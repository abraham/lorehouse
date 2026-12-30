# Operations

## Data directory

Everything lives in `/data` (the `lorehouse-data` volume):

| Path           | What                                                                 |
| -------------- | -------------------------------------------------------------------- |
| `zim/`         | Installed ZIM files, including [your own](#your-own-zim-files).      |
| `incoming/`    | Downloads in progress (`.part` plus a `.part.state` checkpoint).     |
| `index/`       | Title indexes for search-as-you-type, one `.titles` file per ZIM.    |
| `library.opds` | The kiwix-serve library. Rebuilt from `zim/` at every start.         |
| `lorehouse.db` | Settings, accounts, sessions, bookmarks, history and the update log. |
| `config.yaml`  | Optional. Seeds the settings on the first start only.                |

## Updates

On its schedule (default 04:00 daily, in the container's `TZ`), at every start, and as soon as you add a pack in
**Settings**, Lorehouse asks the Kiwix catalog for the newest version of each pack. If it isn't installed yet, Lorehouse:

1. Checks the free space: the download must fit and leave `min_free_gb` spare. If not, the pack is skipped, you get a
   notification, and the run counts as failed until space is freed.
2. Downloads it into `incoming/` from the mirrors in the catalog's metalink, checking the SHA-256 as it goes. Progress
   is checkpointed every GiB, so a restart or a dropped connection resumes from the last checkpoint.
3. Moves it to `zim/`, adds it to the library and reloads kiwix-serve. If adding it fails, the next run checks the file
   already in `zim/` against the SHA-256 and adds it, without downloading it again.
4. Prunes the pack: keeps the newest `keep` versions plus pinned ones and deletes the rest with their indexes.

Old versions are pruned only when the newest version is installed, so a failed download never costs you a version.
Lowering `keep` takes effect on the next run. Files you add to `zim/` by hand are pruned only if they belong to a
configured pack (same name, flavour and language in the ZIM's metadata); pin a version to keep it (see [Packs and versions](#packs-and-versions)).

Only one update run happens at a time, but it can download up to two packs at once if there's enough free disk space.
A pack added during a run can start as soon as a slot is free. In **Settings**, admins can start an update with
**Update now** and **Pause**, **Resume** or **Cancel** each download independently. Cancelling deletes the partial file;
the next run starts that file afresh. A pause doesn't outlast a restart.

`bandwidth_limit_mbps` caps the combined download speed, and all downloads pause during `quiet_hours`. After a run, partial
downloads untouched for seven days are deleted, except the one for a pack's newest version, which resumes whenever
there's space.

## Settings

Members of the admin group find **Settings** in the account menu. Admin access lasts as long as their
Lorehouse session: 30 days, or 7 without a visit. Group changes apply from the next sign-in.

| Page              | What                                                                                                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Dashboard         | The update in progress (live), last and next run, disk space, recent runs, totals of users and data.                                                       |
| Library           | Every pack and its versions: add a pack from the Kiwix catalog, stop updating one, pin, delete, title index status and rebuild; how many versions to keep. |
| Schedule & limits | Update schedule, minimum free space, bandwidth limit, quiet hours, catalog URL.                                                                            |
| Notifications     | ntfy, webhook and Healthchecks.io, with a test button that reports each channel.                                                                           |
| Users & privacy   | History retention, deleting inactive users, signing everyone out.                                                                                          |
| MCP               | The `/mcp` switch and its limits.                                                                                                                          |
| Logs & audit      | Recent log lines (live), the audit trail of admin actions, and what the server sees of your request.                                                       |

Changes apply at once and are recorded in the audit trail (for settings, which sections changed, not their values).
The newest version of a pack you keep can't be deleted, since the next update would download it again; stop
updating the pack first.

Live updates use server-sent events from `/api/admin/events`. They pass through nginx and Nginx Proxy Manager (the
response turns buffering off with `X-Accel-Buffering: no`) and through proxies that close idle connections (a ping
every 15 s). Each stream ends after two minutes, and within 15 seconds once its session ends; the browser reconnects through the sign-in check and catches up on what it missed.
Proxies that buffer whole responses delay them; the pages still work, as each event only refreshes data the
page can reload.

## Packs and versions

A pack is a line of ZIMs, such as `wikipedia_en_knots_maxi`, and each release of it is a version, such as
`wikipedia_en_knots_maxi_2026-10` (or `…_2026-10a`, if Kiwix releases it again that month). Up to `keep` versions stay
installed, but users only see the pack's **primary edition**. That's the latest version, unless you pin another under **Settings → Library**:

- Pinning takes effect at once. Updates still download new versions, but users stay on the pinned one until you unpin it.
- A pack has one pinned version; pinning another replaces it. The pinned version is never pruned.
- Links to a version that isn't primary answer 404, in the reader, the API and `/kiwix/`. Only the raw OPDS feed at
  `/kiwix/catalog/` still lists every version.
- Bookmarks and history open the primary edition. Ones for articles it doesn't have are kept, and work again when they
  come back.

## Your own ZIM files

You can add ZIM files that the Kiwix catalog doesn't have, or that you downloaded or made yourself:

1. Copy the file into `/data/zim/`, not a subfolder. The container's user (uid 65532 unless you set `user:`) must be able
   to read it, and to delete it if you want to use **Delete**.
2. Choose **Scan for new files** in **Settings → Library**, or restart Lorehouse. The page says why if a file can't be added.

The file name becomes the pack's name in links, in lower case, without accents and with `_` for spaces: `My Wiki.zim` is
`my_wiki`. Rename the file first if you want another one. Lorehouse doesn't look for new versions of these packs. To update one yourself:

- End the names with a date, such as `my_wiki_2026-12.zim`, and add the new version next to the old one. Both belong to the
  pack `my_wiki`, and users see the latest.
- Or keep the same name: delete the old file, copy the new one in its place, and scan. Don't write over a file while it's
  in use.

A scan also drops files you've deleted. It works during downloads, but not at the moment a pack is being installed or
deleted. A second copy of a ZIM under another name is skipped. A file that belongs to a pack that's updated automatically
(same name, flavour and language) is pruned like any other version; pin it to keep it.

## Title indexes

Each ZIM gets a title index in `index/` for typo-tolerant search-as-you-type. The updater builds it after verifying a
download and before the new version goes live; at startup, Lorehouse builds any that are missing or from an older
Lorehouse in the background and deletes those of removed versions. Until a version's index is ready, its suggestions come
from kiwix-serve without typo tolerance. Building English Wikipedia's index takes about a minute and a few hundred MB
of memory; the file is a few hundred MB. Indexes can always be rebuilt, so backups can skip them.

## Storage

Plan for `(keep + 1) × pack size` per pack, plus `min_free_gb`. English Wikipedia with images (`wikipedia_en_all`
`maxi`) is about 120 GB per version, so the default `keep: 2` peaks around 400 GB. Use an SSD: search and page reads
are random access.

## Notifications

Set any of `notify.ntfy`, `notify.webhook` or `notify.healthchecks` in Settings (or `config.yaml` before the first
start). Lorehouse notifies when a version is installed, a pack is skipped for space, or a run fails. Healthchecks.io
is pinged after every run (`/fail` on failure, including a pack skipped for space), so a missed ping means the updater
stopped running.

## Health checks

Two endpoints on the main port report on the server. They answer JSON, need no account, are logged only at the
`debug` level, and count against `REQUEST_RATE` like every request.

| Endpoint       | Answers                                                                                                     |
| -------------- | ----------------------------------------------------------------------------------------------------------- |
| `GET /healthz` | 200 `{"status":"ok"}` whenever Lorehouse is running. Use it to tell whether the process is alive.           |
| `GET /readyz`  | 200 `{"status":"ready"}` once kiwix-serve answers; 503 `{"status":"starting"}` while it starts or restarts. |

The image's `HEALTHCHECK` runs `lorehouse healthcheck` every 30 seconds (after a 60-second start period), which calls
`/healthz` on localhost inside the container, so Docker marks the container unhealthy when the server stops answering.
It doesn't depend on the reverse proxy.

Whether the proxy forwards them doesn't matter much: they reveal nothing but "up" and "ready", and nothing outside
needs them. For an uptime monitor, use `/readyz` (it also catches kiwix-serve being down), either through `PUBLIC_URL`
or directly at `lorehouse:8080` from a container on the same network. To keep them private, block `/healthz` and
`/readyz` at the proxy; the container's own check is unaffected.

## Metrics

Prometheus metrics are served on `METRICS_ADDR`. The image leaves them off (`METRICS_ADDR=off`); see `compose.yaml` for
binding them to a monitoring network. Besides the HTTP, rate-limit, kiwix-serve and Go runtime metrics:

| Metric                                        | Meaning                                                                                                  |
| --------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `lorehouse_update_last_run_success`           | 1 if the last run succeeded, 0 if it failed or a pack was skipped for space. Absent until the first run. |
| `lorehouse_update_last_run_timestamp_seconds` | When the last run finished. Absent until the first run.                                                  |
| `lorehouse_download_bytes_total`              | Bytes downloaded.                                                                                        |
| `lorehouse_download_bytes_per_second`         | Combined download speed; 0 when idle.                                                                    |
| `lorehouse_download_progress_ratio`           | Fraction of bytes complete across active downloads.                                                      |
| `lorehouse_download_eta_seconds`              | Longest estimated time left among active, unpaused downloads.                                            |
| `lorehouse_disk_free_bytes`                   | Free space in `/data`.                                                                                   |
| `lorehouse_versions_installed`                | Pack versions (ZIM files) in the library.                                                                |
| `lorehouse_kiwix_up`                          | 1 while kiwix-serve is healthy.                                                                          |
| `lorehouse_title_indexes_loaded`              | Pack versions with a title index open.                                                                   |
| `lorehouse_title_index_build_progress_ratio`  | Fraction of the current title index build done; 0 when idle.                                             |
| `lorehouse_title_index_builds_total{result}`  | Title index builds, `ok` or `failed`.                                                                    |
| `lorehouse_mcp_tool_calls_total{tool,result}` | MCP tool calls; see [MCP](mcp.md).                                                                       |
| `lorehouse_mcp_rejected_total{reason}`        | MCP requests refused: `disabled`, `origin`, `rate` or `concurrency`.                                     |

Useful alerts: `lorehouse_update_last_run_success == 0`, `time() - lorehouse_update_last_run_timestamp_seconds > 2 *
86400`, and `lorehouse_disk_free_bytes` below your `min_free_gb`. The last-run metrics only appear after the first run
finishes, so a fresh install doesn't trigger these alerts.

## User data

Signed-in users' bookmarks, reading lists, history and preferences are stored in `lorehouse.db`. Every hour, history
older than `users.history_retention_days` (default 90) is deleted, and so are users who haven't signed in for
`users.inactive_user_days` (default 365; 0 keeps them), with all their data. Users can pause their history and delete
all their data themselves under **Account**. Admins never see other users' lists.

## Backups

Only `lorehouse.db` holds data you can't download again: users, bookmarks, history and settings. ZIM files and
indexes can be skipped; the updater fetches and rebuilds them.

Back it up while the server runs:

```sh
docker compose exec lorehouse lorehouse backup
```

This writes a consistent copy to `/data/backups/lorehouse-<UTC time>.db` (readable only by the container user) and
prints its path. Give a file name to write somewhere else in the container, such as another mounted volume. It never
overwrites a file. Copy the backups off the host with your usual tools, and delete old ones; Lorehouse doesn't.

A filesystem snapshot (ZFS, Btrfs) of the whole volume also works, since it includes the WAL files next to the
database.

To restore:

1. `docker compose stop lorehouse`
2. Replace `lorehouse.db` in the volume with the backup, and delete `lorehouse.db-wal` and `lorehouse.db-shm` next to it.
   The file must be owned by uid 65532 (or the `user:` set in compose).
3. `docker compose start lorehouse`. Migrations bring an older backup up to date.

Signed-in sessions are in the database too, so a restore signs everyone out of sessions created since the backup.

## Upgrades

Change `LOREHOUSE_TAG` (or pull `latest`) and run `docker compose up -d`. Database migrations run at startup. An update
interrupted by the restart resumes from its last checkpoint once Lorehouse is back up.

Lorehouse 0.2.3 and older kept the library in `library.xml`, which kiwix-tools 4 can't read. Newer versions rebuild it
as `library.opds` from the files in `zim/` on their first start and ignore `library.xml`. Keep that file if you might go
back to an older version; otherwise you can delete it.
