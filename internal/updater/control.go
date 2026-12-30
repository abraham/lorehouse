// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/opds"
)

// Pause holds the download of file, keeping its progress, until Resume.
func (u *Updater) Pause(file string) error { return u.setPaused(file, true) }

func (u *Updater) Resume(file string) error { return u.setPaused(file, false) }

func (u *Updater) setPaused(file string, paused bool) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	p := u.activeDownload(file)
	if p == nil {
		return ErrNoDownload
	}
	p.status.Paused = paused
	u.downloadMetrics(0)
	return nil
}

// Cancel stops the download of file and deletes what was downloaded. The
// run goes on with the next pack; the next run starts the file afresh.
func (u *Updater) Cancel(file string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	p := u.activeDownload(file)
	if p == nil {
		return ErrNoDownload
	}
	p.cancelled = true
	p.cancel()
	return nil
}

// activeDownload is called with u.mu held.
func (u *Updater) activeDownload(file string) *packUpdate {
	for _, p := range u.active {
		if p != nil && p.cancel != nil && p.status.File == file {
			return p
		}
	}
	return nil
}

// Pin makes an installed version its pack's primary edition, the one users
// see, and keeps it from being pruned. A pack has one pin, so this replaces
// any other.
func (u *Updater) Pin(ctx context.Context, file string) error {
	lib, z, err := u.installed(file)
	if err != nil {
		return err
	}
	var others []string
	for _, v := range lib.ZIMs {
		if v.Pack() == z.Pack() && v.File() != file {
			others = append(others, v.File())
		}
	}
	if err := u.cfg.Store.Pin(ctx, file, others, u.cfg.Now()); err != nil {
		return err
	}
	return u.libraryChanged(ctx)
}

// Unpin makes the latest version primary again, and lets this one be pruned
// from the next run.
func (u *Updater) Unpin(ctx context.Context, file string) error {
	if _, _, err := u.installed(file); err != nil {
		return err
	}
	if err := u.cfg.Store.Unpin(ctx, file); err != nil {
		return err
	}
	return u.libraryChanged(ctx)
}

// installed finds a file in the library, or fails with ErrNotInstalled.
func (u *Updater) installed(file string) (*kiwix.Library, kiwix.ZIM, error) {
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return nil, kiwix.ZIM{}, err
	}
	i := slices.IndexFunc(lib.ZIMs, func(z kiwix.ZIM) bool { return z.File() == file })
	if i < 0 {
		return nil, kiwix.ZIM{}, ErrNotInstalled
	}
	return lib, lib.ZIMs[i], nil
}

// Scan brings the library in line with the ZIM directory, for files added,
// replaced or deleted by hand, and queues title indexes for the new ones. It
// can run during downloads, but not while a pack is installed or deleted: then
// it fails with ErrLibraryBusy, as building an index first can take minutes.
func (u *Updater) Scan(ctx context.Context) (kiwix.Changes, error) {
	if !u.libraryMu.TryLock() {
		return kiwix.Changes{}, ErrLibraryBusy
	}
	defer u.libraryMu.Unlock()
	ctx = context.WithoutCancel(ctx) // finish once started: the library and kiwix-serve go together
	c, err := u.cfg.Library.Reconcile(ctx, u.cfg.ZimDir)
	c.Log(u.cfg.Log)
	if !c.Any() {
		return c, err
	}
	added := slices.Concat(c.Added, c.Replaced)
	if u.cfg.Indexes != nil {
		for _, p := range slices.Concat(c.Removed, c.Replaced) {
			if err := u.cfg.Indexes.Remove(p); err != nil {
				u.cfg.Log.Warn("deleting the title index of a removed version", "file", p, "err", err)
			}
		}
	}
	// As in register, packs move to new versions once kiwix-serve has them.
	rerr := u.reloadUntil(ctx, func(ctx context.Context) bool {
		return u.serves(ctx, added, true) && u.serves(ctx, c.Removed, false)
	})
	lerr := u.libraryChanged(ctx)
	if u.cfg.Indexes != nil {
		for _, p := range added {
			u.cfg.Indexes.Rebuild(p)
		}
	}
	return c, errors.Join(err, rerr, lerr)
}

// serves reports whether kiwix-serve lists all of the ZIMs, or none of them.
func (u *Updater) serves(ctx context.Context, paths []string, want bool) bool {
	for _, p := range paths {
		if has, err := u.cfg.Server.HasZIM(ctx, urlName(p)); err != nil || has != want {
			return false
		}
	}
	return true
}

// DeleteVersion removes an installed version and its index. It refuses the
// newest installed version of a configured pack (the next update would only
// download it again) and waits for no run: it fails with ErrBusy during one.
func (u *Updater) DeleteVersion(ctx context.Context, file string) error {
	if !u.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer u.release()
	unlock, err := lockFile(filepath.Join(u.cfg.DataDir, ".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	// Or a scan could add the file again before it's deleted.
	u.libraryMu.Lock()
	defer u.libraryMu.Unlock()
	lib, b, err := u.installed(file)
	if err != nil {
		return err
	}
	for _, p := range u.cfg.Settings.Get().Packs {
		if p.Name != b.Name || p.Flavour != b.Flavour {
			continue
		}
		versions := packVersions(lib, opds.Release{Name: p.Name, Flavour: p.Flavour, Lang: b.Language})
		newest := slices.MaxFunc(versions, func(x, y kiwix.ZIM) int { return strings.Compare(versionKey(x), versionKey(y)) })
		if newest.Path == b.Path {
			return ErrNewest
		}
	}
	ctx = context.WithoutCancel(ctx) // finish once started: library.opds, reload and files go together
	if err := u.removeVersion(ctx, b); err != nil {
		return err
	}
	if err := u.cfg.Store.Unpin(ctx, file); err != nil {
		return err
	}
	u.cfg.Log.Info("version deleted", "file", b.Path)
	return nil
}
