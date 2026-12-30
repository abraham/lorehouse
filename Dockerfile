# syntax=docker/dockerfile:1
# Lorehouse image: the Go server with the embedded web UI, plus the static
# kiwix-serve and kiwix-manage binaries, on distroless as uid/gid 65532.
# No stage runs target-architecture code, so arm64 builds natively on amd64
# runners (and vice versa) without QEMU.

# 1. Web UI: plain JS/CSS, built once for every architecture.
FROM --platform=$BUILDPLATFORM node:26@sha256:92161bd46fb90ae229ff170d73c37f231bb152f52d2264b72b8ac5d00c760f21 AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ ./
RUN npm run build && npm run notices

# 2. Go binary, cross-compiled, plus license texts of every linked module.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY LICENSE ./
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=web /src/web/dist/ internal/ui/dist/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -tags embedui -ldflags "-s -w -X main.version=${VERSION}" -o /out/lorehouse ./cmd/lorehouse
# go-licenses is built for the build platform; GOOS/GOARCH only select which packages it inspects.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -o /usr/local/bin/go-licenses github.com/google/go-licenses/v2 \
    && export GOOS=$TARGETOS GOARCH=$TARGETARCH \
    && go-licenses save ./cmd/lorehouse --save_path /out/licenses/go --ignore github.com/abraham/lorehouse 2>/dev/null \
    && go-licenses report ./cmd/lorehouse --ignore github.com/abraham/lorehouse 2>/dev/null > /out/go-licenses.csv
COPY --from=web /src/web/dist-licenses/ /out/licenses/npm/
COPY --from=web /src/web/dist-licenses.csv /out/npm-licenses.csv
RUN { \
      echo 'Third-party software in this image'; \
      echo '=================================='; \
      echo; \
      echo 'Lorehouse itself is MIT licensed: /licenses/LICENSE.'; \
      echo; \
      echo 'Go modules linked into /usr/local/bin/lorehouse (license texts in /licenses/go/):'; \
      echo; \
      awk -F, '{ printf "  %-70s %-14s %s\n", $1, $3, $2 }' /out/go-licenses.csv; \
      echo; \
      echo 'npm packages bundled into the web UI (license texts in /licenses/npm/):'; \
      echo; \
      tail -n +2 /out/npm-licenses.csv | tr -d '"' | awk -F, '{ printf "  %-70s %-14s %s\n", $1, $2, $3 }'; \
      echo; \
      echo 'kiwix-tools (GPL-3.0-or-later): /usr/local/bin/kiwix-serve and /usr/local/bin/kiwix-manage.'; \
      echo 'They run as separate processes. See /licenses/kiwix-tools/COPYING and SOURCE.md.'; \
    } > /out/licenses/THIRD_PARTY_NOTICES \
    && mkdir -p /out/data/zim /out/data/index /out/data/incoming

# 3. kiwix-tools for the target platform: supplies files only, never runs.
FROM ghcr.io/kiwix/kiwix-tools:4.0.0@sha256:96585af44d68af5b845b72556703827500f1badd438bec2ccf4981df97ca59c3 AS kiwix

# The same tag and digest on the build platform, so --version runs natively.
FROM --platform=$BUILDPLATFORM ghcr.io/kiwix/kiwix-tools:4.0.0@sha256:96585af44d68af5b845b72556703827500f1badd438bec2ccf4981df97ca59c3 AS kiwix-meta
# The kiwix-build tag that built these binaries: the one that first releases this
# kiwix-tools version (REF_kiwix_tools in its cd.yml, and "kiwix-tools": 0 in its
# versions.py). Update it with the kiwix-tools image; scripts/check-versions.sh
# checks they match.
ARG KIWIX_BUILD_REF=r_122
RUN set -e; mkdir -p /licenses/kiwix-tools; \
    out=$(kiwix-serve --version); \
    v=$(echo "$out" | awk 'NR==1 { print $2 }'); \
    dep() { echo "$out" | grep -m1 -E "^(\+ )?$1 " | awk '{ print $NF }'; }; \
    { \
      echo "# kiwix-tools $v"; \
      echo; \
      echo "/usr/local/bin/kiwix-serve and /usr/local/bin/kiwix-manage are the unmodified static release binaries of"; \
      echo "kiwix-tools $v, copied from ghcr.io/kiwix/kiwix-tools:$v. They are licensed under GPL-3.0-or-later (see COPYING)."; \
      echo "Lorehouse runs them as separate processes and does not link to them."; \
      echo; \
      echo 'Versions reported by `kiwix-serve --version`:'; \
      echo; echo '```'; echo "$out"; echo '```'; echo; \
      echo '## Source'; \
      echo; \
      echo "- kiwix-tools $v: https://github.com/kiwix/kiwix-tools/archive/refs/tags/$v.tar.gz"; \
      echo "- libkiwix $(dep libkiwix): https://github.com/kiwix/libkiwix/archive/refs/tags/$(dep libkiwix).tar.gz"; \
      echo "- libzim $(dep libzim): https://github.com/openzim/libzim/archive/refs/tags/$(dep libzim).tar.gz"; \
      echo "- kiwix-build $KIWIX_BUILD_REF, the static build recipes and patches: https://github.com/kiwix/kiwix-build/archive/refs/tags/$KIWIX_BUILD_REF.tar.gz"; \
      echo "- Every other bundled library (Xapian, ICU, curl, libmicrohttpd, pugixml, zstd, xz, zlib, ...), as pinned by"; \
      echo "  kiwix-build $KIWIX_BUILD_REF: kiwix-tools-$v-dependency-sources.tar"; \
      echo; \
      echo "Each Lorehouse release attaches all of these archives: https://github.com/abraham/lorehouse/releases"; \
    } > /licenses/kiwix-tools/SOURCE.md

# 4. Runtime.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION=dev
LABEL org.opencontainers.image.title="Lorehouse" \
      org.opencontainers.image.description="An offline reader for Kiwix ZIM packs such as Wikipedia" \
      org.opencontainers.image.source="https://github.com/abraham/lorehouse" \
      org.opencontainers.image.licenses="MIT AND GPL-3.0-or-later" \
      org.opencontainers.image.version="${VERSION}"
COPY --from=kiwix /usr/local/bin/kiwix-serve /usr/local/bin/kiwix-manage /usr/local/bin/
COPY --from=build /out/lorehouse /usr/local/bin/lorehouse
COPY LICENSE /licenses/LICENSE
COPY licenses/kiwix-tools/COPYING /licenses/kiwix-tools/COPYING
COPY --from=kiwix-meta /licenses/kiwix-tools/SOURCE.md /licenses/kiwix-tools/SOURCE.md
COPY --from=build /out/licenses/ /licenses/
COPY --from=build --chown=65532:65532 /out/data /data
ENV DATA_DIR=/data LISTEN_ADDR=:8080 METRICS_ADDR=off
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --start-interval=2s CMD ["/usr/local/bin/lorehouse", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/lorehouse"]
CMD ["serve"]
