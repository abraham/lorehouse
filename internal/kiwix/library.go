// SPDX-License-Identifier: MIT

// Package kiwix supervises kiwix-serve, manages library.xml through
// kiwix-manage, and proxies the allowlisted part of kiwix-serve's URL space.
package kiwix

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Collection is one <book> entry of library.xml, as written by kiwix-manage.
type Collection struct {
	ID       string `xml:"id,attr"`
	Path     string `xml:"path,attr"` // relative to the library file's directory, or absolute
	Name     string `xml:"name,attr"` // ZIM "Name" metadata, e.g. wikipedia_en_knots (not the URL name)
	Title    string `xml:"title,attr"`
	Flavour  string `xml:"flavour,attr"`
	Language string `xml:"language,attr"`
	Date     string `xml:"date,attr"`

	Description  string `xml:"description,attr"`
	Creator      string `xml:"creator,attr"`
	Publisher    string `xml:"publisher,attr"`
	Tags         string `xml:"tags,attr"`
	ArticleCount int64  `xml:"articleCount,attr"`
	MediaCount   int64  `xml:"mediaCount,attr"`
	SizeKB       int64  `xml:"size,attr"` // kiwix-manage writes the file size in KiB
}

// URLName is the collection name kiwix-serve uses in URLs: the file name without
// its .zim extension, with spaces as "_" and "+" as "plus" (libkiwix's
// getHumanReadableIdFromPath; its accent stripping is not reproduced, as
// downloaded ZIM file names are ASCII).
func (b Collection) URLName() string {
	n := filepath.Base(b.Path)
	n = zimExt.ReplaceAllString(n, "")
	n = strings.ReplaceAll(n, " ", "_")
	return strings.ReplaceAll(n, "+", "plus")
}

var (
	zimExt    = regexp.MustCompile(`\.zim[a-z]*$`)
	datedName = regexp.MustCompile(`^(.+)_(\d{4}-\d{2})$`)
)

// SplitDated splits "wikipedia_en_all_maxi_2026-08" into the undated alias
// "wikipedia_en_all_maxi" and "2026-08".
func SplitDated(urlName string) (alias, date string, ok bool) {
	m := datedName.FindStringSubmatch(urlName)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

type Library struct {
	Version     string       `xml:"version,attr"`
	Collections []Collection `xml:"book"`
}

// ReadLibrary parses library.xml and makes every collection path absolute.
func ReadLibrary(path string) (*Library, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var lib Library
	if err := xml.Unmarshal(b, &lib); err != nil {
		return nil, fmt.Errorf("kiwix: parse %s: %w", path, err)
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	for i, bk := range lib.Collections {
		if !filepath.IsAbs(bk.Path) {
			lib.Collections[i].Path = filepath.Join(dir, bk.Path)
		}
	}
	return &lib, nil
}

// EnsureLibrary creates an empty library.xml if none exists; kiwix-serve
// refuses to start without one.
func EnsureLibrary(path string) error {
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte("<library version=\"20110515\">\n</library>\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Catalog answers name lookups for the proxy. kiwix-serve's own -z aliases
// pick an arbitrary version when several share a name, so Lorehouse resolves
// undated names to the newest dated version itself.
type Catalog struct {
	dated       map[string]Collection // URL name -> collection
	aliases     map[string]string     // undated alias -> newest dated URL name
	collections []Collection          // sorted by URL name
}

func NewCatalog(lib *Library) *Catalog {
	c := &Catalog{dated: map[string]Collection{}, aliases: map[string]string{}}
	newest := map[string]string{}
	if lib == nil {
		return c
	}
	c.collections = slices.Clone(lib.Collections)
	slices.SortFunc(c.collections, func(a, b Collection) int { return strings.Compare(a.URLName(), b.URLName()) })
	for _, b := range lib.Collections {
		n := b.URLName()
		c.dated[n] = b
		if alias, date, ok := SplitDated(n); ok && date > newest[alias] {
			newest[alias] = date
			c.aliases[alias] = n
		}
	}
	for alias := range c.aliases {
		if _, clash := c.dated[alias]; clash {
			// A collection file without a date suffix owns the name; never shadow it.
			delete(c.aliases, alias)
		}
	}
	return c
}

// Resolve maps a URL collection name to the name kiwix-serve knows. isAlias reports
// that name was undated and resolved to its newest version.
func (c *Catalog) Resolve(name string) (urlName string, isAlias, ok bool) {
	if c == nil {
		return "", false, false
	}
	if _, ok := c.dated[name]; ok {
		return name, false, true
	}
	if n, ok := c.aliases[name]; ok {
		return n, true, true
	}
	return "", false, false
}

// Collection returns the collection with a URL name, dated or not (no alias resolution).
func (c *Catalog) Collection(urlName string) (Collection, bool) {
	if c == nil {
		return Collection{}, false
	}
	b, ok := c.dated[urlName]
	return b, ok
}

// Collections returns every collection, sorted by URL name.
func (c *Catalog) Collections() []Collection {
	if c == nil {
		return nil
	}
	return c.collections
}

// Alias returns the undated alias that resolves to a collection, or "" when the
// collection isn't the newest of its name or has no date.
func (c *Catalog) Alias(urlName string) string {
	if alias, _, ok := SplitDated(urlName); ok && c != nil && c.aliases[alias] == urlName {
		return alias
	}
	return ""
}

// Current returns the newest version of every pack plus collections without a
// date, each under the name clients should use: the alias when there is one.
func (c *Catalog) Current() []NamedCollection {
	var out []NamedCollection
	for _, b := range c.Collections() {
		n := b.URLName()
		if alias := c.Alias(n); alias != "" {
			out = append(out, NamedCollection{Name: alias, Collection: b})
		} else if _, _, dated := SplitDated(n); !dated {
			out = append(out, NamedCollection{Name: n, Collection: b})
		}
	}
	return out
}

// NamedCollection is a collection and the name a client used for it.
type NamedCollection struct {
	Name       string
	Collection Collection
}

func (c *Catalog) Len() int {
	if c == nil {
		return 0
	}
	return len(c.dated)
}
