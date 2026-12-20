// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/kiwix"
)

// Pause holds the download of file, keeping its progress, until Resume.
func (u *Updater) Pause(file string) error { return u.setPaused(file, true) }

func (u *Updater) Resume(file string) error { return u.setPaused(file, false) }

// setPaused checks the download and sets the flag under one lock, so a pause
// can't land after its download ended and hold up the next one.
func (u *Updater) setPaused(file string, paused bool) error {
	u.dlMu.Lock()
	if file == "" || u.dlFile != file {
		u.dlMu.Unlock()
		return ErrNoDownload
	}
	u.paused.Store(paused)
	u.dlMu.Unlock()
	u.setStatus(func(st *Status) { st.Paused = paused })
	return nil
}

// Cancel stops the download of file and deletes what was downloaded. The
// run goes on with the next pack; the next run starts the file afresh.
func (u *Updater) Cancel(file string) error {
	u.dlMu.Lock()
	defer u.dlMu.Unlock()
	if file == "" || u.dlFile != file || u.dlCancel == nil {
		return ErrNoDownload
	}
	u.cancelled = true
	u.dlCancel()
	return nil
}

func (u *Updater) downloading(file string) bool {
	u.dlMu.Lock()
	defer u.dlMu.Unlock()
	return file != "" && u.dlFile == file
}

// DeleteVersion removes an installed version and its index. It refuses the
// newest installed version of a configured pack (the next update would only
// download it again) and waits for no run: it fails with ErrBusy during one.
func (u *Updater) DeleteVersion(ctx context.Context, file string) error {
	if !u.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer u.running.Store(false)
	unlock, err := lockFile(filepath.Join(u.cfg.DataDir, ".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(lib.Books, func(b kiwix.Book) bool { return filepath.Base(b.Path) == file })
	if idx < 0 {
		return ErrNotInstalled
	}
	b := lib.Books[idx]
	for _, p := range u.cfg.Settings.Get().Packs {
		if p.Name != b.Name || p.Flavour != b.Flavour {
			continue
		}
		versions := packBooks(lib, Release{Pack: p, Lang: b.Language})
		newest := slices.MaxFunc(versions, func(x, y kiwix.Book) int { return strings.Compare(versionKey(x), versionKey(y)) })
		if newest.Path == b.Path {
			return ErrNewest
		}
	}
	ctx = context.WithoutCancel(ctx) // finish once started: library.xml, reload and files go together
	if err := u.removeBook(ctx, b); err != nil {
		return err
	}
	if err := u.cfg.Store.Unpin(ctx, file); err != nil {
		return err
	}
	u.cfg.Log.Info("version deleted", "file", b.Path)
	return nil
}
