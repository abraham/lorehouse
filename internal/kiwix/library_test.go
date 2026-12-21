// SPDX-License-Identifier: MIT

package kiwix

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadLibrary(t *testing.T) {
	lib, err := ReadLibrary("testdata/library.xml")
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs("testdata/zim/wikipedia_en_knots_maxi_2026-07.zim")
	if len(lib.Collections) != 3 || lib.Collections[0].Path != abs || lib.Collections[2].Path != "/srv/other/stackexchange_en_cooking.zim" {
		t.Fatalf("paths not resolved against the library directory: %+v", lib.Collections)
	}
	if lib.Collections[0].Name != "wikipedia_en_knots" || lib.Collections[0].Date != "2026-07-20" || lib.Collections[0].Flavour != "maxi" {
		t.Errorf("attributes: %+v", lib.Collections[0])
	}
}

func TestURLName(t *testing.T) {
	for path, want := range map[string]string{
		"/data/zim/wikipedia_en_all_maxi_2026-08.zim": "wikipedia_en_all_maxi_2026-08",
		"zim/my collection+extra.zimaa":               "my_collectionplusextra",
	} {
		if got := (Collection{Path: path}).URLName(); got != want {
			t.Errorf("URLName(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestCatalogResolve(t *testing.T) {
	lib, err := ReadLibrary("testdata/library.xml")
	if err != nil {
		t.Fatal(err)
	}
	c := NewCatalog(lib)
	for _, tc := range []struct {
		in, want      string
		alias, wantOK bool
	}{
		{"wikipedia_en_knots_maxi", "wikipedia_en_knots_maxi_2026-10", true, true},
		{"wikipedia_en_knots_maxi_2026-07", "wikipedia_en_knots_maxi_2026-07", false, true},
		{"stackexchange_en_cooking", "stackexchange_en_cooking", false, true},
		{"wikipedia_en_knots_maxi_2026-01", "", false, false},
		{"nope", "", false, false},
	} {
		got, alias, ok := c.Resolve(tc.in)
		if got != tc.want || alias != tc.alias || ok != tc.wantOK {
			t.Errorf("Resolve(%q) = %q, %v, %v; want %q, %v, %v", tc.in, got, alias, ok, tc.want, tc.alias, tc.wantOK)
		}
	}
	if (*Catalog)(nil).Len() != 0 {
		t.Error("nil catalog")
	}
}

func TestCatalogUndatedFileOwnsName(t *testing.T) {
	c := NewCatalog(&Library{Collections: []Collection{{Path: "/z/foo.zim"}, {Path: "/z/foo_2026-01.zim"}}})
	if got, alias, _ := c.Resolve("foo"); got != "foo" || alias {
		t.Errorf("Resolve(foo) = %q alias=%v, want the undated file itself", got, alias)
	}
}

func TestEnsureLibrary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "library.xml")
	if err := EnsureLibrary(p); err != nil {
		t.Fatal(err)
	}
	lib, err := ReadLibrary(p)
	if err != nil || len(lib.Collections) != 0 {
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
