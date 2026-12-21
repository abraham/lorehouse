// SPDX-License-Identifier: MIT

package kiwix

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Manager runs kiwix-manage against one library.xml. Calls are serialized so
// two writers never interleave; kiwix-serve only rereads the file on SIGHUP.
type Manager struct {
	Bin     string
	Library string

	mu sync.Mutex
}

// manageTimeout bounds one kiwix-manage call. It isn't tied to the caller's
// context: killing kiwix-manage mid-write could leave a truncated library.xml,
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

// Remove unregisters a collection by ID.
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

// Reconcile registers .zim files in zimDir that the library lacks and removes
// library entries whose file no longer exists. Each file is added on its own,
// so one unreadable ZIM doesn't block the rest.
func (m *Manager) Reconcile(ctx context.Context, zimDir string) (added, removed []string, err error) {
	lib, err := m.Read()
	if err != nil {
		return nil, nil, err
	}
	known := map[string]bool{}
	var errs []error
	for _, b := range lib.Collections {
		p := filepath.Clean(b.Path)
		if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
			if err := m.Remove(ctx, b.ID); err != nil {
				errs = append(errs, err)
				continue
			}
			removed = append(removed, p)
			continue
		}
		known[p] = true
	}
	files, err := filepath.Glob(filepath.Join(zimDir, "*.zim"))
	if err != nil {
		return added, removed, err
	}
	for _, f := range files {
		f = filepath.Clean(f)
		if known[f] {
			continue
		}
		if err := m.Add(ctx, f); err != nil {
			errs = append(errs, err)
			continue
		}
		added = append(added, f)
	}
	return added, removed, errors.Join(errs...)
}
