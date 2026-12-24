# Lorehouse

An offline reader for Kiwix ZIM packs such as Wikipedia, kept up to date automatically. It's built for homelabs and runs
as one small container behind your reverse proxy.

![Reading an article: contents beside the text, bookmarks and the reading list a click away](docs/images/reader.png)

| Search as you type, forgiving typos                               | Settings for admins: updates, disk and the library  |
| ----------------------------------------------------------------- | --------------------------------------------------- |
| ![Suggestions for the misspelt "bowlnie"](docs/images/search.png) | ![The Settings dashboard](docs/images/settings.png) |

## Features

- **Always current.** Downloads new versions of your packs on a schedule, verifies them and keeps the newest N. Pin a
  version to stay on it. An old version is only removed once its replacement is installed.
- **Fast reading.** A clean reader with light and dark themes and a table of contents, typo-tolerant search-as-you-type,
  and full-text search.
- **Open to everyone, personal when signed in.** Reading and searching need no account. Signing in with your OIDC
  provider (Authelia, Authentik, …) adds bookmarks, a reading list and history, synced across devices.
- **Settings for admins.** Members of `admins` manage packs, retention, the schedule and bandwidth, and watch downloads live.
- **For tools and AI.** A JSON API, an MCP server at `/mcp`, OpenSearch for your browser's address bar, and Prometheus metrics.
- **Small and locked down.** About 21 MB compressed, amd64 and arm64, distroless, non-root. ZIM pages run in a sandbox.

## Quick start

You need a reverse proxy that serves HTTPS. An OIDC provider is optional: it adds accounts and Settings.

1. Copy [compose.yaml](compose.yaml) and [.env.example](.env.example) (renamed to `.env`) into a directory.
2. In `.env`, set `PUBLIC_URL`, `TRUSTED_PROXIES`, `PROXY_NETWORK`, `OIDC_ISSUER_URL` and `OIDC_CLIENT_ID`.
3. Put your OIDC client secret in a file named `oidc_client_secret`.
4. Optionally pick packs before the first start: copy [config.example.yaml](config.example.yaml) to `config.yaml` and
   uncomment its line in `compose.yaml`.
5. Start it:

```sh
docker compose up -d
```

Open your `PUBLIC_URL`, sign in as an admin, and choose packs under **Settings**.

**Without sign-in:** skip step 3, delete the `OIDC_*` lines from `.env`, and remove the `secrets:` entries from
`compose.yaml`. Everyone can still read and search, but there are no accounts, so there's no Settings page either.

**Storage:** English Wikipedia with images is about 120 GB per version. Two retained versions plus its next download
take roughly 400 GB. Up to two packs can download at once, so budget space for both and plan for 1 TB on an SSD.

## Documentation

- [Development](docs/development.md)
- [Reverse proxy examples](docs/proxy-examples.md): Traefik, Caddy, nginx, NPM, Tailscale, Cloudflare Tunnel
- OIDC setup: [Authelia](docs/oidc-authelia.md), [Authentik](docs/oidc-authentik.md)
- [API](docs/api.md) and [MCP](docs/mcp.md)
- [Operations](docs/operations.md): updates, storage, backups, metrics
- [Security](SECURITY.md): the security model and how to report a vulnerability

## License

Lorehouse is MIT licensed. The image also contains the unmodified GPL-3.0-or-later `kiwix-serve` and `kiwix-manage`,
which run as separate processes. All license texts and source pointers are in `/licenses/` inside the image. Pack
content belongs to its authors (Wikipedia is CC BY-SA).
