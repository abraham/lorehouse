// SPDX-License-Identifier: MIT

package titleindex

import (
	"bufio"
	"container/heap"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// record is one index posting: a title (or redirect) key and its entry.
type record struct {
	key    string
	idx    uint32 // the matched entry: an article, or a redirect to one
	target uint32 // the article; == idx for articles
	rank   uint32
}

func (r record) redirect() bool { return r.idx != r.target }

// less orders by key, then articles before redirects, then by rank (highest
// first), so each key's postings come out best first.
func compareRecords(a, b record) int {
	if c := strings.Compare(a.key, b.key); c != 0 {
		return c
	}
	if ar, br := a.redirect(), b.redirect(); ar != br {
		if br {
			return -1
		}
		return 1
	}
	if a.rank != b.rank {
		if a.rank > b.rank {
			return -1
		}
		return 1
	}
	return int(a.idx) - int(b.idx)
}

// recordOverhead approximates a record's memory beyond its key bytes.
const recordOverhead = 40

// sorter is an external merge sort over records: chunks of about chunkBytes
// are sorted in memory and spilled to temporary files, then merged.
type sorter struct {
	dir        string
	chunkBytes int
	buf        []record
	bufBytes   int
	spills     []string
}

func (s *sorter) add(r record) error {
	s.buf = append(s.buf, r)
	s.bufBytes += len(r.key) + recordOverhead
	if s.bufBytes >= s.chunkBytes {
		return s.spill()
	}
	return nil
}

func (s *sorter) spill() error {
	slices.SortFunc(s.buf, compareRecords)
	f, err := os.CreateTemp(s.dir, ".titleindex-sort-*")
	if err != nil {
		return err
	}
	s.spills = append(s.spills, f.Name())
	w := bufio.NewWriterSize(f, 1<<20)
	var scratch []byte
	for _, r := range s.buf {
		scratch = binary.AppendUvarint(scratch[:0], uint64(len(r.key)))
		scratch = append(scratch, r.key...)
		scratch = binary.AppendUvarint(scratch, uint64(r.idx))
		scratch = binary.AppendUvarint(scratch, uint64(r.target))
		scratch = binary.AppendUvarint(scratch, uint64(r.rank))
		if _, err := w.Write(scratch); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	s.buf, s.bufBytes = s.buf[:0], 0
	return f.Close()
}

// each calls fn with every record in order.
func (s *sorter) each(fn func(record) error) error {
	if len(s.spills) == 0 {
		slices.SortFunc(s.buf, compareRecords)
		for _, r := range s.buf {
			if err := fn(r); err != nil {
				return err
			}
		}
		return nil
	}
	if len(s.buf) > 0 {
		if err := s.spill(); err != nil {
			return err
		}
	}
	s.buf = nil
	h := &mergeHeap{}
	for _, name := range s.spills {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		rd := &spillReader{r: bufio.NewReaderSize(f, 256<<10)}
		if ok, err := rd.next(); err != nil {
			return err
		} else if ok {
			heap.Push(h, rd)
		}
	}
	for h.Len() > 0 {
		rd := (*h)[0]
		if err := fn(rd.cur); err != nil {
			return err
		}
		ok, err := rd.next()
		if err != nil {
			return err
		}
		if ok {
			heap.Fix(h, 0)
		} else {
			heap.Pop(h)
		}
	}
	return nil
}

func (s *sorter) cleanup() {
	for _, name := range s.spills {
		_ = os.Remove(name)
	}
	s.spills = nil
}

type spillReader struct {
	r   *bufio.Reader
	cur record
	key []byte
}

func (s *spillReader) next() (bool, error) {
	n, err := binary.ReadUvarint(s.r)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if n > maxKeyBytes*4 {
		return false, fmt.Errorf("titleindex: corrupt sort chunk")
	}
	s.key = slices.Grow(s.key[:0], int(n))[:n]
	if _, err := io.ReadFull(s.r, s.key); err != nil {
		return false, err
	}
	var v [3]uint64
	for i := range v {
		if v[i], err = binary.ReadUvarint(s.r); err != nil {
			return false, err
		}
	}
	s.cur = record{key: string(s.key), idx: uint32(v[0]), target: uint32(v[1]), rank: uint32(v[2])}
	return true, nil
}

type mergeHeap []*spillReader

func (h mergeHeap) Len() int           { return len(h) }
func (h mergeHeap) Less(i, j int) bool { return compareRecords(h[i].cur, h[j].cur) < 0 }
func (h mergeHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *mergeHeap) Push(x any)        { *h = append(*h, x.(*spillReader)) }
func (h *mergeHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}
