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

- **Traefik** at <https://lorehouse.localhost:8443>, forwarding `X-Forwarded-For` the way a homelab proxy does.
  HTTP on <http://localhost:8000> redirects to HTTPS. Containers reach every dev hostname through Traefik too.
- **Lorehouse** with `TRUSTED_PROXIES` set to Traefik's fixed address. A one-shot `zim` service first downloads
  `wikipedia_en_knots_maxi` (13 MB) into the data volume, and Lorehouse adds it to `library.opds` on startup.
  `dev/config.yaml` seeds the settings with that pack, so the updater runs against the real Kiwix catalog at every
  start; signing in as `ada` and calling `POST /api/admin/update` runs it again.
- **Authelia** at <https://auth.lorehouse.localhost:8443> for sign-in. Sign in as `ada` (in `admins`) or `bob`
  (no groups); both passwords are `lorehouse`.
- **Prometheus** at <http://localhost:9091>, scraping `lorehouse:9090` over an internal monitoring network. Lorehouse binds
  its metrics listener to its address on that network only, so nothing on the proxy network can read `/metrics`.

TLS uses a dev CA that the one-shot `certs` service generates into `dev-certs/` (git-ignored) on first start. Lorehouse
trusts it through `SSL_CERT_DIR`. To stop browser warnings, trust `dev-certs/ca.public.crt` in your browser or OS, or
accept the warning once per hostname. `curl --cacert dev-certs/ca.public.crt` works too.

To sign in with **Authentik** instead (Postgres, server and worker, so heavier; the first start takes a minute or two):

```sh
DEV_OIDC_ISSUER_URL=https://authentik.lorehouse.localhost:8443/application/o/lorehouse/ \
  docker compose -f compose.dev.yaml --profile authentik up --build
```

The blueprint in `dev/authentik/` creates the provider, the `admins` group, and the same `ada` and `bob` users.
Authentik's admin UI is at <https://authentik.lorehouse.localhost:8443> (user `akadmin`, password `lorehouse`).
File changes under a macOS bind mount don't always reach Authentik's watcher. After editing the blueprint, run
`docker compose -f compose.dev.yaml --profile authentik exec authentik-worker ak apply_blueprint custom/lorehouse.yaml`.

`docker compose -f compose.dev.yaml down -v` removes everything, including the data volumes.

## Run it natively, with hot reload

```sh
scripts/dev.sh
```

Open <http://localhost:5173> and sign in as `ada` (an admin) or `bob` (no groups); there are no passwords. One
command starts everything, and Ctrl-C stops it all:

- **Vite** on port 5173 with hot reload. It proxies `/api`, `/auth`, `/kiwix`, `/mcp`, `/opensearch.xml`, `/healthz`
  and `/readyz` to the Go server without changing the `Origin` or `Host` headers, so cookies and Origin checks behave
  as in production.
- **The Go server** on `127.0.0.1:8080` (metrics on `127.0.0.1:9090`), with debug logs. It's rebuilt when a Go
  file, an embedded file or `go.mod` changes (edited, added or deleted) and restarted only if the build succeeds; a
  failed build leaves the last server running.
- **The fake OIDC provider** (`internal/auth/authtest/fakeoidc`) on `127.0.0.1:8082`.
- **kiwix-serve and kiwix-manage** (4.0 or newer): the native ones if both are on `PATH`, else the `ghcr.io/kiwix/kiwix-tools`
  image the `Dockerfile` pins, through the wrappers in `dev/kiwix/` (so Docker is needed then, but no Rosetta on
  Apple Silicon). The wrappers mount `DATA_DIR` at the same path and adapt kiwix-serve to a container: its port is
  published on `127.0.0.1` only, SIGHUP (reload the library) and SIGTERM reach it, and it's removed if the Go server
  dies.
- **Data** in `.cache/dev`: the first run downloads `wikipedia_en_knots_maxi` (13 MB, shared with `scripts/e2e.sh`
  in `.cache/zim`) into it, and `dev/config.yaml` seeds the settings with that pack. Delete `.cache/dev` to start
  over.

Every server variable can be overridden from the environment, e.g. `LOG_LEVEL=info scripts/dev.sh`, or
`OIDC_ISSUER_URL=` to run without sign-in. `go run` and `go build` serve a placeholder page at `:8080` instead of
the UI: the real UI is embedded only by the Docker build (`-tags embedui` after copying `web/dist` to
`internal/ui/dist`); during development, Vite serves it. `cd web && npm start` runs Vite alone, against a server you
start yourself.

## Tests and checks

| What                    | Command                                                                                                         |
| ----------------------- | --------------------------------------------------------------------------------------------------------------- |
| Go tests                | `go test -race ./...`                                                                                           |
| Go lint                 | `golangci-lint run` (v2, config in `.golangci.yml`)                                                             |
| Vulnerabilities         | `govulncheck ./...`                                                                                             |
| Go licenses             | `go tool go-licenses check ./... --disallowed_types=forbidden,restricted --ignore github.com/abraham/lorehouse` |
| Web typecheck and build | `cd web && npm run typecheck && npm run build`                                                                  |
| Web unit tests          | `cd web && npm test` (or `npm run test:coverage`; needs `npx playwright install chromium` once)                 |
| npm licenses            | `cd web && npm run licenses:check`                                                                              |
| Formatting (whole repo) | `cd web && npm run format` (or `format:check`); `.svelte` files through `prettier-plugin-svelte`                |
| Web lint                | `cd web && npm run lint` (ESLint with `typescript-eslint` and `eslint-plugin-svelte`)                           |
| Toolchain versions      | `scripts/check-versions.sh`                                                                                     |
| Image smoke test        | `docker build -t lorehouse:dev . && scripts/smoke.sh lorehouse:dev`                                             |
| Browser tests           | `cd web && npx playwright install chromium`, then `scripts/e2e.sh lorehouse:dev`                                |

The smoke test starts the image with a tiny ZIM, read-only and without capabilities as `compose.yaml` runs it, then
checks health, the UI, the kiwix proxy (allowlist, sandbox CSP, alias resolution, cache headers), the content API,
metrics, the Docker health status, `lorehouse backup` and `/licenses/`.

`scripts/e2e.sh` runs the Playwright suite in `web/e2e/` against the image with the knots ZIM and a fake OIDC provider
(`internal/auth/authtest/fakeoidc`, built for the image's architecture and never shipped in it). The provider runs in
the Lorehouse container's network namespace, so `http://127.0.0.1:18081` is the issuer for both the server and the
browser; its sign-in page offers `ada` (in `admins`) and `bob`. The tests cover typeahead, search, the reader and its
sandboxed original view, signing in to bookmark an article and find it in My library, and Settings. `csp.spec.ts`
visits every page as a visitor, a user and an admin and fails on any Content Security Policy violation or uncaught
error, so a change that needs an inline style or script shows up there. On a failure, Playwright
keeps a trace in `web/test-results/` (`npx playwright show-trace …`).

On macOS with Colima, only the home directory is shared with the VM, so run both scripts with
`TMPDIR=$PWD/.cache/tmp` (create it first).

The web unit tests (`npm test` in `web/`) are Vitest in browser mode: every `src/**/*.test.ts` runs in headless
Chromium, with each file in fresh modules, and components render through `vitest-browser-svelte`. The helpers live
in `web/src/test/`: `fetch.ts` replaces `fetch` with routes keyed `"METHOD /path"`, `fixtures.ts` builds API objects,
`admin.ts` resets the Settings pages' state, and `setup.ts` resets the session, library, preferences, URL and storage
between tests. Full page loads go through
`src/lib/location.ts` so tests can spy on them. CI runs `npm run test:coverage`, which fails below the thresholds in
`vite.config.ts`.

## Conventions

- **Requests in the UI are `RemoteData`.** Anything asynchronous is in one of four states: initial, pending, success or
  failure. Loads are a `Remote<T>` shown through `RemoteContent`, which covers loading, the failure and trying again;
  writes are an `Action` with an `ActionStatus`, and disable their button while pending. Never show an empty or default
  value for data that hasn't loaded. Only prefetching and recording history ignore failures, on purpose.
- **Versions live in one place.** Go is set in `go.mod` and Node in `web/package.json` `engines.node`. CI checks that
  the Dockerfile images agree (`scripts/check-versions.sh`).
- **Workflows are locked.** After changing any `uses:` in `.github/workflows/`, run `gh actions-lock` and commit
  `.github/workflows/actions.lock`; the `lint` job runs `gh actions-lock --verify`.
- **One required check.** The `ci-required` job in `ci.yml` needs every other CI job, and the repository ruleset
  requires only `ci-required`. Add each new CI job to its `needs` list in the same change.
- **Read environment variables only in `internal/config`**, through `internal/env`. Required variables have no
  default and fail startup when unset; the rest have defaults. Add a new one there with its type and range.
- **Depend on the database through small interfaces.** Each package that uses `internal/store` declares the methods it
  calls as its own `Store` interface (`settings` calls it `Storage`), and `*store.Store` satisfies all of them. Tests
  still use a real SQLite file; handlers behind the auth guards are tested directly with `auth.WithIdentity`.
- **APIs answer through `internal/httpjson`.** `Write`/`WriteError` for responses, `Decode` for bodies (unknown
  fields are a 400, oversized bodies a 413), and `Fail` for errors: return an `httpjson.Errorf(status, …)` for
  anything the client should see; other errors become a logged 500. Errors are never cached, and the auth guard sets
  `private, no-store` on every signed-in API.
- **No inline styles or scripts in the UI.** The app's CSP allows scripts and styles only from `<PUBLIC_URL>/assets/`
  (not `'self'`, which would include ZIM files under `/kiwix/`): use classes,
  and set dynamic values through the CSSOM (`element.style.setProperty`), which the policy allows.
- **Never copy code** from libzim, libkiwix or kiwix-serve (GPL). Lorehouse only runs kiwix-tools as separate processes.

## Releasing

Push a `v*` tag on a commit of `main` (for example `git tag v1.2.0 && git push origin v1.2.0`). `release.yml`:

1. builds amd64 and runs the smoke test;
2. collects the release assets from the image: `third-party-licenses.tar.gz`; the kiwix-tools, libkiwix, libzim and
   kiwix-build (recipes and patches) source archives at the versions the image names in
   `/licenses/kiwix-tools/SOURCE.md`; and `kiwix-tools-<version>-dependency-sources.tar`, with every other library in
   the static binaries (Xapian, ICU, curl, …) as pinned by that kiwix-build tag, checked against its SHA-256s
   (`scripts/kiwix-sources.py`);
3. creates the GitHub release as a draft with generated notes and those assets;
4. pushes `ghcr.io/abraham/lorehouse` for both architectures as `1.2.0`, `1.2` and `1` (and `latest` unless the tag
   has a `-` suffix, which also marks a pre-release);
5. publishes the release.

It doesn't check CI: `main` only takes commits that passed `ci-required`, so always tag one of those.

The image is never public without its source. A failed run leaves at most a draft, which a rerun replaces. Release
builds restore no caches.

Don't publish the release on GitHub yourself: it would have no assets, and as releases are immutable, it couldn't get any
and its tag couldn't be used again, even after deleting it. The workflow fails before pushing an image for such a tag;
push the next version's tag instead.

When the kiwix-tools image is updated, also set `KIWIX_BUILD_REF` in the Dockerfile to the kiwix-build tag that
first released that version (its `.github/workflows/cd.yml` has the version in `REF_kiwix_tools`, and its
`kiwixbuild/versions.py` has `"kiwix-tools": 0` in `release_versions`).
`scripts/check-versions.sh` fails until they match.

## Dependency updates

Dependabot opens weekly grouped PRs for Go, npm, actions and base images (`.github/dependabot.yml`).
`dependabot-automerge.yml` turns on auto-merge for grouped patch and minor updates, which merge once `ci-required`
passes. Majors, kiwix-tools and the sign-in modules (`go-oidc`, `go-jose`, `x/oauth2`) get their own PRs and wait for review.
Dependabot also updates `actions.lock` in its action PRs.

It needs these repository settings: **Allow auto-merge** (General), Dependabot alerts and security updates (Code
security), and a ruleset on `main` that requires `ci-required`.

## How the pieces fit

- `cmd/lorehouse`: `serve`, `migrate`, `backup`, `healthcheck` and `version` subcommands. `serve.go` wires the
  server: `newApp` builds every part without starting anything, `start` runs the background work, and `serveUntil`
  serves HTTP and shuts down in order (listeners, updater, background services, kiwix-serve, then the database).
- `internal/config`: the environment variables. `Load` reads the server's; `LoadBasic` reads only `DATA_DIR` and
  `LISTEN_ADDR`, for `migrate`, `backup` and `healthcheck`. Both go through `internal/env`, a typed reader (strings,
  bounded integers, choices, absolute paths, listen addresses, `_FILE` secrets) that collects every missing or
  invalid value, so startup lists them all at once.
- `internal/server`: router and middleware (recover → real IP → log → security headers → body limit), the SPA
  handler, and `/healthz` and `/readyz`. Every route is registered with a group, which sets its per-IP rate limit
  and write deadline and labels its logs and metrics (the article route picks between two by its `Purpose` header). It mounts each API behind
  its guard and serves none of their routes itself.
- `internal/httpjson`: JSON responses, request bodies and errors shared by every API, and `Routes`, which gives a
  `ServeMux` JSON 404 and 405 answers.
- `internal/kiwix`:
  - `Supervisor` runs `kiwix-serve` on `127.0.0.1:8081` under `/kiwix`, restarts it with backoff, and reloads it with SIGHUP.
  - `Manager` wraps `kiwix-manage` and reconciles `/data/zim` with `library.opds` at startup.
  - `Proxy` forwards only allowlisted `/kiwix/` routes to primary editions, strips credentials and sandboxes every response.
  - `Client` speaks kiwix-serve's HTTP API (raw entries, full-text search, suggestions, random articles, the catalog).
    Everything else that talks to kiwix-serve goes through it, so its routes and formats are known in this package
    only.
  - A `ZIM` is one installed version of a `Pack`. `Catalog` resolves a pack (such as `wikipedia_en_all_maxi`) to its
    primary edition, the only version users can reach: the pinned one, or else the latest. kiwix-serve's own `-z`
    aliases pick an arbitrary version, so they aren't used.
- `internal/auth`: OIDC sign-in (code flow with PKCE), per-attempt signed login cookies, server-side sessions,
  CSRF checks, page and API guards, RP-initiated and back-channel logout. `internal/auth/authtest`
  is a fake OIDC provider for tests.
- `internal/store`: SQLite (pure Go) with embedded migrations: users, sessions, secrets, audit log, settings, pins
  and update runs.
- `internal/settings`: runtime settings stored in SQLite, seeded once from `config.yaml`, validated, with change
  listeners.
- `internal/updater`: the scheduled updater. Finds each pack's newest release, downloads with resumable SHA-256
  checkpoints, mirror failover, a bandwidth cap and quiet hours, registers the new version, reloads kiwix-serve and
  prunes old versions. It owns pins (`Pin`/`Unpin`), one per pack, which set the primary edition and
  protect it from pruning. A file lock keeps runs
  exclusive.
- `internal/opds`: the Kiwix online library (library.kiwix.org): the newest release of a pack, the metalinks that
  list its size, checksum and mirrors, and catalog browsing for Settings → Library → Add pack.
- `internal/disk`: free and total space of a filesystem (`statfs`).
- `internal/notify`: ntfy, webhook and Healthchecks.io notifications.
- `internal/zim`: a minimal reader of ZIM directories (header, MIME types, paths, titles, redirects); it never
  decompresses content. `internal/zim/zimtest` writes small ZIMs for tests.
- `internal/titleindex`: the title index. One file per ZIM holds a vellum FST over normalized titles and redirects,
  their postings, and the best entries for every 1–3 letter prefix; an external sort bounds memory while building.
  Queries try exact prefixes, then a Levenshtein prefix automaton (1 typo from 4 letters, 2 from 8), and read titles
  back from the ZIM. `Manager` opens indexes as the library changes, builds missing ones, and is the only code that
  creates or deletes index files (the updater calls its `Build` and `Remove`).
- `internal/content`: the `/api/v1` content API (packs, suggest, search, article, random), article cleaning
  (MediaWiki and generic pages; bluemonday, html-to-markdown), its cache, the OpenAPI spec and `/opensearch.xml`.
- `internal/realip`, `internal/ratelimit`, `internal/metrics`: trusted-proxy client IPs, token buckets per key in a
  bounded LRU (per IP, IPv6 by /64, for routes and MCP; per user for `/api/me`), and Prometheus collectors on a
  separate listener.
- `internal/me`: the signed-in user's API under `/api/me` (profile and CSRF token, bookmarks, reading list, history,
  preferences, signing out other devices, delete my data), a per-user rate limit, and the hourly purge of old history and inactive users. Every query is scoped by the
  session's user.
- `internal/admin`: the `/api/admin` API behind Settings (status, settings, upstream catalog, update and download
  controls, versions, index rebuilds, notification tests, logs, audit, whoami, signing everyone out), the SSE hub
  with its replay ring, and the log buffer: a `slog` handler that keeps recent records and streams them.
- `internal/mcp`: the `/mcp` server (official Go SDK, stateless, JSON responses): seven read-only tools and a
  `lorehouse://` resource template over `internal/content`, with the Origin check, the on/off switch, per-IP rate and
  concurrency limits and a global in-flight cap, all read from the runtime settings on each request.
- `internal/ui`: the embedded SPA (or a placeholder without `-tags embedui`).
- `web/`: the Vite + TypeScript + Svelte app, with no router or UI library:
  - `src/lib/`: the API client and types (hand-written from `internal/content/openapi.json`, as `openapi-typescript`
    doesn't support TypeScript 6 yet), routing, the session and CSRF writes, preferences and the installed packs;
  - `src/lib/remote.svelte.ts`: the state of everything asynchronous (see Conventions), which
    `src/components/RemoteContent.svelte` and `ActionStatus.svelte` show;
  - `src/routes/`: home, search, the installed packs (`/packs`, **Library** in the header), the API page (`/developers`, linked from the
    footer), the reader (`/wiki/{pack}` is a pack's main page), and the
    lazily loaded My library (`routes/me/`) and Settings chunks;
  - `src/test/`: helpers for the unit tests, which sit next to the files they test (`*.test.ts`);
  - `e2e/`: the Playwright suite.
