package prompting

import (
	"context"
	"strings"
	"testing"
)

// Within a line, a phrase of one to four words repeated back to back
// more than three times keeps three - the first ones and the last,
// which carries the closing punctuation.
func TestRunawayPhrasesAreTrimmedWithinALine(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"Rise rise rise rise rise rise rise", "Rise rise rise"},
		{"Run, run, run, run, run!", "Run, run, run!"},
		{"I said no no no no no way out", "I said no no no way out"},
		{"Hold on, hold on, hold on, hold on, hold on", "Hold on, hold on, hold on"},
		{"We will not go, we will not go, we will not go, we will not go", "We will not go, we will not go, we will not go"},
		{"La-la-la-la-la-la in the rain", "La-la-la in the rain"},
		{"oh oh oh oh, la la la la la", "oh oh oh, la la la"},
		// Cutting one run can uncover another.
		{"a a a a b a a a a b a a a a b a a a a b", "a a a b a a a b a a a b"},
		// Other scripts repeat the same way.
		{"Да, да, да, да, да, да!", "Да, да, да!"},
		{"Takbo takbo takbo takbo takbo sa dilim", "Takbo takbo takbo sa dilim"},
		// Three times is a hook, and so is anything less regular.
		{"Rise rise rise", "Rise rise rise"},
		{"Hold on, hold on, hold on", "Hold on, hold on, hold on"},
		{"We run and we run and we run and we fall", "We run and we run and we run and we fall"},
		{"A five word phrase goes here a five word phrase goes here a five word phrase goes here a five word phrase goes here",
			"A five word phrase goes here a five word phrase goes here a five word phrase goes here a five word phrase goes here"},
	} {
		got := trimRepeats("[Verse]\n" + tc.line)
		if want := "[Verse]\n" + tc.want; got.Text != want {
			t.Errorf("trimRepeats(%q)\n got %q\nwant %q", tc.line, got.Text, want)
		}
		if got.trimmed() != (tc.line != tc.want) {
			t.Errorf("trimRepeats(%q): trimmed = %v", tc.line, got.trimmed())
		}
	}
	got := trimRepeats("[Chorus]\n" + strings.Repeat("burn ", 181))
	if got.Text != "[Chorus]\nburn burn burn" || got.WordsCut != 178 || got.LongestRun != 181 {
		t.Fatalf("one word 181 times: %+v", got)
	}
}

// Identical lines following each other beyond four keep four, however
// they are cased and punctuated; a section tag starts the count again.
func TestRunawayLinesAreTrimmed(t *testing.T) {
	loop := "[Verse 1]\nThe river takes the bridge\nWe count the lights\n\n[Chorus]\n" +
		"Hold the line\nhold the line!\nHOLD THE LINE\nHold the line...\nHold the line\n\nHold the line\nHold, the line\n\n" +
		"[Verse 2]\nMorning on the levee\nNobody goes home"
	got := trimRepeats(loop)
	want := "[Verse 1]\nThe river takes the bridge\nWe count the lights\n\n[Chorus]\n" +
		"Hold the line\nhold the line!\nHOLD THE LINE\nHold the line...\n\n" +
		"[Verse 2]\nMorning on the levee\nNobody goes home"
	if got.Text != want || got.LinesCut != 3 || got.LongestRun != 7 || got.degenerate() {
		t.Fatalf("trimmed sheet (%+v):\n%s", got, got.Text)
	}

	// An ordinary chorus - the hook four times, in every chorus of the
	// song - is left exactly as written.
	ordinary := "[Verse 1]\nThe river takes the bridge\nWe count the lights\n\n" +
		"[Chorus]\nHold the line\nHold the line\nHold the line\nHold the line\n\n" +
		"[Verse 2]\nMorning on the levee\nNobody goes home\n\n" +
		"[Chorus]\nHold the line\nHold the line\nHold the line\nHold the line\n\n[Outro]\nHold the line\nHold the line"
	if got := trimRepeats(ordinary); got.trimmed() || got.Text != ordinary {
		t.Fatalf("an ordinary chorus was trimmed: %+v", got)
	}
	// Another script, the same rule.
	russian := "[Припев]\n" + strings.Repeat("Мы идём домой\n", 6) + "\n[Куплет]\nВетер над рекой"
	if got := trimRepeats(russian); got.LinesCut != 2 || strings.Count(got.Text, "Мы идём домой") != 4 {
		t.Fatalf("a repeated line in another script: %+v", got)
	}
}

// A sheet that was the loop and little else is degenerate: more than
// half its sung lines went, or what is left is too short to be a song.
func TestASheetThatWasMostlyALoopIsDegenerate(t *testing.T) {
	// One line ninety-one times after a verse of two.
	looped := "[Verse]\nThe river takes the bridge\nWe count the lights\n\n[Chorus]\n" + strings.Repeat("Hold the line\n", 91)
	if got := trimRepeats(looped); !got.degenerate() || got.LinesCut != 87 {
		t.Fatalf("a sheet that lost 87 of 93 lines is not degenerate: %+v", got)
	}
	// One word, over and over, is a sheet of three words once trimmed.
	if got := trimRepeats("[Chorus]\n" + strings.Repeat("burn ", 60)); !got.degenerate() {
		t.Fatalf("a one-word sheet is not degenerate: %+v", got)
	}
	// A real song with one runaway line is trimmed and kept.
	song := "[Verse 1]\nThe river takes the bridge tonight\nWe count the lights along the shore\nNobody sleeps, nobody leaves\n" +
		"The water climbs the kitchen door\n\n[Chorus]\nHold hold hold hold hold hold the line\nWe stack the bags until the dawn"
	if got := trimRepeats(song); !got.trimmed() || got.degenerate() ||
		!strings.Contains(got.Text, "\nHold hold hold the line\n") {
		t.Fatalf("a song with one runaway line: %+v\n%s", got, got.Text)
	}
	// A sheet too short to be a song is not judged unless it was trimmed.
	if got := trimRepeats("[Verse]\nsteel in the water"); got.degenerate() {
		t.Fatal("an untrimmed sheet was called degenerate")
	}
}

const (
	loopedSheet = "[Verse]\nSteel in the water\n\n[Chorus]\n" +
		"Hold the line\nHold the line\nHold the line\nHold the line\nHold the line\nHold the line\n" +
		"Hold the line\nHold the line\nHold the line\nHold the line\nHold the line\nHold the line"
	trimmableSheet = "[Verse 1]\nThe river takes the bridge tonight\nWe count the lights along the shore\n" +
		"Nobody sleeps, nobody leaves\nThe water climbs the kitchen door\n\n" +
		"[Chorus]\nHold hold hold hold hold hold the line\nWe stack the bags until the dawn"
)

// Every generator's sheet is trimmed after it is written: the song is
// made from the trimmed words, and the log says a trim happened.
func TestAWrittenSheetIsTrimmed(t *testing.T) {
	f := &langFake{sheets: []string{trimmableSheet}, names: []string{`{"title":"Levee","subtitle":"rock"}`}}
	logs := &logSink{}
	b := langBuilder(t, f, logs)
	s := wordsmithSession()

	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets", wrote)
	}
	spec := b.BuildSpec(context.Background(), s, 150)
	if !strings.Contains(spec.Lyrics, "\nHold hold hold the line\n") || strings.Contains(spec.Lyrics, "hold hold hold hold") {
		t.Fatalf("the song is made from untrimmed words:\n%s", spec.Lyrics)
	}
	trimmed := logs.events("lyrics_repeats_trimmed")
	if len(trimmed) != 1 || trimmed[0]["words_cut"] != float64(3) || trimmed[0]["longest_run"] != float64(6) ||
		trimmed[0]["generator"] != "smoothbrain" {
		t.Fatalf("lyrics_repeats_trimmed = %v", trimmed)
	}
	if n := f.lyric.Load(); n != 1 {
		t.Fatalf("a trimmed sheet was asked for %d times", n)
	}
}

// A degenerate sheet is asked for once more. A good second answer is
// the song's words.
func TestADegenerateSheetIsAskedForAgain(t *testing.T) {
	good := "[Verse]\nSteel in the water\n\n[Chorus]\nWe hold the line tonight"
	f := &langFake{sheets: []string{loopedSheet, good}, names: []string{`{"title":"Levee","subtitle":"rock"}`}}
	logs := &logSink{}
	b := langBuilder(t, f, logs)
	s := wordsmithSession()

	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets", wrote)
	}
	if spec := b.BuildSpec(context.Background(), s, 150); spec.Lyrics != good {
		t.Fatalf("the song's words:\n%s", spec.Lyrics)
	}
	if n := f.lyric.Load(); n != 2 {
		t.Fatalf("the writer was asked %d times, want 2", n)
	}
	if len(logs.events("lyrics_repeats_retry")) != 1 || len(logs.events("lyrics_repeats_dropped")) != 0 {
		t.Fatalf("log: retry %v dropped %v", logs.events("lyrics_repeats_retry"), logs.events("lyrics_repeats_dropped"))
	}
}

// A sheet degenerate twice running is dropped: no song is made from
// it, its premise goes back, the log says so, and it is not counted as
// a sheet that came back in English.
func TestASheetDegenerateTwiceIsDropped(t *testing.T) {
	f := &langFake{sheets: []string{loopedSheet}, names: []string{`{"title":"Levee","subtitle":"rock"}`}}
	logs := &logSink{}
	b := langBuilder(t, f, logs)
	s := wordsmithSession()
	s.LyricsTheme = "the flood, the levee"
	src := b.premiseSource(s, Render(s))
	list, _ := parsePremises(premiseBatchJSON(1, 2, 3))
	for _, pr := range list {
		b.premises.accept(src, pr)
	}

	if wrote := b.StockLyricsRound(context.Background(), s, 3, nil); wrote != 0 {
		t.Fatalf("wrote %d sheets from a writer stuck in a loop", wrote)
	}
	if spec := b.BuildSpec(context.Background(), s, 150); spec.Lyrics != "" {
		t.Fatalf("a dropped sheet is sung:\n%s", spec.Lyrics)
	}
	dropped := logs.events("lyrics_repeats_dropped")
	if len(dropped) == 0 || dropped[0]["lines_cut"] != float64(8) || dropped[0]["attempts"] != float64(2) {
		t.Fatalf("lyrics_repeats_dropped = %v", dropped)
	}
	// Each dropped sheet was asked for twice, and a writer that does
	// nothing else is rested like one whose calls fail: the round does
	// not go on asking.
	if n := int(f.lyric.Load()); n != 2*len(dropped) || len(dropped) != maxOllamaFailures {
		t.Fatalf("%d lyric calls for %d dropped sheets", n, len(dropped))
	}
	if b.helperUsable() {
		t.Fatal("a writer stuck in a loop is still being asked")
	}
	if have, _ := b.premises.status(src.key()); have != 3 {
		t.Fatalf("pool holds %d premises, want all 3 back", have)
	}
	if n := b.WrongLanguageDrops(s); n != 0 || b.WrongLanguageWait(s) != 0 || len(logs.events("lyrics_wrong_language_batch")) != 0 {
		t.Fatalf("a looping sheet was counted as an English one: %d drops", n)
	}
}

// A script written without spaces makes a whole line one "word". A
// loop inside it is found among its characters, a hook sung three
// times is left alone, and the sheet's length is counted in characters
// so an ordinary one is not taken for too short to be a song.
func TestRunawayRepeatsInScriptsWithoutSpaces(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{strings.Repeat("ら", 150), "ららら"},
		{"愛してる愛してる愛してる愛してる愛してる", "愛してる愛してる愛してる"},
		{"รักรักรักรักรักเธอ", "รักรักรักเธอ"},
		{"不要回头，不要回头，不要回头，不要回头，不要回头！", "不要回头，不要回头，不要回头！"},
		// Three in a row is a hook, and a doubled word is a word.
		{"ラララ 夜の街で", "ラララ 夜の街で"},
		{"さくらさくら 春の空", "さくらさくら 春の空"},
		{"我走在雨夜的街", "我走在雨夜的街"},
		// Words that differ only in their vowel signs are different
		// words, in a script with spaces as much as in one without.
		{"कि का की कु के को", "कि का की कु के को"},
		{"กากิกุเกโก", "กากิกุเกโก"},
		{"ना ना ना ना ना ना", "ना ना ना"},
	} {
		got, _, _ := trimPhraseRuns(strings.Fields(tc.line))
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%q trimmed to %q, want %q", tc.line, strings.Join(got, " "), tc.want)
		}
	}

	// One syllable 150 times in a line of a Japanese sheet.
	japanese := "[Verse 1]\n夜の街を歩いている\n君の声が聞こえる\n\n[Chorus]\n" + strings.Repeat("ら", 150) +
		"\n光の中へ走り出す\n\n[Verse 2]\n朝が来るまで歌う\n風が頬をなでる"
	trim := trimRepeats(japanese)
	if trim.WordsCut != 147 || trim.LongestRun != 150 || trim.degenerate() ||
		!strings.Contains(trim.Text, "[Chorus]\nららら\n光の中へ走り出す") {
		t.Fatalf("Japanese loop: cut %d, longest run %d, degenerate %v:\n%s",
			trim.WordsCut, trim.LongestRun, trim.degenerate(), trim.Text)
	}

	// Ten lines of Chinese whose hook comes five times running lose one
	// line, and what is left is a song.
	hook := "不要回头\n"
	chinese := "[Verse 1]\n我走在雨夜的街\n心里还有一盏灯\n\n[Chorus]\n" + strings.Repeat(hook, 5) +
		"\n[Verse 2]\n风吹过旧的窗\n明天还会再来\n星星落在屋顶"
	trim = trimRepeats(chinese)
	if trim.LinesCut != 1 || trim.sungAfter != 9 || trim.wordsAfter < minSongWords || trim.degenerate() {
		t.Fatalf("Chinese sheet: lines cut %d, sung lines %d, words %d, degenerate %v",
			trim.LinesCut, trim.sungAfter, trim.wordsAfter, trim.degenerate())
	}
	if strings.Count(trim.Text, "不要回头") != maxLineRepeats {
		t.Fatalf("the hook is sung %d times after the trim:\n%s", strings.Count(trim.Text, "不要回头"), trim.Text)
	}
	// A sheet that was the loop and little else is still degenerate.
	if trim := trimRepeats("[Chorus]\n" + strings.Repeat(hook, 12)); !trim.degenerate() {
		t.Fatalf("a Chinese sheet of one line twelve times is not degenerate: %+v", trim)
	}
}

// The loop inside an unspaced line is cut out of the song that is
// sung, and the sheet is asked for once.
func TestAJapaneseSheetIsTrimmed(t *testing.T) {
	sheet := "[Verse 1]\n夜の街を歩いている\n君の声が聞こえる\n\n[Chorus]\n" + strings.Repeat("ら", 150) +
		"\n光の中へ走り出す\n\n[Verse 2]\n朝が来るまで歌う\n風が頬をなでる"
	f := &langFake{sheets: []string{sheet}, names: []string{`{"title":"夜の街","subtitle":"rock"}`}}
	logs := &logSink{}
	b := langBuilder(t, f, logs)
	b.SetLanguages([]string{"Japanese"})
	s := wordsmithSession()
	s.SungLanguages = []string{"Japanese"}

	if wrote := b.StockLyricsRound(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets", wrote)
	}
	spec := b.BuildSpec(context.Background(), s, 150)
	if !strings.Contains(spec.Lyrics, "\nららら\n") || strings.Contains(spec.Lyrics, "らららら") {
		t.Fatalf("the song is made from untrimmed words:\n%s", spec.Lyrics)
	}
	trimmed := logs.events("lyrics_repeats_trimmed")
	if len(trimmed) != 1 || trimmed[0]["words_cut"] != float64(147) || trimmed[0]["longest_run"] != float64(150) {
		t.Fatalf("lyrics_repeats_trimmed = %v", trimmed)
	}
	if n := f.lyric.Load(); n != 1 {
		t.Fatalf("a trimmed sheet was asked for %d times", n)
	}
}
