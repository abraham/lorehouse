// SPDX-License-Identifier: MIT

package notify

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/abraham/lorehouse/internal/settings"
)

type hit struct {
	path, title, priority, tags, ctype string
	body                               []byte
}

func TestSendAndHeartbeat(t *testing.T) {
	var mu sync.Mutex
	var hits []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, hit{r.URL.Path, r.Header.Get("Title"), r.Header.Get("Priority"), r.Header.Get("Tags"), r.Header.Get("Content-Type"), b})
		mu.Unlock()
		if r.URL.Path == "/broken" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	cfg := settings.Notify{Ntfy: srv.URL + "/topic", Webhook: srv.URL + "/hook", Healthchecks: srv.URL + "/ping/abc"}
	n := New(func() settings.Notify { return cfg }, slog.New(slog.NewTextHandler(io.Discard, nil)))

	n.Send(t.Context(), Event{Kind: Failure, Title: "Update failed", Message: "wikipedia_en_all (maxi): checksum mismatch"})
	if len(hits) != 2 {
		t.Fatalf("hits = %+v", hits)
	}
	if h := hits[0]; h.path != "/topic" || h.title != "Update failed" || h.priority != "high" || h.tags != "warning" ||
		string(h.body) != "wikipedia_en_all (maxi): checksum mismatch" {
		t.Errorf("ntfy = %+v", h)
	}
	var ev map[string]any
	if err := json.Unmarshal(hits[1].body, &ev); err != nil || hits[1].ctype != "application/json" || ev["event"] != "failure" || ev["time"] == nil {
		t.Errorf("webhook = %s, %v", hits[1].body, err)
	}

	n.Heartbeat(t.Context(), true, "ok")
	n.Heartbeat(t.Context(), false, "1 pack failed")
	if hits[2].path != "/ping/abc" || hits[3].path != "/ping/abc/fail" || string(hits[3].body) != "1 pack failed" {
		t.Errorf("heartbeats = %+v %+v", hits[2], hits[3])
	}

	cfg = settings.Notify{Webhook: srv.URL + "/broken"}
	n.Send(t.Context(), Event{Kind: NewVersion}) // logged, not fatal
	cfg = settings.Notify{}
	before := len(hits)
	n.Send(t.Context(), Event{Kind: NewVersion})
	n.Heartbeat(t.Context(), true, "")
	if len(hits) != before {
		t.Error("nothing configured must send nothing")
	}
}

func TestTestReportsEachChannel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hook" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	n := New(func() settings.Notify {
		return settings.Notify{Ntfy: srv.URL + "/topic", Webhook: srv.URL + "/hook"}
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := n.Test(t.Context())
	if got["ntfy"] != "ok" || !strings.Contains(got["webhook"], "500") || len(got) != 2 {
		t.Errorf("Test = %v", got)
	}
}

func TestErrorsHideTheURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // connections are refused
	secret := srv.URL + "/topic-s3cret"
	var logs strings.Builder
	n := New(func() settings.Notify { return settings.Notify{Ntfy: secret, Healthchecks: "http://x\x7f/s3cret"} },
		slog.New(slog.NewTextHandler(&logs, nil)))
	got := n.Test(t.Context())
	n.Send(t.Context(), Event{Kind: Failure})
	n.Heartbeat(t.Context(), false, "")
	for _, s := range []string{got["ntfy"], got["healthchecks"], logs.String()} {
		if s == "" || strings.Contains(s, "s3cret") {
			t.Errorf("error output %q must be set and must not contain the URL", s)
		}
	}
}
