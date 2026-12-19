// SPDX-License-Identifier: MIT

package titleindex

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blevesearch/vellum"

	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

func entries() []zimtest.Entry {
	es := []zimtest.Entry{
		{Path: "The_Beatles", Title: "The Beatles"},
		{Path: "Beatles", Redirect: "The_Beatles"},
		{Path: "Fab_Four", Title: "Fab Four", Redirect: "The_Beatles"},
		{Path: "The_Beach_Boys", Title: "The Beach Boys"},
		{Path: "Bowline", Title: "Bowline"},
		{Path: "Bowline_on_a_bight", Title: "Bowline on a bight"},
		{Path: "Bow_(ship)", Title: "Bow (ship)"},
		{Path: "Café_Society", Title: "Café Society"},
		{Path: "Cafe_society", Title: "Cafe society", Redirect: "Café_Society"},
		{Path: "Reef_knot", Title: "Reef knot"},
		{Path: "Albert_Einstein", Title: "Albert Einstein"},
		{Path: "Long", Title: longTitle},
		{Path: "Square_knot", Title: "Square knot", Redirect: "Reef_knot"},
		{Path: "Square", Redirect: "Square_knot"}, // a chain
		{Path: "logo.png", MIME: "image/png"},
		{Path: "Logo", Redirect: "logo.png"}, // to an image: not indexed
		{Namespace: 'M', Path: "Title", MIME: "text/plain"},
	}
	// Popularity: Bowline gets more redirects than Bowline on a bight.
	for i := range 3 {
		es = append(es, zimtest.Entry{Path: fmt.Sprintf("Bowline_knot_%d", i), Title: fmt.Sprintf("Bwl %d", i), Redirect: "Bowline"})
	}
	return es
}

const longTitle = "Knots and splices of the merchant navy in the age of sail, volume two"

func build(t *testing.T, es []zimtest.Entry, o BuildOptions) *Index {
	t.Helper()
	dir := t.TempDir()
	zp, ip := filepath.Join(dir, "t.zim"), filepath.Join(dir, "t.titles")
	zimtest.Write(t, zp, es, zimtest.Options{UUID: [16]byte{1}})
	if _, err := Build(t.Context(), zp, ip, o); err != nil {
		t.Fatal(err)
	}
	x, err := Open(ip, zp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Close() })
	return x
}

func titles(ss []Suggestion) []string {
	var out []string
	for _, s := range ss {
		t := s.Title
		if s.RedirectFrom != "" {
			t = s.RedirectFrom + "->" + t
		}
		if s.Fuzzy {
			t += "~"
		}
		out = append(out, t)
	}
	return out
}

func TestSuggest(t *testing.T) {
	for name, o := range map[string]BuildOptions{"in memory": {}, "spilled sort": {ChunkBytes: 100}} {
		t.Run(name, func(t *testing.T) {
			x := build(t, entries(), o)
			for _, tc := range []struct {
				q    string
				want []string
			}{
				// Prefix table (≤ 3 runes), by rank: Bowline has 3 redirects.
				{"bow", []string{"Bowline", "Bow (ship)", "Bowline on a bight"}},
				// Articles outrank redirects to equally popular ones; each article once.
				{"b", []string{"Bowline", "Beatles->The Beatles", "Bow (ship)", "Bowline on a bight"}},
				// Fewer exact matches than asked for: typo matches fill up.
				{"bowl", []string{"Bowline", "Bowline on a bight", "Bow (ship)~"}},
				// Each article once, through the best key.
				{"beatles", []string{"Beatles->The Beatles"}},
				{"the bea", []string{"The Beatles", "The Beach Boys"}},
				{"fab", []string{"Fab Four->The Beatles"}},
				// Diacritics, case and punctuation don't matter.
				{"CAFE soc", []string{"Café Society"}},
				{"bow ship", []string{"Bow (ship)"}},
				// Redirect chains resolve to the article.
				{"square", []string{"Square->Reef knot"}},
				// Typos: one edit up to 7 runes, a transposition counts as one.
				{"bowlnie", []string{"Bowline~", "Bowline on a bight~"}},
				{"teh beatles", []string{"The Beatles~"}}, //nolint:misspell // a deliberate typo
				{"reef knto", []string{"Reef knot~"}},
				{"albert einstien", []string{"Albert Einstein~"}}, // transposition, 15 runes
				{"alber einst", []string{"Albert Einstein~"}},     // a missing letter inside a prefix
				// 5 runes allow one edit only: "bxwlx" is two away from "bowli".
				{"bxwlx", nil},
				// Over 48 bytes: exact prefixes still match, typos don't (no fuzzy matching).
				{longTitle[:60], []string{longTitle}},
				{strings.Replace(longTitle[:60], "merchant", "merhcant", 1), nil}, //nolint:misspell // a deliberate typo
				{"zzzz", nil},
				{"  ", nil},
				{"logo", nil}, // only a redirect to an image
			} {
				got, err := x.Suggest(tc.q, 10)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(titles(got), tc.want) {
					t.Errorf("Suggest(%q) = %q, want %q", tc.q, titles(got), tc.want)
				}
			}
			if got, _ := x.Suggest("bow", 1); len(got) != 1 {
				t.Errorf("limit 1 returned %d", len(got))
			}
		})
	}
}

func TestIndexMustMatchItsZIM(t *testing.T) {
	dir := t.TempDir()
	zp, other, ip := filepath.Join(dir, "a.zim"), filepath.Join(dir, "b.zim"), filepath.Join(dir, "a.titles")
	zimtest.Write(t, zp, entries(), zimtest.Options{UUID: [16]byte{1}})
	zimtest.Write(t, other, entries(), zimtest.Options{UUID: [16]byte{2}})
	if _, err := Build(t.Context(), zp, ip, BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := Check(ip, zp); err != nil {
		t.Errorf("own ZIM: %v", err)
	}
	if err := Check(ip, other); !errors.Is(err, ErrFormat) {
		t.Errorf("other ZIM: %v, want ErrFormat", err)
	}
	x, err := Open(ip, zp)
	if err != nil {
		t.Fatal(err)
	}
	_ = x.Close()
	if _, err := x.Suggest("bow", 5); !errors.Is(err, ErrClosed) {
		t.Errorf("after close: %v", err)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Café_Society (film)":    "cafe society film",
		"  Straße  ":             "strasse",
		"Ｆｕｌｌｗｉｄｔｈ":              "fullwidth",
		"C++":                    "c",
		"東京":                     "東京",
		strings.Repeat("a", 300): strings.Repeat("a", maxKeyBytes),
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRealZIM indexes the knots ZIM that scripts/smoke.sh downloads, if present.
func TestRealZIM(t *testing.T) {
	zp := "../../.cache/zim/wikipedia_en_knots_maxi_2026-10.zim"
	ip := filepath.Join(t.TempDir(), "k.titles")
	st, err := Build(t.Context(), zp, ip, BuildOptions{})
	if err != nil {
		t.Skip("no cached knots ZIM:", err)
	}
	t.Logf("%+v", st)
	x, err := Open(ip, zp)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = x.Close() }()
	for _, q := range []string{"s", "sh", "bowl", "bowlnie", "reef", "sheet bend"} {
		got, err := x.Suggest(q, 5)
		if err != nil || len(got) == 0 {
			t.Errorf("Suggest(%q) = %v, %v", q, titles(got), err)
		}
		t.Logf("%q -> %q", q, titles(got))
	}
}

// vellum's BuildDfa ignores its distance argument, so each distance needs its
// own builder: a distance-1 automaton must not accept distance-2 prefixes.
func TestFuzzyDistanceIsExact(t *testing.T) {
	for _, tc := range []struct {
		q, key string
		d      uint8
		want   bool
	}{
		{"bxwlx", "bowline", 1, false},
		{"bxwlx", "bowline", 2, true},
		{"bowlx", "bowline", 1, true},
		{"bwolin", "bowline", 1, true}, // transposition
		{"bxxlxne", "bowline", 2, false},
	} {
		a, err := newPrefixAutomaton(tc.q, tc.d)
		if err != nil {
			t.Fatal(err)
		}
		if got := vellum.AutomatonContains(a, []byte(tc.key)); got != tc.want {
			t.Errorf("distance %d: %q matches %q = %v, want %v", tc.d, tc.q, tc.key, got, tc.want)
		}
	}
	if fuzzyDistance(3) != 0 || fuzzyDistance(4) != 1 || fuzzyDistance(7) != 1 || fuzzyDistance(8) != 2 {
		t.Error("fuzzyDistance thresholds changed")
	}
}

func TestScanBudgetCapsBroadQueries(t *testing.T) {
	var es []zimtest.Entry
	for i := range 50 {
		es = append(es, zimtest.Entry{Path: fmt.Sprintf("Item_%02d", i), Title: fmt.Sprintf("Item %02d", i)})
	}
	for i := range 3 { // the last key alphabetically is the most popular
		es = append(es, zimtest.Entry{Path: fmt.Sprintf("Other_%d", i), Title: fmt.Sprintf("Other %d", i), Redirect: "Item_49"})
	}
	x := build(t, es, BuildOptions{})
	if got, _ := x.Suggest("item", 1); len(got) != 1 || got[0].Title != "Item 49" {
		t.Fatalf("full scan = %q", titles(got))
	}
	defer func(n int) { scanBudget = n }(scanBudget)
	scanBudget = 10
	got, _ := x.Suggest("item", 1)
	if len(got) != 1 || got[0].Title != "Item 00" {
		t.Errorf("budget of 10 keys = %q, want the best of the first 10", titles(got))
	}
}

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
