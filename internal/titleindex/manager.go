// SPDX-License-Identifier: MIT

package titleindex

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/abraham/lorehouse/internal/kiwix"
)

const fileExt = ".titles"

// Metrics receives index measurements; nil disables them.
type Metrics interface {
	IndexBuildProgress(ratio float64)
	IndexBuilt(ok bool, took time.Duration)
	IndexesLoaded(n int)
}

// Manager keeps one open index per library book, builds missing ones one at
// a time, and swaps indexes as the library changes.
type Manager struct {
	Dir     string
	ZimDir  string // an index whose ZIM is here is kept even before the ZIM is registered
	Log     *slog.Logger
	Metrics Metrics

	buildMu sync.Mutex // one build at a time; also guards cleanup of temporary files

	mu       sync.RWMutex
	open     map[string]*Index // by book URL name
	lib      *kiwix.Library
	building string
	progress float64
}

func (m *Manager) Path(urlName string) string { return filepath.Join(m.Dir, urlName+fileExt) }

// Get returns the open index for a book, or nil.
func (m *Manager) Get(urlName string) *Index {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.open[urlName]
}

// Building reports the book being indexed and the fraction done.
func (m *Manager) Building() (string, float64) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.building, m.progress
}

// Build indexes the ZIM at zimPath unless a current index exists. It's the
// updater's index step, so a new version has suggestions when it goes live.
func (m *Manager) Build(ctx context.Context, zimPath string) error {
	m.buildMu.Lock()
	defer m.buildMu.Unlock()
	return m.build(ctx, zimPath)
}

func (m *Manager) build(ctx context.Context, zimPath string) error {
	name := kiwix.Book{Path: zimPath}.URLName()
	out := m.Path(name)
	if Check(out, zimPath) == nil {
		return nil
	}
	m.setBuilding(name, 0)
	defer m.setBuilding("", 0)
	m.Log.Info("building title index", "book", name)
	st, err := Build(ctx, zimPath, out, BuildOptions{Progress: func(f float64) {
		m.setBuilding(name, f)
		if m.Metrics != nil {
			m.Metrics.IndexBuildProgress(f)
		}
	}})
	if m.Metrics != nil {
		m.Metrics.IndexBuilt(err == nil, st.Took)
		m.Metrics.IndexBuildProgress(0)
	}
	if err != nil {
		return err
	}
	m.Log.Info("title index built", "book", name, "articles", st.Articles, "redirects", st.Redirects,
		"keys", st.Keys, "bytes", st.Bytes, "took", st.Took.Round(time.Millisecond).String())
	return nil
}

// Rebuild deletes a book's index and builds it again; suggestions fall back
// to kiwix-serve meanwhile. It waits for any build in progress.
func (m *Manager) Rebuild(ctx context.Context, zimPath string) error {
	m.buildMu.Lock()
	defer m.buildMu.Unlock()
	name := kiwix.Book{Path: zimPath}.URLName()
	m.mu.Lock()
	if x := m.open[name]; x != nil {
		delete(m.open, name)
		go func() { _ = x.Close() }() // waits for queries in flight
	}
	m.mu.Unlock()
	if err := os.Remove(m.Path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := m.build(ctx, zimPath); err != nil {
		return err
	}
	m.mu.Lock()
	m.syncLocked()
	m.mu.Unlock()
	return nil
}

func (m *Manager) setBuilding(name string, f float64) {
	m.mu.Lock()
	m.building, m.progress = name, f
	m.mu.Unlock()
}

// Sync opens the current index of every book in lib and closes the indexes of
// books no longer in it. Books without a current index are left to Reconcile.
func (m *Manager) Sync(lib *kiwix.Library) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lib = lib
	m.syncLocked()
}

func (m *Manager) syncLocked() {
	if m.open == nil {
		m.open = map[string]*Index{}
	}
	want := map[string]string{}
	if m.lib != nil {
		for _, b := range m.lib.Books {
			want[b.URLName()] = b.Path
		}
	}
	for name, x := range m.open {
		if _, ok := want[name]; !ok {
			delete(m.open, name)
			// Queries in flight hold the index's read lock; Close waits for them.
			go func() { _ = x.Close() }()
		}
	}
	for name, zp := range want {
		if m.open[name] != nil {
			continue
		}
		x, err := Open(m.Path(name), zp)
		switch {
		case err == nil:
			m.open[name] = x
		case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrFormat):
			m.Log.Warn("opening title index", "book", name, "err", err)
		}
	}
	if m.Metrics != nil {
		m.Metrics.IndexesLoaded(len(m.open))
	}
}

// Reconcile deletes indexes of books that are gone and leftover temporary
// files, then builds the missing or outdated indexes, opening each when done.
// It runs in the background at startup; suggestions fall back to kiwix-serve
// for books without an index meanwhile.
func (m *Manager) Reconcile(ctx context.Context) {
	m.buildMu.Lock()
	m.mu.RLock()
	lib := m.lib
	m.mu.RUnlock()
	m.removeOrphans(lib)
	m.buildMu.Unlock()
	if lib == nil {
		return
	}
	books := slices.Clone(lib.Books)
	for _, b := range books {
		if ctx.Err() != nil {
			return
		}
		if m.Get(b.URLName()) != nil {
			continue
		}
		if err := m.Build(ctx, b.Path); err != nil {
			if ctx.Err() == nil {
				m.Log.Error("building title index failed; suggestions fall back to kiwix-serve", "book", b.URLName(), "err", err)
			}
			continue
		}
		m.mu.Lock()
		m.syncLocked()
		m.mu.Unlock()
	}
}

func (m *Manager) removeOrphans(lib *kiwix.Library) {
	keep := map[string]bool{}
	if lib != nil {
		for _, b := range lib.Books {
			keep[b.URLName()+fileExt] = true
		}
	}
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		m.Log.Warn("listing title indexes", "err", err)
		return
	}
	for _, e := range entries {
		n := e.Name()
		stale := strings.HasPrefix(n, ".titleindex-") || strings.HasSuffix(n, fileExt+".tmp") ||
			(strings.HasSuffix(n, fileExt) && !keep[n] && !m.zimExists(strings.TrimSuffix(n, fileExt)))
		if e.IsDir() || !stale {
			continue
		}
		if err := os.Remove(filepath.Join(m.Dir, n)); err != nil {
			m.Log.Warn("removing stale title index file", "file", n, "err", err)
		} else {
			m.Log.Info("removed stale title index file", "file", n)
		}
	}
}

// zimExists reports whether the ZIM directory has a file for the URL name, as
// the updater builds a new version's index before registering it.
func (m *Manager) zimExists(urlName string) bool {
	if m.ZimDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(m.ZimDir, urlName+".zim"))
	return err == nil
}

// Close closes every open index.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, x := range m.open {
		_ = x.Close()
		delete(m.open, name)
	}
}
