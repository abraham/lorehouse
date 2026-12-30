// SPDX-License-Identifier: MIT

// Package zim reads the directory of a ZIM archive: its header, MIME types and
// directory entries (paths, titles, redirects). It never reads clusters, so it
// needs no decompression; article content comes from kiwix-serve.
//
// Format: https://wiki.openzim.org/wiki/ZIM_file_format
package zim

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	magic        = 72173914
	headerSize   = 80
	mimeRedirect = 0xffff
	mimeLink     = 0xfffe // deprecated linktarget
	mimeDeleted  = 0xfffd // deprecated deleted entry
	maxDirent    = 64 << 10
)

// defaultWindowSize is the read-ahead used by Scan. Directory entries of
// recent ZIMs are stored together in path order, so a scan reads sequentially.
const defaultWindowSize = 1 << 20

var ErrFormat = errors.New("zim: not a valid ZIM file")

// ErrIncomplete means a ZIM file isn't the size its header says, as when it's still being copied.
var ErrIncomplete = errors.New("zim: incomplete ZIM file")

type Header struct {
	Major, Minor uint16
	UUID         [16]byte
	EntryCount   uint32
	ClusterCount uint32
	PathPtrPos   uint64
	TitlePtrPos  uint64
	ClusterPtr   uint64
	MIMEListPos  uint64
	MainPage     uint32
}

// Entry is one directory entry.
type Entry struct {
	Index     uint32
	Namespace byte
	Path      string
	Title     string // the path when the entry has no title
	MIME      uint16 // index into MIMETypes; meaningless for redirects
	Redirect  bool
	Target    uint32 // redirect target's index
	Skip      bool   // a deprecated linktarget or deleted entry
}

type Archive struct {
	f          *os.File
	size       int64
	h          Header
	mimes      []string
	windowSize int // Scan's read-ahead
}

func Open(path string) (*Archive, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	a, err := newArchive(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return a, nil
}

// Inspect reads only a ZIM's header. It returns the ZIM's UUID, the ID it has
// in a Kiwix library, if the file is as long as it should be.
func Inspect(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	b := make([]byte, headerSize)
	if _, err := f.ReadAt(b, 0); err != nil || binary.LittleEndian.Uint32(b) != magic {
		return "", ErrFormat
	}
	// An MD5 of everything before it ends the file, except in the oldest ZIMs,
	// whose shorter header has no position for one.
	mimeList, end := binary.LittleEndian.Uint64(b[56:]), binary.LittleEndian.Uint64(b[72:])
	if mimeList >= headerSize && uint64(fi.Size()) != end+md5.Size {
		return "", ErrIncomplete
	}
	u := b[8:24]
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[:4], u[4:6], u[6:8], u[8:10], u[10:]), nil
}

func newArchive(f *os.File) (*Archive, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	b := make([]byte, headerSize)
	if _, err := f.ReadAt(b, 0); err != nil {
		return nil, ErrFormat
	}
	le := binary.LittleEndian
	if le.Uint32(b[0:]) != magic {
		return nil, ErrFormat
	}
	a := &Archive{f: f, size: fi.Size(), windowSize: defaultWindowSize}
	h := &a.h
	h.Major, h.Minor = le.Uint16(b[4:]), le.Uint16(b[6:])
	copy(h.UUID[:], b[8:24])
	h.EntryCount, h.ClusterCount = le.Uint32(b[24:]), le.Uint32(b[28:])
	h.PathPtrPos, h.TitlePtrPos = le.Uint64(b[32:]), le.Uint64(b[40:])
	h.ClusterPtr, h.MIMEListPos = le.Uint64(b[48:]), le.Uint64(b[56:])
	h.MainPage = le.Uint32(b[64:])
	size := uint64(a.size)
	if h.PathPtrPos > size || uint64(h.EntryCount) > (size-h.PathPtrPos)/8 || h.MIMEListPos >= size {
		return nil, ErrFormat
	}

	mb := make([]byte, min(int64(maxDirent), a.size-int64(h.MIMEListPos)))
	if _, err := f.ReadAt(mb, int64(h.MIMEListPos)); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	for {
		i := bytes.IndexByte(mb, 0)
		if i < 0 {
			return nil, ErrFormat
		}
		if i == 0 {
			break
		}
		a.mimes = append(a.mimes, string(mb[:i]))
		mb = mb[i+1:]
	}
	return a, nil
}

func (a *Archive) Close() error { return a.f.Close() }

func (a *Archive) Header() Header { return a.h }

func (a *Archive) EntryCount() uint32 { return a.h.EntryCount }

func (a *Archive) MIMETypes() []string { return a.mimes }

// MIMEType returns e's MIME type, or "" for redirects and unknown indexes.
func (a *Archive) MIMEType(e Entry) string {
	if e.Redirect || e.Skip || int(e.MIME) >= len(a.mimes) {
		return ""
	}
	return a.mimes[e.MIME]
}

// ContentNamespace is where articles live: "C" since ZIM 6.1, "A" before.
func (a *Archive) ContentNamespace() byte {
	if a.h.Major > 6 || (a.h.Major == 6 && a.h.Minor >= 1) {
		return 'C'
	}
	return 'A'
}

// Entry reads the directory entry with path-ordered index i.
func (a *Archive) Entry(i uint32) (Entry, error) {
	if i >= a.h.EntryCount {
		return Entry{}, fmt.Errorf("zim: entry %d out of range", i)
	}
	var pb [8]byte
	if _, err := a.f.ReadAt(pb[:], int64(a.h.PathPtrPos)+8*int64(i)); err != nil {
		return Entry{}, err
	}
	off := int64(binary.LittleEndian.Uint64(pb[:]))
	if off < 0 || off >= a.size {
		return Entry{}, fmt.Errorf("zim: entry %d: %w", i, ErrFormat)
	}
	for n := int64(1024); ; n *= 4 {
		b := make([]byte, min(n, a.size-off))
		if _, err := a.f.ReadAt(b, off); err != nil && !errors.Is(err, io.EOF) {
			return Entry{}, err
		}
		e, ok, err := parseDirent(b, i, int64(len(b)) < n || n >= maxDirent)
		if err != nil || ok {
			return e, err
		}
	}
}

// FindPath looks up an entry by namespace and path with a binary search over
// the path-ordered pointer list.
func (a *Archive) FindPath(ns byte, path string) (Entry, bool, error) {
	want := string(ns) + path
	lo, hi := uint32(0), a.h.EntryCount
	for lo < hi {
		mid := lo + (hi-lo)/2
		e, err := a.Entry(mid)
		if err != nil {
			return Entry{}, false, err
		}
		switch got := string(e.Namespace) + e.Path; {
		case got == want:
			return e, true, nil
		case got < want:
			lo = mid + 1
		default:
			hi = mid
		}
	}
	return Entry{}, false, nil
}

// Resolve follows redirects from e, at most hops times, to a non-redirect entry.
func (a *Archive) Resolve(e Entry, hops int) (Entry, error) {
	for range hops {
		if !e.Redirect {
			return e, nil
		}
		next, err := a.Entry(e.Target)
		if err != nil {
			return Entry{}, err
		}
		e = next
	}
	if e.Redirect {
		return Entry{}, fmt.Errorf("zim: redirect chain from %q is too long", e.Path)
	}
	return e, nil
}

// Scan calls fn for every entry in index order. Entries are read through a
// read-ahead window, so a scan of a recent ZIM reads the directory once,
// sequentially, with constant memory.
func (a *Archive) Scan(fn func(Entry) error) error {
	ptrs := &window{r: a.f, size: a.size, buf: make([]byte, a.windowSize)}
	dirents := &window{r: a.f, size: a.size, buf: make([]byte, a.windowSize)}
	for i := range a.h.EntryCount {
		pb, err := ptrs.at(int64(a.h.PathPtrPos)+8*int64(i), 8)
		if err != nil {
			return err
		}
		off := int64(binary.LittleEndian.Uint64(pb))
		b, err := dirents.at(off, 8)
		if err != nil {
			return err
		}
		e, ok, err := parseDirent(b, i, dirents.reachesEnd())
		// The entry straddles the end of the window: restart the window at it,
		// growing it for an entry longer than the window.
		for err == nil && !ok {
			if len(dirents.buf) < dirents.n+1 && dirents.off == off {
				if len(dirents.buf) >= maxDirent {
					return fmt.Errorf("zim: entry %d is too long: %w", i, ErrFormat)
				}
				dirents.buf = make([]byte, 2*len(dirents.buf))
			}
			if b, err = dirents.refill(off); err == nil {
				e, ok, err = parseDirent(b, i, dirents.reachesEnd())
			}
		}
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

// parseDirent decodes a directory entry from b. ok is false when b ends
// before the entry does and complete is false (read more and retry).
func parseDirent(b []byte, i uint32, complete bool) (Entry, bool, error) {
	le := binary.LittleEndian
	if len(b) < 8 {
		return incomplete(i, complete)
	}
	e := Entry{Index: i, MIME: le.Uint16(b), Namespace: b[3]}
	var rest []byte
	switch e.MIME {
	case mimeLink, mimeDeleted:
		e.Skip = true
		return e, true, nil
	case mimeRedirect:
		if len(b) < 12 {
			return incomplete(i, complete)
		}
		e.Redirect, e.Target = true, le.Uint32(b[8:])
		rest = b[12:]
	default:
		if len(b) < 16 {
			return incomplete(i, complete)
		}
		rest = b[16:]
	}
	p := bytes.IndexByte(rest, 0)
	if p < 0 {
		return incomplete(i, complete)
	}
	t := bytes.IndexByte(rest[p+1:], 0)
	if t < 0 {
		return incomplete(i, complete)
	}
	e.Path = string(rest[:p])
	e.Title = string(rest[p+1 : p+1+t])
	if e.Title == "" {
		e.Title = e.Path
	}
	return e, true, nil
}

func incomplete(i uint32, complete bool) (Entry, bool, error) {
	if complete {
		return Entry{}, false, fmt.Errorf("zim: entry %d is truncated: %w", i, ErrFormat)
	}
	return Entry{}, false, nil
}

// window is a read-ahead buffer over a file.
type window struct {
	r    io.ReaderAt
	size int64
	buf  []byte
	off  int64 // file offset of buf[0]
	n    int   // valid bytes in buf
}

// at returns the buffered bytes from off on: at least need of them, refilling
// the window at off when they aren't buffered.
func (w *window) at(off int64, need int) ([]byte, error) {
	// Compared as a difference: off comes from the file and off+need can overflow.
	if off >= w.off && off-w.off <= int64(w.n)-int64(need) {
		return w.buf[off-w.off : w.n], nil
	}
	b, err := w.refill(off)
	if err != nil {
		return nil, err
	}
	if len(b) < need {
		return nil, fmt.Errorf("zim: read at %d: %w", off, io.ErrUnexpectedEOF)
	}
	return b, nil
}

func (w *window) refill(off int64) ([]byte, error) {
	if off < 0 || off >= w.size {
		return nil, fmt.Errorf("zim: offset %d out of range: %w", off, ErrFormat)
	}
	n, err := w.r.ReadAt(w.buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	w.off, w.n = off, n
	return w.buf[:n], nil
}

// reachesEnd reports whether the window holds the end of the file, so an
// entry cut short in it is truncated rather than cut off by the window.
func (w *window) reachesEnd() bool { return w.off+int64(w.n) >= w.size }
