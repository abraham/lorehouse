// SPDX-License-Identifier: MIT

package titleindex

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// maxKeyBytes caps index keys; nobody types more of a title than this.
const maxKeyBytes = 120

var folder = cases.Fold()

// Normalize turns a title or query into an index key: compatibility
// decomposition without diacritics, case-folded, with every run of
// punctuation, symbols and spaces collapsed to one space.
// "Café_Society (film)" and "cafe society film" give the same key.
func Normalize(s string) string {
	t := transform.Chain(norm.NFKD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	s, _, err := transform.String(t, s)
	if err != nil {
		return ""
	}
	s = folder.String(s)
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		} else {
			space = true
		}
		if b.Len() >= maxKeyBytes {
			break
		}
	}
	return truncate(b.String(), maxKeyBytes)
}

// truncate cuts s to at most n bytes on a rune boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// runePrefix returns the first n runes of s, or false if s is shorter.
func runePrefix(s string, n int) (string, bool) {
	i := 0
	for range n {
		if i >= len(s) {
			return "", false
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i], true
}
