// SPDX-License-Identifier: MIT

package updater

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/opds"
)

// versionKey orders books of one pack: the date in the file name, falling back to library.xml's date.
func versionKey(b kiwix.Book) string {
	if _, date, ok := kiwix.SplitDated(b.URLName()); ok {
		return date
	}
	return b.Date
}

// packBooks returns the library's books for rel's pack: same name, flavour and language.
func packBooks(lib *kiwix.Library, rel opds.Release) []kiwix.Book {
	var out []kiwix.Book
	for _, b := range lib.Books {
		if b.Name == rel.Name && b.Flavour == rel.Flavour && b.Language == rel.Lang {
			out = append(out, b)
		}
	}
	return out
}

// planPrune returns the books to remove: all but the newest keep versions,
// never the newest one, and never a pinned file.
func planPrune(books []kiwix.Book, keep int, pins map[string]bool) []kiwix.Book {
	sorted := slices.Clone(books)
	slices.SortStableFunc(sorted, func(a, b kiwix.Book) int { return strings.Compare(versionKey(b), versionKey(a)) })
	var out []kiwix.Book
	for i, b := range sorted {
		if i == 0 || i < keep || pins[filepath.Base(b.Path)] {
			continue
		}
		out = append(out, b)
	}
	return out
}
