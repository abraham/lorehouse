// SPDX-License-Identifier: MIT

package content

import "testing"

func TestLRUEvictsLeastRecentlyUsedBySize(t *testing.T) {
	c := newLRU(100)
	a, b, d := &cached{path: "A"}, &cached{path: "B"}, &cached{path: "D"}
	c.add("a", a, 40)
	c.add("b", b, 40)
	if _, ok := c.get("a"); !ok { // a is now the most recently used
		t.Fatal("a missing")
	}
	c.add("d", d, 40) // 120 bytes: b, the least recently used, goes
	if _, ok := c.get("b"); ok {
		t.Error("b should have been evicted")
	}
	if got, ok := c.get("a"); !ok || got != a {
		t.Error("a should still be cached")
	}
	if c.bytes != 80 {
		t.Errorf("bytes = %d, want 80", c.bytes)
	}
}

func TestLRUReplacesAndRefusesOversized(t *testing.T) {
	c := newLRU(100)
	c.add("a", &cached{path: "old"}, 60)
	c.add("a", &cached{path: "new"}, 30) // replaces, so the old size is no longer counted
	if got, _ := c.get("a"); got.path != "new" || c.bytes != 30 || c.ll.Len() != 1 {
		t.Errorf("after replacing: %q, bytes %d, entries %d", got.path, c.bytes, c.ll.Len())
	}
	c.add("huge", &cached{path: "huge"}, 101) // larger than the whole cache: never stored
	if _, ok := c.get("huge"); ok || c.bytes != 30 {
		t.Errorf("an entry larger than the cache was stored (bytes %d)", c.bytes)
	}
}
