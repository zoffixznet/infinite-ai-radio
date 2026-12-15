package prosody

import (
	"sort"
	"strings"
	"sync"
)

// This file finds rhyme candidates: common words sharing a rime or
// nucleus with a seed word, for handing a lyric-writing model concrete
// end-word options instead of asking it to invent rhymes.

// familyCoda groups final consonants into family-rhyme sets (plosives,
// fricatives, nasals). Swapping the coda within a set keeps the rhyme's
// feel while escaping cliché pairs.
var familyCoda = map[string]int{
	"P": 1, "B": 1, "T": 1, "D": 1, "K": 1, "G": 1,
	"F": 2, "V": 2, "TH": 2, "DH": 2, "S": 2, "Z": 2, "SH": 2, "ZH": 2,
	"M": 3, "N": 3, "NG": 3,
}

// RhymeSet is a seed word's usable rhyme candidates.
type RhymeSet struct {
	Seed string
	// Perfect share the full rime; Family swap the final consonant
	// within its articulation family; Assonance share only the vowel.
	Perfect   []string
	Family    []string
	Assonance []string
}

// Candidates flattens the set into one mixed list capped at n: perfect
// and family rhymes interleaved (a mixed diet reads less nursery-rhyme
// than all-perfect). Words that share only the vowel are never
// offered: they rhyme well enough when a writer lands on one, but
// handed out as a menu they are a handful of arbitrary words a line
// then has to be bent around.
func (rs RhymeSet) Candidates(n int) []string {
	var out []string
	p, f := rs.Perfect, rs.Family
	for len(out) < n && (len(p) > 0 || len(f) > 0) {
		if len(p) > 0 {
			out, p = append(out, p[0]), p[1:]
		}
		if len(out) < n && len(f) > 0 {
			out, f = append(out, f[0]), f[1:]
		}
	}
	return out
}

var (
	rhymeOnce sync.Once
	// byNucleus maps a stressed-vowel nucleus to the words a line may be
	// handed to end on (1-3 syllables), the most frequent first: the
	// candidate pool for rhyming.
	byNucleus map[string][]string
)

// shortEnders are the two-letter words a line can end on. Every other
// two-letter entry of the frequency list is a function word or an
// abbreviation.
var shortEnders = map[string]bool{
	"go": true, "me": true, "we": true, "he": true, "no": true,
	"up": true, "do": true, "us": true,
}

// weakEnders are grammar words that close a line on nothing. They are
// among the most frequent words there are, so without this list they
// would head every menu.
var weakEnders = map[string]bool{
	"they": true, "them": true, "their": true, "when": true, "what": true,
	"who": true, "how": true, "why": true, "which": true, "whose": true,
	"would": true, "could": true, "should": true, "shall": true,
	"have": true, "has": true, "had": true, "does": true, "did": true,
	"been": true, "being": true, "were": true, "some": true, "just": true,
	"about": true, "into": true, "onto": true, "very": true, "really": true,
	"these": true, "those": true, "his": true, "its": true, "our": true,
	"from": true, "until": true, "while": true, "because": true, "also": true,
	"the": true, "and": true,
}

// RhymeWord reports whether a word may be offered as the word a line
// ends on: an ordinary, common English word. The frequency list alone
// does not say so - it was counted on the web, and holds "aaa", "acm"
// and "allentown" beside "day" and "town" - so names, places,
// abbreviations and web vocabulary are left out (data/norhyme.txt),
// along with the weak words no line should end on.
func RhymeWord(word string) bool {
	load()
	if !common[word] || noRhyme[word] || functionWords[word] || weakEnders[word] ||
		strings.ContainsRune(word, '\'') {
		return false
	}
	if len(word) < 3 {
		return shortEnders[word]
	}
	return strings.ContainsAny(word, "aeiouy")
}

func buildRhymeIndex() {
	rhymeOnce.Do(func() {
		load()
		byNucleus = map[string][]string{}
		for w := range common {
			if !RhymeWord(w) {
				continue
			}
			if n, ok := Syllables(w); !ok || n > 3 {
				continue
			}
			if nuc := Nucleus(w); nuc != "" {
				byNucleus[nuc] = append(byNucleus[nuc], w)
			}
		}
		// The most frequent first, so a short menu is made of the words
		// everybody knows. In alphabetical order the first six rhymes
		// for "day" were "aaa, aba, ae, airway, ama, andre".
		for _, list := range byNucleus {
			sort.Slice(list, func(i, j int) bool { return rank[list[i]] < rank[list[j]] })
		}
	})
}

// codaFamily returns the family class of a rime's final consonant
// (0 when it ends on the vowel).
func codaFamily(rimeKey string) int {
	phs := strings.Fields(rimeKey)
	if len(phs) == 0 {
		return 0
	}
	return familyCoda[phs[len(phs)-1]]
}

// FindRhymes collects rhyme candidates for a seed word among the common
// vocabulary (see RhymeWord), each kind the most frequent first,
// excluding the seed itself and anything in used. Empty result when the
// seed has no known pronunciation.
func FindRhymes(seed string, used map[string]bool) RhymeSet {
	buildRhymeIndex()
	rs := RhymeSet{Seed: seed}
	seedKey := RimeKey(seed)
	nuc := Nucleus(seed)
	if nuc == "" {
		return rs
	}
	seedFam := codaFamily(seedKey)
	// Words no longer than the seed come first in each kind: "home"
	// wants "stone" and "alone" wants "home", but a menu for "home" that
	// opens on "syndrome" and "chromosome" - frequent on the web the
	// list was counted on - sings worse than one of short words.
	seedLen, _ := Syllables(seed)
	var long RhymeSet
	for _, w := range byNucleus[nuc] {
		if w == seed || used[w] || Stem(w) == Stem(seed) {
			continue
		}
		into := &rs
		if n, _ := Syllables(w); n > seedLen {
			into = &long
		}
		key := RimeKey(w)
		switch {
		case key == seedKey:
			into.Perfect = append(into.Perfect, w)
		case seedFam != 0 && codaFamily(key) == seedFam && codaSwap(seedKey, key):
			into.Family = append(into.Family, w)
		default:
			into.Assonance = append(into.Assonance, w)
		}
	}
	rs.Perfect = append(rs.Perfect, long.Perfect...)
	rs.Family = append(rs.Family, long.Family...)
	rs.Assonance = append(rs.Assonance, long.Assonance...)
	return rs
}

// codaSwap reports whether two rimes differ in their final consonant
// alone, so a family rhyme swaps that consonant and keeps the rest:
// "hand" goes with "plant", not with "last".
func codaSwap(a, b string) bool {
	pa, pb := strings.Fields(a), strings.Fields(b)
	if len(pa) != len(pb) || len(pa) == 0 {
		return false
	}
	for i := 0; i < len(pa)-1; i++ {
		if pa[i] != pb[i] {
			return false
		}
	}
	return true
}
