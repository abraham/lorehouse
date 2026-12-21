// SPDX-License-Identifier: MIT

// Package me serves signed-in users' own data under /api/me: bookmarks, the
// reading list, history and preferences, and deleting all of it. Every query
// is scoped by the session's user; IDs from the client only ever select
// among that user's rows.
package me

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/content"
	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/ratelimit"
	"github.com/abraham/lorehouse/internal/store"
	"github.com/abraham/lorehouse/internal/titleindex"
)

// Indexes finds a collection's open title index, used to check that an article
// still exists in a version.
type Indexes interface {
	Get(urlName string) *titleindex.Index
}

// Store is what the user API needs from the database. Every method is
// scoped to one user, except the purges. *store.Store implements it.
type Store interface {
	Limits() store.Limits
	Bookmarks(ctx context.Context, userID int64, q store.BookmarkQuery) ([]store.Bookmark, int, error)
	AddBookmark(ctx context.Context, userID int64, b store.Bookmark, now time.Time) (store.Bookmark, error)
	UpdateBookmark(ctx context.Context, userID, id int64, u store.BookmarkUpdate, now time.Time) (store.Bookmark, error)
	DeleteBookmark(ctx context.Context, userID, id int64) error
	History(ctx context.Context, userID int64, after store.HistoryCursor, limit int) ([]store.HistoryEntry, error)
	AddHistory(ctx context.Context, userID int64, e store.HistoryEntry, now time.Time) error
	DeleteHistory(ctx context.Context, userID int64, from, to time.Time) (int64, error)
	DeleteHistoryEntry(ctx context.Context, userID, id int64) error
	HistoryPaused(ctx context.Context, userID int64) (bool, error)
	SetHistoryPaused(ctx context.Context, userID int64, paused bool) error
	Preferences(ctx context.Context, userID int64) ([]byte, error)
	SavePreferences(ctx context.Context, userID int64, doc []byte) error
	DeleteUserSessions(ctx context.Context, userID int64, keep string) (int64, error)
	DeleteUser(ctx context.Context, userID int64) error
	PurgeHistory(ctx context.Context, before time.Time) (int64, error)
	PurgeInactiveUsers(ctx context.Context, before time.Time) (int64, error)
}

type Config struct {
	Store   Store
	Catalog func() *kiwix.Catalog
	Indexes Indexes // nil: availability can't be checked and is assumed
	Log     *slog.Logger
	Now     func() time.Time
	// RatePerMinute limits each user's requests; default 300 (burst 100).
	RatePerMinute int
}

type API struct {
	cfg    Config
	routes http.Handler

	limiter *ratelimit.Limiter[int64] // by user ID
}

func New(cfg Config) *API {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.RatePerMinute == 0 {
		cfg.RatePerMinute = 300
	}
	// A burst of a third of the minute's allowance (at least 10) covers a page
	// that loads several lists at once.
	a := &API{cfg: cfg, limiter: ratelimit.New[int64](cfg.RatePerMinute, max(cfg.RatePerMinute/3, 10), 10_000)}
	m := http.NewServeMux()
	m.HandleFunc("GET /api/me", a.profile)
	m.HandleFunc("DELETE /api/me", a.deleteMe)
	m.HandleFunc("POST /api/me/sessions/revoke-others", a.revokeOthers)
	m.HandleFunc("GET /api/me/bookmarks", a.listBookmarks)
	m.HandleFunc("POST /api/me/bookmarks", a.addBookmark)
	m.HandleFunc("GET /api/me/bookmarks/check", a.checkBookmark)
	m.HandleFunc("PATCH /api/me/bookmarks/{id}", a.updateBookmark)
	m.HandleFunc("DELETE /api/me/bookmarks/{id}", a.deleteBookmark)
	m.HandleFunc("GET /api/me/history", a.listHistory)
	m.HandleFunc("POST /api/me/history", a.recordHistory)
	m.HandleFunc("DELETE /api/me/history", a.clearHistory)
	m.HandleFunc("DELETE /api/me/history/{id}", a.deleteHistoryEntry)
	m.HandleFunc("PUT /api/me/history/paused", a.setPaused)
	m.HandleFunc("GET /api/me/preferences", a.getPreferences)
	m.HandleFunc("PUT /api/me/preferences", a.putPreferences)
	a.routes = httpjson.Routes(m)
	return a
}

// ServeHTTP serves /api/me and /api/me/*. It must sit behind
// auth.RequireUser, which supplies the identity and checks CSRF on writes.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	if id == nil {
		httpjson.WriteError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	if ok, wait := a.limiter.Allow(id.User.ID); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		httpjson.WriteError(w, http.StatusTooManyRequests, "too many requests")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	a.routes.ServeHTTP(w, r)
}

func userID(r *http.Request) int64 { return auth.FromContext(r.Context()).User.ID }

// article is a collection and path as the client names them, resolved to the
// undated alias and the version it was read in.
type article struct {
	alias, version, path, title string
}

const (
	maxPath  = 1024
	maxTitle = 512
	maxNote  = 2000
)

func (a *API) resolveArticle(collection, path, title string) (article, error) {
	if collection == "" || path == "" || len(path) > maxPath {
		return article{}, httpjson.Errorf(http.StatusBadRequest, "collection and path are required")
	}
	dated, _, ok := a.cfg.Catalog().Resolve(collection)
	if !ok {
		return article{}, httpjson.Errorf(http.StatusNotFound, "unknown collection")
	}
	alias, version := dated, ""
	if al, date, ok := kiwix.SplitDated(dated); ok {
		alias, version = al, date
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = strings.ReplaceAll(path, "_", " ")
	}
	return article{alias: alias, version: version, path: path, title: truncate(title, maxTitle)}, nil
}

// Availability of a saved article in the installed versions.
const (
	availCurrent = "current" // in the newest version: open it by alias
	availVersion = "version" // gone from the newest version, but the saved version is still installed
	availMissing = "missing" // in no installed version
)

// locate says where a saved article can be read and under which collection name.
func (a *API) locate(alias, version, path string) (string, string) {
	cat := a.cfg.Catalog()
	if newest, _, ok := cat.Resolve(alias); ok && a.has(newest, path) {
		return alias, availCurrent
	}
	if version != "" {
		saved := alias + "_" + version
		if _, ok := cat.Collection(saved); ok && a.has(saved, path) {
			return saved, availVersion
		}
	}
	return alias, availMissing
}

// has reports whether a version has the path. Without a title index there's
// no cheap way to tell, so it's assumed present.
func (a *API) has(dated, path string) bool {
	if a.cfg.Indexes == nil {
		return true
	}
	x := a.cfg.Indexes.Get(dated)
	if x == nil {
		return true
	}
	_, ok := x.Title(path)
	return ok
}

type bookmarkJSON struct {
	ID           int64  `json:"id"`
	Collection   string `json:"collection"`
	Path         string `json:"path"`
	Title        string `json:"title"`
	Version      string `json:"version"`
	List         string `json:"list"`
	Note         string `json:"note"`
	ReadAt       *int64 `json:"read_at"`
	CreatedAt    int64  `json:"created_at"`
	Availability string `json:"availability"`
	URL          string `json:"url"` // where to read it, given availability
}

func (a *API) bookmarkJSON(b store.Bookmark) bookmarkJSON {
	open, avail := a.locate(b.Collection, b.VersionDate, b.Path)
	out := bookmarkJSON{ID: b.ID, Collection: b.Collection, Path: b.Path, Title: b.Title, Version: b.VersionDate, List: b.List,
		Note: b.Note, CreatedAt: b.CreatedAt.Unix(), Availability: avail, URL: content.WikiURL(open, b.Path)}
	if !b.ReadAt.IsZero() {
		t := b.ReadAt.Unix()
		out.ReadAt = &t
	}
	return out
}

func (a *API) listBookmarks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list := q.Get("list")
	if list == "" {
		list = "bookmarks"
	}
	if list != "bookmarks" && list != "reading" {
		a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "list must be bookmarks or reading"))
		return
	}
	sort := q.Get("sort")
	if sort != "" && sort != "newest" && sort != "oldest" && sort != "title" {
		a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "sort must be newest, oldest or title"))
		return
	}
	limit, err := intParam(q.Get("limit"), 50)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	offset, err := intParam(q.Get("offset"), 0)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	// Pages keep the availability checks (ZIM lookups) to what's shown.
	bq := store.BookmarkQuery{List: list, Search: strings.TrimSpace(q.Get("q")), Sort: sort,
		Limit: min(max(limit, 1), 200), Offset: max(offset, 0)}
	if v := q.Get("read"); v != "" {
		read, err := strconv.ParseBool(v)
		if err != nil {
			a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "read must be true or false"))
			return
		}
		bq.Read = &read
	}
	bs, total, err := a.cfg.Store.Bookmarks(r.Context(), userID(r), bq)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	out := make([]bookmarkJSON, 0, len(bs))
	for _, b := range bs {
		out = append(out, a.bookmarkJSON(b))
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"bookmarks": out, "total": total})
}

func (a *API) addBookmark(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Collection, Path, Title, List, Note string
	}
	if err := httpjson.Decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	if in.List == "" {
		in.List = "bookmarks"
	}
	if in.List != "bookmarks" && in.List != "reading" {
		a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "list must be bookmarks or reading"))
		return
	}
	art, err := a.resolveArticle(in.Collection, in.Path, in.Title)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	b, err := a.cfg.Store.AddBookmark(r.Context(), userID(r), store.Bookmark{Collection: art.alias, Path: art.path, Title: art.title,
		VersionDate: art.version, List: in.List, Note: truncate(in.Note, maxNote)}, a.cfg.Now())
	switch {
	case errors.Is(err, store.ErrExists):
		httpjson.Write(w, http.StatusOK, a.bookmarkJSON(b))
	case errors.Is(err, store.ErrFull):
		a.fail(w, r, httpjson.Errorf(http.StatusConflict, "you have reached the limit of %d bookmarks", a.cfg.Store.Limits().Bookmarks))
	case err != nil:
		a.fail(w, r, err)
	default:
		httpjson.Write(w, http.StatusCreated, a.bookmarkJSON(b))
	}
}

// checkBookmark is the reader's button state for one article.
func (a *API) checkBookmark(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	art, err := a.resolveArticle(q.Get("collection"), q.Get("path"), "")
	if err != nil {
		a.fail(w, r, err)
		return
	}
	bs, _, err := a.cfg.Store.Bookmarks(r.Context(), userID(r), store.BookmarkQuery{Collection: art.alias, Path: art.path})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	out := map[string]any{"bookmarks": nil, "reading": nil}
	for _, b := range bs {
		out[b.List] = a.bookmarkJSON(b)
	}
	httpjson.Write(w, http.StatusOK, out)
}

func (a *API) updateBookmark(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var in struct {
		Note *string `json:"note"`
		Read *bool   `json:"read"`
	}
	if err := httpjson.Decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	if in.Note != nil {
		n := truncate(*in.Note, maxNote)
		in.Note = &n
	}
	b, err := a.cfg.Store.UpdateBookmark(r.Context(), userID(r), id, store.BookmarkUpdate{Note: in.Note, Read: in.Read}, a.cfg.Now())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, a.bookmarkJSON(b))
}

func (a *API) deleteBookmark(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err == nil {
		err = a.cfg.Store.DeleteBookmark(r.Context(), userID(r), id)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type historyJSON struct {
	ID         int64  `json:"id"`
	Collection string `json:"collection"`
	Version    string `json:"version"`
	Path       string `json:"path"`
	Title      string `json:"title"`
	ViewedAt   int64  `json:"viewed_at"`
	URL        string `json:"url"`
}

func (a *API) listHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := intParam(q.Get("limit"), 100)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	// The next page starts after the last entry shown: before=<its viewed_at>&before_id=<its id>.
	var after store.HistoryCursor
	if v := q.Get("before"); v != "" {
		sec, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "before must be a Unix time"))
			return
		}
		after.ViewedAt, after.ID = time.Unix(sec, 0), math.MaxInt64
		if v := q.Get("before_id"); v != "" {
			if after.ID, err = strconv.ParseInt(v, 10, 64); err != nil {
				a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "before_id must be a number"))
				return
			}
		}
	}
	uid := userID(r)
	hs, err := a.cfg.Store.History(r.Context(), uid, after, min(max(limit, 1), 500))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	paused, err := a.cfg.Store.HistoryPaused(r.Context(), uid)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	out := make([]historyJSON, 0, len(hs))
	for _, h := range hs {
		open, _ := a.locate(h.Collection, h.VersionDate, h.Path)
		out = append(out, historyJSON{ID: h.ID, Collection: h.Collection, Version: h.VersionDate, Path: h.Path, Title: h.Title,
			ViewedAt: h.ViewedAt.Unix(), URL: content.WikiURL(open, h.Path)})
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"history": out, "paused": paused})
}

// recordHistory is called by the reader after an article renders. The pause
// is checked here, from the database, whatever the client thinks.
func (a *API) recordHistory(w http.ResponseWriter, r *http.Request) {
	var in struct{ Collection, Path, Title string }
	if err := httpjson.Decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	uid := userID(r)
	paused, err := a.cfg.Store.HistoryPaused(r.Context(), uid)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if paused {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	art, err := a.resolveArticle(in.Collection, in.Path, in.Title)
	if err == nil {
		err = a.cfg.Store.AddHistory(r.Context(), uid, store.HistoryEntry{Collection: art.alias, VersionDate: art.version,
			Path: art.path, Title: art.title}, a.cfg.Now())
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// clearHistory deletes all history, or the views in [from, to) (Unix times).
func (a *API) clearHistory(w http.ResponseWriter, r *http.Request) {
	var bounds [2]time.Time
	for i, k := range []string{"from", "to"} {
		if v := r.URL.Query().Get(k); v != "" {
			sec, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "%s must be a Unix time", k))
				return
			}
			bounds[i] = time.Unix(sec, 0)
		}
	}
	n, err := a.cfg.Store.DeleteHistory(r.Context(), userID(r), bounds[0], bounds[1])
	if err != nil {
		a.fail(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]int64{"deleted": n})
}

func (a *API) deleteHistoryEntry(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err == nil {
		err = a.cfg.Store.DeleteHistoryEntry(r.Context(), userID(r), id)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) setPaused(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paused *bool `json:"paused"`
	}
	if err := httpjson.Decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	if in.Paused == nil {
		a.fail(w, r, httpjson.Errorf(http.StatusBadRequest, "paused is required"))
		return
	}
	if err := a.cfg.Store.SetHistoryPaused(r.Context(), userID(r), *in.Paused); err != nil {
		a.fail(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]bool{"paused": *in.Paused})
}

// Preferences sync the reader's look and the default collection across devices.
type Preferences struct {
	Theme             string `json:"theme"`              // system, light or dark
	FontSize          int    `json:"font_size"`          // px, 14–24
	Width             string `json:"width"`              // narrow, normal or wide
	DefaultCollection string `json:"default_collection"` // a collection name, or "" for the first installed
}

func defaultPreferences() Preferences {
	return Preferences{Theme: "system", FontSize: 18, Width: "normal"}
}

func (p Preferences) validate() error {
	switch {
	case p.Theme != "system" && p.Theme != "light" && p.Theme != "dark":
		return httpjson.Errorf(http.StatusBadRequest, "theme must be system, light or dark")
	case p.FontSize < 14 || p.FontSize > 24:
		return httpjson.Errorf(http.StatusBadRequest, "font_size must be between 14 and 24")
	case p.Width != "narrow" && p.Width != "normal" && p.Width != "wide":
		return httpjson.Errorf(http.StatusBadRequest, "width must be narrow, normal or wide")
	case len(p.DefaultCollection) > 200:
		return httpjson.Errorf(http.StatusBadRequest, "default_collection is too long")
	}
	return nil
}

func (a *API) getPreferences(w http.ResponseWriter, r *http.Request) {
	p := defaultPreferences()
	b, err := a.cfg.Store.Preferences(r.Context(), userID(r))
	switch {
	case err == nil:
		_ = json.Unmarshal(b, &p) // a stored document always validated; unknown fields from older versions are dropped
	case !errors.Is(err, store.ErrNotFound):
		a.fail(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, p)
}

func (a *API) putPreferences(w http.ResponseWriter, r *http.Request) {
	p := defaultPreferences()
	if err := httpjson.Decode(r, &p); err != nil {
		a.fail(w, r, err)
		return
	}
	if err := p.validate(); err != nil {
		a.fail(w, r, err)
		return
	}
	b, _ := json.Marshal(p)
	if err := a.cfg.Store.SavePreferences(r.Context(), userID(r), b); err != nil {
		a.fail(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, p)
}

// profile is GET /api/me: who's signed in, with the CSRF token the SPA sends
// on writes.
func (a *API) profile(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	httpjson.Write(w, http.StatusOK, map[string]any{
		"id":                 id.User.ID,
		"email":              id.User.Email,
		"name":               id.User.Name,
		"is_admin":           id.IsAdmin,
		"admin_fresh":        id.AdminFresh,
		"history_paused":     id.User.HistoryPaused,
		"csrf_token":         id.Session.CSRFToken,
		"authenticated_at":   id.Session.AuthenticatedAt.Unix(),
		"session_expires_at": id.Session.ExpiresAt.Unix(),
	})
}

// revokeOthers is POST /api/me/sessions/revoke-others: sign out the user's
// other devices.
func (a *API) revokeOthers(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	n, err := a.cfg.Store.DeleteUserSessions(r.Context(), id.User.ID, id.Session.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"revoked": n})
}

// deleteMe is DELETE /api/me: the user's account, sessions, bookmarks,
// history and preferences all go. The next sign-in starts afresh.
func (a *API) deleteMe(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	if err := a.cfg.Store.DeleteUser(r.Context(), id.User.ID); err != nil {
		a.fail(w, r, err)
		return
	}
	a.cfg.Log.Info("user deleted their data", "user_id", id.User.ID)
	auth.ClearSession(w)
	w.WriteHeader(http.StatusNoContent)
}

// Retention is how long data is kept; zero keeps it forever.
type Retention struct {
	HistoryDays, InactiveUserDays int
}

// Purge deletes history past its retention and users inactive for too long.
func (a *API) Purge(ctx context.Context, rt Retention) {
	now := a.cfg.Now()
	day := 24 * time.Hour
	if rt.HistoryDays > 0 {
		if n, err := a.cfg.Store.PurgeHistory(ctx, now.Add(-time.Duration(rt.HistoryDays)*day)); err != nil {
			a.cfg.Log.Error("purging history", "err", err)
		} else if n > 0 {
			a.cfg.Log.Info("purged old history", "rows", n, "days", rt.HistoryDays)
		}
	}
	if rt.InactiveUserDays > 0 {
		if n, err := a.cfg.Store.PurgeInactiveUsers(ctx, now.Add(-time.Duration(rt.InactiveUserDays)*day)); err != nil {
			a.cfg.Log.Error("purging inactive users", "err", err)
		} else if n > 0 {
			a.cfg.Log.Info("purged inactive users and their data", "users", n, "days", rt.InactiveUserDays)
		}
	}
}

// RunPurge purges now and then hourly until ctx ends, with the retention
// read afresh each time.
func (a *API) RunPurge(ctx context.Context, retention func() Retention) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		a.Purge(ctx, retention())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// fail answers err; a missing row is a 404.
func (a *API) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		err = httpjson.Errorf(http.StatusNotFound, "not found")
	}
	httpjson.Fail(w, r, a.cfg.Log, err)
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, httpjson.Errorf(http.StatusNotFound, "not found")
	}
	return id, nil
}

func intParam(v string, def int) (int, error) {
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, httpjson.Errorf(http.StatusBadRequest, "%s is not a number", v)
	}
	return n, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
