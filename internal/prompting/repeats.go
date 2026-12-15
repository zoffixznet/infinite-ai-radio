package prompting

import (
	"slices"
	"strings"
	"unicode"
)

// This file trims runaway repeats out of a lyric sheet. A small model
// sometimes falls into a loop - one word a hundred times in a line,
// one line ninety times in a row - and what the listener hears is a
// chorus of one word shouted until the song is skipped. The trim is
// deliberately loose: a hook sung four times running is an ordinary
// chorus and is left exactly as written. It applies to every lyric
// generator and every language, after the sheet is written.

const (
	// maxPhraseRepeats is how many times a phrase may follow itself
	// within a line; maxPhraseWords is the longest phrase looked for.
	maxPhraseRepeats = 3
	maxPhraseWords   = 4
	// maxLineRepeats is how many identical lines may follow each other.
	maxLineRepeats = 4
	// A trimmed sheet with fewer sung lines or words than these is no
	// longer a song.
	minSongLines = 4
	minSongWords = 12
	// maxRepeatRetries is how many more times a sheet that was mostly
	// one repeated line is asked for before it is dropped.
	maxRepeatRetries = 1
)

// repeatTrim is what trimming one sheet found and did.
type repeatTrim struct {
	// Text is the sheet with its runaway repeats cut; the sheet as it
	// was written when there were none.
	Text string
	// WordsCut and LinesCut count what was removed: repeats inside
	// lines, and whole repeated lines.
	WordsCut int
	LinesCut int
	// LongestRun is the longest run found of one phrase or one line
	// following itself.
	LongestRun int
	// sungBefore and sungAfter count the sung lines before and after,
	// and wordsAfter the words left in them.
	sungBefore int
	sungAfter  int
	wordsAfter int
}

// trimmed reports whether anything was cut.
func (t repeatTrim) trimmed() bool { return t.WordsCut > 0 || t.LinesCut > 0 }

// degenerate reports a sheet that was a loop and little else: more
// than half its sung lines went, or what is left is too short to be a
// song. Only a sheet that needed trimming is ever judged.
func (t repeatTrim) degenerate() bool {
	return t.trimmed() &&
		(t.LinesCut*2 > t.sungBefore || t.sungAfter < minSongLines || t.wordsAfter < minSongWords)
}

// trimRepeats cuts a sheet's runaway repeats: within a line, a phrase
// of one to four words repeated back to back more than three times
// keeps three; identical lines following each other (case and
// punctuation aside) beyond four keep four. Blank lines do not break a
// run of lines; a section tag does, so a chorus that comes round again
// is never counted against itself.
func trimRepeats(lyrics string) repeatTrim {
	t := repeatTrim{Text: lyrics}
	var out []string
	prev, run := "", 0
	for _, line := range strings.Split(lyrics, "\n") {
		bare := strings.TrimSpace(line)
		if bare == "" {
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(bare, "[") {
			prev, run = "", 0
			out = append(out, line)
			continue
		}
		t.sungBefore++
		words, cut, longest := trimPhraseRuns(strings.Fields(bare))
		if cut > 0 {
			line = strings.Join(words, " ")
			t.WordsCut += cut
		}
		t.LongestRun = max(t.LongestRun, longest)
		key := strings.Join(wordKeys(words), " ")
		if key == prev {
			run++
		} else {
			prev, run = key, 1
		}
		t.LongestRun = max(t.LongestRun, run)
		if run > maxLineRepeats {
			t.LinesCut++
			continue
		}
		out = append(out, line)
		t.sungAfter++
		t.wordsAfter += len(words)
	}
	if !t.trimmed() {
		return t
	}
	// Lines cut from between blank lines leave the blanks behind.
	kept := make([]string, 0, len(out))
	blank := false
	for _, line := range out {
		empty := strings.TrimSpace(line) == ""
		if empty && blank {
			continue
		}
		blank = empty
		kept = append(kept, line)
	}
	t.Text = strings.TrimSpace(strings.Join(kept, "\n"))
	return t
}

// wordKeys reduces words to what they are compared on: lowercase
// letters and digits only, so "Fire," and "fire!" are one word. A
// token with neither is compared as written.
func wordKeys(words []string) []string {
	keys := make([]string, len(words))
	for i, w := range words {
		key := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, w)
		if key == "" {
			key = w
		}
		keys[i] = key
	}
	return keys
}

// trimPhraseRuns cuts runs of a repeated phrase out of one line's
// words. Of a run it keeps the first repeats and the last, which is
// the one carrying the run's closing punctuation. It returns the words
// kept, how many were cut, and the longest run found. A word that is
// itself a chant joined by hyphens ("la-la-la-la-la") is trimmed the
// same way.
func trimPhraseRuns(words []string) (kept []string, cut, longest int) {
	for i, w := range words {
		parts := strings.Split(w, "-")
		if len(parts) <= maxPhraseRepeats {
			continue
		}
		if short, n, run := trimRuns(parts); n > 0 {
			if kept == nil {
				kept = slices.Clone(words)
			}
			kept[i] = strings.Join(short, "-")
			cut += n
			longest = max(longest, run)
		}
	}
	if kept != nil {
		words = kept
	}
	// Cutting one run can uncover another ("a a a a b" four times over
	// is, once each "a a a a" is cut, "a a a b" four times over), so
	// the line is gone over until nothing more comes out. Every pass
	// that goes round again has shortened the line.
	for {
		out, n, run := trimRuns(words)
		words, cut, longest = out, cut+n, max(longest, run)
		if n == 0 {
			return words, cut, longest
		}
	}
}

// trimRuns is trimPhraseRuns for words already split.
func trimRuns(words []string) (kept []string, cut, longest int) {
	keys := wordKeys(words)
	kept = make([]string, 0, len(words))
	for i := 0; i < len(words); {
		size, repeats := 0, 1
		for s := 1; s <= maxPhraseWords && i+s*(maxPhraseRepeats+1) <= len(words); s++ {
			n := 1
			for j := i + s; j+s <= len(words) && slices.Equal(keys[i:i+s], keys[j:j+s]); j += s {
				n++
			}
			if n > maxPhraseRepeats {
				size, repeats = s, n
				break
			}
		}
		if size == 0 {
			kept = append(kept, words[i])
			i++
			continue
		}
		kept = append(kept, words[i:i+size*(maxPhraseRepeats-1)]...)
		kept = append(kept, words[i+size*(repeats-1):i+size*repeats]...)
		cut += size * (repeats - maxPhraseRepeats)
		longest = max(longest, repeats)
		i += size * repeats
	}
	return kept, cut, longest
}
