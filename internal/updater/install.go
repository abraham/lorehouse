// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/notify"
	"github.com/abraham/lorehouse/internal/opds"
	"github.com/abraham/lorehouse/internal/settings"
)

// install downloads, verifies and registers rel. A non-empty skip reason
// means there wasn't enough space and nothing was changed.
func (u *Updater) install(ctx context.Context, s settings.Settings, rel opds.Release, log *slog.Logger) (int64, string, error) {
	final := filepath.Join(u.cfg.ZimDir, rel.File)
	if _, err := os.Stat(final); err == nil {
		// An earlier run verified and moved the file but failed to register it.
		return 0, "", u.registerExisting(ctx, rel, final, log)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, "", err
	}

	var partSize int64
	if fi, err := os.Stat(filepath.Join(u.cfg.IncomingDir, rel.File+".part")); err == nil {
		partSize = fi.Size()
	}
	free, err := u.cfg.FreeBytes(u.cfg.IncomingDir)
	if err != nil {
		return 0, "", fmt.Errorf("checking free space: %w", err)
	}
	if u.cfg.Metrics != nil {
		u.cfg.Metrics.DiskFree(free)
	}
	need := max(rel.Length-partSize, 0) + int64(s.MinFreeGB*1e9)
	if int64(free) < need {
		msg := fmt.Sprintf("not enough space for %s: need %s, have %s", rel.File, humanBytes(need), humanBytes(int64(free)))
		log.Warn(msg)
		u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.LowDisk, Title: "Lorehouse is low on disk space", Message: msg})
		return 0, msg, nil
	}

	m4, err := u.meta4(ctx, rel)
	if err != nil {
		return 0, "", err
	}
	u.setStatus(func(st *Status) { st.File, st.Phase, st.Total = rel.File, "download", m4.Size })
	u.mu.Lock()
	u.lastDone, u.lastAt = partSize, u.cfg.Now()
	u.mu.Unlock()
	d := &Downloader{
		Client:          u.cfg.Client,
		Dir:             u.cfg.IncomingDir,
		CheckpointEvery: u.cfg.CheckpointEvery,
		Limit:           func() float64 { return u.cfg.Settings.Get().BandwidthLimitMbps * 125_000 },
		Quiet: func(now time.Time) (bool, time.Time) {
			if u.paused.Load() {
				return true, now.Add(time.Second)
			}
			q, _ := settings.ParseQuietHours(u.cfg.Settings.Get().QuietHours)
			return q.Active(now)
		},
		Progress: u.progress,
		Log:      log,
	}
	log.Info("downloading", "file", rel.File, "size", m4.Size, "mirrors", len(m4.Mirrors))
	dctx, cancel := context.WithCancel(ctx)
	u.dlMu.Lock()
	u.dlFile, u.dlCancel, u.cancelled = rel.File, cancel, false
	u.paused.Store(false) // a pause belongs to one download, never the next
	u.dlMu.Unlock()
	u.setStatus(func(st *Status) { st.Paused = false })
	part, err := d.Fetch(dctx, Target{Name: m4.Name, Size: m4.Size, SHA256: m4.SHA256, Mirrors: m4.Mirrors, Meta4: rel.Meta4})
	u.dlMu.Lock()
	cancelled := u.cancelled && ctx.Err() == nil
	u.dlFile, u.dlCancel, u.cancelled = "", nil, false
	u.paused.Store(false)
	u.dlMu.Unlock()
	cancel()
	u.setStatus(func(st *Status) { st.Paused = false })
	if cancelled {
		for _, f := range []string{rel.File + ".part", rel.File + ".part.state"} {
			_ = os.Remove(filepath.Join(u.cfg.IncomingDir, f))
		}
		log.Info("download cancelled; partial download deleted", "file", rel.File)
		return 0, "", errCancelled
	}
	if err != nil {
		return 0, "", err
	}
	if err := moveFile(part, final); err != nil {
		return 0, "", err
	}
	log.Info("download verified", "file", final)
	if err := u.register(ctx, rel, final, log); err != nil {
		return 0, "", err
	}
	return m4.Size, "", nil
}

func (u *Updater) meta4(ctx context.Context, rel opds.Release) (opds.Meta4, error) {
	m4, err := opds.FetchMeta4(ctx, u.cfg.Client, rel.Meta4)
	if err != nil {
		return m4, err
	}
	if m4.Name != rel.File {
		return m4, fmt.Errorf("meta4 describes %s, expected %s", m4.Name, rel.File)
	}
	return m4, nil
}

// registerExisting checks a file already in the ZIM directory against the
// catalog's size and SHA-256 and registers it, instead of downloading it again.
func (u *Updater) registerExisting(ctx context.Context, rel opds.Release, final string, log *slog.Logger) error {
	m4, err := u.meta4(ctx, rel)
	if err != nil {
		return err
	}
	u.setStatus(func(st *Status) { st.File, st.Phase = rel.File, "verify" })
	log.Info("new version is already on disk but not registered; verifying it", "file", final)
	if err := verifyFile(ctx, final, m4.Size, m4.SHA256); err != nil {
		return fmt.Errorf("%s is already on disk but %w; delete it to download it again", final, err)
	}
	return u.register(ctx, rel, final, log)
}

// register indexes and adds a verified file, then reloads kiwix-serve.
func (u *Updater) register(ctx context.Context, rel opds.Release, final string, log *slog.Logger) error {
	if u.cfg.Indexes != nil {
		u.setStatus(func(st *Status) { st.Phase = "index" })
		if err := u.cfg.Indexes.Build(ctx, final); err != nil {
			// Suggestions fall back to kiwix-serve until the index exists.
			log.Error("title index failed; registering anyway", "err", err)
			u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.Failure, Title: "Title index failed",
				Message: fmt.Sprintf("%s: %v", rel.File, err)})
		}
	}

	u.setStatus(func(st *Status) { st.Phase = "register" })
	if err := u.cfg.Library.Add(ctx, final); err != nil {
		return err
	}
	// Move the undated alias only once kiwix-serve has the new collection, so it never
	// points at a collection kiwix-serve doesn't serve yet. If the reload fails, still
	// move it: library.xml has the collection, and the next kiwix-serve start loads it.
	rerr := u.reload(ctx, urlName(rel.File), true)
	if err := u.libraryChanged(); err != nil {
		return err
	}
	return rerr
}

func (u *Updater) prune(ctx context.Context, s settings.Settings, rel opds.Release, pins map[string]bool, log *slog.Logger) ([]string, error) {
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return nil, err
	}
	doomed := planPrune(packCollections(lib, rel), s.Keep, pins)
	if len(doomed) == 0 {
		return nil, nil
	}
	u.setStatus(func(st *Status) { st.Phase = "prune" })
	var pruned []string
	for _, b := range doomed {
		if err := u.removeCollection(ctx, b); err != nil {
			return pruned, err
		}
		pruned = append(pruned, filepath.Base(b.Path))
		log.Info("old version pruned", "file", b.Path)
	}
	return pruned, nil
}

// removeCollection unregisters a collection, then deletes its file (if Lorehouse manages
// it) and its index.
func (u *Updater) removeCollection(ctx context.Context, b kiwix.Collection) error {
	if err := u.cfg.Library.Remove(ctx, b.ID); err != nil {
		return err
	}
	// Unlike an add, move the alias off the old collection before kiwix-serve drops it.
	if err := u.libraryChanged(); err != nil {
		return err
	}
	if err := u.reload(ctx, b.URLName(), false); err != nil {
		return err
	}
	// Only delete files Lorehouse manages; a collection registered from elsewhere is just unlisted.
	if filepath.Dir(filepath.Clean(b.Path)) == filepath.Clean(u.cfg.ZimDir) {
		if err := os.Remove(b.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if u.cfg.Indexes != nil {
		if err := u.cfg.Indexes.Remove(b.Path); err != nil {
			// Left over, it's deleted at the next start, as an index without a collection.
			u.cfg.Log.Warn("deleting the title index of a removed version", "collection", b.URLName(), "err", err)
		}
	}
	return nil
}

func (u *Updater) libraryChanged() error {
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return err
	}
	if u.cfg.OnLibraryChange != nil {
		u.cfg.OnLibraryChange(lib)
	}
	if u.cfg.Metrics != nil {
		u.cfg.Metrics.CollectionsInstalled(len(lib.Collections))
	}
	return nil
}

// reload tells kiwix-serve to reread library.xml and waits until the collection is
// (or isn't) listed. When kiwix-serve isn't running, its next start reads the file anyway.
func (u *Updater) reload(ctx context.Context, name string, want bool) error {
	ctx, cancel := context.WithTimeout(ctx, u.cfg.ReloadTimeout)
	defer cancel()
	err := u.cfg.Server.Reload(ctx, func(ctx context.Context) bool {
		has, err := u.cfg.Server.HasCollection(ctx, name)
		return err == nil && has == want
	})
	if errors.Is(err, kiwix.ErrNotRunning) {
		u.cfg.Log.Warn("kiwix-serve isn't running; it will load the library when it starts")
		return nil
	}
	return err
}

func libraryHas(lib *kiwix.Library, file string) bool {
	for _, b := range lib.Collections {
		if filepath.Base(b.Path) == file {
			return true
		}
	}
	return false
}

func urlName(file string) string { return kiwix.Collection{Path: file}.URLName() }
