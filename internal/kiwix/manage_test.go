// SPDX-License-Identifier: MIT

package kiwix

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReconcile(t *testing.T) {
	dir := t.TempDir()
	zimDir := filepath.Join(dir, "zim")
	if err := os.Mkdir(zimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a_2026-01.zim", "b_2026-02.zim", "gone_2025-01.zim", "corrupt.zim", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(zimDir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{Bin: fakeBin(t, "kiwix-manage"), Library: filepath.Join(dir, "library.xml")}
	if err := EnsureLibrary(m.Library); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := m.Add(ctx, filepath.Join(zimDir, "a_2026-01.zim")); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(ctx, filepath.Join(zimDir, "gone_2025-01.zim")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(zimDir, "gone_2025-01.zim")); err != nil {
		t.Fatal(err)
	}

	added, removed, err := m.Reconcile(ctx, zimDir)
	if err == nil || !strings.Contains(err.Error(), "corrupt.zim") {
		t.Errorf("want an error naming corrupt.zim, got %v", err)
	}
	if want := []string{filepath.Join(zimDir, "b_2026-02.zim")}; !slices.Equal(added, want) {
		t.Errorf("added = %v, want %v", added, want)
	}
	if want := []string{filepath.Join(zimDir, "gone_2025-01.zim")}; !slices.Equal(removed, want) {
		t.Errorf("removed = %v, want %v", removed, want)
	}
	lib, err := m.Read()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range lib.Collections {
		names = append(names, b.URLName())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"a_2026-01", "b_2026-02"}) {
		t.Errorf("library = %v", names)
	}
}
