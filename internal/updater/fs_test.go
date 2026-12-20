// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockFileIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".lock")
	unlock, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockFile(path); !errors.Is(err, ErrLocked) {
		t.Errorf("second lock = %v, want ErrLocked", err)
	}
	unlock()
	again, err := lockFile(path)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	again()
}

func TestMoveAndCopyFile(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.part"), filepath.Join(dir, "a.zim")
	if err := os.WriteFile(src, []byte("zim"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := moveFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "zim" {
		t.Errorf("moved file = %q, %v", b, err)
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("source still there: %v", err)
	}

	// The cross-filesystem path: a copy through a temporary file, renamed into place.
	cp := filepath.Join(dir, "copy.zim")
	if err := copyFile(dst, cp); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(cp); err != nil || string(b) != "zim" {
		t.Errorf("copied file = %q, %v", b, err)
	}
	if _, err := os.Stat(cp + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary file left behind: %v", err)
	}
	if err := copyFile(filepath.Join(dir, "missing"), cp); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("copying a missing file = %v", err)
	}
}

func TestVerifyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.zim")
	data := []byte("the whole file")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if err := verifyFile(t.Context(), path, int64(len(data)), sum[:]); err != nil {
		t.Errorf("a matching file: %v", err)
	}
	if err := verifyFile(t.Context(), path, 1, sum[:]); err == nil || !strings.Contains(err.Error(), "size is 14 bytes, not 1") {
		t.Errorf("wrong size: %v", err)
	}
	other := sha256.Sum256([]byte("something else"))
	if err := verifyFile(t.Context(), path, int64(len(data)), other[:]); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("wrong checksum: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := verifyFile(ctx, path, int64(len(data)), sum[:]); !errors.Is(err, context.Canceled) {
		t.Errorf("hashing after cancellation = %v, want context.Canceled", err)
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{999: "999 bytes", 1_500_000: "1.5 MB", 127_400_000_000: "127.4 GB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
