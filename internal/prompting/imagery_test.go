package prompting

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// harborSheet is one synthetic English sheet: a few lines every sheet
// of the test shares or not, as asked.
func harborSheet(i int, words ...string) string {
	return fmt.Sprintf("[Verse 1]\nWe know the %s by the water\nI don't feel the cold at %d\n\n[Chorus]\nLa la la, we keep the %s",
		strings.Join(words, " and the "), i, words[0])
}

// The words a third of the last twenty sheets share are the worn ones:
// counted by stem, the commonest first, and never the small words
// that carry any line.
func TestWornWordsAreTheOnesAThirdOfTheSheetsShare(t *testing.T) {
	m := newImagery()
	for i := 0; i < 20; i++ {
		words := []string{"gull"}
		if i < 9 {
			words = append(words, "anchor")
		}
		if i >= 9 && i < 16 {
			words = append(words, "Anchors")
		}
		if i%3 == 0 { // 7 of 20
			words = append(words, "lantern")
		}
		if i%4 == 0 { // 5 of 20: under a third
			words = append(words, "rope")
		}
		m.note("en", harborSheet(i, words...))
	}
	got := m.worn("en")
	// "water" and "cold" are in every sheet, as is "gull"; "anchor"
	// and "anchors" are one word in 16; "lantern" just makes the third.
	if want := "cold,gull,water,anchor,lantern"; strings.Join(got, ",") != want {
		t.Fatalf("worn words = %v, want %s", got, want)
	}
	for _, not := range []string{"know", "feel", "keep", "don't", "rope", "la"} {
		for _, w := range got {
			if w == not {
				t.Errorf("%q counted as worn", not)
			}
		}
	}

	// Only the last twenty sheets count: twenty fresh ones forget it all.
	for i := 0; i < 20; i++ {
		m.note("en", fmt.Sprintf("[Verse]\nA fresh line about subject %s", madeUpWords(i, 3)))
	}
	if got := m.worn("en"); strings.Join(got, ",") != "fresh,line,subject" {
		t.Fatalf("after twenty new sheets the worn words are %v", got)
	}

	// A young session: a word in two of four sheets is not worn yet,
	// in three it is.
	m = newImagery()
	for i := 0; i < 4; i++ {
		word := "harbor"
		if i >= 2 {
			word = "meadow"
		}
		extra := "bell"
		if i == 3 {
			extra = "drum"
		}
		m.note("en", fmt.Sprintf("[Verse]\nThe %s and the %s", word, extra))
	}
	if got := m.worn("en"); len(got) != 1 || got[0] != "bell" {
		t.Fatalf("worn words of a four-sheet session = %v, want [bell]", got)
	}
	// A plain verb or adjective is held to a higher bar than an image:
	// "stands" in a third of the sheets is how songs are written, and
	// only at two fifths is it worn. The words no line can do without
	// ("know", "feel", "see") never are.
	m = newImagery()
	for i := 0; i < 10; i++ {
		sheet := "[Verse]\nWe know and feel and see it"
		if i < 4 {
			sheet += "\nShe stands by the wall" // four of ten: a third, and two fifths
		}
		if i >= 4 && i < 7 {
			sheet += "\nHe held the rope" // three of ten: under a third
		}
		if i >= 6 {
			sheet += "\nSlow river, a lantern" // four of ten
		}
		m.note("en", sheet)
	}
	if got := m.worn("en"); strings.Join(got, ",") != "lantern,river,wall,slow,stands" {
		t.Fatalf("worn words = %v, want the images, then the plain words at two fifths", got)
	}
	m = newImagery()
	for i := 0; i < 20; i++ {
		sheet := "[Verse]\nA line"
		if i < 7 {
			sheet += "\nShe stands by the wall" // seven of twenty: a third, not two fifths
		}
		m.note("en", sheet)
	}
	if got := m.worn("en"); strings.Join(got, ",") != "line,wall" {
		t.Fatalf("worn words = %v: a plain word in a third of the sheets is not worn yet", got)
	}
	// The list handed to the writer is capped.
	m = newImagery()
	for i := 0; i < 5; i++ {
		m.note("en", "[Verse]\n"+strings.Join(strings.Fields(madeUpWords(1, 30)), " and "))
	}
	if got := m.worn("en"); len(got) != imageryMaxWords {
		t.Fatalf("%d worn words handed over, want the cap of %d", len(got), imageryMaxWords)
	}
}

// Sheets in other languages are remembered by their plain words of
// four letters or more, each language on its own, and the words no
// writer could leave out are not among the worn ones.
func TestWornWordsInOtherLanguages(t *testing.T) {
	m := newImagery()
	for i := 0; i < 6; i++ {
		// Synthetic Tagalog: "hindi" and "bawat" are grammar; "ako",
		// "sa" and "ng" are too short to count.
		m.note("tl", fmt.Sprintf("[Verse 1]\nHindi ako tumatakbo sa dilim ng gabi\nBawat hakbang, tulay %d\n\n[Chorus]\nTumatakbo, tumatakbo!", i))
		m.note("ru", "[Куплет]\nЯ иду через мост, только ветер и дождь")
	}
	got := m.worn("tl")
	if want := "dilim,gabi,hakbang,tulay,tumatakbo"; strings.Join(got, ",") != want {
		t.Fatalf("worn Tagalog words = %v, want %s", got, want)
	}
	if got := m.worn("ru"); strings.Join(got, ",") != "ветер,дождь,мост" {
		t.Fatalf("worn Russian words = %v", got)
	}
	if got := m.worn("en"); len(got) != 0 {
		t.Fatalf("English songs wore out %v without one being written", got)
	}
	if imageryLanguage("", "") != "en" || imageryLanguage("en", "English") != "en" ||
		imageryLanguage("tl", "Tagalog") != "tl" || imageryLanguage("", "Bisaya (Cebuano)") != "bisaya (cebuano)" {
		t.Fatal("languages are not told apart")
	}
}

// A restart does not forget: the memory is seeded from the songbook's
// recent songs, and the first sheet written is already told what the
// songs before it wore out. Sheets written since count too.
func TestWornWordsAreSeededAndReachTheWriter(t *testing.T) {
	f := &langFake{
		sheets: []string{"[Verse]\nA lighthouse over the reef\n\n[Chorus]\nThe lighthouse turns"},
		names:  []string{`{"title":"Lighthouse","subtitle":"nu-metal"}`},
	}
	logs := &logSink{}
	b := langBuilder(t, f, logs)
	s := wordsmithSession()
	for i := 0; i < 5; i++ {
		b.SeedImagery("en", harborSheet(i, "anchor"))
		// Songs in another language, an instrumental, and a song whose
		// language nobody recorded and whose words are not English:
		// none of them is an English song.
		b.SeedImagery("tl", "[Verse 1]\nTumatakbo sa dilim ng gabi")
		b.SeedImagery("", "[Instrumental]")
		b.SeedImagery("", tagalogSheet)
	}
	// A song recorded without a language whose words read as English
	// is an English song.
	b.SeedImagery("", englishSheet)

	if wrote := b.StockLyrics(context.Background(), s, 3, nil); wrote != 3 {
		t.Fatalf("wrote %d sheets", wrote)
	}
	f.mu.Lock()
	first, third := f.users[0], f.users[2]
	f.mu.Unlock()
	// "cold" is in all five seeded sheets and in the one read as English.
	if !strings.Contains(first, "Words worn out by recent songs, do not build this song on them: cold, anchor, water") {
		t.Fatalf("the first sheet after a restart was not told the worn words:\n%s", first)
	}
	if strings.Contains(first, "tumatakbo") || strings.Contains(first, "lighthouse") {
		t.Fatalf("the first request carries words no English song wore out:\n%s", first)
	}
	// Two sheets on, "lighthouse" is in three of the last eight.
	if !strings.Contains(third, "anchor") || strings.Contains(third, "lighthouse") {
		t.Fatalf("the third request:\n%s", third)
	}
	b.StockLyrics(context.Background(), s, 4, nil)
	f.mu.Lock()
	fourth := f.users[3]
	f.mu.Unlock()
	if !strings.Contains(fourth, "lighthouse") {
		t.Fatalf("three sheets about a lighthouse did not wear the word out:\n%s", fourth)
	}
}
