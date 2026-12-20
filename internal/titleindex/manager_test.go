// SPDX-License-Identifier: MIT

package titleindex

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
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

	// Leftovers: an index of a deleted book, a temp file, and a stale index for b.
	for _, n := range []string{"gone_2025-01.titles", "a_2026-01.titles.tmp", ".titleindex-sort-1"} {
		_ = os.WriteFile(filepath.Join(idxDir, n), []byte("x"), 0o644)
	}
	_ = os.WriteFile(m.Path("b_2026-01"), []byte("old format"), 0o644)
	// c isn't registered yet but its ZIM is in place (the updater builds first).
	if err := m.Build(t.Context(), c); err != nil {
		t.Fatal(err)
	}

	m.Sync(&kiwix.Library{Books: []kiwix.Book{{Path: a}, {Path: b}}})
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

	// Removing a book closes its index; adding c opens the prebuilt one.
	old := m.Get("a_2026-01")
	m.Sync(&kiwix.Library{Books: []kiwix.Book{{Path: b}, {Path: c}}})
	if m.Get("a_2026-01") != nil || m.Get("c_2026-01") == nil {
		t.Error("sync didn't swap indexes")
	}
	_ = old.Close() // idempotent with the manager's background close
}

func TestRebuild(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "a_2026-01.zim")
	zimtest.Write(t, zp, entries(), zimtest.Options{UUID: [16]byte{1}})
	m := &Manager{Dir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer m.Close()
	m.Sync(&kiwix.Library{Books: []kiwix.Book{{Path: zp}}})
	m.Reconcile(t.Context())
	before := m.Get("a_2026-01")
	if before == nil {
		t.Fatal("not built")
	}
	if err := m.Rebuild(t.Context(), zp); err != nil {
		t.Fatal(err)
	}
	after := m.Get("a_2026-01")
	if after == nil || after == before {
		t.Fatal("index not reopened after the rebuild")
	}
	if got, err := after.Suggest("beatles", 1); err != nil || len(got) != 1 {
		t.Errorf("suggest after rebuild = %v, %v", got, err)
	}
	// The old index closes once queries in flight are done.
	for range 100 {
		if _, err := before.Suggest("x", 1); errors.Is(err, ErrClosed) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("old index left open")
}
