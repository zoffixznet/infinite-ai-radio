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

func TestTagalogWithSomeEnglishPasses(t *testing.T) {
	if readsEnglish(tagalogSheet, "tl") {
		t.Fatalf("a Taglish sheet read as English (share %.3f)", englishShare(sungWords(tagalogSheet), "tl"))
	}
}

func TestEnglishSheetFails(t *testing.T) {
	for _, tag := range []string{"tl", "es", "ru", "pl", ""} {
		if !readsEnglish(englishSheet, tag) {
			t.Errorf("an English sheet passed for %q (share %.3f)", tag, englishShare(sungWords(englishSheet), tag))
		}
	}
	// Vocal runs pad an English song out; they do not make it Tagalog.
	padded := strings.Repeat("naa-ah-ee-ee-ee\n", 12) + englishSheet
	if !readsEnglish(padded, "tl") {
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
	if readsEnglish(tagged, "tl") {
		t.Fatal("English words inside section tags were counted")
	}
	words := sungWords("[Intro - the band]\n[Koro]Hindi ako susuko [ad lib: oh yeah]")
	if strings.Join(words, " ") != "hindi ako susuko" {
		t.Fatalf("sung words = %q", words)
	}
}

// Words the requested language spells like an English marker are its
// own: lyrics in those languages are not English.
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
		if readsEnglish(sheet, tag) {
			t.Errorf("%s lyrics read as English (share %.3f)", tag, englishShare(sungWords(sheet), tag))
		}
	}
}

// A sheet of a few words is too short to tell a language by.
func TestShortSheetsAreNotJudged(t *testing.T) {
	if readsEnglish("[Chorus]\nI love you", "tl") {
		t.Fatal("three words were judged")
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
	mu      sync.Mutex
	sheets  []string // lyric replies in order; the last repeats
	names   []string // name replies (JSON) in order; the last repeats
	systems []string // system prompts of the lyric calls
	users   []string // user prompts of the lyric calls
	nameSys []string // system prompts of the naming calls
	lyric   atomic.Int32
	naming  atomic.Int32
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
			f.mu.Lock()
			switch {
			case len(req.Format) > 0:
				f.nameSys = append(f.nameSys, system)
				reply = pick(f.names, f.naming.Add(1)-1)
			case strings.Contains(system, "song lyrics"):
				f.systems = append(f.systems, system)
				f.users = append(f.users, user)
				reply = pick(f.sheets, f.lyric.Add(1)-1)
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
// instruction made stricter, and the Tagalog one is the one sung.
func TestEnglishSheetIsAskedForAgain(t *testing.T) {
	var logs logSink
	f := &langFake{sheets: []string{englishSheet, englishSheet, tagalogSheet}, names: []string{tagalogName}}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)

	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets, want 1", wrote)
	}
	if n := f.lyric.Load(); n != 3 {
		t.Fatalf("%d lyric calls, want 3 (one and two retries)", n)
	}
	f.mu.Lock()
	first, retry := f.systems[0], f.systems[1]
	retryUser := f.users[2]
	f.mu.Unlock()
	if strings.Contains(first, "came back in English") {
		t.Fatal("the first request was already the strict one")
	}
	if !strings.Contains(retry, "write this song in Tagalog") || !strings.Contains(retry, "No English lines") {
		t.Fatalf("the retry was not stricter:\n%s", retry)
	}
	if !strings.Contains(retryUser, "Tagalog only") {
		t.Fatalf("the retry's request does not name the language: %q", retryUser)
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
}

// A writer that only ever answers in English never gets a sheet sung:
// each is dropped after two retries, the round goes on and then ends
// - it neither stalls nor loops - and the drops are logged, the batch
// once.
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
	go func() { done <- b.StockLyrics(context.Background(), s, 5, nil) }()
	wrote := <-done
	if wrote != 0 {
		t.Fatalf("wrote %d English sheets", wrote)
	}
	if n := f.lyric.Load(); n != int32(maxWrongLanguageRun*(1+maxLanguageRetries)) {
		t.Fatalf("%d lyric calls, want %d", n, maxWrongLanguageRun*(1+maxLanguageRetries))
	}
	if f.naming.Load() != 0 {
		t.Fatal("a dropped sheet's song was named")
	}
	drops := logs.events("lyrics_wrong_language")
	if len(drops) != maxWrongLanguageRun {
		t.Fatalf("%d drops logged, want %d", len(drops), maxWrongLanguageRun)
	}
	if drops[0]["language"] != "Tagalog" || drops[0]["model"] != "test-model" {
		t.Fatalf("drop record = %v", drops[0])
	}
	batch := logs.events("lyrics_wrong_language_batch")
	if len(batch) != 1 || batch[0]["dropped"] != float64(maxWrongLanguageRun) || batch[0]["languages"] != "Tagalog" {
		t.Fatalf("batch summary = %v", batch)
	}
	if len(logs.events("lyrics_wrong_language_rest")) != 1 {
		t.Fatal("the rest was not logged")
	}
	mu.Lock()
	if len(notes) != 1 || !strings.Contains(notes[0], "English instead of Tagalog") {
		t.Fatalf("terminal notices = %q", notes)
	}
	mu.Unlock()
	// Resting, the writer is not awaited: the planner goes on with the
	// engine's own words, which the engine writes in the tagged
	// language - nothing waits on a writer that cannot deliver.
	if b.helperUsable() || b.AwaitingLyrics(s) {
		t.Fatal("the writer still holds the planner up")
	}
	b.SetEngineBusy(false) // the card coming back does not end this rest
	if b.helperUsable() {
		t.Fatal("handing the card back ended a rest earned by language")
	}
	spec := b.BuildSpec(context.Background(), s, 150)
	if spec.Lyrics != "" || spec.VocalLanguage != "tl" || !strings.Contains(spec.SampleQuery, "sung in Tagalog") {
		t.Fatalf("the song fell back wrongly: lyrics %q language %q query %q",
			firstLine(spec.Lyrics), spec.VocalLanguage, spec.SampleQuery)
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
	b.mu.Lock()
	stocked := 0
	for _, q := range b.lyrReady {
		stocked += len(q)
	}
	b.mu.Unlock()
	if stocked != 0 {
		t.Fatalf("%d English sheets were stocked", stocked)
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
