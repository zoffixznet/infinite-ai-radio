package prompting

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"iar/internal/session"
)

// tagalogSheet is Taglish the way a good writer writes it: Tagalog
// lines with English borrowed here and there - a hook phrase, a
// "baby", one "I love you".
const tagalogSheet = `[Verse 1]
Naglalakad ako sa ulan ng gabi
Hawak ang puso kong sugatan pa rin
Sa bawat hakbang may liwanag sa daan
Hindi ako susuko kahit mahirap

[Chorus]
Ito ang inner fire ko, hindi mamamatay
Sigaw ng puso, baby, sabay tayo
Mahal kita, I love you, hanggang dulo
Sa dilim ng mundo ako'y babangon

[Verse 2]
Tinatago ko 'to sa loob ng dibdib
'Di mo makikita ang luha sa mata
Gagawin ko to para sa ating dalawa
Ganda ng umaga, no?`

// englishSheet is what a small model hands back for a Tagalog song.
const englishSheet = `[Verse 1]
We walk the streets when the night is cold
Holding on to all the dreams we had
The fire in my heart will never fade
And I will rise above it all

[Chorus]
We are the flame, we are the light
We break the chains and win the fight`

// moreTagalogSheets are Tagalog sheets that share no word of any
// weight with tagalogSheet or with each other, for a writer whose
// songs are not all the same song.
var moreTagalogSheets = []string{
	`[Verse 1]
Tumatakbo kami patungo sa dagat
Dala ang pangarap na matagal nang tulog

[Chorus]
Sumisigaw ang alon, gising na
Bukas ay atin, walang takot`,
	`[Verse 1]
Umaawit si lola tuwing tanghali
Amoy kape, tinapay, lumang bahay

[Chorus]
Kwento niya'y baon namin palagi
Ngiti niyang tahimik, yaman namin`,
	`[Verse 1]
Lumilipad ang saranggola sa bukid
Tawanan ng magkakapatid, init ng araw

[Chorus]
Hinahabol namin ang hangin
Malaya, masaya, pawisan`,
}

func TestTagalogWithSomeEnglishPasses(t *testing.T) {
	for i, sheet := range moreTagalogSheets {
		if r := readSheet(sheet); r.readsAsEnglish() {
			t.Fatalf("Tagalog sheet %d read as English: %+v", i, r)
		}
	}
	if r := readSheet(tagalogSheet); r.readsAsEnglish() {
		t.Fatalf("a Taglish sheet read as English: %+v", r)
	}
}

func TestEnglishSheetFails(t *testing.T) {
	if r := readSheet(englishSheet); !r.readsAsEnglish() {
		t.Fatalf("an English sheet passed: %+v", r)
	}
	// Vocal runs pad an English song out; they do not make it Tagalog.
	padded := strings.Repeat("naa-ah-ee-ee-ee\n", 12) + englishSheet
	if !readsEnglish(padded) {
		t.Fatal("an English sheet padded with vocal runs passed")
	}
}

// Section tags are not sung: a Tagalog sheet whose tags are English
// prose is still Tagalog, and an English one with Tagalog tags is
// still English.
func TestSectionTagsAreNotSung(t *testing.T) {
	tagged := strings.NewReplacer(
		"[Verse 1]", "[Verse 1 - with the band, it is soft and low]",
		"[Chorus]", "[Chorus - all of the band and the crowd, so loud]",
	).Replace(tagalogSheet)
	if readsEnglish(tagged) {
		t.Fatal("English words inside section tags were counted")
	}
	words := sungWords("[Intro - the band]\n[Koro]Hindi ako susuko [ad lib: oh yeah]")
	if strings.Join(words, " ") != "hindi ako susuko" {
		t.Fatalf("sung words = %q", words)
	}
	lines, n := judgedLines("[Intro - the band]\n[Koro]Hindi ako susuko [ad lib: oh yeah]\n[Koro] Hindi ako susuko!")
	if len(lines) != 1 || lines[0] != "Hindi ako susuko" || n != 3 {
		t.Fatalf("judged lines = %q (%d words)", lines, n)
	}
}

// Lyrics in other languages are not English - the ones that spell
// English words of their own ("no me" in Spanish, "on" in Polish, "in"
// in German) included.
func TestOtherLanguagesPass(t *testing.T) {
	for tag, sheet := range map[string]string{
		"es": `No me dejes solo en esta noche fria
A veces pienso que no vas a volver
Me duele el alma cuando no estas aqui
No quiero perderte, no me digas adios
A la orilla del rio te espere`,
		"pt": `A noite cai e eu penso em voce
No meu peito a saudade nao tem fim
Me abraca forte antes do amanhecer
A vida passa e eu fico aqui
No silencio a tua voz me chama`,
		"pl": `To nie jest koniec, to dopiero poczatek
On mowi, ze wszystko bedzie dobrze
My jestesmy razem i nic nas nie zlamie
Noc jest dluga a ja nie moge spac
I znowu czekam na twoj glos`,
		"de": `Was bleibt uns noch, wenn alles bricht
So viele Jahre sind vergangen
An deiner Seite will ich sein
In meinem Herzen brennt ein Licht
So laut, so frei, so wild`,
		"nl": `Het is koud maar ik denk aan jou
We waren samen in de zomer
Het leven is een lied dat we zingen
In de nacht hoor ik je stem
Het is voorbij, het is gedaan`,
		"ru": `Я иду по улице одна
Дождь стучит в моё окно
Ты ушёл и не сказал ни слова
Сердце бьётся только для тебя`,
	} {
		if r := readSheet(sheet); r.readsAsEnglish() {
			t.Errorf("%s lyrics read as English: %+v", tag, r)
		}
	}
}

// A sheet of a few words is too short to tell a language by, however
// English they are.
func TestShortSheetsAreNotJudged(t *testing.T) {
	if readsEnglish("[Chorus]\nI love you") {
		t.Fatal("three words were judged")
	}
	// Eleven words, every one English; a twelfth makes it a sheet.
	short := "[Chorus]\nWe are the fire\nWe will never let it go down"
	if r := readSheet(short); r.Words != minJudgedWords-1 || r.readsAsEnglish() {
		t.Fatalf("eleven English words were judged: %+v", r)
	}
	if !readsEnglish(short + " tonight") {
		t.Fatal("twelve English words passed")
	}
}

// The rule has two ways to call a sheet English, and each is a limit:
// the whole sheet read as English with enough confidence, or enough of
// its distinct lines read as English one by one. Below both, and under
// minJudgedWords whatever the reading, the sheet stands.
func TestEnglishRuleBranches(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    sheetReading
		want bool
	}{
		{"too short to judge", sheetReading{Words: 11, English: true, Confidence: 1, Lines: 2, EnglishLines: 2}, false},
		{"whole sheet at the confidence limit", sheetReading{Words: 12, English: true, Confidence: englishSheetConfidence, Lines: 10}, true},
		{"whole sheet below the confidence limit", sheetReading{Words: 40, English: true, Confidence: 0.149, Lines: 10, EnglishLines: 3}, false},
		{"lines at the share limit", sheetReading{Words: 40, Lines: 10, EnglishLines: 4}, true},
		{"lines at the limit, sheet unsure", sheetReading{Words: 40, English: true, Confidence: 0.1, Lines: 10, EnglishLines: 4}, true},
		{"lines below the share limit", sheetReading{Words: 40, Lines: 10, EnglishLines: 3}, false},
		{"another language throughout", sheetReading{Words: 40, Lines: 10}, false},
	} {
		if got := tc.r.readsAsEnglish(); got != tc.want {
			t.Errorf("%s: %+v reads as English = %v, want %v", tc.name, tc.r, got, tc.want)
		}
	}
}

// strippedEnglishSheet is englishSheet with every common English
// function word taken out - what a word count of "the", "and" and
// "you" cannot see.
const strippedEnglishSheet = `[Verse 1]
walk streets night cold
Holding dreams had
fire heart will never fade
will rise above

[Chorus]
flame, light
break chains win fight`

// terseEnglishSheet is English in short phrases, with hardly a
// function word in it.
const terseEnglishSheet = `[Verse]
Steel rain falls hard
Concrete heart, broken glass
Engines roar, city burns
Never stop, never fall

[Chorus]
Rise up, fight back
Burn bright, stand tall`

// English the whole sheet reads as: running English, English without
// its function words, and English in short phrases are all caught on
// the reading of the sheet as a whole.
func TestEnglishByTheWholeSheet(t *testing.T) {
	for name, sheet := range map[string]string{
		"running": englishSheet, "stripped": strippedEnglishSheet, "terse": terseEnglishSheet,
	} {
		r := readSheet(sheet)
		if !r.English || r.Confidence < englishSheetConfidence || !r.readsAsEnglish() {
			t.Errorf("%s English was not read as English as a whole: %+v", name, r)
		}
	}
}

// halfEnglishSheet is long Tagalog lines with short English ones
// between them: as a whole it reads as Tagalog, but four of its nine
// lines are English.
const halfEnglishSheet = `[Verse 1]
Naglalakad ako sa ulan ng gabi, hawak ang puso kong sugatan
We walk the streets tonight
Sa bawat hakbang may liwanag sa daan na hindi mawawala
The fire in my heart
Hindi ako susuko kahit mahirap ang buhay sa mundong ito

[Chorus]
Ikaw ang tahanan ng puso ko, ikaw ang liwanag ng aking gabi
We are the flame
Kahit saan ka man magpunta, nandito lang ako naghihintay
We break the chains`

// A sheet the identifier reads as another language as a whole is
// still English when enough of its lines are English one by one.
func TestEnglishLineByLine(t *testing.T) {
	r := readSheet(halfEnglishSheet)
	if r.English && r.Confidence >= englishSheetConfidence {
		t.Fatalf("the fixture tests nothing: the whole sheet already reads as English: %+v", r)
	}
	if r.lineShare() < englishLineShare || !r.readsAsEnglish() {
		t.Fatalf("a sheet with four English lines in nine passed: %+v", r)
	}
}

// fewEnglishSheet is Tagalog with two whole English lines in it: under
// both limits.
const fewEnglishSheet = `[Verse 1]
Naglalakad ako sa ulan ng gabi
Hawak ang puso kong sugatan pa rin
Sa bawat hakbang may liwanag sa daan
Hindi ako susuko kahit mahirap
We are the flame, we are the light

[Chorus]
Ikaw ang tahanan ng puso ko
I will never let you go
Kahit saan ka man magpunta
You are the fire in my soul`

func TestAFewEnglishLinesPass(t *testing.T) {
	r := readSheet(fewEnglishSheet)
	if r.EnglishLines == 0 {
		t.Fatalf("the fixture tests nothing: no line reads as English: %+v", r)
	}
	if r.readsAsEnglish() {
		t.Fatalf("a Tagalog sheet with two English lines read as English: %+v", r)
	}
}

// Tagalog's "'to" is "ito", not "to".
func TestElidedWordsKeepTheirApostrophe(t *testing.T) {
	for in, want := range map[string]string{
		"'to": "'to", "‘to": "'to", "'Di,": "'di", "don't": "don't",
		"ako'y": "ako'y", "(oh!)": "oh", "...": "",
	} {
		if got := sungWord(in); got != want {
			t.Errorf("sungWord(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChecksLanguage(t *testing.T) {
	for _, tc := range []struct {
		req  LyricsRequest
		want bool
	}{
		{LyricsRequest{}, false},
		{LyricsRequest{Language: "en", LanguageName: "English"}, false},
		{LyricsRequest{Language: "tl", LanguageName: "Tagalog"}, true},
		{LyricsRequest{Language: "ceb", LanguageName: "Bisaya (Cebuano)"}, true},
		{LyricsRequest{LanguageName: "Taglish"}, false},
		{LyricsRequest{LanguageName: "English (UK)"}, false},
	} {
		if got := checksLanguage(tc.req); got != tc.want {
			t.Errorf("checksLanguage(%+v) = %v, want %v", tc.req, got, tc.want)
		}
	}
}

func TestTitleReadsEnglish(t *testing.T) {
	for _, tc := range []struct {
		title string
		want  bool
	}{
		{"Fire Within", true},
		{"Echoes of the Night", true},
		{"Breaking Chains", true},
		{"Eclipse", true},
		{"Liwanag sa Daan", false},
		{"Puso Kong Sugatan", false},
		{"Inner Fire Ko", false}, // the song's own words, Taglish and all
		{"Ganda ng Umaga", false},
	} {
		if got := titleReadsEnglish(tc.title, tagalogSheet, "tl"); got != tc.want {
			t.Errorf("titleReadsEnglish(%q) = %v, want %v", tc.title, got, tc.want)
		}
	}
}

func TestTitleFromOwnLine(t *testing.T) {
	if got := titleFromOwnLine(tagalogSheet, "tl"); got != "Naglalakad Ako Sa Ulan Ng Gabi" {
		t.Fatalf("title = %q", got)
	}
	// Filler and English lines are passed over for the first line in
	// the song's language.
	sheet := "[Intro]\nOh oh oh oh\nWe are the fire, we are the light\n\n[Verse]\nSa bawat hakbang may liwanag sa daan na hindi mawawala"
	if got := titleFromOwnLine(sheet, "tl"); got != "Sa Bawat Hakbang May Liwanag Sa" {
		t.Fatalf("title = %q", got)
	}
	// A script without spaces is cut between characters, never inside
	// one.
	if got := titleFromOwnLine("[Verse]\n雨の中をひとりで歩いている夜の街は静かだ", "ja"); !strings.HasPrefix("雨の中をひとりで歩いている夜の街は静かだ", got) || got == "" {
		t.Fatalf("title = %q", got)
	}
	if got := titleFromOwnLine(englishSheet, "tl"); got != "" {
		t.Fatalf("an English song was named after an English line: %q", got)
	}
}

// langFake is a fake helper daemon that answers each kind of call from
// its own script: lyric sheets, song names, and the descriptions in
// between. It records the instructions the lyric calls carried.
type langFake struct {
	mu     sync.Mutex
	sheets []string // lyric replies in order; the last repeats
	// sheetFor, when set, answers a lyric call from what it was asked.
	sheetFor func(user string) string
	names    []string // name replies (JSON) in order; the last repeats
	systems  []string // system prompts of the lyric calls
	users    []string // user prompts of the lyric calls
	nameSys  []string // system prompts of the naming calls
	lyric    atomic.Int32
	naming   atomic.Int32
}

func (f *langFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "test-model"}}})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
			Format json.RawMessage `json:"format"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		reply := "OK"
		if len(req.Messages) == 2 {
			system, user := req.Messages[0].Content, req.Messages[1].Content
			pick := func(list []string, n int32) string {
				if int(n) >= len(list) {
					n = int32(len(list) - 1)
				}
				return list[n]
			}
			premises, angles := isPremiseCall(system)
			f.mu.Lock()
			switch {
			case premises:
				// This helper writes no premises: the songs take their
				// subject from the theme, as the scripts here expect.
				reply = `{"premises":[]}`
			case angles:
				reply = `{"angles":[]}`
			case len(req.Format) > 0:
				f.nameSys = append(f.nameSys, system)
				reply = pick(f.names, f.naming.Add(1)-1)
			case strings.Contains(system, "song lyrics"):
				f.systems = append(f.systems, system)
				f.users = append(f.users, user)
				n := f.lyric.Add(1) - 1
				if f.sheetFor != nil {
					reply = f.sheetFor(user)
				} else {
					reply = pick(f.sheets, n)
				}
			case strings.Contains(system, "describe songs"):
				reply = "A driving track with heavy guitars and a shouted hook."
			}
			f.mu.Unlock()
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": reply}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// tagalogSession is a vocal session singing in Tagalog only.
func tagalogSession(b *Builder) *session.Session {
	b.SetLanguages([]string{"Tagalog"})
	s := wordsmithSession()
	s.SungLanguages = []string{"Tagalog"}
	return s
}

// langBuilder returns a probed builder logging into logs.
func langBuilder(t *testing.T, f *langFake, logs *logSink) *Builder {
	t.Helper()
	b := NewBuilder(NewOllama(f.server(t).URL, "", 0), sinkLogger(logs))
	b.ProbeAsync(context.Background())
	awaitUsable(t, b)
	return b
}

const tagalogName = `{"title":"Liwanag sa Daan","subtitle":"nu-metal, defiant"}`

// English twice, then Tagalog: the sheet is asked for again with the
// instruction made stricter, and the Tagalog one is the one sung. Both
// writers that take a language are held to it - Scribe, the default,
// as much as Smoothbrain.
func TestEnglishSheetIsAskedForAgain(t *testing.T) {
	for _, gen := range []string{"scribe", "smoothbrain"} {
		t.Run(gen, func(t *testing.T) {
			var logs logSink
			f := &langFake{sheets: []string{englishSheet, englishSheet, tagalogSheet}, names: []string{tagalogName}}
			b := langBuilder(t, f, &logs)
			s := tagalogSession(b)
			s.LyricsGenerator = gen

			if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
				t.Fatalf("wrote %d sheets, want 1", wrote)
			}
			if n := f.lyric.Load(); n != 3 {
				t.Fatalf("%d lyric calls, want 3 (one and two retries)", n)
			}
			f.mu.Lock()
			first, firstUser := f.systems[0], f.users[0]
			for i := 1; i < 3; i++ {
				if !strings.Contains(f.systems[i], "write this song in Tagalog") || !strings.Contains(f.systems[i], "No English lines") {
					t.Errorf("retry %d was not stricter:\n%s", i, f.systems[i])
				}
				if !strings.Contains(f.users[i], "Tagalog only") {
					t.Errorf("retry %d's request does not name the language: %q", i, f.users[i])
				}
			}
			f.mu.Unlock()
			if strings.Contains(first, "came back in English") || strings.Contains(firstUser, "Tagalog only") {
				t.Fatal("the first request was already the strict one")
			}
			spec := b.BuildSpec(context.Background(), s, 150)
			if spec.Lyrics != tagalogSheet || spec.VocalLanguage != "tl" || spec.Title != "Liwanag sa Daan" {
				t.Fatalf("spec: language %q title %q lyrics %q", spec.VocalLanguage, spec.Title, firstLine(spec.Lyrics))
			}
			if n := len(logs.events("lyrics_wrong_language_retry")); n != 2 {
				t.Fatalf("%d retries logged, want 2", n)
			}
			if n := len(logs.events("lyrics_wrong_language")); n != 0 {
				t.Fatalf("a sheet that came good was logged as dropped (%d)", n)
			}
		})
	}
}

// A writer that only ever answers in English never gets a sheet sung,
// and its songs never fall to words the music engine invents: each
// sheet is dropped after two retries, the round gives up after
// roundGivesUpAfter of them - it neither stalls nor loops - and the
// writer is asked again after a wait, while the songs keep waiting for
// it. The drops are logged, the batch once, and the wait once.
func TestAlwaysEnglishIsDroppedAndTheRoundEnds(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	var notes []string
	var mu sync.Mutex
	b.SetNotify(func(n string) {
		mu.Lock()
		notes = append(notes, n)
		mu.Unlock()
	})

	done := make(chan int, 1)
	go func() { done <- b.StockLyricsRound(context.Background(), s, 5, nil) }()
	wrote := <-done
	if wrote != 0 {
		t.Fatalf("wrote %d English sheets", wrote)
	}
	if n := f.lyric.Load(); n != int32(roundGivesUpAfter*(1+maxLanguageRetries)) {
		t.Fatalf("%d lyric calls, want %d", n, roundGivesUpAfter*(1+maxLanguageRetries))
	}
	if f.naming.Load() != 0 {
		t.Fatal("a dropped sheet's song was named")
	}
	drops := logs.events("lyrics_wrong_language")
	if len(drops) != roundGivesUpAfter {
		t.Fatalf("%d drops logged, want %d", len(drops), roundGivesUpAfter)
	}
	if drops[0]["language"] != "Tagalog" || drops[0]["model"] != "test-model" {
		t.Fatalf("drop record = %v", drops[0])
	}
	if c, ok := drops[0]["english_confidence"].(float64); !ok || c < englishSheetConfidence {
		t.Fatalf("drop record without the reading: %v", drops[0])
	}
	batch := logs.events("lyrics_wrong_language_batch")
	if len(batch) != 1 || batch[0]["dropped"] != float64(roundGivesUpAfter) || batch[0]["languages"] != "Tagalog" {
		t.Fatalf("batch summary = %v", batch)
	}
	waits := logs.events("lyrics_wrong_language_backoff")
	if len(waits) != 1 || waits[0]["minutes"] != 1.0 || waits[0]["language"] != "Tagalog" {
		t.Fatalf("wait records = %v", waits)
	}
	mu.Lock()
	if len(notes) != 1 || !strings.Contains(notes[0], "English instead of Tagalog") ||
		!strings.Contains(notes[0], "never sung") {
		t.Fatalf("terminal notices = %q", notes)
	}
	mu.Unlock()
	// Nothing rests the writer, and the songs wait for it: the planner
	// is held up, never handed the engine's own words.
	if !b.helperUsable() || !b.AwaitingLyrics(s) {
		t.Fatal("the planner is no longer waiting for the writer")
	}
	if got := b.WrongLanguageDrops(s); got != roundGivesUpAfter {
		t.Fatalf("%d drops counted, want %d", got, roundGivesUpAfter)
	}
	if wait := b.WrongLanguageWait(s); wait <= 0 || wait > wrongLanguageWaitFirst {
		t.Fatalf("wait before the next round = %v, want up to %v", wait, wrongLanguageWaitFirst)
	}
	if len(logs.events("lyrics_wrong_language_rest")) != 0 {
		t.Fatal("the writer was rested")
	}
}

// Every round whose sheets all come back in English doubles the wait
// before the next, from a minute up to a quarter of an hour, logged
// once per change; the first sheet accepted ends it, and with it the
// count of drops.
func TestTheWaitGrowsToItsCapAndEndsWithASheet(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
		wrongLanguageWaitMax, wrongLanguageWaitMax, wrongLanguageWaitMax}
	for round, w := range want {
		calls := f.lyric.Load()
		if wrote := b.StockLyricsRound(context.Background(), s, 10, nil); wrote != 0 {
			t.Fatalf("round %d wrote %d English sheets", round+1, wrote)
		}
		if n := f.lyric.Load() - calls; n != int32(roundGivesUpAfter*(1+maxLanguageRetries)) {
			t.Fatalf("round %d made %d lyric calls", round+1, n)
		}
		b.mu.Lock()
		got := b.wrongLang.wait
		b.mu.Unlock()
		if got != w {
			t.Fatalf("after round %d the wait is %v, want %v", round+1, got, w)
		}
	}
	if n := len(logs.events("lyrics_wrong_language_backoff")); n != 5 {
		t.Fatalf("the wait was logged %d times, want once for each of its 5 values", n)
	}
	if got := b.WrongLanguageDrops(s); got != len(want)*roundGivesUpAfter {
		t.Fatalf("%d drops counted, want %d", got, len(want)*roundGivesUpAfter)
	}

	f.mu.Lock()
	f.sheets = []string{tagalogSheet}
	f.mu.Unlock()
	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d Tagalog sheets, want 1", wrote)
	}
	if wait, drops := b.WrongLanguageWait(s), b.WrongLanguageDrops(s); wait != 0 || drops != 0 {
		t.Fatalf("after a Tagalog sheet: wait %v, %d drops; want neither", wait, drops)
	}
	ends := logs.events("lyrics_wrong_language_backoff")
	if len(ends) != 6 || ends[5]["minutes"] != 0.0 {
		t.Fatalf("the end of the wait was not logged: %v", ends)
	}
}

// The count and the wait belong to the languages they were earned in:
// a session that moves to another language starts with neither, and
// so does one switched back.
func TestTheWaitDoesNotFollowAnotherLanguage(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyricsRound(context.Background(), s, 1, nil); wrote != 0 {
		t.Fatalf("wrote %d", wrote)
	}
	if b.WrongLanguageDrops(s) != 1 || b.WrongLanguageWait(s) == 0 {
		t.Fatal("the drop did not count")
	}
	spanish := s.Snapshot()
	spanish.SungLanguages = []string{"Spanish"}
	if b.WrongLanguageDrops(spanish) != 0 || b.WrongLanguageWait(spanish) != 0 {
		t.Fatal("Tagalog's drops followed the session to Spanish")
	}
	if b.WrongLanguageDrops(s) != 0 || b.WrongLanguageWait(s) != 0 {
		t.Fatal("the drops came back with Tagalog")
	}
	if b.WrongLanguageDrops(wordsmithSession()) != 0 {
		t.Fatal("an English session counts drops")
	}
}

// A sheet asked for in English is never second-guessed.
func TestEnglishSessionsAreNotChecked(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet}, names: []string{`{"title":"The Flame","subtitle":"rock"}`}}
	b := langBuilder(t, f, &logs)
	if wrote := b.StockLyrics(context.Background(), wordsmithSession(), 1, nil); wrote != 1 {
		t.Fatalf("wrote %d", wrote)
	}
	if f.lyric.Load() != 1 || len(logs.events("lyrics_wrong_language_retry")) != 0 {
		t.Fatal("an English sheet for an English song was asked for again")
	}
}

// The background writer of the fused path follows the same rule.
func TestBackgroundFillDropsEnglish(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	b.BuildSpec(context.Background(), s, 150) // nothing stocked: starts a fill
	waitCond(t, "the fill to be dropped", func() bool { return len(logs.events("lyrics_wrong_language")) == 1 })
	waitCond(t, "the fill to finish", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.pending) == 0
	})
	if stocked := stockedSheets(b); stocked != 0 {
		t.Fatalf("%d English sheets were stocked", stocked)
	}
	// The header counts it like a round's.
	waitCond(t, "the drop to be counted", func() bool { return b.WrongLanguageDrops(s) == 1 })
}

// stockedSheets is how many sheets sit on the builder's shelves.
func stockedSheets(b *Builder) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	stocked := 0
	for _, q := range b.lyrReady {
		stocked += len(q)
	}
	return stocked
}

// A sheet the background writer gets right ends the wait and the count
// of drops, just as one from a round does.
func TestABackgroundSheetEndsTheWait(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyricsRound(context.Background(), s, 1, nil); wrote != 0 {
		t.Fatalf("wrote %d English sheets", wrote)
	}
	if b.WrongLanguageDrops(s) != 1 || b.WrongLanguageWait(s) == 0 {
		t.Fatal("the round's drop did not count")
	}
	f.mu.Lock()
	f.sheets = []string{tagalogSheet}
	f.mu.Unlock()
	b.BuildSpec(context.Background(), s, 150) // nothing stocked: starts a fill
	waitCond(t, "the fill's sheet to end the wait", func() bool {
		return b.WrongLanguageWait(s) == 0 && b.WrongLanguageDrops(s) == 0
	})
	if stocked := stockedSheets(b); stocked != 1 {
		t.Fatalf("%d sheets stocked, want the Tagalog one", stocked)
	}
}

// An English name on a Tagalog song is asked for once more; a Tagalog
// answer is kept.
func TestEnglishNameIsAskedForAgain(t *testing.T) {
	var logs logSink
	f := &langFake{
		sheets: []string{tagalogSheet},
		names:  []string{`{"title":"Fire Within","subtitle":"nu-metal, defiant"}`, tagalogName},
	}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d", wrote)
	}
	spec := b.BuildSpec(context.Background(), s, 150)
	if spec.Title != "Liwanag sa Daan" || spec.Subtitle != "nu-metal, defiant" {
		t.Fatalf("title %q subtitle %q", spec.Title, spec.Subtitle)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.nameSys) != 2 || !strings.Contains(f.nameSys[1], "must be in Tagalog") {
		t.Fatalf("naming calls: %q", f.nameSys)
	}
	if len(logs.events("song_name_wrong_language")) != 1 {
		t.Fatal("the English name was not logged")
	}
}

// Still English after the retry: the song is named after its own first
// line, in its own language, in the same round - named once, for good.
func TestStillEnglishNameFallsBackToTheFirstLine(t *testing.T) {
	var logs logSink
	f := &langFake{
		sheets: []string{tagalogSheet},
		names:  []string{`{"title":"Fire Within","subtitle":"nu-metal, defiant"}`, `{"title":"Burning Bright","subtitle":"nu-metal"}`},
	}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d", wrote)
	}
	spec := b.BuildSpec(context.Background(), s, 150)
	if spec.Title != "Naglalakad Ako Sa Ulan Ng Gabi" {
		t.Fatalf("title = %q", spec.Title)
	}
	if spec.Subtitle == "" {
		t.Fatal("the subtitle was lost with the English name")
	}
	if f.naming.Load() != 2 {
		t.Fatalf("%d naming calls; an English name gets one retry", f.naming.Load())
	}
	if len(logs.events("song_name_from_lyrics")) != 1 {
		t.Fatal("the fallback name was not logged")
	}
}

// Love songs in languages the music engine has no tag for, whose own
// core words spell English markers: "is", "in", "my", "so", "was",
// "by" in Afrikaans; "an", "a", "i", "is" in Irish; "i", "a", "he",
// "me", "no" in Maori and Hawaiian. A count of English words read each
// of these as English.
var uncheckedSheets = map[string]string{
	"Afrikaans": `[Verse 1]
My hart is vol van jou
In die donker is jy my lig
Ek was so alleen by die see
Toe kom jy en alles is nuut

[Chorus]
Jy is my liefde, jy is my lied
My hart is joune vir altyd
So sag is jou stem in die nag
Ek is by jou, ek bly by jou

[Verse 2]
Die wind was koud in my gesig
Maar jy het my hand vasgehou
In jou oe is ek tuis
So mooi is die lewe met jou`,
	"Irish": `[Verse 1]
Is tu mo ghra, is tu mo chroi
Ta an oiche fuar ach ta tu liom
I gcein no i gcongar beidh me ann
An ghealach ag soilsiu ar an tra

[Chorus]
Is tu an solas i mo shaol
Is tu an ceol i mo cheann
A stor, a stor, na himigh uaim
Is tu mo ghra go deo

[Verse 2]
Bhi an fharraige ciuin is an speir glan
Shiuil muid le cheile cois na habhann
I mo chroi ta d'ainm scriofa
An gra seo ni imeoidh se`,
	"Maori": `[Verse 1]
E te aroha, ko koe taku whetu
I te po roa ka tangi au
He wai, he hau, he maunga teitei
Ka noho tahi taua i konei

[Chorus]
Ko koe te ra i taku ao
Me te aroha i a koe
Kaua e haere, e hoa
He aroha mutunga kore

[Verse 2]
I te ata ka whiti te ra
Ka rongo au i to reo
Mai i te moana ki te maunga
No reira, ka mau tonu taku aroha ki a koe`,
	"Hawaiian": `[Verse 1]
Aloha au ia oe, kuu ipo
I ka po malie, he mele no oe
Ke a nei ke ahi i loko o kou puuwai
Me ka makani e pa mai ana

[Chorus]
O oe kuu lei, o oe kuu hoku
He aloha no oe a mau loa
E hoi mai, e hoi mai i ka hale
Me oe ke ola, me oe ka hauoli

[Verse 2]
I ke kai nui, i ka lani akea
He leo aloha e kahea mai
A hiki i ka wa e hui hou ai
No oe wale no keia mele`,
}

// Lyrics in languages the music engine has no tag for are not English
// either, and an English name on such a song is still caught: the name
// is read word by word, by the English words no other language
// spells.
func TestUncheckedLanguagesPass(t *testing.T) {
	for name, sheet := range uncheckedSheets {
		tag := languageTag("", name)
		if tag != "" {
			t.Fatalf("%s has the tag %q; the fixture is for a language without one", name, tag)
		}
		if !checksLanguage(LyricsRequest{LanguageName: name}) {
			t.Fatalf("%s is not checked at all", name)
		}
		if r := readSheet(sheet); r.readsAsEnglish() {
			t.Errorf("%s lyrics read as English: %+v", name, r)
		}
		if !titleReadsEnglish("Fire Within", sheet, tag) {
			t.Errorf("an English name passed for a %s song", name)
		}
	}
	// A name of the language's own short words is its own.
	if calibratedTag("tr") || calibratedTag("") {
		t.Fatal("an unchecked language's name is judged on the full list")
	}
	if titleReadsEnglish("Die Pad Huis Toe", uncheckedSheets["Afrikaans"], "") {
		t.Fatal("an Afrikaans name read as English")
	}
}

// Finnish sings "on" (is), "me" (we) and "no" (well) in every other
// line.
func TestFinnishOwnWordsPass(t *testing.T) {
	sheet := `[Verse 1]
Sina olet kaikki mita mulla on
Me kuljetaan yhdessa lapi yon
Kun sydan on raskas ja tie on pitka
Sina olet valo joka mulla on

[Chorus]
Me ollaan vapaita, me ollaan nuoria
Tama hetki on meidan, se on totta
No niin, nyt lahdetaan
Me ei koskaan pysahdyta

[Verse 2]
Han sanoi etta rakkaus on vahva
Me uskottiin siihen koko kesan
Ja jos maailma on kylma
Me sytytetaan tulen uudestaan`
	if r := readSheet(sheet); r.readsAsEnglish() {
		t.Fatalf("Finnish lyrics read as English: %+v", r)
	}
}

// taglishChorusSheet is Tagalog with a chorus half in English - two
// whole English lines - sung three times.
const taglishChorusSheet = `[Verse 1]
Naglalakad ako sa ulan ng gabi
Hawak ang puso kong sugatan pa rin
Sa bawat hakbang may liwanag sa daan
Hindi ako susuko kahit mahirap

[Chorus]
Ikaw ang tahanan ng puso ko
I will never let you go
Kahit saan ka man magpunta
You are the fire in my soul

[Verse 2]
Tinatago ko 'to sa loob ng dibdib
'Di mo makikita ang luha sa mata
Gagawin ko lahat para sa ating dalawa
Ganda ng umaga sa piling mo

[Chorus]
Ikaw ang tahanan ng puso ko
I will never let you go
Kahit saan ka man magpunta
You are the fire in my soul

[Bridge]
Sa dilim ng mundo ako'y babangon
Hawak kamay tayo hanggang dulo

[Chorus]
Ikaw ang tahanan ng puso ko
I will never let you go
Kahit saan ka man magpunta
You are the fire in my soul`

// heavyChorusSheet is Tagalog verses with a chorus three quarters
// English, sung three times.
const heavyChorusSheet = `[Verse 1]
Naglalakad ako sa ulan ng gabi
Hawak ang puso kong sugatan pa rin
Sa bawat hakbang may liwanag sa daan
Hindi ako susuko kahit mahirap

[Chorus]
We are the flame, we are the light
We break the chains and win the fight
The fire in my heart will never fade
Ikaw ang tahanan ng puso ko

[Verse 2]
Tinatago ko 'to sa loob ng dibdib
'Di mo makikita ang luha sa mata
Gagawin ko lahat para sa ating dalawa
Ganda ng umaga sa piling mo

[Chorus]
We are the flame, we are the light
We break the chains and win the fight
The fire in my heart will never fade
Ikaw ang tahanan ng puso ko

[Chorus]
We are the flame, we are the light
We break the chains and win the fight
The fire in my heart will never fade
Ikaw ang tahanan ng puso ko`

// A chorus is one part of the song however often it comes round: its
// English lines count once.
func TestRepeatedChorusCountsOnce(t *testing.T) {
	for name, sheet := range map[string]string{"light": taglishChorusSheet, "heavy": heavyChorusSheet} {
		// Every sung line, repeats and all, the way the sheet is sung.
		var sung []string
		english := 0
		for _, line := range strings.Split(sheet, "\n") {
			if line = strings.TrimSpace(sectionTagRe.ReplaceAllString(line, " ")); line != "" {
				sung = append(sung, line)
				if en, _ := identifiedEnglish(line); en {
					english++
				}
			}
		}
		r := readSheet(sheet)
		if r.Lines >= len(sung) {
			t.Fatalf("%s: %d judged lines of %d sung; the repeats were counted", name, r.Lines, len(sung))
		}
		if r.readsAsEnglish() {
			t.Errorf("%s: a Tagalog sheet with an English chorus read as English: %+v", name, r)
		}
		if name == "heavy" && float64(english)/float64(len(sung)) < englishLineShare {
			t.Fatalf("the fixture tests nothing: with every repeat counted only %d of %d lines are English",
				english, len(sung))
		}
	}
	// A repeated Tagalog chorus does not hide English verses either.
	if !readsEnglish(englishSheet + "\n\n[Chorus]\nKahit saan ka man magpunta\nKahit saan ka man magpunta") {
		t.Fatal("an English sheet with a Tagalog line passed")
	}
}

// Spoken Tagalog drops the front of "ito" and "ano": "gagawin ko to",
// "ganda, no?". Those are Tagalog, not English "to" and "no".
func TestTagalogToAndNoAreItsOwn(t *testing.T) {
	sheet := `[Verse 1]
Ganito pala ang buhay no
Gagawin ko to para sa iyo
Sino ba talaga ako no
Kanino ba to, sabihin mo

[Chorus]
Ano ba to, bakit ganito
Hindi ko alam kung saan to
Ikaw lang, ikaw lang no
Ikaw ang mahal ko, totoo to`
	if r := readSheet(sheet); r.readsAsEnglish() {
		t.Fatalf("Tagalog's own to/no read as English: %+v", r)
	}
	if titleReadsEnglish("Ano Ba To", sheet, "tl") {
		t.Fatal("a Tagalog name with its own to read as English")
	}
}

// A song in a language the engine has no tag for is written and sung
// as written, the first time it is asked for.
func TestUncheckedLanguageSheetIsKept(t *testing.T) {
	var logs logSink
	sheet := uncheckedSheets["Afrikaans"]
	f := &langFake{sheets: []string{sheet}, names: []string{`{"title":"Jy Is My Lig","subtitle":"rock"}`}}
	b := langBuilder(t, f, &logs)
	b.SetLanguages([]string{"Afrikaans"})
	s := wordsmithSession()
	s.SungLanguages = []string{"Afrikaans"}
	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets, want 1", wrote)
	}
	if f.lyric.Load() != 1 || len(logs.events("lyrics_wrong_language_retry")) != 0 {
		t.Fatal("an Afrikaans sheet was asked for again")
	}
	spec := b.BuildSpec(context.Background(), s, 150)
	if spec.Lyrics != sheet {
		t.Fatalf("the Afrikaans sheet was not sung: %q", firstLine(spec.Lyrics))
	}
}

// A sheet that comes back right ends the count of drops, and a round
// with one in it is not followed by a wait: only a round whose every
// sheet came back in English slows the asking down. Each sheet the
// round is missing is asked for once.
func TestAGoodSheetEndsTheCountOfDrops(t *testing.T) {
	var logs logSink
	e := englishSheet
	f := &langFake{
		// A drop, a good sheet, a drop.
		sheets: []string{e, e, e, tagalogSheet, e},
		names:  []string{tagalogName},
	}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyricsRound(context.Background(), s, 3, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets, want 1", wrote)
	}
	if n := f.lyric.Load(); n != 7 {
		t.Fatalf("%d lyric calls; three sheets asked for once each come to 7", n)
	}
	if n := len(logs.events("lyrics_wrong_language")); n != 2 {
		t.Fatalf("%d drops logged, want 2", n)
	}
	if got := b.WrongLanguageDrops(s); got != 1 {
		t.Fatalf("%d drops counted; the good sheet should have ended the count before the last", got)
	}
	if b.WrongLanguageWait(s) != 0 || len(logs.events("lyrics_wrong_language_backoff")) != 0 {
		t.Fatal("a round with a good sheet in it is followed by a wait")
	}
	if !b.helperUsable() || b.AwaitingLyrics(s) {
		t.Fatal("the good sheet is not on the shelf")
	}
}

// An export stocks its songs once, before its engine starts, with no
// later round on the card: a sheet dropped for coming back in English
// is asked for again, until three in a row are dropped. The radio's
// own round asks for each sheet once and leaves the rest to its next
// round.
func TestAnExportAsksAgainForADroppedSheet(t *testing.T) {
	e := englishSheet
	// A drop, a good sheet, a drop, then good sheets for good, each a
	// song of its own: the same sheet four times over would be asked
	// for again on other grounds.
	sheets := append([]string{e, e, e, tagalogSheet, e, e, e}, moreTagalogSheets...)

	var logs logSink
	f := &langFake{sheets: sheets, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyrics(context.Background(), s, 4, nil); wrote != 4 {
		t.Fatalf("the export stocked %d of its 4 songs", wrote)
	}
	if n := f.lyric.Load(); n != 10 {
		t.Fatalf("%d lyric calls, want 10: two sheets dropped and asked for again", n)
	}

	var roundLogs logSink
	rf := &langFake{sheets: sheets, names: []string{tagalogName}}
	rb := langBuilder(t, rf, &roundLogs)
	rs := tagalogSession(rb)
	if wrote := rb.StockLyricsRound(context.Background(), rs, 4, nil); wrote != 2 {
		t.Fatalf("the round wrote %d sheets, want 2: each of the 4 asked for once", wrote)
	}
	if n := rf.lyric.Load(); n != 8 {
		t.Fatalf("the round made %d lyric calls, want 8", n)
	}
}

// An export whose writer turns to English for good stops asking after
// three sheets in a row are dropped, sheets written before them or
// not, and starts the wait only when it wrote nothing.
func TestAnExportGivesUpAfterThreeDropsInARow(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{tagalogSheet, englishSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyrics(context.Background(), s, 5, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets, want the one Tagalog sheet", wrote)
	}
	if n := f.lyric.Load(); n != int32(1+roundGivesUpAfter*(1+maxLanguageRetries)) {
		t.Fatalf("%d lyric calls, want %d", n, 1+roundGivesUpAfter*(1+maxLanguageRetries))
	}
	if b.WrongLanguageDrops(s) != roundGivesUpAfter || b.WrongLanguageWait(s) != 0 {
		t.Fatalf("%d drops, wait %v; want %d drops and no wait after a sheet was written",
			b.WrongLanguageDrops(s), b.WrongLanguageWait(s), roundGivesUpAfter)
	}

	var allLogs logSink
	af := &langFake{sheets: []string{englishSheet}, names: []string{tagalogName}}
	ab := langBuilder(t, af, &allLogs)
	as := tagalogSession(ab)
	if wrote := ab.StockLyrics(context.Background(), as, 5, nil); wrote != 0 {
		t.Fatalf("wrote %d English sheets", wrote)
	}
	if n := af.lyric.Load(); n != int32(roundGivesUpAfter*(1+maxLanguageRetries)) {
		t.Fatalf("%d lyric calls, want %d", n, roundGivesUpAfter*(1+maxLanguageRetries))
	}
	if ab.WrongLanguageWait(as) == 0 {
		t.Fatal("an export that wrote nothing in the song's language started no wait")
	}
}

// Only a sheet accepted in a language other than English ends the
// count of drops. In a session singing Tagalog and English, the
// English sheets the writer gets right say nothing about its Tagalog:
// they end the wait - the writer is answering again - but the header
// keeps counting the Tagalog sheets it drops.
func TestOnlyASheetInAnotherLanguageEndsTheCount(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	b.SetLanguages([]string{"Tagalog", "English"})
	s := wordsmithSession()
	s.SungLanguages = []string{"Tagalog", "English"}
	langs := languagesKey(s, Render(s))
	for range 3 {
		b.noteWrongLanguage(langs)
	}
	b.noteRoundDropped(langs, map[string]int{"Tagalog": 3})
	if b.WrongLanguageDrops(s) != 3 || b.WrongLanguageWait(s) == 0 {
		t.Fatalf("set-up: %d drops, wait %v", b.WrongLanguageDrops(s), b.WrongLanguageWait(s))
	}

	b.noteAccepted(langs, checksLanguage(LyricsRequest{Language: "en", LanguageName: "English"}))
	if got := b.WrongLanguageDrops(s); got != 3 {
		t.Fatalf("an English sheet ended the count of Tagalog drops: %d left", got)
	}
	if b.WrongLanguageWait(s) != 0 {
		t.Fatal("an accepted sheet did not end the wait")
	}

	b.noteAccepted(langs, checksLanguage(LyricsRequest{Language: "tl", LanguageName: "Tagalog"}))
	if got := b.WrongLanguageDrops(s); got != 0 {
		t.Fatalf("a Tagalog sheet left %d drops counted", got)
	}
}
