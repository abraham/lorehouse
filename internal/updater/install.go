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

// prepare verifies an existing file or downloads and moves it into place. A non-empty skip reason
// means there wasn't enough space and nothing was changed.
func (p *packUpdate) prepare(ctx context.Context, s settings.Settings, rel opds.Release, final string, log *slog.Logger) (int64, string, error) {
	u := p.u
	if _, err := os.Stat(final); err == nil {
		// An earlier run verified and moved the file but failed to register it.
		return 0, "", p.verifyExisting(ctx, rel, final, log)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, "", err
	}

	var partSize int64
	if fi, err := os.Stat(filepath.Join(u.cfg.IncomingDir, rel.File+".part")); err == nil {
		partSize = fi.Size()
	}
	m4, err := u.meta4(ctx, rel)
	if err != nil {
		return 0, "", err
	}
	if partSize > m4.Size {
		partSize = 0 // the downloader will truncate an oversized partial
	}
	size := m4.Size - partSize
	minFree := int64(s.MinFreeGB * 1e9)
	free, reserved, err := p.reserveSpace(ctx, size, minFree)
	if err != nil {
		return 0, "", err
	}
	if !reserved {
		need := size + minFree
		msg := fmt.Sprintf("not enough space for %s: need %s, have %s", rel.File, humanBytes(need), humanBytes(free))
		log.Warn(msg)
		u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.LowDisk, Title: "Lorehouse is low on disk space", Message: msg})
		return 0, msg, nil
	}

	d := &Downloader{
		Client:          u.cfg.Client,
		Dir:             u.cfg.IncomingDir,
		CheckpointEvery: u.cfg.CheckpointEvery,
		sharedLimiter:   u.downloadLimiter,
		Quiet: func(now time.Time) (bool, time.Time) {
			u.mu.Lock()
			paused := p.status.Paused
			u.mu.Unlock()
			if paused {
				return true, now.Add(time.Second)
			}
			q, _ := settings.ParseQuietHours(u.cfg.Settings.Get().QuietHours)
			return q.Active(now)
		},
		Progress: p.progress,
		Log:      log,
	}
	log.Info("downloading", "file", rel.File, "size", m4.Size, "mirrors", len(m4.Mirrors))
	dctx, cancel := context.WithCancel(ctx)
	u.mu.Lock()
	p.status.Phase, p.status.Done, p.status.Total = "download", partSize, m4.Size
	p.lastDone, p.lastAt, p.cancel = partSize, u.cfg.Now(), cancel
	u.downloadMetrics(0)
	u.mu.Unlock()
	part, err := d.Fetch(dctx, Target{Name: m4.Name, Size: m4.Size, SHA256: m4.SHA256, Mirrors: m4.Mirrors, Meta4: rel.Meta4})
	u.mu.Lock()
	cancelled := p.cancelled && ctx.Err() == nil
	p.cancel, p.status.Paused, p.status.Phase = nil, false, "install"
	u.downloadMetrics(0)
	u.mu.Unlock()
	cancel()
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
	u.libraryMu.Lock()
	err = moveFile(part, final)
	u.libraryMu.Unlock()
	if err != nil {
		return 0, "", err
	}
	log.Info("download verified", "file", final)
	return m4.Size, "", nil
}

// Hold reservations until the pack finishes: registration may prune files and free
// enough space for a waiting pack. Count the full reservation while writes are in flight
// so a free-space sample cannot race a write and overcommit the disk.
func (p *packUpdate) reserveSpace(ctx context.Context, size, minFree int64) (int64, bool, error) {
	u := p.u
	for {
		u.mu.Lock()
		free, err := u.cfg.FreeBytes(u.cfg.IncomingDir)
		if err != nil {
			u.mu.Unlock()
			return 0, false, fmt.Errorf("checking free space: %w", err)
		}
		if u.cfg.Metrics != nil {
			u.cfg.Metrics.DiskFree(free)
		}
		var reserved int64
		var wait <-chan struct{}
		for _, other := range u.active {
			if other != nil && other != p && other.reserved > 0 {
				reserved += other.reserved
				wait = other.finished
			}
		}
		if int64(free)-reserved-minFree >= size {
			p.reserved = size
			u.mu.Unlock()
			return int64(free), true, nil
		}
		p.status.Phase = "waiting_space"
		u.mu.Unlock()
		if wait == nil {
			return int64(free), false, nil
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return 0, false, ctx.Err()
		}
	}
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

func (p *packUpdate) verifyExisting(ctx context.Context, rel opds.Release, final string, log *slog.Logger) error {
	m4, err := p.u.meta4(ctx, rel)
	if err != nil {
		return err
	}
	p.setPhase("verify")
	log.Info("new version is already on disk but not registered; verifying it", "file", final)
	if err := verifyFile(ctx, final, m4.Size, m4.SHA256); err != nil {
		return fmt.Errorf("%s is already on disk but %w; delete it to download it again", final, err)
	}
	return nil
}

// register indexes and adds a verified file, then reloads kiwix-serve.
func (p *packUpdate) register(ctx context.Context, rel opds.Release, final string, log *slog.Logger) error {
	u := p.u
	if u.cfg.Indexes != nil {
		p.setPhase("index")
		if err := u.cfg.Indexes.Build(ctx, final); err != nil {
			// Suggestions fall back to kiwix-serve until the index exists.
			log.Error("title index failed; registering anyway", "err", err)
			u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.Failure, Title: "Title index failed",
				Message: fmt.Sprintf("%s: %v", rel.File, err)})
		}
	}

	p.setPhase("register")
	if err := u.cfg.Library.Add(ctx, final); err != nil {
		return err
	}
	// Make the new version primary only once kiwix-serve has it, so the pack never
	// resolves to a version kiwix-serve doesn't serve yet. If the reload fails, do it
	// anyway: library.opds has the version, and the next kiwix-serve start loads it.
	rerr := u.reload(ctx, urlName(rel.File), true)
	if err := u.libraryChanged(ctx); err != nil {
		return err
	}
	return rerr
}

func (p *packUpdate) prune(ctx context.Context, s settings.Settings, rel opds.Release, log *slog.Logger) ([]string, error) {
	u := p.u
	// Read now, not when the run started: a version pinned since is what users see.
	pins, err := u.cfg.Store.Pins(ctx)
	if err != nil {
		return nil, err
	}
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return nil, err
	}
	doomed := planPrune(packVersions(lib, rel), s.Keep, pins)
	if len(doomed) == 0 {
		return nil, nil
	}
	p.setPhase("prune")
	var pruned []string
	for _, b := range doomed {
		if err := u.removeVersion(ctx, b); err != nil {
			return pruned, err
		}
		pruned = append(pruned, filepath.Base(b.Path))
		log.Info("old version pruned", "file", b.Path)
	}
	return pruned, nil
}

// removeVersion unregisters a version, then deletes its file (if Lorehouse manages
// it) and its index.
func (u *Updater) removeVersion(ctx context.Context, b kiwix.ZIM) error {
	if err := u.cfg.Library.Remove(ctx, b.ID); err != nil {
		return err
	}
	// Unlike an add, stop resolving to the old version before kiwix-serve drops it.
	if err := u.libraryChanged(ctx); err != nil {
		return err
	}
	if err := u.reload(ctx, b.URLName(), false); err != nil {
		return err
	}
	// Only delete files Lorehouse manages; a version registered from elsewhere is just unlisted.
	if filepath.Dir(filepath.Clean(b.Path)) == filepath.Clean(u.cfg.ZimDir) {
		if err := os.Remove(b.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if u.cfg.Indexes != nil {
		if err := u.cfg.Indexes.Remove(b.Path); err != nil {
			// Left over, it's deleted at the next start, as an index without a version.
			u.cfg.Log.Warn("deleting the title index of a removed version", "version", b.URLName(), "err", err)
		}
	}
	return nil
}

// libraryChanged passes the library and pins on to whatever depends on them.
// It finishes even if ctx ends, as what changed them is already done.
func (u *Updater) libraryChanged(ctx context.Context) error {
	u.notifyMu.Lock()
	defer u.notifyMu.Unlock()
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return err
	}
	pins, err := u.cfg.Store.Pins(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	if u.cfg.OnLibraryChange != nil {
		u.cfg.OnLibraryChange(lib, pins)
	}
	if u.cfg.Metrics != nil {
		u.cfg.Metrics.VersionsInstalled(len(lib.ZIMs))
	}
	return nil
}

// reload tells kiwix-serve to reread library.opds and waits until the version is
// (or isn't) listed.
func (u *Updater) reload(ctx context.Context, name string, want bool) error {
	return u.reloadUntil(ctx, func(ctx context.Context) bool {
		has, err := u.cfg.Server.HasZIM(ctx, name)
		return err == nil && has == want
	})
}

// reloadUntil tells kiwix-serve to reread library.opds and waits for done. When
// kiwix-serve isn't running, its next start reads the file anyway.
func (u *Updater) reloadUntil(ctx context.Context, done func(context.Context) bool) error {
	ctx, cancel := context.WithTimeout(ctx, u.cfg.ReloadTimeout)
	defer cancel()
	err := u.cfg.Server.Reload(ctx, done)
	if errors.Is(err, kiwix.ErrNotRunning) {
		u.cfg.Log.Warn("kiwix-serve isn't running; it will load the library when it starts")
		return nil
	}
	return err
}

func libraryHas(lib *kiwix.Library, file string) bool {
	for _, b := range lib.ZIMs {
		if filepath.Base(b.Path) == file {
			return true
		}
	}
	return false
}

func urlName(file string) string { return kiwix.ZIM{Path: file}.URLName() }
