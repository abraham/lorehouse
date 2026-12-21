// SPDX-License-Identifier: MIT

package me

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/store"
)

// harness calls the API directly, as the user guard would after signing in
// user with session.
type harness struct {
	t       *testing.T
	api     *API
	db      *store.Store
	now     time.Time
	user    store.User
	session store.Session
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "lorehouse.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h := &harness{t: t, db: db, now: time.Unix(1_900_000_000, 0)}
	cat := kiwix.NewCatalog(&kiwix.Library{Collections: []kiwix.Collection{
		{ID: "1", Path: "/data/zim/knots_en_maxi_2026-10.zim", Name: "knots_en", Flavour: "maxi", Date: "2026-10-01"},
	}})
	h.api = New(Config{
		Store: db, Catalog: func() *kiwix.Catalog { return cat }, Now: func() time.Time { return h.now },
		Log: slog.New(slog.DiscardHandler),
	})
	if h.user, err = db.UpsertUser(t.Context(), "https://idp", "ada", "ada@example.com", "Ada", h.now); err != nil {
		t.Fatal(err)
	}
	h.session = h.newSession("s1")
	return h
}

func (h *harness) newSession(id string) store.Session {
	h.t.Helper()
	s := store.Session{ID: id, UserID: h.user.ID, CreatedAt: h.now, LastSeenAt: h.now, ExpiresAt: h.now.Add(24 * time.Hour),
		AuthenticatedAt: h.now, CSRFToken: "csrf"}
	if err := h.db.CreateSession(h.t.Context(), s); err != nil {
		h.t.Fatal(err)
	}
	return s
}

func (h *harness) do(method, target, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequestWithContext(h.t.Context(), method, target, strings.NewReader(body))
	r = r.WithContext(auth.WithIdentity(r.Context(), &auth.Identity{User: h.user, Session: h.session}))
	w := httptest.NewRecorder()
	h.api.ServeHTTP(w, r)
	return w
}

func (h *harness) json(method, target, body string, want int) map[string]any {
	h.t.Helper()
	w := h.do(method, target, body)
	if w.Code != want {
		h.t.Fatalf("%s %s = %d %s, want %d", method, target, w.Code, w.Body, want)
	}
	var v map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			h.t.Fatal(err)
		}
	}
	return v
}

func paths(v map[string]any) []string {
	var out []string
	for _, e := range v["history"].([]any) {
		out = append(out, e.(map[string]any)["path"].(string))
	}
	return out
}

func TestHistoryPagingClearingAndPause(t *testing.T) {
	h := newHarness(t)
	var times []int64
	for _, p := range []string{"A", "B", "C"} {
		h.json("POST", "/api/me/history", `{"collection":"knots_en_maxi","path":"`+p+`"}`, http.StatusNoContent)
		times = append(times, h.now.Unix())
		h.now = h.now.Add(time.Minute)
	}

	page := h.json("GET", "/api/me/history?limit=2", "", http.StatusOK)
	if got := paths(page); strings.Join(got, ",") != "C,B" {
		t.Fatalf("first page = %v", got)
	}
	last := page["history"].([]any)[1].(map[string]any)
	next := "/api/me/history?limit=2&before=" + strconv.FormatInt(int64(last["viewed_at"].(float64)), 10) +
		"&before_id=" + strconv.FormatInt(int64(last["id"].(float64)), 10)
	if got := paths(h.json("GET", next, "", http.StatusOK)); strings.Join(got, ",") != "A" {
		t.Errorf("second page = %v", got)
	}
	for _, q := range []string{"limit=x", "before=x", "before=1&before_id=x"} {
		if w := h.do("GET", "/api/me/history?"+q, ""); w.Code != http.StatusBadRequest {
			t.Errorf("history?%s = %d, want 400", q, w.Code)
		}
	}

	// Clearing a range takes the views in [from, to) only.
	if w := h.do("DELETE", "/api/me/history?from=x", ""); w.Code != http.StatusBadRequest {
		t.Errorf("from=x = %d, want 400", w.Code)
	}
	del := h.json("DELETE", "/api/me/history?from="+strconv.FormatInt(times[1], 10)+"&to="+strconv.FormatInt(times[2], 10), "", http.StatusOK)
	if del["deleted"] != 1.0 {
		t.Errorf("deleted = %v, want 1", del["deleted"])
	}
	if got := paths(h.json("GET", "/api/me/history", "", http.StatusOK)); strings.Join(got, ",") != "C,A" {
		t.Errorf("after clearing B's minute = %v", got)
	}

	// A paused history records nothing, whatever the client sends.
	if w := h.do("PUT", "/api/me/history/paused", `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("pause without a value = %d, want 400", w.Code)
	}
	h.json("PUT", "/api/me/history/paused", `{"paused":true}`, http.StatusOK)
	h.json("POST", "/api/me/history", `{"collection":"knots_en_maxi","path":"D"}`, http.StatusNoContent)
	got := h.json("GET", "/api/me/history", "", http.StatusOK)
	if strings.Join(paths(got), ",") != "C,A" || got["paused"] != true {
		t.Errorf("while paused = %v paused=%v", paths(got), got["paused"])
	}
}

func TestRevokeOthersKeepsThisSession(t *testing.T) {
	h := newHarness(t)
	h.newSession("s2")
	h.newSession("s3")
	if got := h.json("POST", "/api/me/sessions/revoke-others", "", http.StatusOK); got["revoked"] != 2.0 {
		t.Errorf("revoked = %v, want 2", got["revoked"])
	}
	if _, err := h.db.Session(t.Context(), "s1"); err != nil {
		t.Errorf("this session: %v", err)
	}
	if _, err := h.db.Session(t.Context(), "s2"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other session: %v, want ErrNotFound", err)
	}
}

func TestPurgeKeepsDataWithinRetention(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	day := 24 * time.Hour
	for _, v := range []struct {
		path string
		age  time.Duration
	}{{"Old", 40 * day}, {"Recent", 10 * day}} {
		if err := h.db.AddHistory(ctx, h.user.ID, store.HistoryEntry{Collection: "knots_en_maxi", Path: v.path, Title: v.path}, h.now.Add(-v.age)); err != nil {
			t.Fatal(err)
		}
	}
	idle, err := h.db.UpsertUser(ctx, "https://idp", "bob", "", "Bob", h.now.Add(-100*day))
	if err != nil {
		t.Fatal(err)
	}

	h.api.Purge(ctx, Retention{}) // zero keeps everything
	if got := paths(h.json("GET", "/api/me/history", "", http.StatusOK)); len(got) != 2 {
		t.Fatalf("zero retention purged history: %v", got)
	}
	if _, err := h.db.UserByID(ctx, idle.ID); err != nil {
		t.Fatalf("zero retention purged a user: %v", err)
	}

	h.api.Purge(ctx, Retention{HistoryDays: 30, InactiveUserDays: 90})
	if got := paths(h.json("GET", "/api/me/history", "", http.StatusOK)); strings.Join(got, ",") != "Recent" {
		t.Errorf("history after a 30-day purge = %v, want [Recent]", got)
	}
	if _, err := h.db.UserByID(ctx, idle.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("user idle for 100 days: %v, want purged", err)
	}
	if _, err := h.db.UserByID(ctx, h.user.ID); err != nil {
		t.Errorf("active user purged: %v", err)
	}
}

func TestTruncateKeepsWholeRunes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"héllo", 2, "h"}, // é is 2 bytes; cutting inside it backs up to its start
		{"héllo", 3, "hé"},
		{"日本", 4, "日"},
	} {
		if got := truncate(tc.in, tc.n); got != tc.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

// Each user has their own bucket; a limited request says how long to wait.
func TestRateLimitPerUser(t *testing.T) {
	h := newHarness(t)
	h.api = New(Config{Store: h.db, Catalog: h.api.cfg.Catalog, Now: h.api.cfg.Now, Log: h.api.cfg.Log, RatePerMinute: 30}) // burst 10
	for i := range 10 {
		if w := h.do("GET", "/api/me", ""); w.Code != http.StatusOK {
			t.Fatalf("request %d = %d", i, w.Code)
		}
	}
	w := h.do("GET", "/api/me", "")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "2" {
		t.Errorf("11th request = %d Retry-After %q, want 429 after 2 s at 30/min", w.Code, w.Header().Get("Retry-After"))
	}
	other, err := h.db.UpsertUser(t.Context(), "https://idp", "bob", "", "Bob", h.now)
	if err != nil {
		t.Fatal(err)
	}
	h.user = other
	if w := h.do("GET", "/api/me", ""); w.Code != http.StatusOK {
		t.Errorf("another user = %d, want their own bucket", w.Code)
	}
}
