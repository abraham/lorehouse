-- Bootstrap secrets (e.g. the auth-cookie HMAC key), generated on first boot.
CREATE TABLE secrets (
  name       TEXT PRIMARY KEY,
  value      BLOB NOT NULL,
  created_at INTEGER NOT NULL
);

-- People who have signed in, keyed by the provider's (iss, sub), never by email.
CREATE TABLE users (
  id             INTEGER PRIMARY KEY,
  iss            TEXT NOT NULL,
  sub            TEXT NOT NULL,
  email          TEXT NOT NULL DEFAULT '',
  name           TEXT NOT NULL DEFAULT '',
  history_paused INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL,
  last_login_at  INTEGER NOT NULL,
  UNIQUE (iss, sub)
);

-- Server-side sessions. id is the SHA-256 of the cookie value, so a copy of
-- the database doesn't contain usable session cookies. Times are Unix seconds.
CREATE TABLE sessions (
  id               TEXT PRIMARY KEY,
  user_id          INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  created_at       INTEGER NOT NULL,
  last_seen_at     INTEGER NOT NULL,
  expires_at       INTEGER NOT NULL,
  authenticated_at INTEGER NOT NULL,
  auth_time_known  INTEGER NOT NULL,
  groups           TEXT NOT NULL DEFAULT '[]',
  csrf_token       TEXT NOT NULL,
  id_token         TEXT NOT NULL DEFAULT '',
  sid              TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_sid ON sessions (sid) WHERE sid != '';

-- Admin actions only; reading activity is never audited.
CREATE TABLE audit (
  id      INTEGER PRIMARY KEY,
  at      INTEGER NOT NULL,
  user_id INTEGER REFERENCES users (id) ON DELETE SET NULL,
  action  TEXT NOT NULL,
  detail  TEXT NOT NULL DEFAULT '{}',
  ip      TEXT NOT NULL DEFAULT ''
);
