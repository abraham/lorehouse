// SPDX-License-Identifier: MIT

package kiwix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newSupervisor(t *testing.T) *Supervisor {
	t.Helper()
	return &Supervisor{
		Bin:         fakeBin(t, "kiwix-serve"),
		Library:     "unused.xml",
		Port:        freePort(t),
		Threads:     1,
		SearchLimit: 1,
		Log:         slog.New(slog.DiscardHandler),
		MinBackoff:  50 * time.Millisecond,
		StopTimeout: 2 * time.Second,
	}
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func hups(t *testing.T, s *Supervisor) string {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+s.Addr()+Root+"/hups", nil)
	if err != nil {
		return "err"
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "err"
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestSupervisorReadyReloadStop(t *testing.T) {
	s := newSupervisor(t)
	var mu sync.Mutex
	var states []bool
	s.OnState = func(up bool) {
		mu.Lock()
		defer mu.Unlock()
		states = append(states, up)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	waitFor(t, "ready", s.Ready)

	rctx, rcancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer rcancel()
	if has, err := s.HasCollection(t.Context(), "collection_2026-01"); err != nil || has {
		t.Fatalf("HasCollection before reload = %v, %v", has, err)
	}
	if err := s.Reload(rctx, func(ctx context.Context) bool {
		has, _ := s.HasCollection(ctx, "collection_2026-01")
		return has && hups(t, s) == "1"
	}); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if s.Ready() {
		t.Error("still ready after stop")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(states, []bool{true, false}) {
		t.Errorf("state changes = %v, want [true false]", states)
	}
	if err := s.Reload(t.Context(), nil); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Reload after stop = %v, want ErrNotRunning", err)
	}
}

// An update at startup can finish before kiwix-serve handles SIGHUP, which
// would kill it.
func TestReloadWaitsForStartup(t *testing.T) {
	s := newSupervisor(t)
	var restarts atomic.Int32
	s.OnRestart = func() { restarts.Add(1) }
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() { _ = s.Run(ctx) }()

	for {
		if err := s.Reload(ctx, func(context.Context) bool { return hups(t, s) == "1" }); err == nil {
			break
		} else if !errors.Is(err, ErrNotRunning) {
			t.Fatal(err)
		}
	}
	if n := restarts.Load(); n != 0 {
		t.Errorf("the reload killed kiwix-serve %d times", n)
	}
}

func TestSupervisorRestartsAfterExit(t *testing.T) {
	t.Setenv("FAKE_CRASH_ONCE", filepath.Join(t.TempDir(), "crashed"))
	s := newSupervisor(t)
	var restarts atomic.Int32
	s.OnRestart = func() { restarts.Add(1) }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = s.Run(ctx) }()

	waitFor(t, "restart", func() bool { return restarts.Load() == 1 })
	waitFor(t, "ready after restart", s.Ready)
}

func TestSupervisorArgs(t *testing.T) {
	s := &Supervisor{Library: "/data/library.xml", Port: 8081, Threads: 8, SearchLimit: 4}
	args := s.args()
	for _, forbidden := range []string{"-z", "-M", "--nodatealiases", "--monitorLibrary"} {
		for _, a := range args {
			if a == forbidden {
				t.Errorf("args contain %s: %v", forbidden, args)
			}
		}
	}
	want := map[string]string{"--library": "/data/library.xml", "-r": Root, "-i": "127.0.0.1", "-p": "8081", "-t": "8", "-s": "4", "-a": itoa(os.Getpid())}
	for i := 0; i+1 < len(args); i++ {
		if v, ok := want[args[i]]; ok {
			if args[i+1] != v {
				t.Errorf("%s = %s, want %s", args[i], args[i+1], v)
			}
			delete(want, args[i])
		}
	}
	if len(want) != 0 {
		t.Errorf("missing args %v in %v", want, args)
	}
}

func TestSupervisorKillsServerThatNeverGetsReady(t *testing.T) {
	t.Setenv("FAKE_NEVER_READY", "1")
	s := newSupervisor(t)
	s.ReadyTimeout = 300 * time.Millisecond
	var restarts atomic.Int32
	s.OnRestart = func() { restarts.Add(1) }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = s.Run(ctx) }()

	waitFor(t, "kill and restart", func() bool { return restarts.Load() >= 1 })
	if s.Ready() {
		t.Error("never-ready server reported ready")
	}
}

func TestLogWriter(t *testing.T) {
	var out bytes.Buffer
	w := &logWriter{log: slog.New(slog.NewJSONHandler(&out, nil))}
	write := func(s string) {
		t.Helper()
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
		if len(w.buf) >= maxLogLine {
			t.Fatalf("buffered %d bytes", len(w.buf))
		}
	}
	write("one\ntw")
	write("o\n\n")
	// Output without newlines is logged in maxLogLine pieces as it arrives.
	long := strings.Repeat("x", 3*maxLogLine+5)
	for c := range slices.Chunk([]byte(long), 1000) {
		write(string(c))
	}
	write("\n")

	var got []string
	for line := range strings.Lines(out.String()) {
		var rec struct{ Msg string }
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		got = append(got, rec.Msg)
	}
	piece := long[:maxLogLine]
	want := []string{"one", "two", piece, piece, piece, "xxxxx"}
	if !slices.Equal(got, want) {
		t.Errorf("logged %d records, want %d", len(got), len(want))
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Errorf("record %d: %d bytes %.10q…, want %d bytes %.10q…", i, len(got[i]), got[i], len(want[i]), want[i])
			}
		}
	}
}
