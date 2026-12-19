// SPDX-License-Identifier: MIT

package updater

import (
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/abraham/lorehouse/internal/settings"
)

func TestParseCatalog(t *testing.T) {
	f, err := os.Open("testdata/opds-knots.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	base, _ := url.Parse("https://library.kiwix.org/catalog/v2/entries")
	r, err := parseCatalog(f, base, settings.Pack{Name: "wikipedia_en_knots", Flavour: "maxi"})
	if err != nil {
		t.Fatal(err)
	}
	if r.File != "wikipedia_en_knots_maxi_2026-10.zim" || r.Date != "2026-10" || r.Lang != "eng" || r.Length != 14094336 ||
		r.Meta4 != "https://lb.download.kiwix.org/zim/wikipedia/wikipedia_en_knots_maxi_2026-10.zim.meta4" {
		t.Errorf("release = %+v", r)
	}
	_, _ = f.Seek(0, 0)
	if _, err := parseCatalog(f, base, settings.Pack{Name: "wikipedia_en_knots", Flavour: "nopic"}); !errors.Is(err, ErrNotInCatalog) {
		t.Errorf("missing flavour err = %v", err)
	}
}

func TestParseCatalogPicksNewestAndResolvesRelative(t *testing.T) {
	feed := `<feed xmlns="http://www.w3.org/2005/Atom">
	<entry><name>x</name><flavour>mini</flavour><language>fra</language>
	  <link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="/zim/x_mini_2026-01.zim.meta4" length="10"/></entry>
	<entry><name>x</name><flavour>mini</flavour><language>fra</language>
	  <link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="/zim/x_mini_2026-03.zim.meta4" length="30"/></entry>
	<entry><name>x</name><flavour>maxi</flavour><language>fra</language>
	  <link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="/zim/x_maxi_2026-09.zim.meta4" length="90"/></entry>
	</feed>`
	base, _ := url.Parse("https://catalog.example/catalog/v2/entries")
	r, err := parseCatalog(strings.NewReader(feed), base, settings.Pack{Name: "x", Flavour: "mini"})
	if err != nil || r.File != "x_mini_2026-03.zim" || r.Meta4 != "https://catalog.example/zim/x_mini_2026-03.zim.meta4" {
		t.Errorf("release = %+v, %v", r, err)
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
