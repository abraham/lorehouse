// SPDX-License-Identifier: MIT

package titleindex

import (
	"math"
	"sync"

	"github.com/blevesearch/vellum/levenshtein"
)

// prefixAutomaton matches keys that have any prefix within the inner
// Levenshtein DFA's distance of the query. vellum's DFA matches whole keys
// only; once it reaches a match, this wrapper moves to an absorbing state
// that matches everything after it.
type prefixAutomaton struct {
	dfa *levenshtein.DFA
}

const matched = math.MaxInt32

func (a prefixAutomaton) Start() int {
	s := a.dfa.Start()
	if a.dfa.IsMatch(s) {
		return matched
	}
	return s
}

func (a prefixAutomaton) IsMatch(s int) bool         { return s == matched }
func (a prefixAutomaton) CanMatch(s int) bool        { return s == matched || a.dfa.CanMatch(s) }
func (a prefixAutomaton) WillAlwaysMatch(s int) bool { return s == matched }

func (a prefixAutomaton) Accept(s int, b byte) int {
	if s == matched {
		return matched
	}
	next := a.dfa.Accept(s, b)
	if a.dfa.IsMatch(next) {
		return matched
	}
	return next
}

// maxFuzzyBytes is the longest normalized query that gets fuzzy matching:
// longer ones make BuildDfa fail with too many states.
const maxFuzzyBytes = 48

// One builder per distance: BuildDfa ignores its distance argument and always
// matches up to the builder's maximum.
var builders = sync.OnceValue(func() [3]*levenshtein.LevenshteinAutomatonBuilder {
	var b [3]*levenshtein.LevenshteinAutomatonBuilder
	for d := uint8(1); d <= 2; d++ {
		lb, err := levenshtein.NewLevenshteinAutomatonBuilder(d, true)
		if err != nil {
			panic(err)
		}
		b[d] = lb
	}
	return b
})

// fuzzyDistance is the edit distance allowed for a normalized query: none
// under 4 runes, 1 up to 7 and 2 from 8.
func fuzzyDistance(runes int) uint8 {
	switch {
	case runes < 4:
		return 0
	case runes < 8:
		return 1
	default:
		return 2
	}
}

func newPrefixAutomaton(query string, d uint8) (prefixAutomaton, error) {
	dfa, err := builders()[d].BuildDfa(query, d)
	if err != nil {
		return prefixAutomaton{}, err
	}
	return prefixAutomaton{dfa: dfa}, nil
}
