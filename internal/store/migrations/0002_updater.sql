-- Runtime settings (packs, retention, schedule, ...), one JSON document,
-- seeded from config.yaml on first boot and edited in Settings later.
CREATE TABLE settings (
  id         INTEGER PRIMARY KEY CHECK (id = 1),
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);

-- ZIM files (by file name) that pruning must keep.
CREATE TABLE pins (
  file       TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL
);

-- One row per updater run.
CREATE TABLE runs (
  id          INTEGER PRIMARY KEY,
  trigger     TEXT NOT NULL,
  started_at  INTEGER NOT NULL,
  finished_at INTEGER,
  status      TEXT NOT NULL,
  bytes       INTEGER NOT NULL DEFAULT 0,
  error       TEXT NOT NULL DEFAULT '',
  detail      TEXT NOT NULL DEFAULT '{}'
);
