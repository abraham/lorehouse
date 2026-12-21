// SPDX-License-Identifier: MIT

package titleindex

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

func TestManager(t *testing.T) {
	dir := t.TempDir()
	zimDir, idxDir := filepath.Join(dir, "zim"), filepath.Join(dir, "index")
	for _, d := range []string{zimDir, idxDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	a, b, c := filepath.Join(zimDir, "a_2026-01.zim"), filepath.Join(zimDir, "b_2026-01.zim"), filepath.Join(zimDir, "c_2026-01.zim")
	zimtest.Write(t, a, entries(), zimtest.Options{UUID: [16]byte{1}})
	zimtest.Write(t, b, entries(), zimtest.Options{UUID: [16]byte{2}})
	zimtest.Write(t, c, entries(), zimtest.Options{UUID: [16]byte{3}})
	m := &Manager{Dir: idxDir, ZimDir: zimDir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer m.Close()

	// Leftovers: an index of a deleted collection, a temp file, and a stale index for b.
	for _, n := range []string{"gone_2025-01.titles", "a_2026-01.titles.tmp", ".titleindex-sort-1"} {
		_ = os.WriteFile(filepath.Join(idxDir, n), []byte("x"), 0o644)
	}
	_ = os.WriteFile(m.Path("b_2026-01"), []byte("old format"), 0o644)
	// c isn't registered yet but its ZIM is in place (the updater builds first).
	if err := m.Build(t.Context(), c); err != nil {
		t.Fatal(err)
	}

	m.Sync(&kiwix.Library{Collections: []kiwix.Collection{{Path: a}, {Path: b}}})
	if m.Get("a_2026-01") != nil || m.Get("b_2026-01") != nil {
		t.Fatal("opened an index that doesn't exist yet or is stale")
	}
	m.Reconcile(t.Context())
	for _, n := range []string{"a_2026-01", "b_2026-01"} {
		x := m.Get(n)
		if x == nil {
			t.Fatalf("%s not built and opened", n)
		}
		if got, _ := x.Suggest("beatles", 1); len(got) != 1 {
			t.Errorf("%s: suggest = %v", n, got)
		}
	}
	for _, n := range []string{"gone_2025-01.titles", "a_2026-01.titles.tmp", ".titleindex-sort-1"} {
		if _, err := os.Stat(filepath.Join(idxDir, n)); err == nil {
			t.Errorf("%s not removed", n)
		}
	}
	if _, err := os.Stat(m.Path("c_2026-01")); err != nil {
		t.Error("index of an unregistered ZIM in the ZIM directory was removed")
	}

	// Removing a collection closes its index; adding c opens the prebuilt one.
	old := m.Get("a_2026-01")
	m.Sync(&kiwix.Library{Collections: []kiwix.Collection{{Path: b}, {Path: c}}})
	if m.Get("a_2026-01") != nil || m.Get("c_2026-01") == nil {
		t.Error("sync didn't swap indexes")
	}
	_ = old.Close() // idempotent with the manager's background close
}

func TestRunRebuildsQueuedIndexes(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a_2026-01.zim")
	zimtest.Write(t, zp, entries(), zimtest.Options{UUID: [16]byte{1}})
	m := &Manager{Dir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer m.Close()
	m.Sync(&kiwix.Library{Collections: []kiwix.Collection{{Path: zp}}})

	ctx, cancel := context.WithCancel(t.Context())
	var run sync.WaitGroup
	run.Go(func() { m.Run(ctx) }) // builds the missing index first
	var before *Index
	for range 500 {
		if before = m.Get("a_2026-01"); before != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if before == nil {
		t.Fatal("not built")
	}

	before.mu.RLock() // a query in flight on the old index
	m.Rebuild(zp)
	m.Rebuild(zp) // already queued
	var after *Index
	for range 500 {
		if after = m.Get("a_2026-01"); after != nil && after != before {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if after == nil || after == before {
		t.Fatal("index not reopened after the rebuild")
	}
	if got, err := after.Suggest("beatles", 1); err != nil || len(got) != 1 {
		t.Errorf("suggest after rebuild = %v, %v", got, err)
	}

	cancel()
	run.Wait() // Run returns once ctx ends
	closed := make(chan struct{})
	go func() { m.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned while the old index still had a query in flight")
	case <-time.After(50 * time.Millisecond):
	}
	before.mu.RUnlock()
	<-closed
	if _, err := before.Suggest("x", 1); !errors.Is(err, ErrClosed) {
		t.Errorf("old index after Close: %v, want ErrClosed", err)
	}
	if _, err := after.Suggest("x", 1); !errors.Is(err, ErrClosed) {
		t.Errorf("current index after Close: %v, want ErrClosed", err)
	}
}

func TestRemoveDeletesAnIndex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	zp := filepath.Join(dir, "a_2026-01.zim")
	zimtest.Write(t, zp, entries(), zimtest.Options{UUID: [16]byte{1}})
	m := &Manager{Dir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer m.Close()
	m.Sync(&kiwix.Library{Collections: []kiwix.Collection{{Path: zp}}})
	m.Reconcile(t.Context())
	x := m.Get("a_2026-01")
	if x == nil {
		t.Fatal("not built")
	}
	tmp := m.Path("a_2026-01") + ".tmp" // left by an interrupted build
	if err := os.WriteFile(tmp, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := m.Remove(zp); err != nil {
		t.Fatal(err)
	}
	if m.Get("a_2026-01") != nil {
		t.Error("removed index still served")
	}
	for _, p := range []string{m.Path("a_2026-01"), tmp} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind: %v", filepath.Base(p), err)
		}
	}
	m.Close() // waits for the background close
	if _, err := x.Suggest("x", 1); !errors.Is(err, ErrClosed) {
		t.Errorf("removed index: %v, want ErrClosed", err)
	}
	if err := m.Remove(filepath.Join(dir, "never_2026-01.zim")); err != nil {
		t.Errorf("removing a collection without an index: %v", err)
	}
}
