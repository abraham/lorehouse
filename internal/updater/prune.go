// SPDX-License-Identifier: MIT

package updater

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/opds"
)

// versionKey orders versions of one pack: the date in the file name, falling back to library.opds's date.
func versionKey(b kiwix.ZIM) string {
	if _, date, ok := kiwix.SplitDated(b.URLName()); ok {
		return date
	}
	return b.Date
}

// packVersions returns the library's versions for rel's pack: same name, flavour and language.
func packVersions(lib *kiwix.Library, rel opds.Release) []kiwix.ZIM {
	var out []kiwix.ZIM
	for _, b := range lib.ZIMs {
		if b.Name == rel.Name && b.Flavour == rel.Flavour && b.Language == rel.Lang {
			out = append(out, b)
		}
	}
	return out
}

// planPrune returns the versions to remove: all but the newest keep versions,
// never the newest one, and never a pinned file.
func planPrune(versions []kiwix.ZIM, keep int, pins map[string]bool) []kiwix.ZIM {
	sorted := slices.Clone(versions)
	slices.SortStableFunc(sorted, func(a, b kiwix.ZIM) int { return strings.Compare(versionKey(b), versionKey(a)) })
	var out []kiwix.ZIM
	for i, b := range sorted {
		if i == 0 || i < keep || pins[filepath.Base(b.Path)] {
			continue
		}
		out = append(out, b)
	}
	return out
}
