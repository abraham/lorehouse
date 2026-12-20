// SPDX-License-Identifier: MIT

package disk

import "testing"

func TestFreeAndSize(t *testing.T) {
	dir := t.TempDir()
	free, err := Free(dir)
	if err != nil {
		t.Fatal(err)
	}
	size, err := Size(dir)
	if err != nil || size == 0 || free > size {
		t.Errorf("free %d, size %d, %v: want 0 < free <= size", free, size, err)
	}
	if _, err := Free(dir + "/missing"); err == nil {
		t.Error("Free of a missing path: no error")
	}
}
