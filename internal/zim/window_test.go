// SPDX-License-Identifier: MIT

package zim

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

// A tiny window makes entries straddle its end, so Scan must refill at them.
func TestScanAcrossWindowBoundaries(t *testing.T) {
	defer func(n int) { windowSize = n }(windowSize)
	windowSize = 16 // smaller than every entry, so the window also has to grow
	var es []zimtest.Entry
	for i := range 50 {
		es = append(es, zimtest.Entry{Path: strings.Repeat("x", i) + "y"})
	}
	p := filepath.Join(t.TempDir(), "t.zim")
	zimtest.Write(t, p, es, zimtest.Options{})
	a, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	seen := map[string]bool{}
	if err := a.Scan(func(e Entry) error {
		seen[e.Path] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if !seen[e.Path] {
			t.Errorf("%q not scanned", e.Path)
		}
	}
}
