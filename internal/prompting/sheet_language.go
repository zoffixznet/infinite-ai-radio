package prompting

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/abadojack/whatlanggo"
)

// This file checks that words asked for in a language other than
// English did not come back in English. A small model asked for
// Tagalog can answer with a whole English song, title and all, and
// nothing downstream would notice: the music engine sings whatever it
// is given.
//
// The check is a language identifier (whatlanggo: letter-trigram
// profiles of 84 languages) with every language it knows competing.
// No language is pushed toward English for lack of a profile of its
// own to fall to, and nothing in the check depends on the language
// asked for: whatever it was, the failure guarded against is the
// writer answering in English. Measured on the radio's own songbook,
// the identifier read none of 1,130 Tagalog sheets as English and all
// 80 English sheets written for Tagalog songs as English, every one at
// full confidence; it also read as English 79 of those 80 with every
// English function word deleted, which a count of "the", "and" and
// "you" cannot.

// minJudgedWords is the fewest sung words a sheet needs before it is
// judged at all; a handful of words is too few to tell a language by.
const minJudgedWords = 12

// englishSheetConfidence is the identifier's confidence at or above
// which a sheet it reads as English is English. Every English sheet in
// the songbook scored 1.0 and no Tagalog one was read as English at
// any confidence; the limit sits low enough to catch English with its
// function words stripped out (lowest 0.197) and a terse English sheet
// of short phrases (0.52).
const englishSheetConfidence = 0.15

// englishLineShare is the share of a sheet's distinct sung lines that,
// each read as English on its own, makes the sheet English whatever the
// whole reads as. A sheet half English and half Tagalog can read as
// Tagalog as a whole; line by line its English half shows. On the
// songbook no Tagalog sheet had more than 0.167 of its lines read as
// English and no English sheet fewer than 0.611.
const englishLineShare = 0.4

// identifier is the language identifier's configuration: no whitelist,
// so every language it has a profile for competes. It needs no setup
// and is shared by every check.
var identifier = whatlanggo.Options{}

// identifiedEnglish reports whether the identifier reads text as
// English, and with what confidence.
func identifiedEnglish(text string) (english bool, confidence float64) {
	info := whatlanggo.DetectWithOptions(text, identifier)
	if info.Lang != whatlanggo.Eng {
		return false, 0
	}
	return true, info.Confidence
}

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

// judgedLines are the lines a sheet is judged by: each distinct sung
// line once, as written with its section tags removed, and words
// counts their sung words. A chorus comes round three or four times,
// and a Tagalog chorus with a couple of English lines in it would
// otherwise weigh as if the whole song were half English.
func judgedLines(text string) (lines []string, words int) {
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		sung := sungWords(line)
		if len(sung) == 0 {
			continue
		}
		key := strings.Join(sung, " ")
		if seen[key] {
			continue
		}
		seen[key] = true
		lines = append(lines, strings.TrimSpace(sectionTagRe.ReplaceAllString(line, " ")))
		words += len(sung)
	}
	return lines, words
}

// sheetReading is what the identifier made of a lyric sheet.
type sheetReading struct {
	// Words counts the sung words of the sheet's distinct lines.
	Words int
	// English and Confidence are the identifier's reading of the
	// distinct lines taken together: whether it is English, and how
	// sure it is (zero when it reads as another language).
	English    bool
	Confidence float64
	// Lines counts the distinct sung lines, EnglishLines those read as
	// English each on its own.
	Lines        int
	EnglishLines int
}

// readSheet reads a lyric sheet's language (see sheetReading).
func readSheet(lyrics string) sheetReading {
	lines, words := judgedLines(lyrics)
	r := sheetReading{Words: words, Lines: len(lines)}
	if len(lines) == 0 {
		return r
	}
	r.English, r.Confidence = identifiedEnglish(strings.Join(lines, "\n"))
	for _, line := range lines {
		if english, _ := identifiedEnglish(line); english {
			r.EnglishLines++
		}
	}
	return r
}

// lineShare is the share of the distinct sung lines read as English.
func (r sheetReading) lineShare() float64 {
	if r.Lines == 0 {
		return 0
	}
	return float64(r.EnglishLines) / float64(r.Lines)
}

// readsAsEnglish reports whether the reading makes the sheet English: it
// has enough words to judge, and either the whole reads as English
// with some confidence, or enough of its lines do one by one. A sheet
// too short to judge is given the benefit of the doubt.
func (r sheetReading) readsAsEnglish() bool {
	if r.Words < minJudgedWords {
		return false
	}
	if r.English && r.Confidence >= englishSheetConfidence {
		return true
	}
	return r.lineShare() >= englishLineShare
}

// readsEnglish reports whether a lyric sheet is written in English.
func readsEnglish(lyrics string) bool {
	return readSheet(lyrics).readsAsEnglish()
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
