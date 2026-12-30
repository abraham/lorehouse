// SPDX-License-Identifier: MIT

package zim_test

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/abraham/lorehouse/internal/zim"
	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

var entries = []zimtest.Entry{
	{Path: "Bowline", Title: "Bowline"},
	{Path: "Reef_knot", Title: "Reef knot"},
	{Path: "Square_knot", Title: "Square knot", Redirect: "Reef_knot"},
	{Path: "Square", Redirect: "Square_knot"},
	{Path: "logo.png", MIME: "image/png"},
	{Namespace: 'M', Path: "Title", MIME: "text/plain"},
	{Path: strings.Repeat("Long_", 400), Title: strings.Repeat("Long ", 400)},
}

func open(t *testing.T, o zimtest.Options) *zim.Archive {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.zim")
	zimtest.Write(t, p, entries, o)
	a, err := zim.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestScanAndLookup(t *testing.T) {
	for name, o := range map[string]zimtest.Options{"path order": {}, "reverse offsets": {Reverse: true}} {
		t.Run(name, func(t *testing.T) {
			a := open(t, o)
			if a.EntryCount() != uint32(len(entries)) || a.ContentNamespace() != 'C' {
				t.Fatalf("count %d, namespace %c", a.EntryCount(), a.ContentNamespace())
			}
			var got []string
			err := a.Scan(func(e zim.Entry) error {
				kind := a.MIMEType(e)
				if e.Redirect {
					kind = "->" + strconv.Itoa(int(e.Target))
				}
				got = append(got, string(e.Namespace)+"/"+e.Title[:min(len(e.Title), 9)]+" "+kind)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"C/Bowline text/html", "C/Long Long text/html", "C/Reef knot text/html",
				"C/Square ->4", "C/Square kn ->2", "C/logo.png image/png", "M/Title text/plain"}
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("scan:\n got %q\nwant %q", got, want)
			}

			e, ok, err := a.FindPath('C', "Square")
			if err != nil || !ok {
				t.Fatalf("FindPath: %v %v", ok, err)
			}
			target, err := a.Resolve(e, 5)
			if err != nil || target.Path != "Reef_knot" {
				t.Errorf("resolve Square = %+v, %v", target, err)
			}
			if _, ok, _ := a.FindPath('C', "Nope"); ok {
				t.Error("found a missing path")
			}
			if _, ok, _ := a.FindPath('M', "Title"); !ok {
				t.Error("metadata entry not found")
			}
		})
	}
}

func TestOldNamespaces(t *testing.T) {
	if a := open(t, zimtest.Options{Major: 5}); a.ContentNamespace() != 'A' {
		t.Errorf("namespace = %c", a.ContentNamespace())
	}
}

func TestNotAZIM(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.zim")
	if err := os.WriteFile(p, []byte(strings.Repeat("not a zim ", 20)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := zim.Open(p); !errors.Is(err, zim.ErrFormat) {
		t.Errorf("err = %v, want ErrFormat", err)
	}
}

// Offsets read from the file must not overflow the bounds checks.
func TestOffsetOverflow(t *testing.T) {
	// Writes v at file offset at, or at the first path pointer when at is -1.
	corrupt := func(t *testing.T, at int64, v uint64) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "t.zim")
		zimtest.Write(t, p, entries, zimtest.Options{})
		if at < 0 {
			a, err := zim.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			at = int64(a.Header().PathPtrPos) + 8 // the second entry's, so the window has been filled
			_ = a.Close()
		}
		f, err := os.OpenFile(p, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if _, err := f.WriteAt(binary.LittleEndian.AppendUint64(nil, v), at); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("path pointer list position", func(t *testing.T) {
		if _, err := zim.Open(corrupt(t, 32, math.MaxUint64-7)); !errors.Is(err, zim.ErrFormat) {
			t.Errorf("Open: err = %v, want ErrFormat", err)
		}
	})
	t.Run("directory entry pointer", func(t *testing.T) {
		a, err := zim.Open(corrupt(t, -1, math.MaxInt64-3))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a.Close() }()
		if err := a.Scan(func(zim.Entry) error { return nil }); !errors.Is(err, zim.ErrFormat) {
			t.Errorf("Scan: err = %v, want ErrFormat", err)
		}
		if _, err := a.Entry(1); !errors.Is(err, zim.ErrFormat) {
			t.Errorf("Entry: err = %v, want ErrFormat", err)
		}
	})
}

// TestRealZIM reads the knots ZIM that scripts/smoke.sh downloads, if present.
func TestRealZIM(t *testing.T) {
	a, err := zim.Open("../../.cache/zim/wikipedia_en_knots_maxi_2026-10.zim")
	if err != nil {
		t.Skip("no cached knots ZIM:", err)
	}
	defer func() { _ = a.Close() }()
	html, redirects := 0, 0
	if err := a.Scan(func(e zim.Entry) error {
		switch {
		case e.Namespace != 'C':
		case e.Redirect:
			redirects++
		case a.MIMEType(e) == "text/html":
			html++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e, ok, err := a.FindPath('C', "Bowline")
	if err != nil || !ok || e.Title != "Bowline" {
		t.Errorf("Bowline: %+v %v %v", e, ok, err)
	}
	t.Logf("%d entries, %d html, %d redirects", a.EntryCount(), html, redirects)
	if html == 0 || redirects == 0 {
		t.Error("expected articles and redirects")
	}
}

func TestInspect(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.zim")
	id := [16]byte{0xb3, 0x72, 0x70, 0xfd, 0xf2, 0x67, 0x39, 0xba, 0xfc, 0x4f, 0x9f, 0x3c, 0x72, 0x0e, 0x5d, 0x8f}
	zimtest.Write(t, p, []zimtest.Entry{{Path: "A"}}, zimtest.Options{UUID: id})
	if got, err := zim.Inspect(p); err != nil || got != "b37270fd-f267-39ba-fc4f-9f3c720e5d8f" {
		t.Errorf("Inspect = %q, %v", got, err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		size int64
		want error
	}{{fi.Size() - 1, zim.ErrIncomplete}, {40, zim.ErrFormat}, {0, zim.ErrFormat}} {
		if err := os.Truncate(p, tc.size); err != nil {
			t.Fatal(err)
		}
		if _, err := zim.Inspect(p); !errors.Is(err, tc.want) {
			t.Errorf("%d bytes: %v, want %v", tc.size, err, tc.want)
		}
	}
}
