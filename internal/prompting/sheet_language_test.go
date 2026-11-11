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

// Love songs in languages the music engine has no tag for, whose own
// core words spell English markers: "is", "in", "my", "so", "was",
// "by" in Afrikaans; "an", "a", "i", "is" in Irish; "i", "a", "he",
// "me", "no" in Maori and Hawaiian. On the full marker list each of
// these read as English.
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

// A language the engine has no tag for is judged only by the English
// words no other language spells: its own words never count against
// it, and an English sheet is still caught.
func TestUncheckedLanguagesPass(t *testing.T) {
	for name, sheet := range uncheckedSheets {
		tag := languageTag("", name)
		if tag != "" {
			t.Fatalf("%s has the tag %q; the fixture is for a language without one", name, tag)
		}
		if !checksLanguage(LyricsRequest{LanguageName: name}) {
			t.Fatalf("%s is not checked at all", name)
		}
		if readsEnglish(sheet, tag) {
			t.Errorf("%s lyrics read as English (share %.3f)", name, englishShare(judgedWords(sheet), tag))
		}
		if !titleReadsEnglish("Fire Within", sheet, tag) {
			t.Errorf("an English name passed for a %s song", name)
		}
	}
	// The same is true of a tagged Latin-alphabet language whose words
	// were never checked against the markers.
	if calibratedTag("tr") || calibratedTag("") {
		t.Fatal("an unchecked language is judged on the full list")
	}
	if !readsEnglish(englishSheet, "tr") || !readsEnglish(englishSheet, "") {
		t.Fatal("an English sheet passed for an unchecked language")
	}
	// A name of the language's own short words is its own.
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
	if readsEnglish(sheet, "fi") {
		t.Fatalf("Finnish lyrics read as English (share %.3f)", englishShare(judgedWords(sheet), "fi"))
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

// A chorus is one part of the song however often it comes round: its
// English lines count once.
func TestRepeatedChorusCountsOnce(t *testing.T) {
	if every := englishShare(sungWords(taglishChorusSheet), "tl"); every < englishShareLimit {
		t.Fatalf("the fixture tests nothing: with every repeat counted it scores only %.3f", every)
	}
	if readsEnglish(taglishChorusSheet, "tl") {
		t.Fatalf("a Tagalog sheet with two English chorus lines read as English (share %.3f)",
			englishShare(judgedWords(taglishChorusSheet), "tl"))
	}
	// A repeated English chorus does not hide English verses either.
	if !readsEnglish(englishSheet+"\n\n[Chorus]\nKahit saan ka man magpunta\nKahit saan ka man magpunta", "tl") {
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
	if !calibratedTag("tl") {
		t.Fatal("Tagalog is not judged on the full marker list it was measured on")
	}
	words := judgedWords(sheet)
	n := 0
	for _, w := range words {
		if w == "to" || w == "no" {
			n++
		}
	}
	if share := float64(n) / float64(len(words)); share < englishShareLimit {
		t.Fatalf("the fixture tests nothing: its to/no share is only %.3f", share)
	}
	if readsEnglish(sheet, "tl") {
		t.Fatalf("Tagalog's own to/no read as English (share %.3f)", englishShare(words, "tl"))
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

// One sheet that comes back right ends a run of drops: only drops in a
// row rest the writer, not a few scattered over a long session.
func TestAGoodSheetEndsARunOfDrops(t *testing.T) {
	var logs logSink
	e := englishSheet
	f := &langFake{
		// One drop, a good sheet, two drops, a good sheet.
		sheets: []string{e, e, e, tagalogSheet, e, e, e, e, e, e, taglishChorusSheet},
		names:  []string{tagalogName},
	}
	b := langBuilder(t, f, &logs)
	s := tagalogSession(b)
	if wrote := b.StockLyrics(context.Background(), s, 2, nil); wrote != 2 {
		t.Fatalf("wrote %d sheets, want 2", wrote)
	}
	if n := len(logs.events("lyrics_wrong_language")); n != 3 {
		t.Fatalf("%d drops logged, want 3", n)
	}
	if rest := logs.events("lyrics_wrong_language_rest"); len(rest) != 0 {
		t.Fatalf("three drops with a good sheet between them rested the writer: %v", rest)
	}
	if !b.helperUsable() {
		t.Fatal("the writer is resting")
	}
}
