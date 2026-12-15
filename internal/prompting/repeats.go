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
	// maxPhraseRunes is the longest phrase looked for, in characters,
	// inside a word of a script written without spaces.
	maxPhraseRunes = 8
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

// unspacedScripts are the scripts written without spaces between
// words. A line of one is a single "word" however long it is, so a
// loop inside it is looked for among its characters, and its length is
// counted in them.
var unspacedScripts = []*unicode.RangeTable{
	unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar,
}

// unspacedRunes counts a word's characters in scripts written without
// spaces.
func unspacedRunes(word string) int {
	n := 0
	for _, r := range word {
		if unicode.In(r, unspacedScripts...) {
			n++
		}
	}
	return n
}

// songWordCount counts the words of a line for judging whether a sheet is
// long enough to be a song. A word in a script written without spaces
// is a phrase or a whole line: it counts as a word for every two of
// its characters.
func songWordCount(words []string) int {
	n := 0
	for _, w := range words {
		n += max(1, (unspacedRunes(w)+1)/2)
	}
	return n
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
// is never counted against itself. In a script written without spaces
// (Chinese, Japanese, Thai) the phrase is one to eight characters, and
// WordsCut counts characters.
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
		t.wordsAfter += songWordCount(words)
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
// letters and digits only, so "Fire," and "fire!" are one word. The
// marks a script writes its vowels and tones with are letters here:
// without them two different Hindi or Thai words are one. A token with
// none of these is compared as written.
func wordKeys(words []string) []string {
	keys := make([]string, len(words))
	for i, w := range words {
		key := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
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
// same way, and so is a word in a script written without spaces, whose
// phrases are runs of characters.
func trimPhraseRuns(words []string) (kept []string, cut, longest int) {
	for i, w := range words {
		short, n, run := w, 0, 0
		if parts := strings.Split(w, "-"); len(parts) > maxPhraseRepeats {
			if out, c, r := trimAllRuns(parts, maxPhraseWords); c > 0 {
				short, n, run = strings.Join(out, "-"), c, r
			}
		}
		if unspacedRunes(short) > 0 {
			if out, c, r := trimAllRuns(characters(short), maxPhraseRunes); c > 0 {
				short, n, run = strings.Join(out, ""), n+c, max(run, r)
			}
		}
		if n == 0 {
			continue
		}
		if kept == nil {
			kept = slices.Clone(words)
		}
		kept[i] = short
		cut += n
		longest = max(longest, run)
	}
	if kept != nil {
		words = kept
	}
	out, n, run := trimAllRuns(words, maxPhraseWords)
	return out, cut + n, max(longest, run)
}

// characters splits a word into its characters, each with the marks
// and punctuation that follow it, so "头！" and "头，" compare as the
// same character the way "fire!" and "fire," compare as the same word.
func characters(word string) []string {
	var out []string
	for _, r := range word {
		if len(out) > 0 && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			out[len(out)-1] += string(r)
			continue
		}
		out = append(out, string(r))
	}
	return out
}

// trimAllRuns is trimRuns gone over until nothing more comes out.
// Cutting one run can uncover another ("a a a a b" four times over is,
// once each "a a a a" is cut, "a a a b" four times over). Every pass
// that goes round again has shortened the line.
func trimAllRuns(words []string, maxSize int) (kept []string, cut, longest int) {
	for {
		out, n, run := trimRuns(words, maxSize)
		words, cut, longest = out, cut+n, max(longest, run)
		if n == 0 {
			return words, cut, longest
		}
	}
}

// trimRuns cuts the runs of a repeated phrase of up to maxSize items
// out of items already split: a line's words, a chant's syllables, or
// the characters of a word written without spaces.
func trimRuns(words []string, maxSize int) (kept []string, cut, longest int) {
	keys := wordKeys(words)
	kept = make([]string, 0, len(words))
	for i := 0; i < len(words); {
		size, repeats := 0, 1
		for s := 1; s <= maxSize && i+s*(maxPhraseRepeats+1) <= len(words); s++ {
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
