// SPDX-License-Identifier: MIT

// Package kiwix supervises kiwix-serve, manages library.opds through
// kiwix-manage, and proxies the allowlisted part of kiwix-serve's URL space.
package kiwix

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// ZIM is one installed version of a pack: an entry of library.opds.
type ZIM struct {
	ID       string // UUID, as kiwix-manage takes it
	Path     string // absolute
	Name     string // ZIM "Name" metadata, e.g. wikipedia_en_knots (not the URL name)
	Title    string
	Flavour  string
	Language string
	Date     string // YYYY-MM-DD

	Description  string
	Creator      string
	Publisher    string
	Tags         string
	ArticleCount int64
	MediaCount   int64
	SizeBytes    int64
}

// URLName is the name kiwix-serve uses for the ZIM in URLs: the file name without
// its .zim extension, in lower case without accents, with spaces as "_" and "+"
// as "plus". Under any other name, kiwix-serve answers 404.
func (z ZIM) URLName() string {
	n := z.File()
	n = strings.ToLower(zimExt.ReplaceAllString(n, ""))
	unaccent := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.M)), norm.NFC)
	if s, _, err := transform.String(unaccent, n); err == nil {
		n = s
	}
	n = strings.ReplaceAll(n, " ", "_")
	return strings.ReplaceAll(n, "+", "plus")
}

// File is the ZIM's file name, which pins and the admin API identify it by.
func (z ZIM) File() string { return filepath.Base(z.Path) }

// Pack is the name of the pack the ZIM is a version of.
func (z ZIM) Pack() string { return PackName(z.URLName()) }

var (
	zimExt    = regexp.MustCompile(`\.zim[a-z]*$`)
	datedName = regexp.MustCompile(`^(.+)_(\d{4}-\d{2}[a-z]?)$`)
)

// SplitDated splits a version's name, "wikipedia_en_all_maxi_2026-08", into its
// pack, "wikipedia_en_all_maxi", and date, "2026-08". Kiwix adds a letter to the
// date, "2026-08a", when it releases a pack again in the same month.
func SplitDated(urlName string) (pack, date string, ok bool) {
	m := datedName.FindStringSubmatch(urlName)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// PackName is the pack a version belongs to. A ZIM without a date in its
// name belongs to the pack of that name.
func PackName(urlName string) string {
	if pack, _, ok := SplitDated(urlName); ok {
		return pack
	}
	return urlName
}

type Library struct {
	ZIMs []ZIM
}

// libraryFeed is library.opds, the OPDS feed kiwix-manage writes. Naming the
// root element makes any other format, such as the library.xml of kiwix-tools
// before 4.0, an error instead of an empty library.
type libraryFeed struct {
	XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
	Entries []struct {
		ID           string `xml:"id"` // urn:uuid:…
		Title        string `xml:"title"`
		Updated      string `xml:"updated"`
		Summary      string `xml:"summary"`
		Language     string `xml:"language"`
		Name         string `xml:"name"`
		Flavour      string `xml:"flavour"`
		Tags         string `xml:"tags"`
		ArticleCount int64  `xml:"articleCount"`
		MediaCount   int64  `xml:"mediaCount"`
		Creator      string `xml:"author>name"`
		Publisher    string `xml:"publisher>name"`
		Links        []struct {
			Type   string `xml:"type,attr"`
			Href   string `xml:"href,attr"` // a file path, not a URL: relative to the library file's directory, or absolute
			Length int64  `xml:"length,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

// ReadLibrary parses library.opds and makes every ZIM path absolute.
func ReadLibrary(path string) (*Library, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var feed libraryFeed
	if err := xml.Unmarshal(b, &feed); err != nil {
		return nil, fmt.Errorf("kiwix: parse %s: %w", path, err)
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	lib := &Library{}
	for _, e := range feed.Entries {
		date, _, _ := strings.Cut(e.Updated, "T")
		z := ZIM{
			ID: strings.TrimPrefix(e.ID, "urn:uuid:"), Name: e.Name, Title: e.Title, Flavour: e.Flavour,
			Language: e.Language, Date: date, Description: e.Summary, Creator: e.Creator, Publisher: e.Publisher,
			Tags: e.Tags, ArticleCount: e.ArticleCount, MediaCount: e.MediaCount,
		}
		for _, l := range e.Links {
			if l.Type == "application/x-zim" {
				z.Path, z.SizeBytes = l.Href, l.Length
				break
			}
		}
		if z.Path == "" {
			return nil, fmt.Errorf("kiwix: parse %s: %s has no ZIM file", path, e.ID)
		}
		if !filepath.IsAbs(z.Path) {
			z.Path = filepath.Join(dir, z.Path)
		}
		lib.ZIMs = append(lib.ZIMs, z)
	}
	return lib, nil
}

const emptyLibrary = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
</feed>
`

// EnsureLibrary creates an empty library.opds if none exists; kiwix-serve
// refuses to start without one.
func EnsureLibrary(path string) error {
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(emptyLibrary), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Pack is a line of ZIMs, such as wikipedia_en_knots_maxi, that gets a new
// version every so often. Users only see its primary edition.
type Pack struct {
	Name    string // undated, e.g. wikipedia_en_knots_maxi
	Primary ZIM    // the pinned version, or else the latest
}

// Catalog knows the installed packs and which version of each is primary.
// kiwix-serve's own -z aliases pick an arbitrary version when several share a
// name, so Lorehouse resolves pack names itself.
type Catalog struct {
	zims   []ZIM             // sorted by URL name
	packs  []Pack            // sorted by name
	byName map[string]Pack   // by pack name
	latest map[string]string // pack name -> the latest version's URL name
}

// NewCatalog indexes a library. pins holds the file names of pinned ZIMs; if
// several versions of a pack are pinned, the newest of them is primary.
func NewCatalog(lib *Library, pins map[string]bool) *Catalog {
	c := &Catalog{byName: map[string]Pack{}, latest: map[string]string{}}
	if lib == nil {
		return c
	}
	c.zims = slices.Clone(lib.ZIMs)
	slices.SortFunc(c.zims, func(a, b ZIM) int { return strings.Compare(a.URLName(), b.URLName()) })
	latest, pinned := map[string]ZIM{}, map[string]ZIM{}
	keepNewest := func(m map[string]ZIM, z ZIM) {
		if cur, ok := m[z.Pack()]; !ok || newer(z, cur) {
			m[z.Pack()] = z
		}
	}
	for _, z := range c.zims {
		keepNewest(latest, z)
		if pins[z.File()] {
			keepNewest(pinned, z)
		}
	}
	for name, z := range latest {
		c.latest[name] = z.URLName()
		if p, ok := pinned[name]; ok {
			z = p
		}
		c.byName[name] = Pack{Name: name, Primary: z}
	}
	c.packs = slices.SortedFunc(maps.Values(c.byName), func(a, b Pack) int { return strings.Compare(a.Name, b.Name) })
	return c
}

// newer compares two versions of one pack. One without a date in its name
// was put there by hand, and counts as the newest.
func newer(a, b ZIM) bool {
	_, da, okA := SplitDated(a.URLName())
	_, db, okB := SplitDated(b.URLName())
	if !okA || !okB {
		return !okA && okB
	}
	return da > db
}

// Resolve finds a pack by its name, or by the dated name of its primary
// edition. Its other versions aren't found: users never see them.
func (c *Catalog) Resolve(name string) (Pack, bool) {
	if c == nil {
		return Pack{}, false
	}
	if p, ok := c.byName[name]; ok {
		return p, true
	}
	if p, ok := c.byName[PackName(name)]; ok && p.Primary.URLName() == name {
		return p, true
	}
	return Pack{}, false
}

// Packs returns every installed pack, sorted by name.
func (c *Catalog) Packs() []Pack {
	if c == nil {
		return nil
	}
	return c.packs
}

// ZIMs returns every installed version of every pack, sorted by URL name.
func (c *Catalog) ZIMs() []ZIM {
	if c == nil {
		return nil
	}
	return c.zims
}

// IsLatest reports whether z is the newest installed version of its pack.
func (c *Catalog) IsLatest(z ZIM) bool { return c != nil && c.latest[z.Pack()] == z.URLName() }

// IsPrimary reports whether z is the version of its pack that users see.
func (c *Catalog) IsPrimary(z ZIM) bool {
	return c != nil && c.byName[z.Pack()].Primary.URLName() == z.URLName()
}
