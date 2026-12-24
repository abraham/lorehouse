// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Settings returns the stored settings document, or ErrNotFound before first boot seeding.
func (s *Store) Settings(ctx context.Context) ([]byte, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE id = 1`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return []byte(v), err
}

func (s *Store) SaveSettings(ctx context.Context, value []byte, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (id, value, updated_at) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, string(value), now.Unix())
	return err
}

// Pins returns the pinned ZIM file names.
func (s *Store) Pins(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT file FROM pins`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out[f] = true
	}
	return out, rows.Err()
}

// Pin pins file and unpins the files it replaces: its pack's other versions.
func (s *Store) Pin(ctx context.Context, file string, replaces []string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, f := range replaces {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pins WHERE file = ?`, f); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pins (file, created_at) VALUES (?, ?) ON CONFLICT (file) DO NOTHING`, file, now.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Unpin(ctx context.Context, file string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM pins WHERE file = ?`, file)
	return err
}

type Run struct {
	ID         int64           `json:"id"`
	Trigger    string          `json:"trigger"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt time.Time       `json:"finished_at,omitzero"`
	Status     string          `json:"status"`
	Bytes      int64           `json:"bytes"`
	Error      string          `json:"error,omitempty"`
	Detail     json.RawMessage `json:"detail"`
}

func (s *Store) StartRun(ctx context.Context, trigger string, now time.Time) (int64, error) {
	r, err := s.db.ExecContext(ctx, `INSERT INTO runs (trigger, started_at, status) VALUES (?, ?, 'running')`, trigger, now.Unix())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) FinishRun(ctx context.Context, id int64, status string, bytes int64, runErr string, detail any, now time.Time) error {
	d, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE runs SET finished_at = ?, status = ?, bytes = ?, error = ?, detail = ? WHERE id = ?`,
		now.Unix(), status, bytes, runErr, string(d), id)
	return err
}

// Runs returns the newest runs first.
func (s *Store) Runs(ctx context.Context, limit int) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, trigger, started_at, COALESCE(finished_at, 0), status, bytes, error, detail
		FROM runs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Run
	for rows.Next() {
		var r Run
		var started, finished int64
		var detail string
		if err := rows.Scan(&r.ID, &r.Trigger, &started, &finished, &r.Status, &r.Bytes, &r.Error, &detail); err != nil {
			return nil, err
		}
		r.StartedAt = time.Unix(started, 0)
		if finished > 0 {
			r.FinishedAt = time.Unix(finished, 0)
		}
		r.Detail = json.RawMessage(detail)
		out = append(out, r)
	}
	return out, rows.Err()
}

// AbandonRuns marks runs left "running" by a previous process as interrupted.
func (s *Store) AbandonRuns(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET status = 'interrupted', finished_at = ? WHERE status = 'running'`, now.Unix())
	return err
}
