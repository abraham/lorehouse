// SPDX-License-Identifier: MIT

// Package opds reads the Kiwix online library (library.kiwix.org): its OPDS
// catalog feeds, for the newest release of a pack and for browsing, and the
// Metalink files that list a release's size, checksum and mirrors.
package opds

import (
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/kiwix"
)

// Release is the newest catalog entry for a pack (a name and flavour).
type Release struct {
	Name    string // wikipedia_en_all
	Flavour string // maxi
	Lang    string // ISO 639-3, as in the catalog and library.opds
	File    string // wikipedia_en_all_maxi_2026-08.zim
	Date    string // 2026-08, from the file name
	Meta4   string // URL of the metalink
	Length  int64  // approximate size from the catalog, for the space check
}

// ErrNotInCatalog means the catalog has no entry for the pack's name and flavour.
var ErrNotInCatalog = errors.New("not in the catalog")

// ErrNoDownload means the catalog has the pack, but no link to it that can be used.
var ErrNoDownload = errors.New("in the catalog, but without a download link Lorehouse can use")

// Secure reports whether u may serve the catalog or a metalink: https, or
// http only to a loopback host (for tests and local mirrors). The metalink
// carries the checksum the download is verified against, so if it or the
// catalog pointing at it came over plain http, an attacker on the network
// path could swap the file along with its checksum. Mirrors may be http.
func Secure(u *url.URL) bool {
	switch u.Scheme {
	case "https":
		return u.Host != ""
	case "http":
		h := u.Hostname()
		ip, err := netip.ParseAddr(h)
		return h == "localhost" || (err == nil && ip.IsLoopback())
	}
	return false
}

type opdsFeed struct {
	Entries []struct {
		Name     string `xml:"name"`
		Flavour  string `xml:"flavour"`
		Language string `xml:"language"`
		Links    []struct {
			Rel    string `xml:"rel,attr"`
			Type   string `xml:"type,attr"`
			Href   string `xml:"href,attr"`
			Length int64  `xml:"length,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

// parseCatalog picks the newest entry for name and flavour from an OPDS acquisition feed.
// Entries link to the ZIM or, as Kiwix's did until December 2026, to its
// metalink, which is at the ZIM's URL with .meta4 added.
func parseCatalog(r io.Reader, base *url.URL, name, flavour string) (Release, error) {
	var f opdsFeed
	if err := xml.NewDecoder(r).Decode(&f); err != nil {
		return Release{}, fmt.Errorf("catalog: %w", err)
	}
	var found []Release
	listed := false
	for _, e := range f.Entries {
		if e.Name != name || e.Flavour != flavour {
			continue
		}
		listed = true
		for _, l := range e.Links {
			if l.Type != "application/x-zim" || !strings.HasSuffix(l.Rel, "acquisition/open-access") {
				continue
			}
			u, err := base.Parse(l.Href)
			if err != nil || !Secure(u) {
				continue
			}
			u.Path, u.RawPath = strings.TrimSuffix(u.Path, ".meta4"), ""
			file := path.Base(u.Path)
			stem, isZIM := strings.CutSuffix(file, ".zim")
			_, date, dated := kiwix.SplitDated(stem)
			if !isZIM || !dated {
				continue
			}
			u.Path += ".meta4"
			found = append(found, Release{Name: name, Flavour: flavour, Lang: e.Language, File: file, Date: date, Meta4: u.String(), Length: l.Length})
		}
	}
	switch {
	case !listed:
		return Release{}, ErrNotInCatalog
	case len(found) == 0:
		return Release{}, ErrNoDownload
	}
	return slices.MaxFunc(found, func(a, b Release) int { return strings.Compare(a.Date, b.Date) }), nil
}

// FetchRelease asks the catalog for the newest release of name and flavour.
func FetchRelease(ctx context.Context, client *http.Client, catalog, name, flavour string) (Release, error) {
	base, err := url.Parse(catalog)
	if err != nil {
		return Release{}, err
	}
	if !Secure(base) {
		return Release{}, fmt.Errorf("catalog: %s must be https", base.Redacted())
	}
	q := base.Query()
	q.Set("name", name)
	q.Set("count", "-1")
	u := *base
	u.RawQuery = q.Encode()
	body, err := get(ctx, client, u.String(), 8<<20)
	if err != nil {
		return Release{}, fmt.Errorf("catalog: %w", err)
	}
	return parseCatalog(strings.NewReader(string(body)), base, name, flavour)
}

// Meta4 is the parts of a metalink (RFC 5854) the downloader needs.
type Meta4 struct {
	Name    string
	Size    int64
	SHA256  []byte
	Mirrors []string // in priority order
}

type meta4URL struct {
	Priority int    `xml:"priority,attr"`
	Value    string `xml:",chardata"`
}

func parseMeta4(r io.Reader) (Meta4, error) {
	var doc struct {
		Files []struct {
			Name   string `xml:"name,attr"`
			Size   int64  `xml:"size"`
			Hashes []struct {
				Type  string `xml:"type,attr"`
				Value string `xml:",chardata"`
			} `xml:"hash"`
			URLs []meta4URL `xml:"url"`
		} `xml:"file"`
	}
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return Meta4{}, fmt.Errorf("meta4: %w", err)
	}
	if len(doc.Files) != 1 {
		return Meta4{}, fmt.Errorf("meta4: want one file, got %d", len(doc.Files))
	}
	f := doc.Files[0]
	m := Meta4{Name: f.Name, Size: f.Size}
	for _, h := range f.Hashes {
		if h.Type == "sha-256" {
			m.SHA256, _ = hex.DecodeString(strings.TrimSpace(h.Value))
		}
	}
	urls := f.URLs
	slices.SortStableFunc(urls, func(a, b meta4URL) int { return a.Priority - b.Priority })
	for _, u := range urls {
		if v := strings.TrimSpace(u.Value); strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://") {
			m.Mirrors = append(m.Mirrors, v)
		}
	}
	switch {
	case m.Name == "" || strings.ContainsAny(m.Name, "/\\") || !strings.HasSuffix(m.Name, ".zim"):
		return m, fmt.Errorf("meta4: bad file name %q", m.Name)
	case m.Size <= 0:
		return m, errors.New("meta4: missing size")
	case len(m.SHA256) != 32:
		return m, errors.New("meta4: missing sha-256")
	case len(m.Mirrors) == 0:
		return m, errors.New("meta4: no mirrors")
	}
	return m, nil
}

// FetchMeta4 reads the metalink at u.
func FetchMeta4(ctx context.Context, client *http.Client, u string) (Meta4, error) {
	if pu, err := url.Parse(u); err != nil || !Secure(pu) {
		return Meta4{}, fmt.Errorf("meta4: %q must be an https URL", u)
	}
	body, err := get(ctx, client, u, 4<<20)
	if err != nil {
		return Meta4{}, fmt.Errorf("meta4: %w", err)
	}
	return parseMeta4(strings.NewReader(string(body)))
}

func get(ctx context.Context, client *http.Client, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}
