// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "lorehouse.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestMigrateIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lorehouse.db")
	for range 2 {
		s, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if v, err := s.Version(t.Context()); err != nil || v < 1 {
			t.Fatalf("version = %d, %v", v, err)
		}
		_ = s.Close()
	}
}

// The path is a file name, not a URI: characters that are special in a URI
// still name the file, and the connection options still apply.
func TestOpenPathWithURICharacters(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"q?x", "hash#x", "pct%20x", "relative"} {
		t.Run(dir, func(t *testing.T) {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "lorehouse.db")
			s, err := Open(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			var mode string
			if err := s.db.QueryRowContext(t.Context(), `PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
				t.Errorf("journal_mode = %q, %v", mode, err)
			}
			if _, err := os.Stat(p); err != nil {
				t.Errorf("database not at %s: %v", p, err)
			}
		})
	}
}

// Stores opening a database with pending migrations at once, as lorehouse
// migrate and a starting server can, apply each migration once between them.
func TestConcurrentMigrate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lorehouse.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			s, err := Open(t.Context(), path)
			if err != nil {
				t.Error(err)
				return
			}
			_ = s.Close()
		})
	}
	wg.Wait()
}

func TestSecretIsStable(t *testing.T) {
	s := open(t)
	a, err := s.Secret(t.Context(), "k", 32)
	if err != nil || len(a) != 32 {
		t.Fatal(a, err)
	}
	b, _ := s.Secret(t.Context(), "k", 32)
	if !bytes.Equal(a, b) {
		t.Error("secret changed between calls")
	}
}

func TestUserIdentityIsIssSub(t *testing.T) {
	s := open(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	a, err := s.UpsertUser(ctx, "https://idp", "sub-1", "old@example.com", "Ann", now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.UpsertUser(ctx, "https://idp", "sub-1", "new@example.com", "Ann B", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID || b.Email != "new@example.com" || !b.LastLoginAt.Equal(now.Add(time.Hour)) || !b.CreatedAt.Equal(now) {
		t.Errorf("email change created a new identity or lost data: %+v %+v", a, b)
	}
	c, _ := s.UpsertUser(ctx, "https://other-idp", "sub-1", "new@example.com", "", now)
	if c.ID == a.ID {
		t.Error("same sub at another issuer must be a different user")
	}
}

func TestSessions(t *testing.T) {
	s := open(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	u, _ := s.UpsertUser(ctx, "iss", "a", "", "", now)
	v, _ := s.UpsertUser(ctx, "iss", "b", "", "", now)
	mk := func(id string, user int64, sid string, seen time.Time, expires time.Time) {
		t.Helper()
		if err := s.CreateSession(ctx, Session{ID: id, UserID: user, CreatedAt: now, LastSeenAt: seen, ExpiresAt: expires,
			Groups: []string{"admins"}, CSRFToken: "c", SID: sid}); err != nil {
			t.Fatal(err)
		}
	}
	mk("s1", u.ID, "sid-1", now, now.Add(time.Hour))
	mk("s2", u.ID, "sid-2", now, now.Add(time.Hour))
	mk("s3", v.ID, "", now, now.Add(time.Hour))

	got, err := s.Session(ctx, "s1")
	if err != nil || got.UserID != u.ID || len(got.Groups) != 1 || got.SID != "sid-1" {
		t.Fatalf("Session = %+v, %v", got, err)
	}
	if _, err := s.Session(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing session err = %v", err)
	}
	if n, _ := s.DeleteUserSessions(ctx, u.ID, "s1"); n != 1 {
		t.Errorf("revoke others removed %d", n)
	}
	if n, _ := s.DeleteSessionsBySID(ctx, "other-iss", "sid-1"); n != 0 {
		t.Error("sid match must be scoped to the issuer")
	}
	if n, _ := s.DeleteSessionsBySID(ctx, "iss", "sid-1"); n != 1 {
		t.Errorf("by sid removed %d", n)
	}
	if n, _ := s.DeleteSessionsBySubject(ctx, "iss", "b"); n != 1 {
		t.Errorf("by subject removed %d", n)
	}

	mk("idle", u.ID, "", now.Add(-8*24*time.Hour), now.Add(time.Hour))
	mk("old", u.ID, "", now, now.Add(-time.Second))
	mk("live", u.ID, "", now, now.Add(time.Hour))
	if n, _ := s.DeleteExpiredSessions(ctx, now, 7*24*time.Hour); n != 2 {
		t.Errorf("expired removed %d, want 2", n)
	}
	if n, _ := s.CountSessions(ctx); n != 1 {
		t.Errorf("remaining = %d", n)
	}
}

func TestAudit(t *testing.T) {
	s := open(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	u, _ := s.UpsertUser(ctx, "iss", "a", "", "", now)
	if err := s.Audit(ctx, u.ID, "sessions.revoke_all", "192.0.2.1", map[string]int{"revoked": 3}, now); err != nil {
		t.Fatal(err)
	}
	log, err := s.AuditLog(ctx, 10)
	if err != nil || len(log) != 1 || log[0].Action != "sessions.revoke_all" || log[0].Detail != `{"revoked":3}` || log[0].UserID != u.ID {
		t.Fatalf("audit = %+v, %v", log, err)
	}
}

func TestSettingsPinsRuns(t *testing.T) {
	s := open(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	if _, err := s.Settings(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("settings before seeding: %v", err)
	}
	for _, v := range []string{`{"keep":2}`, `{"keep":3}`} {
		if err := s.SaveSettings(ctx, []byte(v), now); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := s.Settings(ctx); string(v) != `{"keep":3}` {
		t.Errorf("settings = %s", v)
	}

	_ = s.Pin(ctx, "old.zim", nil, now)
	_ = s.Pin(ctx, "a.zim", []string{"old.zim", "older.zim"}, now)
	_ = s.Pin(ctx, "a.zim", nil, now)
	_ = s.Pin(ctx, "b.zim", nil, now)
	_ = s.Unpin(ctx, "b.zim")
	if p, _ := s.Pins(ctx); len(p) != 1 || !p["a.zim"] {
		t.Errorf("pins = %v", p)
	}

	id, err := s.StartRun(ctx, "schedule", now)
	if err != nil {
		t.Fatal(err)
	}
	stale, _ := s.StartRun(ctx, "manual", now)
	if err := s.FinishRun(ctx, id, "ok", 42, "", map[string]any{"packs": 1}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.AbandonRuns(ctx, now); err != nil {
		t.Fatal(err)
	}
	runs, err := s.Runs(ctx, 10)
	if err != nil || len(runs) != 2 || runs[0].ID != stale || runs[0].Status != "interrupted" ||
		runs[1].Status != "ok" || runs[1].Bytes != 42 || string(runs[1].Detail) != `{"packs":1}` {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
}

func TestBackup(t *testing.T) {
	s := open(t)
	ctx := t.Context()
	if _, err := s.UpsertUser(ctx, "https://idp", "ada", "ada@example.com", "Ada", time.Now()); err != nil {
		t.Fatal(err)
	}
	// A write in progress on the live database neither blocks the backup nor ends up in it.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (iss, sub, email, name, created_at, last_login_at) VALUES ('https://idp', 'bob', '', 'Bob', 0, 0)`); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Backup(ctx, dst); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("backup file: %v %v, want mode 0600", fi.Mode(), err)
	}
	if err := s.Backup(ctx, dst); !errors.Is(err, fs.ErrExist) {
		t.Errorf("backup over an existing file: %v, want ErrExist", err)
	}

	b, err := Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	var names []string
	rows, err := b.db.QueryContext(ctx, `SELECT name FROM users ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names = append(names, n)
	}
	_ = rows.Close()
	if len(names) != 1 || names[0] != "Ada" {
		t.Errorf("users in the backup = %v, want [Ada]", names)
	}
}

// Migrations 4 and 5 renamed book_name to collection_name to pack_name, and
// the default_book preference likewise; 6 dropped session columns. Users keep
// what they had saved, and stay signed in.
func TestMigrationsKeepData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lorehouse.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`)
	for v, f := range []string{"0001_init.sql", "0002_updater.sql", "0003_me.sql"} {
		body, err := fs.ReadFile(migrations, "migrations/"+f)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(body))
		exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, 0)`, v+1)
	}
	exec(`INSERT INTO users (id, iss, sub, created_at, last_login_at) VALUES (1, 'i', 's', 0, 0)`)
	exec(`INSERT INTO bookmarks (user_id, book_name, path, title, list, created_at) VALUES (1, 'knots', 'Bowline', 'Bowline', 'bookmarks', 0)`)
	exec(`INSERT INTO history (user_id, book_name, path, title, viewed_at) VALUES (1, 'knots', 'Bowline', 'Bowline', 0)`)
	exec(`INSERT INTO preferences (user_id, json) VALUES (1, '{"theme":"dark","default_book":"knots"}')`)
	exec(`INSERT INTO sessions (id, user_id, created_at, last_seen_at, expires_at, authenticated_at, auth_time_known, groups, csrf_token)
		VALUES ('s1', 1, 0, 0, 100, 0, 1, '["admins"]', 'c')`)
	_ = db.Close()

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var b, h, prefs string
	_ = s.db.QueryRowContext(t.Context(), `SELECT pack_name FROM bookmarks`).Scan(&b)
	_ = s.db.QueryRowContext(t.Context(), `SELECT pack_name FROM history`).Scan(&h)
	_ = s.db.QueryRowContext(t.Context(), `SELECT json FROM preferences`).Scan(&prefs)
	if b != "knots" || h != "knots" || prefs != `{"theme":"dark","default_pack":"knots"}` {
		t.Errorf("bookmark %q history %q preferences %s", b, h, prefs)
	}
	if x, err := s.Session(t.Context(), "s1"); err != nil || x.UserID != 1 || len(x.Groups) != 1 {
		t.Errorf("session = %+v, %v", x, err)
	}
}
