// SPDX-License-Identifier: MIT

// Package disk reports the space on a filesystem: what the updater checks
// before a download, and what Settings and the metrics show.
package disk

import "golang.org/x/sys/unix"

// Free returns the space available to unprivileged users on path's filesystem.
func Free(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil //nolint:unconvert // Bsize's type differs between platforms
}

// Size returns the total size of path's filesystem.
func Size(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Blocks) * uint64(st.Bsize), nil //nolint:unconvert // Bsize's type differs between platforms
}
