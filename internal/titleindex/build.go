// SPDX-License-Identifier: MIT

// Package titleindex builds and queries the typo-tolerant title index used
// for search-as-you-type. One index file per ZIM holds an FST over normalized
// titles and redirects, the postings for each key, and the precomputed best
// entries for every one- to three-letter prefix. Titles and paths are read
// back from the ZIM's directory, so the index stays small.
package titleindex

import (
	"bufio"
	"container/heap"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/blevesearch/vellum"

	"github.com/abraham/lorehouse/internal/zim"
)

// File layout, little endian:
//
//	header  (headerSize bytes, see below)
//	fst     vellum FST: normalized key -> best rank << 32 | postings offset
//	dat     postings: per key, uvarint n, then n × (uvarint idx, uvarint target, uvarint rank)
//	top     uvarint count, then per prefix: uvarint len, prefix, uvarint n, n × uvarint postings offset
const (
	fileMagic     = "LHTITLES"
	formatVersion = 1
	headerSize    = 96
	// topK is how many keys are kept for each short prefix, and the most
	// suggestions a query returns.
	topK = 20
	// maxPostings caps the entries kept for one key.
	maxPostings = 64
	// maxPrefix is the longest prefix (in runes) answered from the top table.
	maxPrefix = 3
	// maxRedirectHops bounds redirect chains followed during a build.
	maxRedirectHops = 5
)

type header struct {
	Version    uint32
	EntryCount uint32
	UUID       [16]byte
	FSTOff     uint64
	FSTLen     uint64
	DatOff     uint64
	DatLen     uint64
	TopOff     uint64
	TopLen     uint64
	Keys       uint64
}

func (h header) marshal() []byte {
	b := make([]byte, 0, headerSize)
	b = append(b, fileMagic...)
	le := binary.LittleEndian
	b = le.AppendUint32(b, h.Version)
	b = le.AppendUint32(b, h.EntryCount)
	b = append(b, h.UUID[:]...)
	for _, v := range []uint64{h.FSTOff, h.FSTLen, h.DatOff, h.DatLen, h.TopOff, h.TopLen, h.Keys} {
		b = le.AppendUint64(b, v)
	}
	return append(b, make([]byte, headerSize-len(b))...)
}

var ErrFormat = errors.New("titleindex: not a title index, or an old format")

func parseHeader(b []byte) (header, error) {
	if len(b) < headerSize || string(b[:8]) != fileMagic {
		return header{}, ErrFormat
	}
	le := binary.LittleEndian
	h := header{Version: le.Uint32(b[8:]), EntryCount: le.Uint32(b[12:])}
	if h.Version != formatVersion {
		return header{}, ErrFormat
	}
	copy(h.UUID[:], b[16:32])
	v := []*uint64{&h.FSTOff, &h.FSTLen, &h.DatOff, &h.DatLen, &h.TopOff, &h.TopLen, &h.Keys}
	for i, p := range v {
		*p = le.Uint64(b[32+8*i:])
	}
	for _, s := range [][2]uint64{{h.FSTOff, h.FSTLen}, {h.DatOff, h.DatLen}, {h.TopOff, h.TopLen}} {
		if s[0] < headerSize || s[0]+s[1] > uint64(len(b)) {
			return header{}, ErrFormat
		}
	}
	return h, nil
}

type BuildOptions struct {
	// ChunkBytes bounds the memory used to sort keys; default 64 MiB.
	ChunkBytes int
	// Progress receives the fraction done, from 0 to 1.
	Progress func(float64)
}

type Stats struct {
	Entries   uint32 // directory entries read
	Articles  int
	Redirects int
	Keys      int // distinct normalized keys
	Bytes     int64
	Took      time.Duration
}

const (
	kindOther = iota
	kindArticle
	kindRedirect
)

// Build writes the title index for the ZIM at zimPath to outPath, atomically.
// Temporary files go next to outPath.
func Build(ctx context.Context, zimPath, outPath string, o BuildOptions) (Stats, error) {
	start := time.Now()
	if o.ChunkBytes == 0 {
		o.ChunkBytes = 64 << 20
	}
	progress := func(f float64) {
		if o.Progress != nil {
			o.Progress(f)
		}
	}
	a, err := zim.Open(zimPath)
	if err != nil {
		return Stats{}, err
	}
	defer func() { _ = a.Close() }()
	st := Stats{Entries: a.EntryCount()}

	kinds, counts, err := classify(ctx, a, func(f float64) { progress(0.3 * f) })
	if err != nil {
		return st, err
	}
	srt := &sorter{dir: filepath.Dir(outPath), chunkBytes: o.ChunkBytes}
	defer srt.cleanup()
	if err := collect(ctx, a, kinds, counts, srt, &st, func(f float64) { progress(0.3 + 0.3*f) }); err != nil {
		return st, err
	}
	h := header{Version: formatVersion, EntryCount: a.EntryCount(), UUID: a.Header().UUID}
	if err := write(ctx, srt, outPath, &h, &st, func(f float64) { progress(0.6 + 0.4*f) }); err != nil {
		return st, err
	}
	st.Took = time.Since(start)
	progress(1)
	return st, nil
}

// scan calls fn for every entry, checking for cancellation and reporting
// the fraction scanned every 1% of entries.
func scan(ctx context.Context, a *zim.Archive, progress func(float64), fn func(zim.Entry) error) error {
	n := a.EntryCount()
	tick := max(n/100, 1)
	return a.Scan(func(e zim.Entry) error {
		if e.Index%tick == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			progress(float64(e.Index) / float64(n))
		}
		return fn(e)
	})
}

// classify is the first pass: what each entry is, and how many redirects
// point at it (its rank).
func classify(ctx context.Context, a *zim.Archive, progress func(float64)) (kinds []uint8, counts []uint16, err error) {
	n := a.EntryCount()
	ns := a.ContentNamespace()
	html := slices.Index(a.MIMETypes(), "text/html")
	kinds, counts = make([]uint8, n), make([]uint16, n)
	err = scan(ctx, a, progress, func(e zim.Entry) error {
		if e.Namespace != ns || e.Skip {
			return nil
		}
		switch {
		case e.Redirect:
			kinds[e.Index] = kindRedirect
			if e.Target < n && counts[e.Target] < ^uint16(0) {
				counts[e.Target]++
			}
		case int(e.MIME) == html:
			kinds[e.Index] = kindArticle
		}
		return nil
	})
	return kinds, counts, err
}

// collect is the second pass: a record for each article and each redirect
// that leads to one, keyed by its normalized title.
func collect(ctx context.Context, a *zim.Archive, kinds []uint8, counts []uint16, srt *sorter, st *Stats, progress func(float64)) error {
	return scan(ctx, a, progress, func(e zim.Entry) error {
		var target uint32
		switch kinds[e.Index] {
		case kindArticle:
			target = e.Index
		case kindRedirect:
			t, ok, err := resolve(a, kinds, e.Target)
			if err != nil || !ok {
				return err
			}
			target = t
		default:
			return nil
		}
		key := Normalize(e.Title)
		if key == "" {
			return nil
		}
		if target == e.Index {
			st.Articles++
		} else {
			st.Redirects++
		}
		return srt.add(record{key: key, idx: e.Index, target: target, rank: uint32(counts[target])})
	})
}

// resolve follows a redirect target to an article; ok is false when it ends
// anywhere else (an image, a broken or overly long chain).
func resolve(a *zim.Archive, kinds []uint8, t uint32) (uint32, bool, error) {
	for range maxRedirectHops {
		if int(t) >= len(kinds) {
			return 0, false, nil
		}
		switch kinds[t] {
		case kindArticle:
			return t, true, nil
		case kindRedirect:
			e, err := a.Entry(t)
			if err != nil {
				return 0, false, err
			}
			t = e.Target
		default:
			return 0, false, nil
		}
	}
	return 0, false, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// write merges the sorted records into the index file: the header, the FST
// of keys, each key's postings, and the table of the best entries per short
// prefix. It's written to a temporary file and renamed into place.
func write(ctx context.Context, srt *sorter, outPath string, h *header, st *Stats, progress func(float64)) (err error) {
	tmp := outPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	// Postings go to their own file while the FST streams into the index,
	// then they're appended after it.
	datFile, err := os.CreateTemp(filepath.Dir(outPath), ".titleindex-dat-*")
	if err != nil {
		return err
	}
	defer func() { _ = datFile.Close(); _ = os.Remove(datFile.Name()) }()

	if _, err := f.Write(make([]byte, headerSize)); err != nil {
		return err
	}
	fw := bufio.NewWriterSize(f, 1<<20)
	fstOut := &countingWriter{w: fw}
	fb, err := vellum.New(fstOut, nil)
	if err != nil {
		return err
	}
	dw := bufio.NewWriterSize(datFile, 1<<20)
	kw := &keyWriter{fst: fb, dat: &countingWriter{w: dw}, top: newTopTable()}
	if err := kw.merge(ctx, srt, st.Articles+st.Redirects, progress); err != nil {
		return err
	}
	if err := fb.Close(); err != nil {
		return err
	}
	if err := dw.Flush(); err != nil {
		return err
	}
	h.FSTOff, h.FSTLen = headerSize, uint64(fstOut.n)
	h.DatOff, h.DatLen = h.FSTOff+h.FSTLen, uint64(kw.dat.n)
	h.Keys = kw.keys
	st.Keys = int(kw.keys)
	if err := appendSections(f, fw, datFile, kw.top.marshal(), h, progress); err != nil {
		return err
	}
	st.Bytes = int64(h.TopOff + h.TopLen)
	err = syncAndClose(f)
	f = nil
	if err != nil {
		return err
	}
	return renameDurably(tmp, outPath)
}

// appendSections follows the FST with the postings from datFile and the
// prefix table, then writes the finished header at the start of f.
func appendSections(f *os.File, fw *bufio.Writer, datFile *os.File, top []byte, h *header, progress func(float64)) error {
	if _, err := datFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.Copy(fw, datFile); err != nil {
		return err
	}
	progress(0.95)
	h.TopOff, h.TopLen = h.DatOff+h.DatLen, uint64(len(top))
	if _, err := fw.Write(top); err != nil {
		return err
	}
	if err := fw.Flush(); err != nil {
		return err
	}
	_, err := f.WriteAt(h.marshal(), 0)
	return err
}

// keyWriter groups the sorted records by key. For each key it writes the
// postings (up to maxPostings) to dat, and the key, with its best score and
// the postings' offset, to the FST and the prefix table.
type keyWriter struct {
	fst     *vellum.Builder
	dat     *countingWriter
	top     *topTable
	group   []record
	keys    uint64
	scratch []byte
}

// merge feeds every record from srt, in key order, through add.
func (k *keyWriter) merge(ctx context.Context, srt *sorter, total int, progress func(float64)) error {
	seen := 0
	err := srt.each(func(r record) error {
		if seen++; seen%100_000 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			progress(0.8 * float64(seen) / float64(max(total, 1)))
		}
		return k.add(r)
	})
	if err != nil {
		return err
	}
	return k.flush()
}

func (k *keyWriter) add(r record) error {
	if len(k.group) > 0 && k.group[0].key != r.key {
		if err := k.flush(); err != nil {
			return err
		}
	}
	if len(k.group) < maxPostings {
		k.group = append(k.group, r)
	}
	return nil
}

// flush writes the current key's postings and FST entry.
func (k *keyWriter) flush() error {
	if len(k.group) == 0 {
		return nil
	}
	off := k.dat.n
	if off > int64(^uint32(0)) {
		return errors.New("titleindex: postings exceed 4 GiB")
	}
	var best uint32
	k.scratch = binary.AppendUvarint(k.scratch[:0], uint64(len(k.group)))
	for _, r := range k.group {
		best = max(best, score(r))
		k.scratch = binary.AppendUvarint(k.scratch, uint64(r.idx))
		k.scratch = binary.AppendUvarint(k.scratch, uint64(r.target))
		k.scratch = binary.AppendUvarint(k.scratch, uint64(r.rank))
	}
	if _, err := k.dat.Write(k.scratch); err != nil {
		return err
	}
	if err := k.fst.Insert([]byte(k.group[0].key), uint64(best)<<32|uint64(off)); err != nil {
		return err
	}
	k.top.add(k.group[0].key, best, uint32(off))
	k.keys++
	k.group = k.group[:0]
	return nil
}

// syncAndClose flushes f to disk and closes it; f is closed either way.
func syncAndClose(f *os.File) error {
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// renameDurably moves tmp to path and syncs the directory, so the rename
// survives a crash.
func renameDurably(tmp, path string) error {
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// score orders keys: by the popularity (redirect count) of the article they
// lead to, with an article's own title above a redirect to an equally
// popular one.
func score(r record) uint32 {
	if r.redirect() {
		return 2 * r.rank
	}
	return 2*r.rank + 1
}

// topTable collects the best keys for every prefix of 1 to maxPrefix runes.
// Keys arrive sorted, so each prefix's keys are contiguous and only one heap
// per prefix length is live at a time.
type topTable struct {
	cur    [maxPrefix + 1]string
	heaps  [maxPrefix + 1]*groupHeap
	result []topEntry
}

type topEntry struct {
	prefix string
	offs   []uint32
}

func newTopTable() *topTable {
	t := &topTable{}
	for l := 1; l <= maxPrefix; l++ {
		t.heaps[l] = &groupHeap{}
	}
	return t
}

func (t *topTable) add(key string, rank, off uint32) {
	for l := 1; l <= maxPrefix; l++ {
		p, ok := runePrefix(key, l)
		if !ok {
			continue
		}
		if p != t.cur[l] {
			t.flush(l)
			t.cur[l] = p
		}
		h := t.heaps[l]
		g := group{off: off, rank: rank, keyLen: len(key)}
		if h.Len() < topK {
			heap.Push(h, g)
		} else if g.better((*h)[0]) {
			(*h)[0] = g
			heap.Fix(h, 0)
		}
	}
}

func (t *topTable) flush(l int) {
	h := t.heaps[l]
	if h.Len() == 0 {
		return
	}
	offs := make([]uint32, h.Len())
	for i := len(offs) - 1; i >= 0; i-- {
		offs[i] = heap.Pop(h).(group).off // worst first
	}
	t.result = append(t.result, topEntry{prefix: t.cur[l], offs: offs})
}

func (t *topTable) marshal() []byte {
	for l := 1; l <= maxPrefix; l++ {
		t.flush(l)
	}
	b := binary.AppendUvarint(nil, uint64(len(t.result)))
	for _, e := range t.result {
		b = binary.AppendUvarint(b, uint64(len(e.prefix)))
		b = append(b, e.prefix...)
		b = binary.AppendUvarint(b, uint64(len(e.offs)))
		for _, o := range e.offs {
			b = binary.AppendUvarint(b, uint64(o))
		}
	}
	return b
}

func parseTop(b []byte) (map[string][]uint32, error) {
	bad := fmt.Errorf("titleindex: corrupt prefix table: %w", ErrFormat)
	n, k := binary.Uvarint(b)
	if k <= 0 {
		return nil, bad
	}
	b = b[k:]
	m := make(map[string][]uint32, n)
	for range n {
		l, k := binary.Uvarint(b)
		if k <= 0 || uint64(len(b)-k) < l {
			return nil, bad
		}
		p := string(b[k : k+int(l)])
		b = b[k+int(l):]
		cnt, k := binary.Uvarint(b)
		if k <= 0 || cnt > topK {
			return nil, bad
		}
		b = b[k:]
		offs := make([]uint32, cnt)
		for i := range offs {
			v, k := binary.Uvarint(b)
			if k <= 0 {
				return nil, bad
			}
			offs[i], b = uint32(v), b[k:]
		}
		m[p] = offs
	}
	return m, nil
}
