# Operations

## Data directory

Everything lives in `/data` (the `lorehouse-data` volume):

| Path           | What                                                                 |
| -------------- | -------------------------------------------------------------------- |
| `zim/`         | Installed ZIM files. You can also drop files here by hand.           |
| `incoming/`    | Downloads in progress (`.part` plus a `.part.state` checkpoint).     |
| `index/`       | Title indexes for search-as-you-type, one `.titles` file per ZIM.    |
| `library.xml`  | The kiwix-serve library. Rebuilt from `zim/` at every start.         |
| `lorehouse.db` | Settings, accounts, sessions, bookmarks, history and the update log. |
| `config.yaml`  | Optional. Seeds the settings on the first start only.                |

## Updates

On its schedule (default 04:00 daily, in the container's `TZ`), Lorehouse asks the Kiwix catalog for the newest
version of each pack. If it isn't installed yet, Lorehouse:

1. Checks the free space: the download must fit and leave `min_free_gb` spare. If not, the pack is skipped, you get a
   notification, and the run counts as failed until space is freed.
2. Downloads it into `incoming/` from the mirrors in the catalog's metalink, checking the SHA-256 as it goes. Progress
   is checkpointed every GiB, so a restart or a dropped connection resumes from the last checkpoint.
3. Moves it to `zim/`, adds it to the library and reloads kiwix-serve. If adding it fails, the next run checks the file
   already in `zim/` against the SHA-256 and adds it, without downloading it again.
4. Prunes the pack: keeps the newest `keep` versions plus pinned ones and deletes the rest with their indexes.

Old versions are pruned only when the newest version is installed, so a failed download never costs you a version.
Lowering `keep` takes effect on the next run. Files you add to `zim/` by hand are pruned only if they belong to a
configured pack (same name, flavour and language in the ZIM's metadata); pin a version to keep it.

Admins can start a run now with **Settings → Update now** (`POST /api/admin/update`). Only one run happens at a time;
the status, the current download and the last ten runs are at `GET /api/admin/status`.

`bandwidth_limit_mbps` caps the download speed, and downloads pause during `quiet_hours`. After a run, partial
downloads untouched for seven days are deleted, except the one for a pack's newest version, which resumes whenever
there's space.

## Title indexes

Each ZIM gets a title index in `index/` for typo-tolerant search-as-you-type. The updater builds it after verifying a
download and before the new version goes live; at startup, Lorehouse builds any that are missing or from an older
Lorehouse in the background and deletes those of removed books. Until a book's index is ready, its suggestions come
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

## Metrics

Prometheus metrics are served on `METRICS_ADDR` (see `compose.yaml` for binding it to a monitoring network). Besides
the HTTP, rate-limit, kiwix-serve and Go runtime metrics:

| Metric                                        | Meaning                                                                                                  |
| --------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `lorehouse_update_last_run_success`           | 1 if the last run succeeded, 0 if it failed or a pack was skipped for space. Absent until the first run. |
| `lorehouse_update_last_run_timestamp_seconds` | When the last run finished. Absent until the first run.                                                  |
| `lorehouse_download_bytes_total`              | Bytes downloaded.                                                                                        |
| `lorehouse_download_bytes_per_second`         | Current speed; 0 when idle.                                                                              |
| `lorehouse_download_progress_ratio`           | Fraction of the current download done.                                                                   |
| `lorehouse_download_eta_seconds`              | Time left for the current download.                                                                      |
| `lorehouse_disk_free_bytes`                   | Free space in `/data`.                                                                                   |
| `lorehouse_books_installed`                   | ZIM files in the library.                                                                                |
| `lorehouse_kiwix_up`                          | 1 while kiwix-serve is healthy.                                                                          |
| `lorehouse_title_indexes_loaded`              | Books with a title index open.                                                                           |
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

Only `lorehouse.db` holds data you can't download again. The image has no shell, so back it up from the host while
the container is stopped, or take a filesystem snapshot (ZFS, Btrfs) of the whole volume, which includes the WAL files
next to the database. ZIM files and indexes can be skipped: the updater fetches them again.

## Upgrades

Change `LOREHOUSE_TAG` (or pull `latest`) and run `docker compose up -d`. Database migrations run at startup. An update
interrupted by the restart resumes from its last checkpoint on the next run.
