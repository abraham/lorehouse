// SPDX-License-Identifier: MIT

// Package store is Lorehouse's SQLite database: users, sessions, secrets and
// the audit log, with embedded, ordered SQL migrations.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver, so the binary stays static
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound is returned when a row doesn't exist.
var ErrNotFound = errors.New("store: not found")

type Store struct {
	db     *sql.DB
	limits Limits
}

// Open opens (creating if needed) the database at path and applies pending migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	// _txlock=immediate: transactions take the write lock when they begin. A
	// deferred transaction that reads and then writes can't upgrade while
	// another connection writes, and fails at once with SQLITE_BUSY, which
	// busy_timeout can't retry.
	// SQLite reads the DSN as a URI, so the path is absolute (a relative one
	// would be taken as the URI's host) and escaped: a "?", "#" or "%" in it
	// would otherwise open another file.
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     abs,
		RawQuery: "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate",
	}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, limits: defaultLimits}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Backup writes a consistent copy of the database to dst, which must not
// exist. It runs while the server is serving: VACUUM INTO reads one snapshot
// and writes a compact file with no WAL to carry along.
func (s *Store) Backup(ctx context.Context, dst string) error {
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_ = f.Close()
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("store: backup: %w", err)
	}
	return nil
}

// migrate applies every embedded NNNN_name.sql file newer than the recorded
// version, each in its own transaction. Several processes may run it at once;
// each migration is still applied once.
func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("store: migrations table: %w", err)
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		v, err := strconv.Atoi(strings.SplitN(path.Base(f), "_", 2)[0])
		if err != nil {
			return fmt.Errorf("store: bad migration name %s", f)
		}
		if v <= current {
			continue
		}
		body, err := migrations.ReadFile(f)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// Recheck under the write lock: another process (lorehouse migrate, or a
		// second server) may have applied it since current was read.
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
			_ = tx.Rollback()
			return err
		}
		if v <= current {
			_ = tx.Rollback()
			continue
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: migration %s: %w", f, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, v, time.Now().Unix()); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Version returns the latest applied migration.
func (s *Store) Version(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// Secret returns the named secret, generating size random bytes the first time.
func (s *Store) Secret(ctx context.Context, name string, size int) ([]byte, error) {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO secrets (name, value, created_at) VALUES (?, ?, ?) ON CONFLICT (name) DO NOTHING`,
		name, b, time.Now().Unix()); err != nil {
		return nil, err
	}
	var v []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM secrets WHERE name = ?`, name).Scan(&v)
	return v, err
}

type User struct {
	ID            int64
	Iss, Sub      string
	Email, Name   string
	HistoryPaused bool
	CreatedAt     time.Time
	LastLoginAt   time.Time
}

const userCols = `id, iss, sub, email, name, history_paused, created_at, last_login_at`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var created, last int64
	err := row.Scan(&u.ID, &u.Iss, &u.Sub, &u.Email, &u.Name, &u.HistoryPaused, &created, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	u.CreatedAt, u.LastLoginAt = time.Unix(created, 0), time.Unix(last, 0)
	return u, err
}

// UpsertUser records a sign-in for (iss, sub), updating email, name and last login.
func (s *Store) UpsertUser(ctx context.Context, iss, sub, email, name string, now time.Time) (User, error) {
	row := s.db.QueryRowContext(ctx, `
		INSERT INTO users (iss, sub, email, name, created_at, last_login_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (iss, sub) DO UPDATE SET email = excluded.email, name = excluded.name, last_login_at = excluded.last_login_at
		RETURNING `+userCols, iss, sub, email, name, now.Unix(), now.Unix())
	return scanUser(row)
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

type Session struct {
	ID              string // SHA-256 of the cookie value, hex
	UserID          int64
	CreatedAt       time.Time
	LastSeenAt      time.Time
	ExpiresAt       time.Time
	AuthenticatedAt time.Time // the provider's auth_time, or the sign-in time when unknown
	AuthTimeKnown   bool
	Groups          []string
	CSRFToken       string
	IDToken         string // raw ID token, sent as id_token_hint on logout
	SID             string // provider session ID, for back-channel logout
}

func (s *Store) CreateSession(ctx context.Context, x Session) error {
	groups, err := json.Marshal(x.Groups)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, created_at, last_seen_at, expires_at, authenticated_at, auth_time_known, groups, csrf_token, id_token, sid)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.ID, x.UserID, x.CreatedAt.Unix(), x.LastSeenAt.Unix(), x.ExpiresAt.Unix(), x.AuthenticatedAt.Unix(),
		x.AuthTimeKnown, string(groups), x.CSRFToken, x.IDToken, x.SID)
	return err
}

func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	var x Session
	var created, seen, expires, authAt int64
	var groups string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, created_at, last_seen_at, expires_at, authenticated_at, auth_time_known, groups, csrf_token, id_token, sid
		FROM sessions WHERE id = ?`, id).Scan(
		&x.ID, &x.UserID, &created, &seen, &expires, &authAt, &x.AuthTimeKnown, &groups, &x.CSRFToken, &x.IDToken, &x.SID)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	if err != nil {
		return x, err
	}
	x.CreatedAt, x.LastSeenAt, x.ExpiresAt, x.AuthenticatedAt = time.Unix(created, 0), time.Unix(seen, 0), time.Unix(expires, 0), time.Unix(authAt, 0)
	return x, json.Unmarshal([]byte(groups), &x.Groups)
}

func (s *Store) TouchSession(ctx context.Context, id string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, now.Unix(), id)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	return err
}

// DeleteUserSessions removes a user's sessions except keep (pass "" to remove all).
func (s *Store) DeleteUserSessions(ctx context.Context, userID int64, keep string) (int64, error) {
	return affected(s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keep))
}

func (s *Store) DeleteAllSessions(ctx context.Context) (int64, error) {
	return affected(s.db.ExecContext(ctx, `DELETE FROM sessions`))
}

// DeleteSessionsBySID removes sessions created from the provider session sid of issuer iss.
func (s *Store) DeleteSessionsBySID(ctx context.Context, iss, sid string) (int64, error) {
	return affected(s.db.ExecContext(ctx, `
		DELETE FROM sessions WHERE sid = ? AND user_id IN (SELECT id FROM users WHERE iss = ?)`, sid, iss))
}

// DeleteSessionsBySubject removes every session of the user (iss, sub).
func (s *Store) DeleteSessionsBySubject(ctx context.Context, iss, sub string) (int64, error) {
	return affected(s.db.ExecContext(ctx, `
		DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE iss = ? AND sub = ?)`, iss, sub))
}

// DeleteExpiredSessions removes sessions past their absolute expiry or idle for longer than idle.
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time, idle time.Duration) (int64, error) {
	return affected(s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`,
		now.Unix(), now.Add(-idle).Unix()))
}

func (s *Store) CountSessions(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&n)
	return n, err
}

// Audit records an admin action.
func (s *Store) Audit(ctx context.Context, userID int64, action, ip string, detail any, now time.Time) error {
	d, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO audit (at, user_id, action, detail, ip) VALUES (?, ?, ?, ?, ?)`,
		now.Unix(), userID, action, string(d), ip)
	return err
}

type AuditEntry struct {
	At     time.Time
	UserID int64
	User   string // name or email at read time; empty once the user is deleted
	Action string
	Detail string
	IP     string
}

// AuditLog returns the newest entries first.
func (s *Store) AuditLog(ctx context.Context, limit int) ([]AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.at, COALESCE(a.user_id, 0), COALESCE(NULLIF(u.name, ''), u.email, ''),
		a.action, a.detail, a.ip FROM audit a LEFT JOIN users u ON u.id = a.user_id ORDER BY a.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err := rows.Scan(&at, &e.UserID, &e.User, &e.Action, &e.Detail, &e.IP); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

func affected(r sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
