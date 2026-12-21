// SPDX-License-Identifier: MIT

package admin

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// events reads n events (skipping comments) from the stream with Last-Event-ID last.
func events(t *testing.T, h *Hub, last string, n int) []string {
	t.Helper()
	srv := httptest.NewServer(h.Stream(nil))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got := make(chan []string, 1)
	go func() {
		var out []string
		var cur strings.Builder
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "" && cur.Len() > 0:
				out = append(out, strings.TrimSpace(cur.String()))
				cur.Reset()
				if len(out) == n {
					got <- out
					return
				}
			case strings.HasPrefix(line, "id: "):
				cur.WriteString(strings.Replace(line, h.boot+"-", "", 1) + " ") // IDs are boot-n
			case strings.HasPrefix(line, "event: "):
				cur.WriteString(line + " ")
			}
		}
		got <- out
	}()
	select {
	case out := <-got:
		return out
	case <-time.After(5 * time.Second):
		t.Fatalf("waited for %d events", n)
		return nil
	}
}

func TestReplayFromLastEventID(t *testing.T) {
	h := NewHub()
	for _, typ := range []string{"a", "b", "c"} {
		h.Publish(typ, map[string]any{})
	}
	if got := strings.Join(events(t, h, h.boot+"-1", 2), "|"); got != "id: 2 event: b|id: 3 event: c" {
		t.Errorf("replay = %s", got)
	}
}

func TestResetWhenTheRingHasMovedOn(t *testing.T) {
	h := NewHub()
	for range ringSize + 10 {
		h.Publish("x", 1)
	}
	got := events(t, h, h.boot+"-3", 2)
	if got[0] != "id: 3 event: reset" || got[1] != "id: 11 event: x" {
		t.Errorf("got %v", got)
	}
}

func TestSlowSubscribersAreDropped(t *testing.T) {
	h := NewHub()
	_, _, ch, cancel := h.subscribe(0)
	defer cancel()
	for range subBuffer + 1 {
		h.Publish("x", 1)
	}
	n := 0
	for range ch {
		n++
	}
	if n != subBuffer {
		t.Errorf("received %d before being dropped", n)
	}
}

// After a restart, the browser's Last-Event-ID is from another boot, and
// may well be above the new counter: either way it gets a reset.
func TestResetAfterRestart(t *testing.T) {
	h := NewHub()
	h.Publish("x", 1)
	for _, last := range []string{"deadbeef-1", h.boot + "-99", "7"} {
		if got := events(t, h, last, 1); !strings.HasSuffix(got[0], "event: reset") {
			t.Errorf("Last-Event-ID %s: %v", last, got)
		}
	}
}

// stream opens the event stream and returns when it ends.
func stream(t *testing.T, h http.Handler) time.Duration {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	start := time.Now()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		close(done)
	}()
	select {
	case <-done:
		return time.Since(start)
	case <-time.After(5 * time.Second):
		t.Fatal("the stream didn't end")
		return 0
	}
}

func TestStreamsEnd(t *testing.T) {
	t.Run("after MaxAge", func(t *testing.T) {
		h := NewHub()
		h.MaxAge = 100 * time.Millisecond
		stream(t, h.Stream(nil))
	})
	t.Run("when the session is no longer allowed", func(t *testing.T) {
		var checks atomic.Int32
		h := NewHub()
		h.PingEvery = 20 * time.Millisecond
		stream(t, h.Stream(func(*http.Request) bool { return checks.Add(1) < 3 })) // signed out after two pings
		if checks.Load() != 3 {
			t.Errorf("%d checks", checks.Load())
		}
	})
	t.Run("when the hub closes for shutdown", func(t *testing.T) {
		h := NewHub()
		time.AfterFunc(50*time.Millisecond, h.Close)
		stream(t, h.Stream(nil))
	})
}
