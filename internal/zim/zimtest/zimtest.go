// SPDX-License-Identifier: MIT

// Package zimtest writes small ZIM archives for tests. They have a valid
// header, MIME list and directory but no clusters, which is all package zim reads.
package zimtest

import (
	"bytes"
	"encoding/binary"
	"os"
	"slices"
	"testing"
)

type Entry struct {
	Namespace byte   // default 'C'
	Path      string // unique within the namespace
	Title     string // "" = same as the path
	MIME      string // default text/html; ignored for redirects
	Redirect  string // path (in the same namespace) this entry redirects to
}

type Options struct {
	Major, Minor uint16 // default 6.1 (new namespaces)
	UUID         [16]byte
	// Reverse writes the directory entries in reverse path order, so their
	// file offsets don't follow the pointer list.
	Reverse bool
}

// Write creates a ZIM archive at path with entries and returns it.
func Write(t testing.TB, path string, entries []Entry, o Options) {
	t.Helper()
	if o.Major == 0 {
		o.Major, o.Minor = 6, 1
	}
	es := slices.Clone(entries)
	for i := range es {
		if es[i].Namespace == 0 {
			es[i].Namespace = 'C'
		}
		if es[i].MIME == "" {
			es[i].MIME = "text/html"
		}
	}
	key := func(e Entry) string { return string(e.Namespace) + e.Path }
	slices.SortFunc(es, func(a, b Entry) int {
		if key(a) < key(b) {
			return -1
		}
		if key(a) > key(b) {
			return 1
		}
		return 0
	})
	index := map[string]uint32{}
	for i, e := range es {
		index[key(e)] = uint32(i)
	}
	var mimes []string
	mimeIdx := map[string]uint16{}
	for _, e := range es {
		if _, ok := mimeIdx[e.MIME]; !ok && e.Redirect == "" {
			mimeIdx[e.MIME] = uint16(len(mimes))
			mimes = append(mimes, e.MIME)
		}
	}

	le := binary.LittleEndian
	var body bytes.Buffer
	mimeListPos := 80
	for _, m := range mimes {
		body.WriteString(m)
		body.WriteByte(0)
	}
	body.WriteByte(0)

	offsets := make([]uint64, len(es))
	order := make([]int, len(es))
	for i := range order {
		order[i] = i
	}
	if o.Reverse {
		slices.Reverse(order)
	}
	for _, i := range order {
		e := es[i]
		offsets[i] = uint64(mimeListPos + body.Len())
		var d []byte
		if e.Redirect != "" {
			target, ok := index[string(e.Namespace)+e.Redirect]
			if !ok {
				t.Fatalf("zimtest: %s redirects to missing %s", e.Path, e.Redirect)
			}
			d = le.AppendUint16(d, 0xffff)
			d = append(d, 0, e.Namespace)
			d = le.AppendUint32(d, 0)
			d = le.AppendUint32(d, target)
		} else {
			d = le.AppendUint16(d, mimeIdx[e.MIME])
			d = append(d, 0, e.Namespace)
			d = le.AppendUint32(d, 0)
			d = le.AppendUint32(d, 0) // cluster
			d = le.AppendUint32(d, 0) // blob
		}
		d = append(d, e.Path...)
		d = append(d, 0)
		if e.Title != e.Path {
			d = append(d, e.Title...)
		}
		d = append(d, 0)
		body.Write(d)
	}
	pathPtrPos := uint64(mimeListPos + body.Len())
	for _, off := range offsets {
		body.Write(le.AppendUint64(nil, off))
	}
	end := uint64(mimeListPos + body.Len())

	h := make([]byte, 0, 80)
	h = le.AppendUint32(h, 72173914)
	h = le.AppendUint16(h, o.Major)
	h = le.AppendUint16(h, o.Minor)
	h = append(h, o.UUID[:]...)
	h = le.AppendUint32(h, uint32(len(es)))
	h = le.AppendUint32(h, 0) // clusters
	h = le.AppendUint64(h, pathPtrPos)
	h = le.AppendUint64(h, ^uint64(0)) // no title pointer list
	h = le.AppendUint64(h, end)        // cluster pointer list (empty)
	h = le.AppendUint64(h, uint64(mimeListPos))
	h = le.AppendUint32(h, ^uint32(0)) // main page
	h = le.AppendUint32(h, ^uint32(0)) // layout page
	h = le.AppendUint64(h, end)        // checksum position
	body.Write(make([]byte, 16))       // the checksum, which nothing checks
	if err := os.WriteFile(path, append(h, body.Bytes()...), 0o644); err != nil {
		t.Fatal(err)
	}
}
