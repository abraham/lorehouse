// SPDX-License-Identifier: MIT

package updater

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/opds"
)

// versionKey orders collections of one pack: the date in the file name, falling back to library.xml's date.
func versionKey(b kiwix.Collection) string {
	if _, date, ok := kiwix.SplitDated(b.URLName()); ok {
		return date
	}
	return b.Date
}

// packCollections returns the library's collections for rel's pack: same name, flavour and language.
func packCollections(lib *kiwix.Library, rel opds.Release) []kiwix.Collection {
	var out []kiwix.Collection
	for _, b := range lib.Collections {
		if b.Name == rel.Name && b.Flavour == rel.Flavour && b.Language == rel.Lang {
			out = append(out, b)
		}
	}
	return out
}

// planPrune returns the collections to remove: all but the newest keep versions,
// never the newest one, and never a pinned file.
func planPrune(collections []kiwix.Collection, keep int, pins map[string]bool) []kiwix.Collection {
	sorted := slices.Clone(collections)
	slices.SortStableFunc(sorted, func(a, b kiwix.Collection) int { return strings.Compare(versionKey(b), versionKey(a)) })
	var out []kiwix.Collection
	for i, b := range sorted {
		if i == 0 || i < keep || pins[filepath.Base(b.Path)] {
			continue
		}
		out = append(out, b)
	}
	return out
}
