// SPDX-License-Identifier: MIT

package opds

import (
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestParseCatalog(t *testing.T) {
	f, err := os.Open("testdata/opds-knots.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	base, _ := url.Parse("https://library.kiwix.org/catalog/v2/entries")
	r, err := parseCatalog(f, base, "wikipedia_en_knots", "maxi")
	if err != nil {
		t.Fatal(err)
	}
	if r.File != "wikipedia_en_knots_maxi_2026-10.zim" || r.Date != "2026-10" || r.Lang != "eng" || r.Length != 14093352 ||
		r.Meta4 != "https://lb.download.kiwix.org/zim/wikipedia/wikipedia_en_knots_maxi_2026-10.zim.meta4" {
		t.Errorf("release = %+v", r)
	}
	_, _ = f.Seek(0, 0)
	if _, err := parseCatalog(f, base, "wikipedia_en_knots", "nopic"); !errors.Is(err, ErrNotInCatalog) {
		t.Errorf("missing flavour err = %v", err)
	}
}

// Links to the ZIM and to its metalink both count.
func TestParseCatalogPicksNewestAndResolvesRelative(t *testing.T) {
	feed := `<feed xmlns="http://www.w3.org/2005/Atom">
	<entry><name>x</name><flavour>mini</flavour><language>fra</language>
	  <link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="/zim/x_mini_2026-01.zim.meta4" length="10"/></entry>
	<entry><name>x</name><flavour>mini</flavour><language>fra</language>
	  <link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="/zim/x_mini_2026-03.zim" length="30"/></entry>
	<entry><name>x</name><flavour>maxi</flavour><language>fra</language>
	  <link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="/zim/x_maxi_2026-09.zim.meta4" length="90"/></entry>
	</feed>`
	base, _ := url.Parse("https://catalog.example/catalog/v2/entries")
	r, err := parseCatalog(strings.NewReader(feed), base, "x", "mini")
	if err != nil || r.File != "x_mini_2026-03.zim" || r.Meta4 != "https://catalog.example/zim/x_mini_2026-03.zim.meta4" {
		t.Errorf("release = %+v, %v", r, err)
	}
}

// The metalink carries the checksum, so it and the catalog must come over
// https; plain http is allowed only on loopback.
func TestPlainHTTPCatalogAndMeta4AreRefused(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://library.kiwix.org/catalog/v2/entries": true,
		"http://127.0.0.1:8080/catalog":                true,
		"http://[::1]/catalog":                         true,
		"http://localhost/catalog":                     true,
		"http://library.kiwix.org/catalog/v2/entries":  false,
		"http://127.0.0.1.evil.example/catalog":        false,
		"ftp://library.kiwix.org/catalog":              false,
		"https:///catalog":                             false,
	} {
		u, _ := url.Parse(raw)
		if got := Secure(u); got != want {
			t.Errorf("Secure(%q) = %v, want %v", raw, got, want)
		}
	}
	feed := `<feed xmlns="http://www.w3.org/2005/Atom"><entry><name>x</name><flavour>mini</flavour>
	  <link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="http://mirror.example/x_mini_2026-03.zim"/></entry></feed>`
	base, _ := url.Parse("https://catalog.example/catalog/v2/entries")
	if _, err := parseCatalog(strings.NewReader(feed), base, "x", "mini"); !errors.Is(err, ErrNoDownload) {
		t.Errorf("http link: err = %v, want ErrNoDownload", err)
	}
	if _, err := FetchRelease(t.Context(), http.DefaultClient, "http://catalog.example/entries", "x", "mini"); err == nil {
		t.Error("an http catalog must be refused before any request")
	}
	if _, err := FetchMeta4(t.Context(), http.DefaultClient, "http://mirror.example/x.zim.meta4"); err == nil {
		t.Error("an http metalink must be refused before any request")
	}
}

func TestParseMeta4(t *testing.T) {
	f, err := os.Open("testdata/knots.meta4")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	m, err := parseMeta4(f)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "wikipedia_en_knots_maxi_2026-10.zim" || m.Size != 14093352 ||
		hex.EncodeToString(m.SHA256) != "29a3ffa52a725d0ef9dd5359d27b864ec8454c61430c0bfb15fd1929f4b73390" {
		t.Errorf("meta4 = %+v", m)
	}
	if len(m.Mirrors) != 6 || !strings.HasPrefix(m.Mirrors[0], "https://wi.mirror.driftle.ss/") || !strings.HasPrefix(m.Mirrors[5], "https://mirrors.dotsrc.org/") {
		t.Errorf("mirrors (publisher URL must be excluded, priority order kept) = %v", m.Mirrors)
	}
	for name, doc := range map[string]string{
		"no hash":      `<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="a.zim"><size>1</size><url>https://m/a.zim</url></file></metalink>`,
		"path in name": `<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="../a.zim"><size>1</size><hash type="sha-256">` + strings.Repeat("ab", 32) + `</hash><url>https://m/a.zim</url></file></metalink>`,
		"no mirrors":   `<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="a.zim"><size>1</size><hash type="sha-256">` + strings.Repeat("ab", 32) + `</hash></file></metalink>`,
	} {
		if _, err := parseMeta4(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
