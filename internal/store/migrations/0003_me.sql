-- Signed-in users' own data. Every query is scoped by user_id from the
-- session, and every row goes with its user (ON DELETE CASCADE).

-- book_name is the undated alias (wikipedia_en_all_maxi), so a bookmark opens
-- the newest version; version_date (2026-08) is the version it was saved from.
CREATE TABLE bookmarks (
  id           INTEGER PRIMARY KEY,
  user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  book_name    TEXT NOT NULL,
  path         TEXT NOT NULL,
  title        TEXT NOT NULL,
  version_date TEXT NOT NULL DEFAULT '',
  list         TEXT NOT NULL CHECK (list IN ('bookmarks', 'reading')),
  note         TEXT NOT NULL DEFAULT '',
  read_at      INTEGER, -- reading list only: NULL = unread
  created_at   INTEGER NOT NULL,
  UNIQUE (user_id, book_name, path, list)
);
CREATE INDEX bookmarks_user ON bookmarks (user_id, list, created_at);

CREATE TABLE history (
  id           INTEGER PRIMARY KEY,
  user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  book_name    TEXT NOT NULL,
  version_date TEXT NOT NULL DEFAULT '',
  path         TEXT NOT NULL,
  title        TEXT NOT NULL,
  viewed_at    INTEGER NOT NULL
);
CREATE INDEX history_user ON history (user_id, viewed_at);
CREATE INDEX history_viewed ON history (viewed_at);

CREATE TABLE preferences (
  user_id INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  json    TEXT NOT NULL
);
