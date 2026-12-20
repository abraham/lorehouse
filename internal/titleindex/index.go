// SPDX-License-Identifier: MIT

package titleindex

import (
	"container/heap"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sync"
	"unicode/utf8"

	"github.com/blevesearch/vellum"
	"golang.org/x/sys/unix"

	"github.com/abraham/lorehouse/internal/zim"
)

// defaultScanBudget bounds the keys visited by one prefix scan, so a short or
// fuzzy prefix matching millions of keys stays fast. Results are then
// best-effort.
const defaultScanBudget = 20_000

var ErrClosed = errors.New("titleindex: index is closed")

// Index is an open title index and the ZIM it was built from.
type Index struct {
	mu     sync.RWMutex // queries hold it shared; Close takes it exclusively before unmapping
	closed bool
	data   []byte
	fst    *vellum.FST
	dat    []byte
	top    map[string][]uint32
	zim    *zim.Archive
	keys   uint64

	scanBudget int // keys one prefix scan may visit
}

// Open maps the index at path and checks it was built from the ZIM at zimPath.
func Open(path, zimPath string) (*Index, error) {
	a, err := zim.Open(zimPath)
	if err != nil {
		return nil, err
	}
	x, err := open(path, a)
	if err != nil {
		_ = a.Close()
		return nil, err
	}
	return x, nil
}

func open(path string, a *zim.Archive) (*Index, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() < headerSize {
		return nil, ErrFormat
	}
	data, err := unix.Mmap(int(f.Fd()), 0, int(fi.Size()), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("titleindex: mmap %s: %w", path, err)
	}
	x, err := load(data, a)
	if err != nil {
		_ = unix.Munmap(data)
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return x, nil
}

func load(data []byte, a *zim.Archive) (*Index, error) {
	h, err := parseHeader(data)
	if err != nil {
		return nil, err
	}
	if zh := a.Header(); zh.UUID != h.UUID || zh.EntryCount != h.EntryCount {
		return nil, fmt.Errorf("titleindex: built from another ZIM: %w", ErrFormat)
	}
	fst, err := vellum.Load(data[h.FSTOff : h.FSTOff+h.FSTLen])
	if err != nil {
		return nil, err
	}
	top, err := parseTop(data[h.TopOff : h.TopOff+h.TopLen])
	if err != nil {
		return nil, err
	}
	return &Index{data: data, fst: fst, dat: data[h.DatOff : h.DatOff+h.DatLen], top: top, zim: a, keys: h.Keys,
		scanBudget: defaultScanBudget}, nil
}

// Check reports whether the index at path is current for the ZIM at zimPath.
func Check(path, zimPath string) error {
	x, err := Open(path, zimPath)
	if err != nil {
		return err
	}
	return x.Close()
}

func (x *Index) Close() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed {
		return nil
	}
	x.closed = true
	err := errors.Join(x.zim.Close(), unix.Munmap(x.data))
	x.data, x.dat, x.fst, x.top = nil, nil, nil, nil
	return err
}

func (x *Index) Keys() uint64 { return x.keys }

// Suggestion is one title match.
type Suggestion struct {
	Title        string // the article's title
	Path         string // the article's path in the ZIM
	RedirectFrom string // the title that matched, when it's a redirect to the article
	Rank         uint32 // redirects pointing at the article
	Fuzzy        bool   // matched with typos rather than as an exact prefix
}

type group struct {
	off    uint32
	rank   uint32
	keyLen int
	fuzzy  bool
}

// better ranks groups: more redirects first, then shorter (closer) keys, then
// earlier keys.
func (g group) better(o group) bool {
	if g.rank != o.rank {
		return g.rank > o.rank
	}
	if g.keyLen != o.keyLen {
		return g.keyLen < o.keyLen
	}
	return g.off < o.off
}

// Suggest returns up to limit articles whose title, or a redirect's title,
// starts with q. Exact prefix matches come first, then (for longer queries,
// when there aren't enough) matches within one or two typos; each by rank.
func (x *Index) Suggest(q string, limit int) ([]Suggestion, error) {
	limit = min(max(limit, 1), topK)
	nq := Normalize(q)
	if nq == "" {
		return nil, nil
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.closed {
		return nil, ErrClosed
	}

	// Several keys can lead to one article, so collect more groups than needed.
	want := 3 * limit
	nRunes := utf8.RuneCountInString(nq)
	seen := map[uint32]bool{}
	if nRunes <= maxPrefix {
		var groups []group
		for _, off := range x.top[nq] {
			groups = append(groups, group{off: off})
		}
		return x.resolve(nil, groups, seen, limit)
	}
	end := append([]byte(nq), 0xff) // keys are UTF-8, which never contains 0xff
	exact, err := x.scan(nil, []byte(nq), end, want, nil)
	if err != nil {
		return nil, err
	}
	out, err := x.resolve(nil, exact, seen, limit)
	d := fuzzyDistance(nRunes)
	if err != nil || len(out) == limit || d == 0 || len(nq) > maxFuzzyBytes {
		return out, err
	}
	aut, err := newPrefixAutomaton(nq, d)
	if err != nil {
		return out, nil // too complex to fuzz: exact matches only
	}
	skip := map[uint32]bool{}
	for _, g := range exact {
		skip[g.off] = true
	}
	fuzzy, err := x.scan(aut, nil, nil, want, skip)
	if err != nil {
		return nil, err
	}
	return x.resolve(out, fuzzy, seen, limit)
}

// scan visits up to scanBudget keys matching aut (or in [start, end)) and
// returns the k best groups by rank, best first.
func (x *Index) scan(aut vellum.Automaton, start, end []byte, k int, skip map[uint32]bool) ([]group, error) {
	var it *vellum.FSTIterator
	var err error
	if aut != nil {
		it, err = x.fst.Search(aut, start, end)
	} else {
		it, err = x.fst.Iterator(start, end)
	}
	h := &groupHeap{}
	for n := 0; err == nil && n < x.scanBudget; n++ {
		key, v := it.Current()
		g := group{off: uint32(v), rank: uint32(v >> 32), keyLen: len(key), fuzzy: aut != nil}
		if !skip[g.off] {
			if h.Len() < k {
				heap.Push(h, g)
			} else if g.better((*h)[0]) {
				(*h)[0] = g
				heap.Fix(h, 0)
			}
		}
		err = it.Next()
	}
	if err != nil && !errors.Is(err, vellum.ErrIteratorDone) {
		return nil, err
	}
	out := make([]group, h.Len())
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = heap.Pop(h).(group)
	}
	return out, nil
}

// resolve appends to out the articles of the groups' postings, skipping
// articles already seen, up to limit. Articles keep the position of their
// best group; when several keys lead to one, its own title wins over a redirect.
func (x *Index) resolve(out []Suggestion, groups []group, seen map[uint32]bool, limit int) ([]Suggestion, error) {
	type cand struct {
		p     posting
		fuzzy bool
	}
	var order []uint32
	best := map[uint32]cand{}
	for _, g := range groups {
		ps, err := x.postings(g.off)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			if seen[p.target] {
				continue
			}
			c, ok := best[p.target]
			switch {
			case !ok:
				order = append(order, p.target)
				best[p.target] = cand{p, g.fuzzy}
			case c.p.idx != c.p.target && p.idx == p.target:
				best[p.target] = cand{p, c.fuzzy}
			}
		}
	}
	for _, t := range order {
		if len(out) >= limit {
			break
		}
		c := best[t]
		seen[t] = true
		art, err := x.zim.Entry(t)
		if err != nil {
			return nil, err
		}
		s := Suggestion{Title: art.Title, Path: art.Path, Rank: c.p.rank, Fuzzy: c.fuzzy}
		if c.p.idx != t {
			red, err := x.zim.Entry(c.p.idx)
			if err != nil {
				return nil, err
			}
			s.RedirectFrom = red.Title
		}
		out = append(out, s)
	}
	return out, nil
}

type posting struct{ idx, target, rank uint32 }

func (x *Index) postings(off uint32) ([]posting, error) {
	if int(off) >= len(x.dat) {
		return nil, ErrFormat
	}
	b := x.dat[off:]
	n, k := binary.Uvarint(b)
	if k <= 0 || n > maxPostings {
		return nil, ErrFormat
	}
	b = b[k:]
	ps := make([]posting, n)
	for i := range ps {
		var v [3]uint64
		for j := range v {
			v[j], k = binary.Uvarint(b)
			if k <= 0 {
				return nil, ErrFormat
			}
			b = b[k:]
		}
		ps[i] = posting{uint32(v[0]), uint32(v[1]), uint32(v[2])}
	}
	return ps, nil
}

// groupHeap keeps the worst group on top.
type groupHeap []group

func (h groupHeap) Len() int           { return len(h) }
func (h groupHeap) Less(i, j int) bool { return h[j].better(h[i]) }
func (h groupHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *groupHeap) Push(x any)        { *h = append(*h, x.(group)) }
func (h *groupHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// Title returns the title of the entry at path in the ZIM's content namespace.
func (x *Index) Title(path string) (string, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.closed {
		return "", false
	}
	e, ok, err := x.zim.FindPath(x.zim.ContentNamespace(), path)
	if err != nil || !ok {
		return "", false
	}
	return e.Title, true
}
