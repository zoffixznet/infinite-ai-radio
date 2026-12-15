package prompting

import (
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"iar/internal/engine"
	"iar/internal/prosody"
)

// This file is the writer's memory of what the recent songs were made
// of. A small model left alone reaches for the same handful of images
// song after song; hook lines are already kept apart (AvoidHooks), but
// a session can share no chorus and still sing "chain" and "fire" in
// every sheet. So the content words of the last sheets are remembered
// per language, and the worn ones are handed to the writer as words to
// write the next song without: an image ("chain", "wall") once a third
// of the sheets carry it, a plain word ("stands", "slow") once two
// fifths do.

const (
	// imagerySheets is how many of the most recent sheets are
	// remembered per language.
	imagerySheets = 20
	// imageryMinSheets is the fewest sheets a word must be in to count
	// as worn, however few are remembered: below it, any word of a
	// young session would be worn at once.
	imageryMinSheets = 3
	// imageryMaxWords caps the words handed to the writer. The list
	// rides every lyric request: a long ban list is one a small model
	// stops reading, and one that takes the plain words away with the
	// images leaves the writer reaching for strange ones.
	imageryMaxWords = 6
	// ImagerySeedSongs is how many of the songbook's most recent songs
	// are read at start, so a restart does not forget what the songs
	// before it wore out. It is several times imagerySheets because
	// the book mixes languages.
	ImagerySeedSongs = 200
)

// lightLyricWords carry a line without being what it is about. Left
// in, they are the most frequent words of any twenty sheets and crowd
// everything else out of a capped list; no song can be written without
// them, so they never count as worn.
var lightLyricWords = stemSet(`let make made take took taken come came see saw seen know knew say said tell
told ask feel felt want need keep kept give gave find found think thought look put way thing time yeah
hey whoa gonna wanna gotta cause`)

// plainLyricWords are the plain verbs of standing, holding and going,
// and the adjectives of size and order. They are not images, and a
// writer told to stay off them the moment three songs share one has
// little plain left to say - but "stands" in seven songs of ten is
// heard all the same. So an image (the fire, the chain, the wall) is
// worn at a third of the sheets and one of these at two fifths: late
// enough that the plain words are there to write with, early enough
// that none of them ends up in more than half the songs.
var plainLyricWords = stemSet(`stand stood hold held sit sat stay hit run ran walk turn move wait watch hear
heard try stop start leave left live call show bring brought carry pull push reach step open close lie
lay rest stare touch speak talk listen begin began end pass meet met follow lead led send sent set use
work play pick lift drop throw threw catch caught fall fell become became remain seem mean meant hang
hung stick stuck slow low high long old new good bad little big small past last first next same real
true right whole full maybe always`)

// stemSet builds a lookup of word stems from a space-separated list,
// so one entry stands for every regular form of its word.
func stemSet(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words) {
		out[wordStem(w)] = true
	}
	return out
}

// grammarWords are the commonest grammar words, of four letters and
// more, of languages the radio is asked to sing in besides English.
// Sheets in those languages are remembered by their plain words - no
// dictionary says which carry meaning - and without this list the
// words every sheet shares are the ones for "not", "every" and "but",
// which no writer can leave out.
var grammarWords = wordList(`
hindi wala walang bawat pero kung lang nang para ikaw kayo sila kami tayo dito doon diyan ngayon
aking ating iyong kanyang akin atin iyon itong kahit dahil kapag hanggang sana naman ngunit saan bakit
paano lahat isang muli pang kasi talaga kaya mula upang habang kanila namin natin ninyo nila niya siya
dili kini kana unsa ngano tanan usab apan aron uban imong akong atong ilang iyang karon didto diri
como cuando donde porque aunque este esta estos estas esos esas aquel todo toda todos todas nada algo
solo también tambien siempre nunca ahora aquí aqui allí alli entre sobre hasta desde eres somos estoy
estás está estamos están tengo tiene tienes quiero puedo puede vamos nuestro nuestra ellos ellas
nosotros usted ustedes mientras otra otro cada quien
pour dans avec sans sous mais donc comme quand parce cette ceux elle elles nous vous leur leurs notre
votre tout toute tous toutes rien plus très tres encore jamais toujours aussi alors être etre avoir
suis sommes êtes etes sont était avait fait faire peux peut veux veut vais vont même meme chaque autre
autres quel quelle vers chez
nicht aber oder denn weil wenn dass diese dieser dieses diesen einem einen einer eines kein keine mein
meine dein deine sein seine unser euer ihre ihren mich dich sich euch immer niemals noch schon auch
sehr mehr alle alles nichts etwas wieder durch über uber unter zwischen gegen ohne nach beim wird
werden wurde habe hast haben hatte bist sind seid waren kann kannst will willst muss
тебя тебе меня мной тобой если чтобы когда потому этот этого этой этом были было была быть есть будет
буду только даже опять снова всегда никогда теперь здесь туда сюда очень свой своя свои моей моего
твой твоя твои наши наша ваши между через после перед пока лишь ведь надо можно нельзя него нему ними
себя себе
quando onde esse essa isso isto aquele tudo muito mais sempre agora até desde você voce vocês eles elas
estou tenho posso nosso nossa minha outro outra ainda
sono come dove perché perche anche questo questa questi queste quello quella tutto tutta tutti tutte
niente molto più adesso ancora dentro sopra sotto senza fino dalla della delle degli nella nelle sulla
loro nostro nostra vostro ogni altro altra essere avere siamo siete hanno aveva fatto fare puoi voglio
vuoi andiamo`)

// imagery remembers, per language, the content words of the most
// recent sheets.
type imagery struct {
	mu sync.Mutex
	// sheets holds each language's sheets oldest first; a sheet is its
	// words, keyed by what they are compared on (the stem in English,
	// the word itself elsewhere) and holding the word as written.
	sheets map[string][]map[string]string
}

func newImagery() *imagery {
	return &imagery{sheets: map[string][]map[string]string{}}
}

// imageryLanguage names the memory a song's words belong to: "en" for
// English (asked for, or left to the engine), otherwise the language's
// tag, or its name when it has no tag.
func imageryLanguage(code, name string) string {
	if (LyricsRequest{Language: code, LanguageName: name}).English() {
		return "en"
	}
	if code = strings.ToLower(strings.TrimSpace(code)); code != "" {
		return code
	}
	return strings.ToLower(strings.TrimSpace(name))
}

// sheetImagery reduces a lyric sheet to the words it is made of. An
// English sheet is read with the prosody package's content words and
// stems; any other is read as its plain words of four letters or more.
func sheetImagery(english bool, lyrics string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(lyrics, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "[") {
			continue
		}
		if english {
			for _, w := range contentWordsPlain(line) {
				stem := wordStem(w)
				if lightLyricWords[stem] || prosody.Vocable(w) {
					continue
				}
				if have, ok := out[stem]; !ok || len(w) < len(have) {
					out[stem] = w
				}
			}
			continue
		}
		for _, w := range strings.FieldsFunc(strings.ToLower(line), func(r rune) bool { return !unicode.IsLetter(r) }) {
			if utf8.RuneCountInString(w) >= 4 && !grammarWords[w] {
				out[w] = w
			}
		}
	}
	return out
}

// note remembers one sheet in its language, forgetting the oldest past
// imagerySheets.
func (m *imagery) note(language string, lyrics string) {
	if strings.TrimSpace(lyrics) == "" || lyrics == engine.InstrumentalLyrics {
		return
	}
	words := sheetImagery(language == "en", lyrics)
	if len(words) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sheets := append(m.sheets[language], words)
	if len(sheets) > imagerySheets {
		sheets = append([]map[string]string(nil), sheets[len(sheets)-imagerySheets:]...)
	}
	m.sheets[language] = sheets
}

// worn lists the words the language's recent sheets lean on, the most
// frequent first: the ones found in a third of them or more (and in
// imageryMinSheets at least), and the plain words (plainLyricWords)
// found in two fifths. Of two words in as many sheets the image comes
// first.
func (m *imagery) worn(language string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	sheets := m.sheets[language]
	need := max(imageryMinSheets, (len(sheets)+2)/3)
	needPlain := max(imageryMinSheets, (2*len(sheets)+4)/5)
	plain := func(key string) bool { return language == "en" && plainLyricWords[key] }
	count := map[string]int{}
	forms := map[string]map[string]int{}
	for _, sheet := range sheets {
		for key, word := range sheet {
			count[key]++
			if forms[key] == nil {
				forms[key] = map[string]int{}
			}
			forms[key][word]++
		}
	}
	var keys []string
	for key, n := range count {
		if n >= needPlain || (n >= need && !plain(key)) {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		if count[a] != count[b] {
			return count[b] - count[a]
		}
		if plain(a) != plain(b) {
			if plain(a) {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	if len(keys) > imageryMaxWords {
		keys = keys[:imageryMaxWords]
	}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, commonestForm(forms[key]))
	}
	return out
}

// SeedImagery remembers one song made before this run, so the writer
// starts out knowing what the songs before it were built on. language
// is the tag the song was sung under; a song with none is remembered
// only when its words read as English, since nothing says what else it
// is. Call it for the songbook's most recent songs, oldest first.
func (b *Builder) SeedImagery(language, lyrics string) {
	language = strings.ToLower(strings.TrimSpace(language))
	switch {
	case language == "" && !readsEnglish(lyrics):
		return
	case language == "":
		language = "en"
	}
	b.imagery.note(language, lyrics)
}

// noteSheet remembers a sheet the writer just wrote.
func (b *Builder) noteSheet(lang Language, lyrics string) {
	b.imagery.note(imageryLanguage(lang.Code, lang.Name), lyrics)
}

// wornWords lists the words the recent songs in lang lean on.
func (b *Builder) wornWords(lang Language) []string {
	return b.imagery.worn(imageryLanguage(lang.Code, lang.Name))
}
