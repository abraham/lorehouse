// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Limits caps what each user can keep.
type Limits struct {
	Bookmarks int // both lists together; AddBookmark answers ErrFull beyond it
	History   int // the oldest entries go first
}

var defaultLimits = Limits{Bookmarks: 10_000, History: 5_000}

// Limits returns the per-user caps.
func (s *Store) Limits() Limits { return s.limits }

var (
	ErrFull   = errors.New("store: limit reached")
	ErrExists = errors.New("store: already exists")
)

type Bookmark struct {
	ID          int64
	Collection  string // undated alias
	Path        string
	Title       string
	VersionDate string
	List        string // bookmarks or reading
	Note        string
	ReadAt      time.Time // zero = unread
	CreatedAt   time.Time
}

const bookmarkCols = `id, collection_name, path, title, version_date, list, note, read_at, created_at`

func scanBookmark(row interface{ Scan(...any) error }) (Bookmark, error) {
	var b Bookmark
	var read sql.NullInt64
	var created int64
	err := row.Scan(&b.ID, &b.Collection, &b.Path, &b.Title, &b.VersionDate, &b.List, &b.Note, &read, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	if read.Valid {
		b.ReadAt = time.Unix(read.Int64, 0)
	}
	b.CreatedAt = time.Unix(created, 0)
	return b, err
}

// AddBookmark saves b for a user. Saving an article already on the list
// returns ErrExists and the existing bookmark.
func (s *Store) AddBookmark(ctx context.Context, userID int64, b Bookmark, now time.Time) (Bookmark, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Bookmark{}, err
	}
	defer func() { _ = tx.Rollback() }()
	existing, err := scanBookmark(tx.QueryRowContext(ctx, `SELECT `+bookmarkCols+` FROM bookmarks
		WHERE user_id = ? AND collection_name = ? AND path = ? AND list = ?`, userID, b.Collection, b.Path, b.List))
	if err == nil {
		return existing, ErrExists
	} else if !errors.Is(err, ErrNotFound) {
		return Bookmark{}, err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM bookmarks WHERE user_id = ?`, userID).Scan(&n); err != nil {
		return Bookmark{}, err
	}
	if n >= s.limits.Bookmarks {
		return Bookmark{}, ErrFull
	}
	out, err := scanBookmark(tx.QueryRowContext(ctx, `
		INSERT INTO bookmarks (user_id, collection_name, path, title, version_date, list, note, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+bookmarkCols,
		userID, b.Collection, b.Path, b.Title, b.VersionDate, b.List, b.Note, now.Unix()))
	if err != nil {
		return Bookmark{}, err
	}
	return out, tx.Commit()
}

type BookmarkQuery struct {
	List       string // bookmarks or reading
	Read       *bool  // reading list filter
	Collection string // with Path: one article
	Path       string
	Search     string // in titles and notes
	Sort       string // newest (default), oldest or title
	Limit      int    // 0: all
	Offset     int
}

var bookmarkOrder = map[string]string{
	"":       "created_at DESC, id DESC",
	"newest": "created_at DESC, id DESC",
	"oldest": "created_at ASC, id ASC",
	"title":  "title COLLATE NOCASE ASC, id ASC",
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Bookmarks lists one page of a user's bookmarks and how many match in all.
func (s *Store) Bookmarks(ctx context.Context, userID int64, q BookmarkQuery) ([]Bookmark, int, error) {
	order, ok := bookmarkOrder[q.Sort]
	if !ok {
		return nil, 0, errors.New("store: unknown bookmark order " + q.Sort)
	}
	where, args := []string{"user_id = ?"}, []any{userID}
	if q.List != "" {
		where, args = append(where, "list = ?"), append(args, q.List)
	}
	if q.Read != nil {
		if *q.Read {
			where = append(where, "read_at IS NOT NULL")
		} else {
			where = append(where, "read_at IS NULL")
		}
	}
	if q.Collection != "" {
		where, args = append(where, "collection_name = ? AND path = ?"), append(args, q.Collection, q.Path)
	}
	if q.Search != "" {
		like := "%" + likeEscaper.Replace(q.Search) + "%"
		where, args = append(where, `(title LIKE ? ESCAPE '\' OR note LIKE ? ESCAPE '\')`), append(args, like, like)
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM bookmarks WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query := `SELECT ` + bookmarkCols + ` FROM bookmarks WHERE ` + cond + ` ORDER BY ` + order
	if q.Limit > 0 {
		query, args = query+` LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	out := []Bookmark{}
	for rows.Next() {
		b, err := scanBookmark(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, b)
	}
	return out, total, rows.Err()
}

type BookmarkUpdate struct {
	Note *string
	Read *bool
}

// UpdateBookmark changes a user's own bookmark; another user's ID is ErrNotFound.
func (s *Store) UpdateBookmark(ctx context.Context, userID, id int64, u BookmarkUpdate, now time.Time) (Bookmark, error) {
	set, args := []string{}, []any{}
	if u.Note != nil {
		set, args = append(set, "note = ?"), append(args, *u.Note)
	}
	if u.Read != nil {
		if *u.Read {
			set, args = append(set, "read_at = COALESCE(read_at, ?)"), append(args, now.Unix())
		} else {
			set = append(set, "read_at = NULL")
		}
	}
	if len(set) == 0 {
		return scanBookmark(s.db.QueryRowContext(ctx, `SELECT `+bookmarkCols+` FROM bookmarks WHERE id = ? AND user_id = ?`, id, userID))
	}
	args = append(args, id, userID)
	return scanBookmark(s.db.QueryRowContext(ctx, `UPDATE bookmarks SET `+strings.Join(set, ", ")+
		` WHERE id = ? AND user_id = ? RETURNING `+bookmarkCols, args...))
}

// DeleteBookmark removes a user's own bookmark; another user's ID is ErrNotFound.
func (s *Store) DeleteBookmark(ctx context.Context, userID, id int64) error {
	n, err := affected(s.db.ExecContext(ctx, `DELETE FROM bookmarks WHERE id = ? AND user_id = ?`, id, userID))
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

type HistoryEntry struct {
	ID          int64
	Collection  string
	VersionDate string
	Path        string
	Title       string
	ViewedAt    time.Time
}

// AddHistory records a view. Viewing the same article as the latest entry
// again only moves that entry's time. Past MaxHistory, the oldest go.
func (s *Store) AddHistory(ctx context.Context, userID int64, e HistoryEntry, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var lastID int64
	var lastCollection, lastPath string
	err = tx.QueryRowContext(ctx, `SELECT id, collection_name, path FROM history WHERE user_id = ?
		ORDER BY viewed_at DESC, id DESC LIMIT 1`, userID).Scan(&lastID, &lastCollection, &lastPath)
	switch {
	case err == nil && lastCollection == e.Collection && lastPath == e.Path:
		_, err = tx.ExecContext(ctx, `UPDATE history SET viewed_at = ?, version_date = ?, title = ? WHERE id = ?`,
			now.Unix(), e.VersionDate, e.Title, lastID)
	case err == nil || errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO history (user_id, collection_name, version_date, path, title, viewed_at)
			VALUES (?, ?, ?, ?, ?, ?)`, userID, e.Collection, e.VersionDate, e.Path, e.Title, now.Unix())
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM history WHERE user_id = ? AND id NOT IN (
				SELECT id FROM history WHERE user_id = ? ORDER BY viewed_at DESC, id DESC LIMIT ?)`, userID, userID, s.limits.History)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// HistoryCursor is the last entry of the previous page. Views can share a
// second, so the ID breaks ties.
type HistoryCursor struct {
	ViewedAt time.Time
	ID       int64
}

// History lists a user's views after the cursor (zero: from the newest),
// newest first.
func (s *Store) History(ctx context.Context, userID int64, after HistoryCursor, limit int) ([]HistoryEntry, error) {
	q, args := `SELECT id, collection_name, version_date, path, title, viewed_at FROM history WHERE user_id = ?`, []any{userID}
	if !after.ViewedAt.IsZero() {
		t := after.ViewedAt.Unix()
		q, args = q+` AND (viewed_at < ? OR (viewed_at = ? AND id < ?))`, append(args, t, t, after.ID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY viewed_at DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []HistoryEntry{}
	for rows.Next() {
		var e HistoryEntry
		var at int64
		if err := rows.Scan(&e.ID, &e.Collection, &e.VersionDate, &e.Path, &e.Title, &at); err != nil {
			return nil, err
		}
		e.ViewedAt = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteHistory removes a user's views in [from, to); zero bounds are open.
func (s *Store) DeleteHistory(ctx context.Context, userID int64, from, to time.Time) (int64, error) {
	q, args := `DELETE FROM history WHERE user_id = ?`, []any{userID}
	if !from.IsZero() {
		q, args = q+` AND viewed_at >= ?`, append(args, from.Unix())
	}
	if !to.IsZero() {
		q, args = q+` AND viewed_at < ?`, append(args, to.Unix())
	}
	return affected(s.db.ExecContext(ctx, q, args...))
}

// DeleteHistoryEntry removes one of a user's own views.
func (s *Store) DeleteHistoryEntry(ctx context.Context, userID, id int64) error {
	n, err := affected(s.db.ExecContext(ctx, `DELETE FROM history WHERE id = ? AND user_id = ?`, id, userID))
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) SetHistoryPaused(ctx context.Context, userID int64, paused bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET history_paused = ? WHERE id = ?`, paused, userID)
	return err
}

// HistoryPaused reads the flag from the database, not the session, so a
// pause takes effect on every device at once.
func (s *Store) HistoryPaused(ctx context.Context, userID int64) (bool, error) {
	var p bool
	err := s.db.QueryRowContext(ctx, `SELECT history_paused FROM users WHERE id = ?`, userID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return p, err
}

// Preferences returns a user's preferences document, or ErrNotFound.
func (s *Store) Preferences(ctx context.Context, userID int64) ([]byte, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT json FROM preferences WHERE user_id = ?`, userID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return []byte(v), err
}

func (s *Store) SavePreferences(ctx context.Context, userID int64, doc []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO preferences (user_id, json) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET json = excluded.json`, userID, string(doc))
	return err
}

// DeleteUser removes a user and, through ON DELETE CASCADE, their sessions,
// bookmarks, history and preferences. Their audit entries keep a NULL user.
func (s *Store) DeleteUser(ctx context.Context, userID int64) error {
	n, err := affected(s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID))
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// PurgeHistory deletes every user's views before a time.
func (s *Store) PurgeHistory(ctx context.Context, before time.Time) (int64, error) {
	return affected(s.db.ExecContext(ctx, `DELETE FROM history WHERE viewed_at < ?`, before.Unix()))
}

// PurgeInactiveUsers deletes users (and their data) who last signed in before a time.
func (s *Store) PurgeInactiveUsers(ctx context.Context, before time.Time) (int64, error) {
	return affected(s.db.ExecContext(ctx, `DELETE FROM users WHERE last_login_at < ?`, before.Unix()))
}

// UserStats are the only figures about users that admins see.
type UserStats struct {
	Users     int `json:"users"`
	Bookmarks int `json:"bookmarks"`
	History   int `json:"history"`
}

func (s *Store) UserStats(ctx context.Context) (UserStats, error) {
	var st UserStats
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM bookmarks),
		(SELECT count(*) FROM history)`).Scan(&st.Users, &st.Bookmarks, &st.History)
	return st, err
}
