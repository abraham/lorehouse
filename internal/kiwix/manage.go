// SPDX-License-Identifier: MIT

package kiwix

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/abraham/lorehouse/internal/zim"
)

// Manager runs kiwix-manage against one library.opds. Calls are serialized so
// two writers never interleave; kiwix-serve only rereads the file on SIGHUP.
type Manager struct {
	Bin     string
	Library string

	mu sync.Mutex
}

// manageTimeout bounds one kiwix-manage call. It isn't tied to the caller's
// context: killing kiwix-manage mid-write could leave a truncated library.opds,
// and an add or remove takes milliseconds.
const manageTimeout = 2 * time.Minute

func (m *Manager) run(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), manageTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, m.Bin, append([]string{m.Library}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("kiwix-manage %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Add registers one ZIM file.
func (m *Manager) Add(ctx context.Context, zimPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.run(ctx, "add", zimPath)
}

// Remove unregisters a version by ID.
func (m *Manager) Remove(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.run(ctx, "remove", id)
}

func (m *Manager) Read() (*Library, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return ReadLibrary(m.Library)
}

// Changes are what Reconcile did, by the ZIMs' paths.
type Changes struct {
	Added    []string
	Replaced []string // another ZIM now has the file name of one in the library
	Removed  []string // the file is gone
	Skipped  []Skipped
}

// Skipped is a .zim file that isn't in the library.
type Skipped struct {
	Path   string
	Reason string // for admins
	Err    error  // for the log, if there's more to say
}

// Any reports whether the library changed.
func (c Changes) Any() bool { return len(c.Added)+len(c.Replaced)+len(c.Removed) > 0 }

func (c Changes) Log(log *slog.Logger) {
	if c.Any() {
		log.Info("library reconciled", "added", c.Added, "replaced", c.Replaced, "removed", c.Removed)
	}
	for _, s := range c.Skipped {
		log.Warn("ZIM file skipped", "file", s.Path, "reason", s.Reason, "err", s.Err)
	}
}

// Reconcile makes the library match the .zim files in zimDir: it registers
// the ones the library lacks and removes entries whose file no longer exists.
// Each file is added on its own, so one unreadable ZIM doesn't block the rest.
//
// A library has one entry per ZIM ID, and adding a second file with that ID
// would replace the first's, so copies of a registered ZIM are skipped.
func (m *Manager) Reconcile(ctx context.Context, zimDir string) (Changes, error) {
	var c Changes
	lib, err := m.Read()
	if err != nil {
		return c, err
	}
	known, replaced := map[string]bool{}, map[string]bool{}
	byID, byName := map[string]string{}, map[string]string{} // paths, by ZIM ID and URL name
	var errs []error
	for _, b := range lib.ZIMs {
		p := filepath.Clean(b.Path)
		id, err := zim.Inspect(p)
		gone := errors.Is(err, fs.ErrNotExist)
		if !gone && (err != nil || id == b.ID) {
			known[p], byID[b.ID], byName[b.URLName()] = true, p, p
			if err != nil {
				// Another file is being copied over it, perhaps. Keep the entry until that can be read.
				c.Skipped = append(c.Skipped, Skipped{Path: p, Reason: whyNotAdded(err), Err: err})
			}
			continue
		}
		if err := m.Remove(ctx, b.ID); err != nil {
			errs = append(errs, err)
			known[p], byName[b.URLName()] = true, p
			continue
		}
		if gone {
			c.Removed = append(c.Removed, p)
		} else {
			replaced[p] = true
		}
	}

	files, err := filepath.Glob(filepath.Join(zimDir, "*.zim"))
	if err != nil {
		return c, err
	}
	for _, f := range files {
		// Hidden files are other programs' leftovers, such as macOS's ._x.zim.
		if known[f] || strings.HasPrefix(filepath.Base(f), ".") {
			continue
		}
		skipped := Skipped{Path: f}
		name := ZIM{Path: f}.URLName()
		id, ierr := zim.Inspect(f)
		if original := byID[id]; ierr == nil && original != "" {
			skipped.Reason = "It’s a copy of " + filepath.Base(original) + "."
		} else if other := byName[name]; other != "" {
			skipped.Reason = "In links, its name would be the same as " + filepath.Base(other) + "’s. Rename it."
		} else if err := m.Add(ctx, f); err != nil {
			skipped.Reason, skipped.Err = whyNotAdded(ierr), err
		}
		switch {
		case skipped.Reason != "":
			c.Skipped = append(c.Skipped, skipped)
			if replaced[f] {
				c.Removed = append(c.Removed, f)
			}
			continue
		case replaced[f]:
			c.Replaced = append(c.Replaced, f)
		default:
			c.Added = append(c.Added, f)
		}
		byName[name] = f
		if ierr == nil {
			byID[id] = f
		}
	}

	nested, err := filepath.Glob(filepath.Join(zimDir, "*", "*.zim"))
	if err != nil {
		return c, err
	}
	for _, f := range nested {
		if rel, err := filepath.Rel(zimDir, f); err == nil && !known[f] && !strings.HasPrefix(rel, ".") && !strings.HasPrefix(filepath.Base(f), ".") {
			c.Skipped = append(c.Skipped, Skipped{Path: f, Reason: "It’s in the subfolder " + filepath.Dir(rel) + ". Move it up into the zim folder."})
		}
	}
	return c, errors.Join(errs...)
}

// whyNotAdded explains why kiwix-manage refused a file, from what reading its header said.
func whyNotAdded(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "Lorehouse isn’t allowed to read it. Check its owner and permissions."
	case errors.Is(err, zim.ErrIncomplete):
		return "It’s incomplete. If it’s still being copied, scan again when that’s done."
	case errors.Is(err, zim.ErrFormat):
		return "It isn’t a ZIM file, or it’s still being copied."
	}
	return "Kiwix couldn’t open it. The log says more."
}
