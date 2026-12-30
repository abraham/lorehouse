// SPDX-License-Identifier: MIT

package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/titleindex"
	"github.com/abraham/lorehouse/internal/updater"
)

type stubUpdater struct {
	mu     sync.Mutex
	status updater.Status
	err    error // returned by every control
}

func (u *stubUpdater) Status() updater.Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

func (u *stubUpdater) set(s updater.Status) {
	u.mu.Lock()
	u.status = s
	u.mu.Unlock()
}

func (u *stubUpdater) Trigger(string) error                        { return u.err }
func (u *stubUpdater) Pause(string) error                          { return u.err }
func (u *stubUpdater) Resume(string) error                         { return u.err }
func (u *stubUpdater) Cancel(string) error                         { return u.err }
func (u *stubUpdater) DeleteVersion(context.Context, string) error { return u.err }
func (u *stubUpdater) Pin(context.Context, string) error           { return u.err }
func (u *stubUpdater) Unpin(context.Context, string) error         { return u.err }
func (u *stubUpdater) withErr(err error) *stubUpdater              { u.err = err; return u }
func (u *stubUpdater) Scan(context.Context) (kiwix.Changes, error) {
	return kiwix.Changes{}, u.err
}
func catalogOf(n int) *kiwix.Catalog {
	return kiwix.NewCatalog(&kiwix.Library{ZIMs: zims(n)}, nil)
}
func quiet() *slog.Logger                        { return slog.New(slog.DiscardHandler) }
func (stubIndexes) Get(string) *titleindex.Index { return nil }
func (stubIndexes) Building() (string, float64)  { return "", 0 }
func (stubIndexes) Rebuild(string)               {}

type stubIndexes struct{}

func zims(n int) []kiwix.ZIM {
	out := make([]kiwix.ZIM, n)
	for i := range out {
		out[i] = kiwix.ZIM{ID: string(rune('a' + i)), Path: "/data/zim/b" + string(rune('a'+i)) + "_2026-01.zim", Name: "b" + string(rune('a'+i))}
	}
	return out
}

// RunEvents publishes progress only when it changes, and library when the
// number of versions does (not on its first look).
func TestRunEventsPublishesChanges(t *testing.T) {
	hub := NewHub()
	upd := &stubUpdater{}
	var cat atomic.Pointer[kiwix.Catalog]
	cat.Store(catalogOf(1))
	a := New(Config{Updater: upd, Catalog: cat.Load, Hub: hub, Log: quiet()})
	a.eventsEvery = 5 * time.Millisecond
	_, _, ch, unsubscribe := hub.subscribe(0)
	defer unsubscribe()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.RunEvents(ctx); close(done) }()
	next := func() Event {
		t.Helper()
		select {
		case ev := <-ch:
			return ev
		case <-time.After(2 * time.Second):
			t.Fatal("no event")
			return Event{}
		}
	}
	none := func(what string) {
		t.Helper()
		select {
		case ev := <-ch:
			t.Fatalf("%s: unexpected %s event %s", what, ev.Type, ev.Data)
		case <-time.After(50 * time.Millisecond):
		}
	}

	if ev := next(); ev.Type != "progress" {
		t.Fatalf("first event %q, want progress", ev.Type)
	}
	none("nothing changed")
	upd.set(updater.Status{Running: true, PackStatus: updater.PackStatus{Phase: "download"}})
	if ev := next(); ev.Type != "progress" || !strings.Contains(string(ev.Data), `"phase":"download"`) {
		t.Errorf("after a status change: %s %s", ev.Type, ev.Data)
	}
	none("status unchanged")
	cat.Store(catalogOf(3))
	if ev := next(); ev.Type != "library" || string(ev.Data) != `{"versions":3}` {
		t.Errorf("after the library changed: %s %s", ev.Type, ev.Data)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunEvents didn't stop with its context")
	}
}

func TestControlsWithoutAnUpdaterOrIndexes(t *testing.T) {
	a := New(Config{Catalog: func() *kiwix.Catalog { return catalogOf(1) }, Log: quiet()})
	for _, req := range []string{
		"POST /api/admin/update", "POST /api/admin/downloads/x.zim/pause", "POST /api/admin/versions/x.zim/pin",
		"DELETE /api/admin/versions/x.zim", "POST /api/admin/index/x.zim/rebuild", "POST /api/admin/library/scan",
	} {
		method, target, _ := strings.Cut(req, " ")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, target, nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s = %d %s, want 503", req, w.Code, w.Body)
		}
	}
}

func TestVersionErrorsMapToStatuses(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{updater.ErrNotInstalled, http.StatusNotFound},
		{updater.ErrBusy, http.StatusConflict},
		{updater.ErrNewest, http.StatusConflict},
		{errors.New("disk on fire"), http.StatusInternalServerError},
	} {
		a := New(Config{Updater: (&stubUpdater{}).withErr(tc.err), Catalog: func() *kiwix.Catalog { return catalogOf(1) },
			Indexes: stubIndexes{}, Log: quiet()})
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/admin/versions/x.zim", nil))
		if w.Code != tc.want {
			t.Errorf("delete answering %v = %d, want %d", tc.err, w.Code, tc.want)
		}
	}
	a := New(Config{Updater: &stubUpdater{}, Catalog: func() *kiwix.Catalog { return catalogOf(1) }, Indexes: stubIndexes{}, Log: quiet()})
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/admin/index/nope.zim/rebuild", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("rebuilding a version that isn't installed = %d, want 404", w.Code)
	}
}
