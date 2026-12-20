// SPDX-License-Identifier: MIT

package titleindex

import (
	"strings"
	"testing"
	"unicode/utf8"
)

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

// Keys are capped at maxKeyBytes without splitting a character.
func TestLongKeysEndOnARuneBoundary(t *testing.T) {
	got := Normalize(strings.Repeat("Ж", 100)) // folds to ж: 2 bytes each, no diacritic to strip
	if len(got) > maxKeyBytes || !utf8.ValidString(got) || got != strings.Repeat("ж", maxKeyBytes/2) {
		t.Errorf("Normalize = %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 5, "abc"},
		{"aé", 2, "a"}, // é is 2 bytes; cutting inside it backs up
		{"a東", 3, "a"}, // 東 is 3 bytes
		{"a東", 4, "a東"},
	} {
		if got := truncate(tc.in, tc.n); got != tc.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

func TestRunePrefix(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
		ok   bool
	}{
		{"東京タワー", 2, "東京", true},
		{"ab", 2, "ab", true},
		{"ab", 3, "", false},
	} {
		if got, ok := runePrefix(tc.in, tc.n); got != tc.want || ok != tc.ok {
			t.Errorf("runePrefix(%q, %d) = %q, %v", tc.in, tc.n, got, ok)
		}
	}
}
