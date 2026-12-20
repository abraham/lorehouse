// SPDX-License-Identifier: MIT

package titleindex

import (
	"fmt"
	"slices"
	"testing"
)

// The sorter holds at most one chunk in memory, spilling the rest to disk.
func TestSortMemoryIsBounded(t *testing.T) {
	const chunk = 4096
	s := &sorter{dir: t.TempDir(), chunkBytes: chunk}
	defer s.cleanup()
	n := 5000
	for i := range n {
		if err := s.add(record{key: fmt.Sprintf("key %05d", (i*7919)%n), idx: uint32(i), target: uint32(i)}); err != nil {
			t.Fatal(err)
		}
		if s.bufBytes >= chunk {
			t.Fatalf("buffer holds %d bytes after record %d", s.bufBytes, i)
		}
	}
	if len(s.spills) < n*(9+recordOverhead)/chunk-1 {
		t.Errorf("%d spills for %d records", len(s.spills), n)
	}
	prev, count := "", 0
	if err := s.each(func(r record) error {
		if r.key < prev {
			t.Fatalf("out of order: %q after %q", r.key, prev)
		}
		prev = r.key
		count++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != n {
		t.Errorf("merged %d of %d records", count, n)
	}
}

// Each key's postings sort best first: articles before redirects, then by
// rank (redirect count), highest first, then by entry.
func TestRecordOrder(t *testing.T) {
	article := func(key string, idx, rank uint32) record { return record{key: key, idx: idx, target: idx, rank: rank} }
	redirect := func(key string, idx, target, rank uint32) record {
		return record{key: key, idx: idx, target: target, rank: rank}
	}
	got := []record{
		redirect("b", 9, 1, 50),
		article("b", 7, 3),
		redirect("a", 5, 2, 9),
		article("b", 4, 8),
		article("b", 2, 8),
	}
	slices.SortFunc(got, compareRecords)
	want := []record{
		redirect("a", 5, 2, 9),
		article("b", 2, 8), // same rank: lower entry first
		article("b", 4, 8),
		article("b", 7, 3),
		redirect("b", 9, 1, 50), // a redirect after every article, whatever its rank
	}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v\nwant    %v", got, want)
	}
}
