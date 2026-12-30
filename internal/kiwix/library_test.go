// SPDX-License-Identifier: MIT

package kiwix

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadLibrary(t *testing.T) {
	lib, err := ReadLibrary("testdata/library.opds")
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs("testdata/zim/wikipedia_en_knots_maxi_2026-07.zim")
	if len(lib.ZIMs) != 3 || lib.ZIMs[0].Path != abs || lib.ZIMs[2].Path != "/srv/other/stackexchange_en_cooking.zim" {
		t.Fatalf("paths not resolved against the library directory: %+v", lib.ZIMs)
	}
	want := ZIM{
		ID: "3a4fe0d0-0bd0-7583-ada8-c52d173ae44d", Path: abs, Name: "wikipedia_en_knots", Title: "Knots by Wikipedia",
		Flavour: "maxi", Language: "eng", Date: "2026-07-20", Description: "A subset of Wikipedia encyclopedia dedicated to knots",
		Creator: "Wikipedia", Publisher: "openZIM", Tags: "wikipedia;_category:wikipedia;_pictures:yes;_videos:no;_details:yes;_ftindex:yes",
		ArticleCount: 1730, MediaCount: 3501, SizeBytes: 18462720,
	}
	if lib.ZIMs[0] != want {
		t.Errorf("ZIM = %+v, want %+v", lib.ZIMs[0], want)
	}
}

func TestReadLibraryFormats(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "library.opds")
	read := func(doc string) (*Library, error) {
		if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		return ReadLibrary(p)
	}
	// kiwix-manage writes file names as they are, so a % in one isn't an escape.
	lib, err := read(`<feed xmlns="http://www.w3.org/2005/Atom"><entry><link type="application/x-zim" href="zim/a&amp;b 50%25.zim"/></entry></feed>`)
	if err != nil || len(lib.ZIMs) != 1 || lib.ZIMs[0].Path != filepath.Join(dir, "zim/a&b 50%25.zim") {
		t.Errorf("library = %+v, %v", lib, err)
	}
	for name, doc := range map[string]string{
		"library.xml of kiwix-tools 3": `<library version="20110515"><book id="x" path="zim/x.zim"/></library>`,
		"entry without a file":         `<feed xmlns="http://www.w3.org/2005/Atom"><entry><id>urn:uuid:x</id></entry></feed>`,
	} {
		if lib, err := read(doc); err == nil {
			t.Errorf("%s: read as %+v, want an error", name, lib)
		}
	}
}

func TestURLName(t *testing.T) {
	for path, want := range map[string]string{
		"/data/zim/wikipedia_en_all_maxi_2026-08.zim": "wikipedia_en_all_maxi_2026-08",
		"zim/my pack+extra.zimaa":                     "my_packplusextra",
		// As kiwix-serve 4.0.0 names them.
		"zim/My Wiki.zim":    "my_wiki",
		"zim/Café_Über.zim":  "cafe_uber",
		"zim/Cafe\u0301.zim": "cafe",
		"zim/Йога.zim":       "иога",
		"zim/Straße 50%.zim": "straße_50%",
	} {
		if got := (ZIM{Path: path}).URLName(); got != want {
			t.Errorf("URLName(%q) = %q, want %q", path, got, want)
		}
	}
}

// Users reach a pack by its name or its primary edition's: the latest version
// unless another is pinned.
func TestCatalogPrimaryEdition(t *testing.T) {
	lib, err := ReadLibrary("testdata/library.opds")
	if err != nil {
		t.Fatal(err)
	}
	const knots, older, latest = "wikipedia_en_knots_maxi", "wikipedia_en_knots_maxi_2026-07", "wikipedia_en_knots_maxi_2026-10"
	for name, tc := range map[string]struct {
		pins   map[string]bool
		want   string
		hidden string
	}{
		"latest by default":              {nil, latest, older},
		"an older version pinned":        {map[string]bool{older + ".zim": true}, older, latest},
		"the latest pinned":              {map[string]bool{latest + ".zim": true}, latest, older},
		"several pinned: the newest one": {map[string]bool{older + ".zim": true, latest + ".zim": true}, latest, older},
		"a pin of an uninstalled file":   {map[string]bool{knots + "_2020-01.zim": true}, latest, older},
	} {
		t.Run(name, func(t *testing.T) {
			c := NewCatalog(lib, tc.pins)
			for _, n := range []string{knots, tc.want} {
				if p, ok := c.Resolve(n); !ok || p.Name != knots || p.Primary.URLName() != tc.want {
					t.Errorf("Resolve(%q) = %s at %s, %v; want %s at %s", n, p.Name, p.Primary.URLName(), ok, knots, tc.want)
				}
			}
			for _, n := range []string{tc.hidden, knots + "_2026-01", "nope", ""} {
				if p, ok := c.Resolve(n); ok {
					t.Errorf("Resolve(%q) = %+v, want nothing", n, p)
				}
			}
			var packs []string
			for _, p := range c.Packs() {
				packs = append(packs, p.Primary.URLName())
			}
			if !slices.Equal(packs, []string{"stackexchange_en_cooking", tc.want}) {
				t.Errorf("packs = %v", packs)
			}
			for _, z := range c.ZIMs()[1:] {
				if n := z.URLName(); c.IsPrimary(z) != (n == tc.want) || c.IsLatest(z) != (n == latest) {
					t.Errorf("%s: primary %v, latest %v", n, c.IsPrimary(z), c.IsLatest(z))
				}
			}
		})
	}
	if _, ok := (*Catalog)(nil).Resolve(knots); ok || (*Catalog)(nil).Packs() != nil || (*Catalog)(nil).ZIMs() != nil {
		t.Error("nil catalog isn't empty")
	}
}

// A file without a date is one someone put there, so it beats dated ones.
func TestCatalogUndatedFileIsLatest(t *testing.T) {
	c := NewCatalog(&Library{ZIMs: []ZIM{{Path: "/z/foo.zim"}, {Path: "/z/foo_2026-01.zim"}}}, nil)
	if p, _ := c.Resolve("foo"); p.Primary.URLName() != "foo" || len(c.Packs()) != 1 {
		t.Errorf("Resolve(foo) = %+v, want the undated file", p)
	}
}

// A second release in a month has a letter after its date.
func TestCatalogLetteredDates(t *testing.T) {
	var lib Library
	for _, v := range []string{"2026-09b", "2026-09", "2026-09a"} {
		lib.ZIMs = append(lib.ZIMs, ZIM{Path: "/z/foo_" + v + ".zim"})
	}
	if p, _ := NewCatalog(&lib, nil).Resolve("foo"); p.Primary.URLName() != "foo_2026-09b" {
		t.Errorf("Resolve(foo) = %+v, want 2026-09b", p)
	}
	lib.ZIMs = append(lib.ZIMs, ZIM{Path: "/z/foo_2026-10.zim"})
	c := NewCatalog(&lib, nil)
	if p, _ := c.Resolve("foo"); p.Primary.URLName() != "foo_2026-10" || len(c.Packs()) != 1 {
		t.Errorf("Resolve(foo) = %+v of %d packs, want 2026-10 of 1", p, len(c.Packs()))
	}
}

func TestEnsureLibrary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "library.opds")
	if err := EnsureLibrary(p); err != nil {
		t.Fatal(err)
	}
	lib, err := ReadLibrary(p)
	if err != nil || len(lib.ZIMs) != 0 {
		t.Fatalf("empty library: %v %v", lib, err)
	}
	if err := os.WriteFile(p, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureLibrary(p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "keep" {
		t.Error("EnsureLibrary overwrote an existing library")
	}
}
