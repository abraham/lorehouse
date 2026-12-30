// SPDX-License-Identifier: MIT

package kiwix

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadLibrary(t *testing.T) {
	lib, err := ReadLibrary("testdata/library.xml")
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs("testdata/zim/wikipedia_en_knots_maxi_2026-07.zim")
	if len(lib.ZIMs) != 3 || lib.ZIMs[0].Path != abs || lib.ZIMs[2].Path != "/srv/other/stackexchange_en_cooking.zim" {
		t.Fatalf("paths not resolved against the library directory: %+v", lib.ZIMs)
	}
	if lib.ZIMs[0].Name != "wikipedia_en_knots" || lib.ZIMs[0].Date != "2026-07-20" || lib.ZIMs[0].Flavour != "maxi" {
		t.Errorf("attributes: %+v", lib.ZIMs[0])
	}
}

func TestURLName(t *testing.T) {
	for path, want := range map[string]string{
		"/data/zim/wikipedia_en_all_maxi_2026-08.zim": "wikipedia_en_all_maxi_2026-08",
		"zim/my pack+extra.zimaa":                     "my_packplusextra",
	} {
		if got := (ZIM{Path: path}).URLName(); got != want {
			t.Errorf("URLName(%q) = %q, want %q", path, got, want)
		}
	}
}

// Users reach a pack by its name or its primary edition's: the latest version
// unless another is pinned.
func TestCatalogPrimaryEdition(t *testing.T) {
	lib, err := ReadLibrary("testdata/library.xml")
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
	p := filepath.Join(t.TempDir(), "library.xml")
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
