# Development

## Requirements

- Go: the version in `go.mod` or newer.
- Node.js: the major in `web/package.json` `engines.node`.
- Docker with Compose and buildx (for the image and the dev stack).

## Run the whole stack in Docker

```sh
docker compose -f compose.dev.yaml up --build
```

This builds the image from this checkout and starts:

- **Traefik** at <https://lorehouse.localhost:8443>, with its self-signed certificate (accept it in the browser),
  forwarding `X-Forwarded-For` the way a homelab proxy does. HTTP on <http://localhost:8000> redirects to HTTPS.
- **Lorehouse** with `TRUSTED_PROXIES` set to Traefik's fixed address. A one-shot `zim` service first downloads
  `wikipedia_en_knots_maxi` (13 MB) into the data volume, and Lorehouse adds it to `library.xml` on startup.
- **Prometheus** at <http://localhost:9091>, scraping `lorehouse:9090` over an internal monitoring network. Lorehouse binds
  its metrics listener to its address on that network only, so nothing on the proxy network can read `/metrics`.

`docker compose -f compose.dev.yaml down -v` removes everything, including the data volume.

## Work on the web UI

`npm start` runs Vite on <http://localhost:5173> with hot reload. It proxies `/api`, `/auth`, `/kiwix`, `/mcp`,
`/opensearch.xml`, `/healthz` and `/readyz` to a Go server on `http://localhost:8080`, without changing the `Origin`
or `Host` headers, so cookies and Origin checks behave as in production.

Run the Go server natively next to it:

```sh
PUBLIC_URL=http://localhost:5173 TRUSTED_PROXIES=127.0.0.1 DATA_DIR=$PWD/.cache/data \
KIWIX_SERVE=/path/to/kiwix-serve KIWIX_MANAGE=/path/to/kiwix-manage \
  go run ./cmd/lorehouse serve

cd web && npm start
```

- Get `kiwix-serve` and `kiwix-manage` 3.8.2 (the version pinned in the `Dockerfile`) from
  <https://download.kiwix.org/release/kiwix-tools/>. macOS builds are x86_64 only, so Apple Silicon needs Rosetta 2;
  otherwise use the Docker stack above.
- Put `.zim` files in `$DATA_DIR/zim/`. They are registered on startup.
- `http://` is accepted for `PUBLIC_URL` only on `localhost`.
- Without kiwix-serve, the UI still loads and `/readyz` reports `starting`.

`go run` serves a placeholder page instead of the UI. The real UI is embedded only by the Docker build (`-tags embedui`
after copying `web/dist` to `internal/ui/dist`); during development, Vite serves it.

## Tests and checks

| What                    | Command                                                                                                         |
| ----------------------- | --------------------------------------------------------------------------------------------------------------- |
| Go tests                | `go test -race ./...`                                                                                           |
| Go lint                 | `golangci-lint run` (v2, config in `.golangci.yml`)                                                             |
| Vulnerabilities         | `govulncheck ./...`                                                                                             |
| Go licenses             | `go tool go-licenses check ./... --disallowed_types=forbidden,restricted --ignore github.com/abraham/lorehouse` |
| Web typecheck and build | `cd web && npm run typecheck && npm run build`                                                                  |
| npm licenses            | `cd web && npm run licenses:check`                                                                              |
| Formatting (whole repo) | `cd web && npm run format` (or `format:check`)                                                                  |
| Toolchain versions      | `scripts/check-versions.sh`                                                                                     |
| Image smoke test        | `docker build -t lorehouse:dev . && scripts/smoke.sh lorehouse:dev`                                             |

The smoke test starts the image with a tiny ZIM, then checks health, the UI, the kiwix proxy (allowlist, sandbox CSP,
alias resolution, cache headers), metrics, the Docker health status and `/licenses/`.

## Conventions

- **Versions live in one place.** Go is set in `go.mod` and Node in `web/package.json` `engines.node`. CI checks that
  the Dockerfile images agree (`scripts/check-versions.sh`).
- **Workflows are locked.** After changing any `uses:` in `.github/workflows/`, run `gh actions-lock` and commit
  `.github/workflows/actions.lock`; the `lint` job runs `gh actions-lock --verify`.
- **One required check.** The `ci-required` job in `ci.yml` needs every other CI job, and the repository ruleset
  requires only `ci-required`. Add each new CI job to its `needs` list in the same change.
- **Never copy code** from libzim, libkiwix or kiwix-serve (GPL). Lorehouse only runs kiwix-tools as separate processes.

## How the pieces fit

- `cmd/lorehouse`: `serve`, `healthcheck` and `version` subcommands.
- `internal/config`: environment configuration and validation.
- `internal/server`: router and middleware (recover → real IP → log → security headers → rate limits and write
  deadlines), the SPA handler, and `/healthz` and `/readyz`.
- `internal/kiwix`:
  - `Supervisor` runs `kiwix-serve` on `127.0.0.1:8081` under `/kiwix`, restarts it with backoff, and reloads it with SIGHUP.
  - `Manager` wraps `kiwix-manage` and reconciles `/data/zim` with `library.xml` at startup.
  - `Proxy` forwards only allowlisted `/kiwix/` routes, strips credentials and sandboxes every response.
  - `Catalog` resolves undated book names (such as `wikipedia_en_all_maxi`) to the newest dated version. kiwix-serve's
    own `-z` aliases pick an arbitrary version, so they aren't used.
- `internal/realip`, `internal/ratelimit`, `internal/metrics`: trusted-proxy client IPs, per-IP token buckets, and
  Prometheus collectors on a separate listener.
- `internal/ui`: the embedded SPA (or a placeholder without `-tags embedui`).
- `web/`: the Vite + TypeScript + Svelte app.
