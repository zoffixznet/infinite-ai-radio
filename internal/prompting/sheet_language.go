package prompting

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"iar/internal/prosody"
)

// This file checks that words asked for in a language other than
// English did not come back in English. A small model asked for
// Tagalog can answer with a whole English song, title and all, and
// nothing downstream would notice: the music engine sings whatever it
// is given. The check is deliberately crude - one count of the most
// frequent English words - because English gives itself away by
// exactly those words, in any style and on any topic, while a song in
// another language almost never strings them together.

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

// englishShareLimit is the share of a sheet's sung words that are
// englishMarkers at which the sheet reads as English. Measured on the
// radio's own songbook: 1,083 Tagalog sheets written by Qwen3 4B
// instruct models peaked at 0.008 (median zero), and the 80 English
// sheets a Qwen3 1.7B model wrote for Tagalog songs ran from 0.28 to
// 0.56 (median 0.39); the 80 Tagalog sheets the same model wrote in
// those batches scored zero. The limit sits far from both: a Taglish
// sheet with whole English lines in it still passes, and an English
// song padded with vocal runs is still caught.
const englishShareLimit = 0.15

// markerHomographs are, per language (keyed by the engine's tag),
// that language's own words spelled like an englishMarker. In words
// written for the language they are its own and are not counted:
// Spanish lyrics run several hundredths "a", "no" and "me", and a
// chorus like "no me dejes" sung four times would otherwise read as
// English. Only languages written in the Latin alphabet need an entry
// - in any other script an English word stands apart by its letters.
// Tagalog's "to" and "no" are "ito" and "ano" with the apostrophe
// left off.
var markerHomographs = map[string]map[string]bool{
	"tl":  wordSet("to", "no"),
	"ceb": wordSet("to", "no"),
	"es":  wordSet("a", "no", "me"),
	"pt":  wordSet("a", "no", "me"),
	"ca":  wordSet("a", "i", "no", "me"),
	"it":  wordSet("a", "i", "in", "no", "me", "so"),
	"fr":  wordSet("a", "on", "me"),
	"ro":  wordSet("a", "in"),
	"la":  wordSet("a", "in", "me", "is"),
	"ht":  wordSet("a"),
	"de":  wordSet("in", "so", "was", "an"),
	"nl":  wordSet("in", "is", "we", "me", "of", "was"),
	"sv":  wordSet("i", "just", "for"),
	"no":  wordSet("i", "for", "to"),
	"da":  wordSet("i", "for", "to"),
	"pl":  wordSet("a", "i", "to", "on", "my", "no", "we", "by"),
	"cs":  wordSet("a", "i", "to", "on", "no"),
	"sk":  wordSet("a", "i", "to", "on", "no"),
	"hr":  wordSet("a", "i", "to", "on", "me", "no"),
	"sr":  wordSet("a", "i", "to", "on", "me", "no"),
	"hu":  wordSet("a"),
	"fi":  wordSet("he"),
	"vi":  wordSet("to", "no", "an"),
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

// minJudgedWords is the fewest sung words a sheet needs before it is
// judged at all; a handful of words is too few to tell a language by.
const minJudgedWords = 12

// sectionTagRe matches a section tag ("[Verse 1]", "[Chorus - big]")
// wherever it sits in a line.
var sectionTagRe = regexp.MustCompile(`\[[^\]]*\]`)

// sungWords splits lyrics into their sung words, lowercased: section
// tags are dropped and punctuation is stripped from around each word.
// A word elided at its front ("'to" for "ito", "'di" for "hindi")
// keeps its apostrophe, so it never reads as the English word it
// happens to spell.
func sungWords(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		for _, tok := range strings.Fields(sectionTagRe.ReplaceAllString(line, " ")) {
			if w := sungWord(tok); w != "" {
				out = append(out, w)
			}
		}
	}
	return out
}

// apostrophes are the marks writers use for an elision.
const apostrophes = "'‘’`"

// sungWord normalizes one token (see sungWords); "" when it holds no
// letter.
func sungWord(tok string) string {
	tok = strings.ToLower(tok)
	start := strings.IndexFunc(tok, unicode.IsLetter)
	if start < 0 {
		return ""
	}
	end := strings.LastIndexFunc(tok, unicode.IsLetter)
	_, size := utf8.DecodeRuneInString(tok[end:])
	w := tok[start : end+size]
	w = strings.Map(func(r rune) rune {
		if strings.ContainsRune(apostrophes, r) {
			return '\''
		}
		return r
	}, w)
	if strings.ContainsAny(tok[:start], apostrophes) {
		w = "'" + w
	}
	return w
}

// englishMarker reports whether w counts as English in words written
// for the language tagged tag.
func englishMarker(w, tag string) bool {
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

// readsEnglish reports whether a lyric sheet asked for in the language
// tagged tag is written in English. A sheet too short to judge is
// given the benefit of the doubt.
func readsEnglish(lyrics, tag string) bool {
	words := sungWords(lyrics)
	return len(words) >= minJudgedWords && englishShare(words, tag) >= englishShareLimit
}

// checksLanguage reports whether words written for req must not come
// back in English: a language other than English was asked for, and
// not one that mixes English in by name ("Taglish", "Spanglish").
func checksLanguage(req LyricsRequest) bool {
	if req.English() {
		return false
	}
	name := strings.ToLower(req.WriteIn())
	return !strings.Contains(name, "english") && !strings.Contains(name, "glish")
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
// words ("Inner Fire", "Breaking Chains").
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
		case asciiWord(bare) && prosody.Common(bare):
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
		if len(words) == 0 || englishShare(words, tag) >= englishShareLimit {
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
