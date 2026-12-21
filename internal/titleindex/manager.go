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

// Manager keeps one open index per library collection, builds missing ones one at
// a time, and swaps indexes as the library changes. Run does its background
// work; Close waits for that to have stopped.
type Manager struct {
	Dir     string
	ZimDir  string // an index whose ZIM is here is kept even before the ZIM is registered
	Log     *slog.Logger
	Metrics Metrics

	buildMu sync.Mutex // one build at a time; also guards cleanup of temporary files

	mu       sync.RWMutex
	open     map[string]*Index // by collection URL name
	lib      *kiwix.Library
	building string
	progress float64
	rebuilds []string      // ZIM paths queued by Rebuild, for Run
	wake     chan struct{} // tells Run there's something in rebuilds

	closing sync.WaitGroup // indexes being closed once their queries finish
}

func (m *Manager) Path(urlName string) string { return filepath.Join(m.Dir, urlName+fileExt) }

// Get returns the open index for a collection, or nil.
func (m *Manager) Get(urlName string) *Index {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.open[urlName]
}

// Building reports the collection being indexed and the fraction done.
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
	name := kiwix.Collection{Path: zimPath}.URLName()
	out := m.Path(name)
	if Check(out, zimPath) == nil {
		return nil
	}
	m.setBuilding(name, 0)
	defer m.setBuilding("", 0)
	m.Log.Info("building title index", "collection", name)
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
	m.Log.Info("title index built", "collection", name, "articles", st.Articles, "redirects", st.Redirects,
		"keys", st.Keys, "bytes", st.Bytes, "took", st.Took.Round(time.Millisecond).String())
	return nil
}

// Remove deletes the index of a ZIM that's been removed: an open index
// closes once its queries finish, and its file and any leftover temporary
// file go. It doesn't wait for builds; an index another build writes for the
// same ZIM meanwhile is deleted at the next start, as an orphan.
func (m *Manager) Remove(zimPath string) error {
	name := kiwix.Collection{Path: zimPath}.URLName()
	m.mu.Lock()
	if x := m.open[name]; x != nil {
		delete(m.open, name)
		m.closeLater(x)
		if m.Metrics != nil {
			m.Metrics.IndexesLoaded(len(m.open))
		}
	}
	m.mu.Unlock()
	var errs []error
	for _, p := range []string{m.Path(name), m.Path(name) + ".tmp"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Run builds missing indexes (see Reconcile), then rebuilds the ones Rebuild
// queues, one at a time, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	m.Reconcile(ctx)
	wake := m.wakeChan()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		m.mu.Lock()
		queued := m.rebuilds
		m.rebuilds = nil
		m.mu.Unlock()
		for _, zimPath := range queued {
			if ctx.Err() != nil {
				return
			}
			if err := m.rebuild(ctx, zimPath); err != nil && ctx.Err() == nil {
				m.Log.Error("rebuilding title index failed", "collection", kiwix.Collection{Path: zimPath}.URLName(), "err", err)
			}
		}
	}
}

func (m *Manager) wakeChan() chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.wake == nil {
		m.wake = make(chan struct{}, 1)
	}
	return m.wake
}

// Rebuild queues a collection's index to be deleted and built again by Run;
// suggestions fall back to kiwix-serve meanwhile. A collection already queued
// isn't queued twice.
func (m *Manager) Rebuild(zimPath string) {
	wake := m.wakeChan()
	m.mu.Lock()
	if !slices.Contains(m.rebuilds, zimPath) {
		m.rebuilds = append(m.rebuilds, zimPath)
	}
	m.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default: // Run is already due to look
	}
}

// rebuild deletes a collection's index and builds it again. It waits for any
// build in progress.
func (m *Manager) rebuild(ctx context.Context, zimPath string) error {
	m.buildMu.Lock()
	defer m.buildMu.Unlock()
	name := kiwix.Collection{Path: zimPath}.URLName()
	m.mu.Lock()
	if x := m.open[name]; x != nil {
		delete(m.open, name)
		m.closeLater(x)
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

// Sync opens the current index of every collection in lib and closes the indexes of
// collections no longer in it. Collections without a current index are left to Reconcile.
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
		for _, b := range m.lib.Collections {
			want[b.URLName()] = b.Path
		}
	}
	for name, x := range m.open {
		if _, ok := want[name]; !ok {
			delete(m.open, name)
			m.closeLater(x)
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
			m.Log.Warn("opening title index", "collection", name, "err", err)
		}
	}
	if m.Metrics != nil {
		m.Metrics.IndexesLoaded(len(m.open))
	}
}

// Reconcile deletes indexes of collections that are gone and leftover temporary
// files, then builds the missing or outdated indexes, opening each when done.
// It runs in the background at startup; suggestions fall back to kiwix-serve
// for collections without an index meanwhile.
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
	collections := slices.Clone(lib.Collections)
	for _, b := range collections {
		if ctx.Err() != nil {
			return
		}
		if m.Get(b.URLName()) != nil {
			continue
		}
		if err := m.Build(ctx, b.Path); err != nil {
			if ctx.Err() == nil {
				m.Log.Error("building title index failed; suggestions fall back to kiwix-serve", "collection", b.URLName(), "err", err)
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
		for _, b := range lib.Collections {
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

// closeLater closes an index that's no longer served once the queries in
// flight, which hold its read lock, are done. Call it with m.mu held.
func (m *Manager) closeLater(x *Index) {
	m.closing.Go(func() { _ = x.Close() })
}

// Close closes every open index and waits for those already being closed.
// Stop Run first.
func (m *Manager) Close() {
	m.mu.Lock()
	for name, x := range m.open {
		_ = x.Close()
		delete(m.open, name)
	}
	m.mu.Unlock()
	m.closing.Wait()
}
