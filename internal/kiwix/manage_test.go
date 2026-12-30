// SPDX-License-Identifier: MIT

package kiwix

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

// zimFolder is a ZIM directory with its library, for a fake kiwix-manage.
type zimFolder struct {
	*Manager
	t   *testing.T
	dir string
}

func newZIMFolder(t *testing.T) zimFolder {
	t.Helper()
	dir := t.TempDir()
	f := zimFolder{&Manager{Bin: fakeBin(t, "kiwix-manage"), Library: filepath.Join(dir, "library.opds")}, t, filepath.Join(dir, "zim")}
	if err := os.Mkdir(f.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureLibrary(f.Library); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f zimFolder) path(name string) string { return filepath.Join(f.dir, name) }

func (f zimFolder) write(name string, id byte) {
	f.t.Helper()
	zimtest.Write(f.t, f.path(name), []zimtest.Entry{{Path: "A"}}, zimtest.Options{UUID: [16]byte{id}})
}

// reconcile checks what changed, by file name ("+a" added, "~a" replaced,
// "-a" removed), and what the library has afterwards.
func (f zimFolder) reconcile(changes, library string) Changes {
	f.t.Helper()
	c, err := f.Reconcile(f.t.Context(), f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for sign, paths := range map[string][]string{"+": c.Added, "~": c.Replaced, "-": c.Removed} {
		for _, p := range paths {
			got = append(got, sign+strings.TrimSuffix(filepath.Base(p), ".zim"))
		}
	}
	slices.Sort(got)
	if s := strings.Join(got, " "); s != changes {
		f.t.Errorf("changes = %q, want %q", s, changes)
	}
	lib, err := f.Read()
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, z := range lib.ZIMs {
		names = append(names, z.URLName())
	}
	slices.Sort(names)
	if s := strings.Join(names, " "); s != library {
		f.t.Errorf("library = %q, want %q", s, library)
	}
	return c
}

func TestReconcile(t *testing.T) {
	f := newZIMFolder(t)
	f.write("a_2026-01.zim", 1)
	f.write("gone_2025-01.zim", 2)
	f.reconcile("+a_2026-01 +gone_2025-01", "a_2026-01 gone_2025-01")

	f.write("b_2026-02.zim", 3)
	if err := os.Remove(f.path("gone_2025-01.zim")); err != nil {
		t.Fatal(err)
	}
	f.reconcile("+b_2026-02 -gone_2025-01", "a_2026-01 b_2026-02")
	f.reconcile("", "a_2026-01 b_2026-02")
}

func TestReconcileSaysWhyFilesAreSkipped(t *testing.T) {
	f := newZIMFolder(t)
	f.write("good.zim", 1)
	f.write("half.zim", 2)
	if err := os.Truncate(f.path("half.zim"), 90); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.path("sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write("sub/nested.zim", 3)
	f.write("secret.zim", 4)
	if err := os.Chmod(f.path("secret.zim"), 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"junk.zim", "._good.zim", "notes.txt"} {
		if err := os.WriteFile(f.path(name), []byte("junk"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := f.reconcile("+good", "good")
	want := map[string]string{"half.zim": "incomplete", "junk.zim": "isn’t a ZIM", "nested.zim": "subfolder", "secret.zim": "permissions"}
	if os.Getuid() == 0 {
		delete(want, "secret.zim") // root can read it
	}
	for _, s := range c.Skipped {
		name := filepath.Base(s.Path)
		if want[name] == "" || !strings.Contains(s.Reason, want[name]) {
			t.Errorf("%s skipped: %q, want %q", name, s.Reason, want[name])
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("not reported: %v", want)
	}
}

// A second file with a ZIM's ID would replace the first in the library, and
// the first would replace it again the next time.
func TestReconcileKeepsTheFirstCopy(t *testing.T) {
	f := newZIMFolder(t)
	f.write("b.zim", 1)
	f.reconcile("+b", "b")
	f.write("a.zim", 1)
	for range 2 {
		c := f.reconcile("", "b")
		if len(c.Skipped) != 1 || filepath.Base(c.Skipped[0].Path) != "a.zim" || !strings.Contains(c.Skipped[0].Reason, "copy of b.zim") {
			t.Errorf("skipped = %+v", c.Skipped)
		}
	}
	if err := os.Remove(f.path("b.zim")); err != nil {
		t.Fatal(err)
	}
	f.reconcile("+a -b", "a")
}

// kiwix-serve would serve only one of them.
func TestReconcileSkipsClashingNames(t *testing.T) {
	f := newZIMFolder(t)
	f.write("my_wiki.zim", 1)
	f.reconcile("+my_wiki", "my_wiki")
	f.write("My Wiki.zim", 2)
	c := f.reconcile("", "my_wiki")
	if len(c.Skipped) != 1 || !strings.Contains(c.Skipped[0].Reason, "the same as my_wiki.zim’s") {
		t.Errorf("skipped = %+v", c.Skipped)
	}
}

func TestReconcileNoticesReplacedFiles(t *testing.T) {
	f := newZIMFolder(t)
	f.write("wiki.zim", 1)
	f.write("other.zim", 2)
	f.reconcile("+other +wiki", "other wiki")
	f.write("wiki.zim", 3)
	if err := os.Truncate(f.path("wiki.zim"), 90); err != nil {
		t.Fatal(err)
	}
	if c := f.reconcile("", "other wiki"); len(c.Skipped) != 1 || !strings.Contains(c.Skipped[0].Reason, "incomplete") {
		t.Errorf("half copied: skipped = %+v", c.Skipped)
	}
	f.write("wiki.zim", 3)
	f.reconcile("~wiki", "other wiki")
	lib, _ := f.Read()
	if i := slices.IndexFunc(lib.ZIMs, func(z ZIM) bool { return z.File() == "wiki.zim" }); lib.ZIMs[i].ID[:2] != "03" {
		t.Errorf("wiki.zim still has ID %s", lib.ZIMs[i].ID)
	}
	f.write("wiki.zim", 2) // now a copy of other.zim
	f.reconcile("-wiki", "other")
}
