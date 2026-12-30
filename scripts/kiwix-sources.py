#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Collects the source of every library in the image's static kiwix-tools.

Usage: scripts/kiwix-sources.py SOURCE.md OUT_DIR

SOURCE.md is /licenses/kiwix-tools/SOURCE.md from the image. It names the
kiwix-tools, libkiwix and libzim versions the binaries report, and the
kiwix-build tag that built them (KIWIX_BUILD_REF in the Dockerfile).

The script checks that tag against the binaries: its cd.yml must build the same
three versions, and its versions.py mark kiwix-tools as first built there. It then follows
the build recipes from kiwix-tools through every dependency and downloads each
pinned archive (sources and meson patches), verifying its SHA-256. libzim,
libkiwix and kiwix-tools themselves are git clones in kiwix-build; the release
attaches their tagged archives separately.

OUT_DIR gets kiwix-tools-<version>-dependency-sources.tar with the archives
and a SHA256SUMS file.
"""

import ast
import hashlib
import io
import re
import sys
import tarfile
import tempfile
import urllib.request
from pathlib import Path

# Built from git (attached separately) or only used by kiwix-build's tests.
NOT_ARCHIVES = {"kiwix-tools", "libkiwix", "libzim", "zim-testing-suite"}


def fetch(url: str) -> bytes:
    req = urllib.request.Request(url, headers={"User-Agent": "lorehouse-release"})
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=300) as resp:
                return resp.read()
        except OSError:
            if attempt == 2:
                raise
    raise AssertionError("unreachable")


def source_md(path: Path) -> dict:
    text = path.read_text()
    found = {
        "kiwix-tools": re.search(r"^# kiwix-tools (\S+)", text, re.M),
        "libkiwix": re.search(r"^libkiwix (\S+)", text, re.M),
        "libzim": re.search(r"^\+ libzim (\S+)", text, re.M),
        "ref": re.search(r"kiwix-build/archive/refs/tags/([^/\s]+)\.tar\.gz", text),
    }
    missing = [k for k, m in found.items() if not m]
    if missing:
        sys.exit(f"{path}: can't find {', '.join(missing)}")
    return {k: m.group(1) for k, m in found.items()}


def dict_literal(tree: ast.Module, name: str) -> dict:
    for node in tree.body:
        if isinstance(node, ast.Assign) and any(isinstance(t, ast.Name) and t.id == name for t in node.targets):
            return ast.literal_eval(node.value)
    sys.exit(f"versions.py: no {name}")


def is_windows_test(test: ast.expr) -> bool:
    return "Windows" in ast.unparse(test)


class Recipe(ast.NodeVisitor):
    """Reads a dependency module: its name, the dependencies it lists, and
    its Remotefile archives, skipping Windows-only branches."""

    def __init__(self):
        self.name = None
        self.deps: set[str] = set()
        self.archives: list[ast.Call] = []

    def visit_If(self, node: ast.If):
        if is_windows_test(node.test):
            for child in node.orelse:
                self.visit(child)
        else:
            self.generic_visit(node)

    def visit_Assign(self, node: ast.Assign):
        targets = [t.id for t in node.targets if isinstance(t, ast.Name)]
        if "name" in targets and isinstance(node.value, ast.Constant) and self.name is None:
            self.name = node.value.value
        if {"dependencies", "deps"} & set(targets) and isinstance(node.value, ast.List):
            self.deps |= {e.value for e in node.value.elts if isinstance(e, ast.Constant)}
        self.generic_visit(node)

    def visit_Return(self, node: ast.Return):
        # get_dependencies() returning a literal list, or deps + ["x"].
        for sub in ast.walk(node):
            if isinstance(sub, ast.List):
                self.deps |= {e.value for e in sub.elts if isinstance(e, ast.Constant) and isinstance(e.value, str)}
        self.generic_visit(node)

    def visit_Call(self, node: ast.Call):
        if isinstance(node.func, ast.Name) and node.func.id == "Remotefile":
            self.archives.append(node)
        self.generic_visit(node)


def main() -> None:
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    want = source_md(Path(sys.argv[1]))
    out = Path(sys.argv[2])
    out.mkdir(parents=True, exist_ok=True)
    ref = want["ref"]

    with tempfile.TemporaryDirectory() as tmp:
        tarfile.open(fileobj=io.BytesIO(fetch(f"https://github.com/kiwix/kiwix-build/archive/refs/tags/{ref}.tar.gz"))).extractall(
            tmp, filter="data"
        )
        repo = next(Path(tmp).iterdir())
        root = repo / "kiwixbuild"

        built = dict(re.findall(r"^ +REF_(\w+): (\S+)$", (repo / ".github/workflows/cd.yml").read_text(), re.M))
        for project in ("kiwix-tools", "libkiwix", "libzim"):
            version = built.get(project.replace("-", "_"))
            if version != want[project]:
                sys.exit(f"kiwix-build {ref} builds {project} {version}, the image has {want[project]}")
        release = dict_literal(ast.parse((root / "versions.py").read_text()), "release_versions")
        if release.get("kiwix-tools") != 0:
            sys.exit(f"kiwix-build {ref} didn't build kiwix-tools {want['kiwix-tools']} (release_versions is {release.get('kiwix-tools')})")

        prefix = re.search(r'REMOTE_PREFIX = "([^"]+)"', (root / "utils.py").read_text()).group(1)
        recipes = {}
        for path in sorted((root / "dependencies").glob("*.py")):
            r = Recipe()
            r.visit(ast.parse(path.read_text()))
            if r.name:
                recipes[r.name] = r

        todo, seen = ["kiwix-tools"], set()
        while todo:
            name = todo.pop()
            if name in seen:
                continue
            if name not in recipes:
                sys.exit(f"kiwix-build {ref}: no recipe for dependency {name}")
            seen.add(name)
            todo.extend(recipes[name].deps)

        archives = []
        for name in sorted(seen - NOT_ARCHIVES):
            if not recipes[name].archives:
                sys.exit(f"kiwix-build {ref}: {name} has no source archive")
            for call in recipes[name].archives:
                try:
                    args = [ast.literal_eval(a) for a in call.args]
                except ValueError:
                    sys.exit(f"kiwix-build {ref}: can't read {name}'s archive: {ast.unparse(call)}")
                file, sha256 = args[0], args[1]
                archives.append((name, file, sha256, args[2] if len(args) > 2 else prefix + file))

    bundle = out / f"kiwix-tools-{want['kiwix-tools']}-dependency-sources.tar"
    sums = []
    with tarfile.open(bundle, "w") as tar:
        for name, file, sha256, url in archives:
            data = fetch(url)
            got = hashlib.sha256(data).hexdigest()
            if sha256 and got != sha256:
                sys.exit(f"{url}: sha256 {got}, kiwix-build {ref} pins {sha256}")
            sums.append(f"{got}  {file}\n")
            info = tarfile.TarInfo(file)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
            print(f"{name}: {file} ({len(data) // 1024} KiB)")
        readme = (
            f"Source archives and build patches of the libraries in the static kiwix-tools {want['kiwix-tools']}\n"
            f"binaries, as pinned by kiwix-build {ref} (https://github.com/kiwix/kiwix-build/tree/{ref}).\n"
            "kiwix-build's own archive (recipes and patches) and the kiwix-tools, libkiwix and libzim archives\n"
            "are attached to the same Lorehouse release.\n"
        ).encode()
        for file, data in (("SHA256SUMS", "".join(sums).encode()), ("README", readme)):
            info = tarfile.TarInfo(file)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    print(bundle)


if __name__ == "__main__":
    main()
