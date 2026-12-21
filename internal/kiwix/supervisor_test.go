// SPDX-License-Identifier: MIT

package kiwix

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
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

func hups(s *Supervisor) string {
	resp, err := http.Get("http://" + s.Addr() + Root + "/hups")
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
		return has && hups(s) == "1"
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
