package prompting

import (
	"strings"
	"unicode/utf8"

	"iar/internal/prosody"
)

// This file checks a song's name, and the lines it may be named after,
// for English when the song is in another language. A name is two to
// five words, too few for a language identifier to tell languages
// apart reliably: the one the lyric check uses read the songbook's
// English names on Tagalog songs as English only 9 times in 21, and
// mislabels short names in Spanish, Polish and Bisaya. A name is read
// word by word instead, against the most frequent English words.

// englishMarkers are the most frequent English function words, and
// "love". Running English text is a third or more these words; text in
// another language rarely is, even with English phrases mixed in
// (Taglish), because the borrowed phrases are content words ("inner
// fire") far more often than glue.
//
// "at" is left out on purpose: it is Tagalog for "and", and the most
// common word in many Tagalog lines. Words other languages spell the
// same way ("a" and "no" in Spanish, "in" in German, "to" in Polish)
// stay on the list and are discounted for those languages only (see
// markerHomographs): together they are a tenth of English text, too
// much sensitivity to give up everywhere.
var englishMarkers = map[string]bool{
	"the": true, "and": true, "you": true, "my": true, "your": true,
	"in": true, "of": true, "to": true, "is": true, "it": true,
	"i": true, "me": true, "we": true, "on": true, "with": true,
	"for": true, "are": true, "be": true, "this": true, "that": true,
	"a": true, "an": true, "by": true, "from": true, "our": true,
	"they": true, "she": true, "he": true, "was": true, "not": true,
	"no": true, "all": true, "but": true, "so": true, "just": true,
	"when": true, "where": true, "what": true, "love": true,
}

// markerShareLimit is the share of a line's sung words that are
// englishMarkers at which the line reads as English, so a song is not
// named after it (see titleFromOwnLine). It was measured on whole
// sheets of the radio's own songbook - Tagalog ones peaked at 0.010,
// English ones written for Tagalog songs ran from 0.30 to 0.53 - and
// sits far from both.
const markerShareLimit = 0.15

// unambiguousMarkers are the englishMarkers no other language is known
// to use as a common word of its own. They are all that counts in
// words written for a language whose own words have not been checked
// against the marker list (see calibratedTag): Afrikaans sings "is",
// "in", "my", "so", "was" and "by", Irish "an", "a", "i" and "is",
// Maori and Hawaiian "i", "a", "he", "me" and "no", Estonian "on" and
// "me", Slovenian "in" - every one of them their own core words - and
// a love song in any of them would read as English on the full list.
// "just" is left out (Swedish, Estonian), and so is "are" (Romanian).
var unambiguousMarkers = wordSet(
	"the", "and", "you", "your", "with", "this", "that", "they", "she",
	"what", "where", "when", "love", "from", "our",
)

// unambiguousShareLimit is markerShareLimit for unambiguousMarkers,
// measured the same way: English sheets ran from 0.115 to 0.296 on
// these words alone, Tagalog ones never reached 0.01.
const unambiguousShareLimit = 0.08

// markerHomographs are, per language (keyed by the engine's tag),
// that language's own words spelled like an englishMarker. In words
// written for the language they are its own and are not counted: a
// Spanish name like "No Me Dejes" is not English. Only languages
// written in the Latin alphabet need an entry - in any other script
// an English word stands apart by its letters - and only a language
// with an entry is judged on the full marker list (see calibratedTag);
// any other is judged on unambiguousMarkers. Tagalog's "to" and "no"
// are "ito" and "ano" with the apostrophe left off.
var markerHomographs = map[string]map[string]bool{
	"tl":  wordSet("to", "no"),
	"ceb": wordSet("to", "no"),
	"es":  wordSet("a", "no", "me", "he"),
	"pt":  wordSet("a", "no", "me"),
	"ca":  wordSet("a", "i", "no", "me", "on", "he"),
	"it":  wordSet("a", "i", "in", "no", "me", "so"),
	"fr":  wordSet("a", "on", "me"),
	"ro":  wordSet("a", "in", "are"),
	"la":  wordSet("a", "in", "me", "is"),
	"ht":  wordSet("a", "an", "me"),
	"de":  wordSet("in", "so", "was", "an"),
	"nl":  wordSet("in", "is", "we", "me", "of", "was"),
	"sv":  wordSet("i", "in", "just", "for"),
	"no":  wordSet("i", "for", "to"),
	"da":  wordSet("i", "for", "to"),
	"pl":  wordSet("a", "i", "to", "on", "my", "no", "we", "by"),
	"cs":  wordSet("a", "i", "to", "on", "no", "my", "by"),
	"sk":  wordSet("a", "i", "to", "on", "no", "my", "by", "so"),
	"hr":  wordSet("a", "i", "to", "on", "me", "no"),
	"sr":  wordSet("a", "i", "to", "on", "me", "no"),
	"hu":  wordSet("a", "is", "be"),
	"fi":  wordSet("he", "on", "me", "no"),
	"vi":  wordSet("to", "no", "an"),
}

// nonLatinTags are the music engine's languages written in a script of
// their own, where no word of the language spells an English one: the
// full marker list is safe for them as it is.
var nonLatinTags = wordSet(
	"ar", "bg", "bn", "el", "fa", "he", "hi", "ja", "ko", "ne", "pa",
	"ru", "sa", "ta", "te", "th", "uk", "ur", "yue", "zh",
)

// calibratedTag reports whether words written for the language tagged
// tag may be judged on the full marker list: a language in a script of
// its own, or a Latin-alphabet one whose words have been checked
// against the list (markerHomographs). Any other - a language the
// engine has no tag for ("Afrikaans", "Irish", "Maori"), or a tagged
// one not yet checked - is judged on unambiguousMarkers alone, so a
// word of its own never counts against it.
func calibratedTag(tag string) bool {
	_, checked := markerHomographs[tag]
	return checked || nonLatinTags[tag]
}

// wordSet builds a word set.
func wordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// languageTag is the engine's tag for a language, worked out from its
// name when the tag is not given.
func languageTag(code, name string) string {
	if code != "" {
		return code
	}
	return LanguageCode(name)
}

// englishMarker reports whether w counts as English in words written
// for the language tagged tag.
func englishMarker(w, tag string) bool {
	if !calibratedTag(tag) {
		return unambiguousMarkers[w]
	}
	return englishMarkers[w] && !markerHomographs[tag][w]
}

// englishShare is the share of words that count as English markers in
// words written for the language tagged tag.
func englishShare(words []string, tag string) float64 {
	if len(words) == 0 {
		return 0
	}
	n := 0
	for _, w := range words {
		if englishMarker(w, tag) {
			n++
		}
	}
	return float64(n) / float64(len(words))
}

// shareLimit is the English share at which words written for the
// language tagged tag read as English.
func shareLimit(tag string) float64 {
	if !calibratedTag(tag) {
		return unambiguousShareLimit
	}
	return markerShareLimit
}

// titleReadsEnglish reports whether a song's name is English when its
// words are not. A name is short, so the marker count alone cannot
// tell ("Fire Within" has no marker in it); each word of the name is
// read instead: a marker is English, a word the song itself sings is
// the song's own whatever its origin (a Taglish chorus about "inner
// fire" may be named after it), and any other common English word is
// English. A name half English or more reads as English. On the
// songbook it flags none of the Tagalog names the 4B models wrote (the
// six names it flags there are English ones taken from the songs'
// descriptions), and 16 of the English names the 1.7B model gave its
// Tagalog songs; most it lets through are the songs' own borrowed
// words ("Inner Fire", "Breaking Chains"). For a language whose words
// have not been checked against the markers (see calibratedTag), a
// short common English word is not held against a name either:
// Afrikaans "Die Pad Huis Toe" is "die", "pad" and "toe" to an English
// reader.
func titleReadsEnglish(title, lyrics, tag string) bool {
	words := sungWords(title)
	if len(words) == 0 {
		return false
	}
	own := map[string]bool{}
	for _, w := range sungWords(lyrics) {
		own[w] = true
	}
	english := 0
	for _, w := range words {
		bare := strings.TrimSuffix(w, "'s")
		switch {
		case englishMarker(w, tag):
			english++
		case own[w] || own[bare]:
		case asciiWord(bare) && prosody.Common(bare) && (calibratedTag(tag) || len(bare) >= 4):
			english++
		}
	}
	return 2*english >= len(words)
}

// asciiWord reports a word written only in the English alphabet (with
// apostrophes and hyphens), the only kind the common-word list holds.
func asciiWord(w string) bool {
	if w == "" {
		return false
	}
	for _, r := range w {
		if !(r >= 'a' && r <= 'z') && r != '\'' && r != '-' {
			return false
		}
	}
	return true
}

// titleFromOwnLine names a song after its own first sung line in its
// language: the first line that is neither filler ("oh oh oh") nor
// English, cut to a name's length. "" when the song has no such line.
func titleFromOwnLine(lyrics, tag string) string {
	for _, line := range strings.Split(lyrics, "\n") {
		line = strings.TrimSpace(sectionTagRe.ReplaceAllString(line, " "))
		if line == "" || chantLine(line) {
			continue
		}
		words := sungWords(line)
		if len(words) == 0 || englishShare(words, tag) >= shareLimit(tag) {
			continue
		}
		name := shortenRunes(strings.Trim(line, " \t,.;:!?-\"()"), 32)
		name = strings.TrimRight(nameFromPhrase(name, 32), " ,.;:!?-\"(")
		if name = sanitizeLine(titleCase(name), 48); name != "" {
			return name
		}
	}
	return ""
}

// shortenRunes trims s to at most n bytes without splitting a
// character, and at a space when one falls in the second half - a line
// in a script written without spaces is cut between characters.
func shortenRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	s = s[:cut]
	if i := strings.LastIndex(s, " "); i > cut/2 {
		s = s[:i]
	}
	return s
}
