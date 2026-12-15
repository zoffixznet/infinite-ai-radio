package prompting

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"iar/internal/prosody"
	"iar/internal/session"
)

// This file is the step between a session's theme and its songs. A
// theme is a handful of words ("inner fire, defiance, breaking
// chains"), and a writer asked for a song about those words every time
// writes the same song every time. So the theme is first turned into
// premises: short paragraphs, each a fuller description of one angle on
// the theme - what one song is about, its mood, what it dwells on -
// written to suit the session's music. Every song is written from a
// premise of its own.
//
// A premise says what a song is about and nothing about how to sing
// it. Whether the song has a narrator, characters or a place is left
// to the lyric writer, as it always was with the bare theme: an anthem
// wants none of them, a ballad may want all three.
//
// The premises are kept in a pool per theme that refills as songs use
// it up, and the pool lives on disk so a restart finds it stocked.

// Premise is one song's subject.
type Premise struct {
	// Summary is the premise in one line: the angle it takes.
	Summary string `json:"summary,omitempty"`
	// Text is the paragraph the song is written from.
	Text string `json:"text"`
	// Drops counts the sheets written from this premise that were
	// thrown away: one line over and over, or the wrong language.
	Drops int `json:"drops,omitempty"`
	// facet marks a stand-in taken from the theme's own words when no
	// premise could be made. It belongs to no pool and is never put
	// back in one.
	facet bool
}

const (
	// premiseBatch is how many premises one call asks for. Measured on
	// the lyric writer's model: eight keeps the cost near a second a
	// premise without the drift a bigger batch shows.
	premiseBatch = 8
	// premiseBatchCrowded is the batch while the music engine holds
	// the graphics card and the writer runs on the processor, where a
	// full batch takes minutes.
	premiseBatchCrowded = 4
	// premiseBatchOpener is the batch for a round of one sheet that
	// finds the pool empty: a session's first song, or the first after
	// a new theme. A full batch and the angles it starts from would
	// hold that song's words back twice as long, so it gets a small
	// batch with no angle call, and the round after it does the rest.
	premiseBatchOpener = 3
	// premiseMaxDrops is how many sheets written from one premise may
	// be thrown away before the premise is: the second.
	premiseMaxDrops = 2
	// premiseRecentShown is how many recent summaries a call is given
	// to steer away from; premiseRecentKept is how many premises a new
	// one is compared against.
	premiseRecentShown = 30
	premiseRecentKept  = 60
	// premiseUnusedMax caps the unused premises kept per theme, and
	// premisePoolsMax the themes remembered: the least recently used
	// pool goes first.
	premiseUnusedMax = 64
	premisePoolsMax  = 12
	// premiseAnglesPerCall is how many angles one angle call lists;
	// premiseAnglesMax caps the unused ones kept.
	premiseAnglesPerCall = 24
	premiseAnglesMax     = 48
	// A premise outside these word counts is thrown away: shorter is
	// the theme again, longer is a story the writer would retell. The
	// model writes 55 to 85.
	premiseMinWords = 30
	premiseMaxWords = 110
	// premiseMinNew is the fewest content words a premise must add to
	// the theme's own: one that adds fewer is the theme restated.
	premiseMinNew = 8
	// premiseBodyAlike and premiseSummaryAlike are the shares of
	// shared content words (Jaccard) at which a premise repeats one
	// already written. Bodies are compared without the theme's words,
	// which every premise of a theme is free to use. Measured: distinct
	// premises of one theme share up to a fifth of their words.
	premiseBodyAlike    = 0.30
	premiseSummaryAlike = 0.5
	// premiseSpareCalls is how many calls a refill may make beyond the
	// ones its size needs, so a run of rejections ends the refill and
	// never loops.
	premiseSpareCalls = 2
	// premiseRest is how long a pool is left alone after a refill that
	// produced nothing. Songs take their subject from the theme's own
	// facets meanwhile.
	premiseRest = 10 * time.Minute
)

// premiseOpenerBudget bounds the opener's premise step (see
// premiseBatchOpener). When it runs out the song is written from one
// of the theme's facets and the pool is not rested: the next round
// refills it at leisure.
var premiseOpenerBudget = 20 * time.Second

const premiseSystem = "You help a songwriter fill an album. You turn the album's short theme into song premises: " +
	"each premise describes what one song is about - one angle on the theme, the song's mood, and what it dwells on - " +
	"written to suit the music's style. Every premise takes a different angle. Write plain English prose. Reply in JSON."

const premiseAngleSystem = "You help a songwriter find subjects. Reply in JSON."

// premiseSchema splits the paragraph into three fields. A single
// "premise" string ignores every word count it is given; short fields
// come back at the right length.
var premiseSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"premises": {
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"summary": {"type": "string"},
					"about":   {"type": "string"},
					"mood":    {"type": "string"},
					"dwells":  {"type": "string"}
				},
				"required": ["summary", "about", "mood", "dwells"]
			}
		}
	},
	"required": ["premises"]
}`)

var premiseAngleSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"angles": {"type": "array", "items": {"type": "string"}}
	},
	"required": ["angles"]
}`)

// premiseSource is what premises are made from: the session's theme
// and the music it is sung over.
type premiseSource struct {
	// Theme is the session's lyric theme; empty draws the premises
	// from the mood of the music.
	Theme string
	// Style is the rendered music description.
	Style string
	// Genres are the session's genre tags, which a premise must not
	// name: a premise that names the music makes a song about the
	// music.
	Genres []string
}

// key names the pool: one per theme, and for a session without a theme
// one per music description.
func (s premiseSource) key() string {
	if t := strings.Join(strings.Fields(strings.ToLower(s.Theme)), " "); t != "" {
		return "theme:" + t
	}
	return "music:" + strings.Join(strings.Fields(strings.ToLower(s.Style)), " ")
}

// premisePool is one theme's premises.
type premisePool struct {
	Key string `json:"key"`
	// Used is when the pool was last drawn from or added to.
	Used time.Time `json:"used"`
	// Unused are the premises no song has been written from yet.
	Unused []Premise `json:"unused,omitempty"`
	// Recent are the newest premises written, used or not, newest
	// last: what the next ones must differ from.
	Recent []Premise `json:"recent,omitempty"`
	// Angles are the unused starting points, already shuffled.
	Angles []string `json:"angles,omitempty"`
	// Facet counts the stand-ins taken from the theme's own facets.
	Facet int `json:"facet,omitempty"`
	// restUntil is when a pool whose refill produced nothing may be
	// refilled again.
	restUntil time.Time
}

// premiseFile is the pools as they are kept on disk.
type premiseFile struct {
	Pools []*premisePool `json:"pools"`
}

// premiseStore holds the pools and keeps them on disk.
type premiseStore struct {
	log *slog.Logger
	// refill is held for a whole refill, so two never run against the
	// same helper at once: the second finds the pool already stocked.
	refill sync.Mutex

	mu    sync.Mutex
	path  string
	pools map[string]*premisePool
	// saveFailed records that a failed save has been reported, so a
	// full disk is said once and not for every song.
	saveFailed bool
}

func newPremiseStore(log *slog.Logger) *premiseStore {
	if log == nil {
		log = slog.Default()
	}
	return &premiseStore{log: log, pools: map[string]*premisePool{}}
}

// open reads the pools kept at path and keeps them there from now on.
// A file that cannot be read is reported and started over: premises
// are cheap to write again.
func (st *premiseStore) open(path string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.path = path
	st.pools = map[string]*premisePool{}
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			st.log.Warn("song premises unreadable; starting over", "event", "premises_unreadable",
				"path", path, "error", err.Error())
		}
		return
	}
	var f premiseFile
	if err := json.Unmarshal(raw, &f); err != nil {
		st.log.Warn("song premises unreadable; starting over", "event", "premises_unreadable",
			"path", path, "error", err.Error())
		return
	}
	for _, p := range f.Pools {
		if p != nil && p.Key != "" {
			st.pools[p.Key] = p
		}
	}
}

// read loads the pools kept at path as something to steer away from
// and nothing more: the premises written there are remembered, none of
// the unused ones is taken, and nothing is ever written back. It is
// for a builder that runs beside the one the file belongs to. Two
// that both drew from the file would hand out the same premises, and
// whichever saved last would undo the other.
func (st *premiseStore) read(path string) {
	st.open(path)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.path = ""
	for _, p := range st.pools {
		p.Unused, p.Angles = nil, nil
	}
}

// poolLocked returns the pool for key, creating it (st.mu held). The
// least recently used pools beyond the cap are forgotten.
func (st *premiseStore) poolLocked(key string) *premisePool {
	p := st.pools[key]
	if p == nil {
		p = &premisePool{Key: key}
		st.pools[key] = p
	}
	p.Used = time.Now()
	for len(st.pools) > premisePoolsMax {
		oldest := ""
		for k, other := range st.pools {
			if k != key && (oldest == "" || other.Used.Before(st.pools[oldest].Used)) {
				oldest = k
			}
		}
		if oldest == "" {
			break
		}
		delete(st.pools, oldest)
	}
	return p
}

// saveLocked writes the pools to disk (st.mu held): to a temporary
// file first, so a crash mid-write leaves the previous pools intact.
func (st *premiseStore) saveLocked() {
	if st.path == "" {
		return
	}
	f := premiseFile{}
	for _, p := range st.pools {
		f.Pools = append(f.Pools, p)
	}
	slices.SortFunc(f.Pools, func(a, b *premisePool) int { return strings.Compare(a.Key, b.Key) })
	err := func() error {
		raw, err := json.MarshalIndent(f, "", " ")
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(st.path), 0o755); err != nil {
			return err
		}
		// A temporary file of its own: an export running beside the
		// radio keeps its pools in the same place.
		tmp, err := os.CreateTemp(filepath.Dir(st.path), filepath.Base(st.path)+".*.tmp")
		if err != nil {
			return err
		}
		_, err = tmp.Write(raw)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), st.path)
		}
		if err != nil {
			os.Remove(tmp.Name())
		}
		return err
	}()
	if err != nil && !st.saveFailed {
		st.log.Warn("song premises not saved; a restart writes them again", "event", "premises_save_failed",
			"path", st.path, "error", err.Error())
	}
	st.saveFailed = err != nil
}

// status reports how many unused premises the pool holds and whether
// it is resting after a refill that produced nothing.
func (st *premiseStore) status(key string) (unused int, resting bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.pools[key]
	if p == nil {
		return 0, false
	}
	return len(p.Unused), time.Now().Before(p.restUntil)
}

// take hands out the pool's oldest unused premise.
func (st *premiseStore) take(key string) (Premise, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.pools[key]
	if p == nil || len(p.Unused) == 0 {
		return Premise{}, false
	}
	out := p.Unused[0]
	p.Unused = append([]Premise(nil), p.Unused[1:]...)
	p.Used = time.Now()
	st.saveLocked()
	return out, true
}

// giveBack returns a premise whose sheet was never written - the call
// failed, or was cut short - to be the next one handed out: nothing
// says the premise had a part in it.
func (st *premiseStore) giveBack(key string, pr Premise) {
	if pr.facet || pr.Text == "" {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(key)
	for _, have := range p.Unused {
		if have.Text == pr.Text {
			return
		}
	}
	p.Unused = append([]Premise{pr}, p.Unused...)
	if len(p.Unused) > premiseUnusedMax {
		p.Unused = p.Unused[:premiseUnusedMax]
	}
	st.saveLocked()
}

// dropped takes back a premise whose sheet was written and thrown
// away: one line over and over, or the wrong language. The premise may
// be what set the writer off, so it goes to the back of the pool,
// behind every premise not yet tried, and one whose second sheet is
// dropped is not kept at all - handed out next, it would be dropped
// again, and the writer rested over a single premise while the good
// ones waited behind it. It reports whether the premise was kept.
func (st *premiseStore) dropped(key string, pr Premise) bool {
	if pr.facet || pr.Text == "" {
		return true
	}
	pr.Drops++
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(key)
	for _, have := range p.Unused {
		if have.Text == pr.Text {
			return true
		}
	}
	if pr.Drops >= premiseMaxDrops || len(p.Unused) >= premiseUnusedMax {
		return false
	}
	p.Unused = append(p.Unused, pr)
	st.saveLocked()
	return true
}

// nextFacet is the stand-in subject when no premise can be had: the
// theme's comma-separated facets, one per song, in rotation. Empty for
// a session without a theme, whose songs then follow the music's mood
// as they always did.
func (st *premiseStore) nextFacet(key, theme string) Premise {
	facets := themeFacets(theme)
	if len(facets) == 0 {
		return Premise{}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(key)
	out := facets[p.Facet%len(facets)]
	p.Facet = (p.Facet + 1) % len(facets)
	st.saveLocked()
	return Premise{Text: out, facet: true}
}

// themeFacets splits a theme into the parts its writer listed.
func themeFacets(theme string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(theme, func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == '\n'
	}) {
		if part = strings.Join(strings.Fields(part), " "); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// recentSummaries lists the newest n premise summaries, newest last.
func (st *premiseStore) recentSummaries(key string, n int) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.pools[key]
	if p == nil {
		return nil
	}
	recent := p.Recent
	if len(recent) > n {
		recent = recent[len(recent)-n:]
	}
	out := make([]string, 0, len(recent))
	for _, pr := range recent {
		if pr.Summary != "" {
			out = append(out, pr.Summary)
		}
	}
	return out
}

// dealAngles hands out up to n unused angles.
func (st *premiseStore) dealAngles(key string, n int) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(key)
	if n > len(p.Angles) {
		n = len(p.Angles)
	}
	out := append([]string(nil), p.Angles[:n]...)
	p.Angles = append([]string(nil), p.Angles[n:]...)
	return out
}

// addAngles shuffles fresh angles in behind the unused ones.
func (st *premiseStore) addAngles(key string, fresh []string) {
	rand.Shuffle(len(fresh), func(i, j int) { fresh[i], fresh[j] = fresh[j], fresh[i] })
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(key)
	p.Angles = append(p.Angles, fresh...)
	if len(p.Angles) > premiseAnglesMax {
		p.Angles = p.Angles[:premiseAnglesMax]
	}
}

// angleCount reports how many unused angles the pool holds.
func (st *premiseStore) angleCount(key string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	if p := st.pools[key]; p != nil {
		return len(p.Angles)
	}
	return 0
}

// accept checks one premise against the rules and the pool, and adds
// it when it passes. It returns why a rejected premise was rejected,
// or "" for one that was kept.
func (st *premiseStore) accept(src premiseSource, pr Premise) string {
	if reason := premiseFault(src, pr); reason != "" {
		return reason
	}
	theme := contentStems(src.Theme)
	body := premiseStems(pr.Summary+" "+pr.Text, theme)
	summary := contentStems(pr.Summary)
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(src.key())
	for _, have := range p.Recent {
		if jaccard(body, premiseStems(have.Summary+" "+have.Text, theme)) >= premiseBodyAlike {
			return "repeats a premise"
		}
	}
	for _, have := range p.Recent {
		if jaccard(summary, contentStems(have.Summary)) >= premiseSummaryAlike {
			return "repeats a summary"
		}
	}
	if reason := premiseMusicFault(src, pr); reason != "" {
		return reason
	}
	if len(p.Unused) >= premiseUnusedMax {
		return "the pool is full"
	}
	p.Unused = append(p.Unused, pr)
	p.Recent = append(p.Recent, pr)
	if len(p.Recent) > premiseRecentKept {
		p.Recent = append([]Premise(nil), p.Recent[len(p.Recent)-premiseRecentKept:]...)
	}
	return ""
}

// premiseEchoWords are the request's own words coming back ("the song
// dwells on ..."): they say nothing about what a premise is about.
var premiseEchoWords = wordList("dwell dwells dwelling mood premise")

// premiseStems is what a premise is made of beyond the theme: its
// content-word stems without the theme's own, which every premise of
// the theme may use, and without the request's echo.
func premiseStems(text string, theme map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, w := range contentWordsPlain(text) {
		if stem := wordStem(w); !theme[stem] && !premiseEchoWords[w] {
			out[stem] = true
		}
	}
	return out
}

// premiseFault applies the rules that need no pool: a premise must be
// whole, the right length, and more than the theme given back. The
// theme's words are welcome in it - a premise is the theme made
// bigger - but one made of little else adds nothing to write from.
func premiseFault(src premiseSource, pr Premise) string {
	if pr.Summary == "" || pr.Text == "" {
		return "incomplete"
	}
	if n := len(strings.Fields(pr.Text)); n < premiseMinWords || n > premiseMaxWords {
		return "wrong length"
	}
	if theme := contentStems(src.Theme); len(theme) > 0 {
		if added := premiseStems(pr.Summary+" "+pr.Text, theme); len(added) < premiseMinNew {
			return "adds nothing to the theme"
		}
	}
	return ""
}

// premiseSoundWords are what a premise that describes the recording is
// made of. A premise is asked what a song is about; told how it
// sounds, the writer sings about guitars.
var premiseSoundWords = stemSet("guitar bass bassline drum riff synth distortion turntable amp amplifier vocal")

// premiseMusicFault rejects a premise that turned the music into its
// subject: it names the session's genre, or describes the instruments.
// A theme that is itself about them ("slap bass and good times") makes
// its words fair.
func premiseMusicFault(src premiseSource, pr Premise) string {
	flat := " " + flattenWords(pr.Summary+" "+pr.Text) + " "
	theme := contentStems(src.Theme)
	hits := map[string]bool{}
	for _, w := range strings.Fields(flat) {
		if stem := wordStem(w); premiseSoundWords[stem] && !theme[stem] {
			hits[stem] = true
		}
	}
	if len(hits) >= 2 {
		return "describes the sound"
	}
	for _, mark := range genreMarks(src.Genres) {
		if strings.Contains(flat, " "+mark+" ") {
			return "names the genre"
		}
	}
	return ""
}

// genreMarks turns genre tags into the phrases that give a premise
// away as being about the music: each tag as a whole, and any word of
// it that is not an everyday one ("synthwave", "lo-fi"). Everyday
// words stay out - a premise may well have a rock, a house or a
// country road in it. A theme that names its genre ("funk nights")
// cannot be written about at all under this rule, which is why the
// songs then fall back on the theme's own facets.
func genreMarks(genres []string) []string {
	var out []string
	add := func(mark string) {
		if len(mark) >= 4 && !slices.Contains(out, mark) {
			out = append(out, mark)
		}
	}
	everyday := func(word string) bool {
		return prosody.Known(word) && prosody.Common(word)
	}
	for _, tag := range genres {
		words := strings.Fields(strings.ToLower(tag))
		for _, w := range words {
			if flat := flattenWords(w); !everyday(flat) && !everyday(strings.ReplaceAll(flat, " ", "")) {
				add(flat)
			}
		}
		if len(words) > 1 {
			add(flattenWords(tag))
		}
	}
	return out
}

// flattenWords lowercases text and reduces everything that is not a
// letter or a digit to single spaces, so phrases compare on words.
func flattenWords(text string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(text) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// wordList builds a lookup from a space-separated list.
func wordList(words string) map[string]bool {
	return wordSet(strings.Fields(words)...)
}

// closedClassWords are grammar words the prosody package's own lists
// leave in: they say nothing about what a text is about, and counting
// them makes any two texts look alike.
var closedClassWords = wordList(`his hers their theirs its our ours mine yours from after before where
while through over under then than too also been were being who whom whose which why these those
only even ever never now still yet again away back off onto upon until till because since though
although despite without within between against among along across around behind beside beyond
toward towards during each every any many much more most other another such same own both few one
two three once should must may might shall cannot something nothing everything anything someone
everyone nobody anyone myself yourself himself herself itself ourselves themselves`)

// contentWordsPlain lists the distinct content words of plain English
// text: letters only, three or more of them, grammar words left out.
func contentWordsPlain(text string) []string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '\'':
			return r
		case r == '’':
			return '\''
		}
		return ' '
	}, text)
	var out []string
	for _, w := range prosody.ContentWords(clean) {
		if len(w) < 3 || closedClassWords[w] || strings.ContainsRune(w, '\'') {
			continue
		}
		out = append(out, w)
	}
	return out
}

// wordStem reduces a word to what its forms share, for telling
// whether two texts use the same word. It goes one step past the
// prosody package's stem, which leaves "fire" and "fires" apart
// ("fire", "fir"): a final e is dropped as well, so fire, fires, fired
// and firing all meet. That folds a few unrelated words together
// ("car", "care"), which is harmless when counting what a text is
// about.
func wordStem(w string) string {
	s := prosody.Stem(prosody.Normalize(w))
	if len(s) >= 4 && strings.HasSuffix(s, "e") {
		s = s[:len(s)-1]
	}
	return s
}

// contentStems is the set of content-word stems of plain English text.
func contentStems(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range contentWordsPlain(text) {
		out[wordStem(w)] = true
	}
	return out
}

// properNames finds the names in a premise: capitalised words inside a
// sentence, and a capitalised opener followed by a comma ("Tomas, the
// pilot, ..."). The dictionary knows most first names as ordinary
// words, so nothing else tells them from things to sing about.
func properNames(text string) map[string]bool {
	names := map[string]bool{}
	start := true
	for _, tok := range strings.Fields(text) {
		word := prosody.Normalize(tok)
		bare := strings.TrimLeft(tok, `"'([`)
		capital := bare != "" && bare[0] >= 'A' && bare[0] <= 'Z'
		if capital && word != "" && word != "i" && (!start || strings.HasSuffix(tok, ",")) {
			names[word] = true
		}
		start = strings.ContainsAny(tok[len(tok)-1:], ".!?")
	}
	return names
}

// jaccard is the share of two sets' members that both hold.
func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	both := 0
	for k := range a {
		if b[k] {
			both++
		}
	}
	return float64(both) / float64(len(a)+len(b)-both)
}

// premiseGenericWords never count as worn: they are how any summary
// is told, not what it is about.
var premiseGenericWords = wordList("says say said tells told asks asked after despite without even though while being gets goes takes")

// wornWords finds what the recent summaries lean on: content words
// found in a quarter of them (and in three at least), at most six. A
// small model copies the shape of the list it is shown - every premise
// becomes "the fire that ..." - and naming the worn words is what
// moves it on. The theme's own words can wear out like any other: that
// is how a theme about fire gets songs that are not all about fire.
// They are taken from the summaries only: taken from whole premises
// they come out as filler the model ignores.
func wornWords(summaries []string) []string {
	need := max(3, len(summaries)/4)
	count := map[string]int{}
	shown := map[string]map[string]int{}
	for _, s := range summaries {
		seen := map[string]bool{}
		for _, w := range contentWordsPlain(s) {
			stem := wordStem(w)
			if premiseGenericWords[w] || seen[stem] {
				continue
			}
			seen[stem] = true
			count[stem]++
			if shown[stem] == nil {
				shown[stem] = map[string]int{}
			}
			shown[stem][w]++
		}
	}
	var stems []string
	for stem, n := range count {
		if n >= need {
			stems = append(stems, stem)
		}
	}
	slices.SortFunc(stems, func(a, b string) int {
		if count[a] != count[b] {
			return count[b] - count[a]
		}
		return strings.Compare(a, b)
	})
	if len(stems) > 6 {
		stems = stems[:6]
	}
	out := make([]string, 0, len(stems))
	for _, stem := range stems {
		out = append(out, commonestForm(shown[stem]))
	}
	return out
}

// commonestForm picks the spelling a stem was seen in most often, so a
// word list reads as words ("refuses") and not as stems ("refus").
func commonestForm(forms map[string]int) string {
	best := ""
	for form, n := range forms {
		if best == "" || n > forms[best] || (n == forms[best] && form < best) {
			best = form
		}
	}
	return best
}

// premisePrompt is the request for one batch of premises. It says what
// a premise holds and that each must differ from the others, and
// nothing about voice, people or places: those are the lyric writer's
// to choose, song by song.
func premisePrompt(src premiseSource, recent, angles []string, n int) string {
	var b strings.Builder
	theme := strings.TrimSpace(src.Theme)
	if theme != "" {
		fmt.Fprintf(&b, "Theme: %s\n", theme)
	} else {
		b.WriteString("There is no theme: the songs follow the mood of the music.\n")
	}
	fmt.Fprintf(&b, "Music: %s\n\n", src.Style)
	if len(recent) > 0 {
		b.WriteString("Already written - take a different angle from every one of these:\n")
		for _, s := range recent {
			b.WriteString("- " + s + "\n")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Write %d new premises.\n", n)
	b.WriteString("For each give: summary (the song's angle in one line, under 12 words); " +
		"about (what this song is about, two sentences); " +
		"mood (the feeling of the song, one sentence: the feeling itself, not the instruments); " +
		"dwells (what the song dwells on - the images, moments or thoughts it keeps coming back to, " +
		"one or two sentences).\n")
	if len(angles) > 0 {
		b.WriteString("Start each premise from its own angle, one per premise, in this order:\n")
		for i, a := range angles {
			fmt.Fprintf(&b, "%d. %s\n", i+1, a)
		}
	}
	if theme != "" {
		b.WriteString("Each premise is a bigger, fuller version of the theme seen from its angle, and fits the music: " +
			"hard music gets hard feelings, gentle music gets gentle ones.\n")
	} else {
		b.WriteString("Each premise fits the music: hard music gets hard feelings, gentle music gets gentle ones.\n")
	}
	if worn := wornWords(recent); len(worn) > 0 {
		fmt.Fprintf(&b, "The premises above lean too hard on these words: %s. "+
			"Build none of the new ones on them; find other sides of the theme.\n", strings.Join(worn, ", "))
	}
	return b.String()
}

// premiseAnglePrompt asks for the angles premises start from. They
// come from the model, for this theme: left to itself a batch of
// premises is eight takes on the theme's first word, and a fixed list
// of subjects would override any theme it did not fit.
func premiseAnglePrompt(src premiseSource) string {
	const shape = "Each is a short phrase of 4 to 10 words: a feeling, a moment, a memory, a promise, " +
		"a question, a celebration, a loss. Make them as different from each other as you can."
	if theme := strings.TrimSpace(src.Theme); theme != "" {
		return fmt.Sprintf("Music: %s\nTheme: %s\nList %d different angles a song could take on this theme. "+
			"Each names one side of the theme and stays plainly about it. %s", src.Style, theme, premiseAnglesPerCall, shape)
	}
	return fmt.Sprintf("Music: %s\nList %d different things a song with this music's mood could be about. %s",
		src.Style, premiseAnglesPerCall, shape)
}

// parsePremises reads one batch, joining each premise's three parts
// into its paragraph. ok is false for a reply that is not a batch at
// all.
func parsePremises(raw string) (out []Premise, ok bool) {
	var reply struct {
		Premises []struct {
			Summary string `json:"summary"`
			About   string `json:"about"`
			Mood    string `json:"mood"`
			Dwells  string `json:"dwells"`
		} `json:"premises"`
	}
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		return nil, false
	}
	for _, p := range reply.Premises {
		pr := Premise{Summary: strings.TrimRight(sanitizeLine(p.Summary, 200), ". ")}
		parts := []string{p.About, p.Mood, p.Dwells}
		whole := true
		for i, part := range parts {
			// The cap is far above any premise that passes: the length
			// rule judges a long one, a cut would only hide it.
			part = sanitizeLine(part, 2000)
			if part == "" {
				whole = false
				break
			}
			if !strings.ContainsAny(part[len(part)-1:], ".!?") {
				part += "."
			}
			parts[i] = part
		}
		if whole {
			pr.Text = strings.Join(parts, " ")
		}
		out = append(out, pr)
	}
	return out, true
}

// parseAngles reads one list of angles, dropping what is not a short
// phrase.
func parseAngles(raw string) []string {
	var reply struct {
		Angles []string `json:"angles"`
	}
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range reply.Angles {
		s = strings.TrimRight(sanitizeLine(s, 160), ". ")
		words := len(strings.Fields(s))
		if words < 2 || words > 20 || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
	}
	return out
}

// premiseRefill is what one refill did.
type premiseRefill struct {
	// Calls counts the premise calls made; none means the pool was
	// already stocked, or resting.
	Calls    int
	Accepted int
	Rejected int
	// Err is the call that failed, when one did.
	Err     error
	Seconds float64
}

// refillPlan is how one refill goes about its work.
type refillPlan struct {
	// batch is how many premises a call asks for.
	batch int
	// angles asks the model for starting points when the pool is short
	// of them; without it a call uses what angles are left, or none.
	angles bool
	// maxCalls caps the premise calls; zero leaves it to the size of
	// the refill.
	maxCalls int
	// budget bounds the whole refill; zero leaves each call its own
	// time. A refill that runs out of it rests nothing.
	budget time.Duration
}

// stock tops the pool for src up to want unused premises, a batch per
// call. The work is bounded: the calls the size needs plus a couple to
// spare, and it stops at the first call that fails or answers with no
// batch at all. A refill that produces nothing rests the pool.
func (st *premiseStore) stock(ctx context.Context, llm LLM, src premiseSource, want, batch int, stop func() bool) premiseRefill {
	return st.refillPool(ctx, llm, src, want, refillPlan{batch: batch, angles: true}, stop)
}

// stockOpener makes sure one premise is waiting, and holds the song
// that waits for it as little as it can: one small batch, no angle
// call, inside premiseOpenerBudget.
func (st *premiseStore) stockOpener(ctx context.Context, llm LLM, src premiseSource, stop func() bool) premiseRefill {
	return st.refillPool(ctx, llm, src, 1,
		refillPlan{batch: premiseBatchOpener, maxCalls: 1, budget: premiseOpenerBudget}, stop)
}

// refillPool is stock and stockOpener.
func (st *premiseStore) refillPool(ctx context.Context, llm LLM, src premiseSource, want int, plan refillPlan, stop func() bool) premiseRefill {
	var res premiseRefill
	key := src.key()
	batch := plan.batch
	// No more than the pool holds: a round deeper than that is topped
	// up again as its sheets use the premises up.
	want = min(want, premiseUnusedMax)
	if have, resting := st.status(key); have >= want || resting {
		return res
	}
	st.refill.Lock()
	defer st.refill.Unlock()
	have, resting := st.status(key)
	if have >= want || resting {
		return res
	}
	batch = max(batch, 1)
	start := time.Now()
	maxCalls := (want-have+batch-1)/batch + premiseSpareCalls
	if plan.maxCalls > 0 {
		maxCalls = min(maxCalls, plan.maxCalls)
	}
	if plan.budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, plan.budget)
		defer cancel()
	}
	noThink := false
	for res.Calls < maxCalls && ctx.Err() == nil && (stop == nil || !stop()) {
		if have, _ := st.status(key); have >= want {
			break
		}
		if plan.angles && st.angleCount(key) < batch {
			callCtx, cancel := context.WithTimeout(ctx, chatTimeout)
			raw, err := llm.ChatWith(callCtx, premiseAngleSystem, premiseAnglePrompt(src), ChatOpts{
				Format: premiseAngleSchema, Temperature: 1, Think: &noThink,
				NumCtx: 8192, NumPredict: 1200, KeepAliveSeconds: scribeKeepAlive,
			})
			cancel()
			if err != nil {
				res.Err = err
				break
			}
			st.addAngles(key, parseAngles(raw))
		}
		// Without angles the call still works, it only drifts sooner;
		// with fewer than a batch, the batch is as many as there are.
		angles := st.dealAngles(key, batch)
		n := batch
		if len(angles) > 0 {
			n = len(angles)
		}
		recent := st.recentSummaries(key, premiseRecentShown)
		res.Calls++
		callCtx, cancel := context.WithTimeout(ctx, chatTimeout)
		raw, err := llm.ChatWith(callCtx, premiseSystem, premisePrompt(src, recent, angles, n), ChatOpts{
			Format: premiseSchema, Temperature: 1, Think: &noThink,
			NumCtx: 8192, NumPredict: 200*n + 200, KeepAliveSeconds: scribeKeepAlive,
		})
		cancel()
		if err != nil {
			res.Err = err
			break
		}
		got, ok := parsePremises(raw)
		if !ok || len(got) == 0 {
			res.Err = fmt.Errorf("the reply held no premises")
			break
		}
		for _, pr := range got {
			if reason := st.accept(src, pr); reason != "" {
				res.Rejected++
				st.log.Debug("song premise rejected", "event", "premise_rejected",
					"reason", reason, "summary", pr.Summary)
				continue
			}
			res.Accepted++
		}
	}
	res.Seconds = time.Since(start).Seconds()
	st.mu.Lock()
	// A refill cut short - a steer, the round's budget, the opener's -
	// says nothing about the model, and rests nothing.
	if res.Accepted == 0 && (res.Calls > 0 || res.Err != nil) && ctx.Err() == nil {
		st.poolLocked(key).restUntil = time.Now().Add(premiseRest)
	}
	st.saveLocked()
	st.mu.Unlock()
	return res
}

// SetPremiseFile names the file the song premises are kept in, and
// reads what a previous run left there. Without it the premises live
// in memory only. The file belongs to one builder at a time: a second
// one beside it uses ReadPremiseFile.
func (b *Builder) SetPremiseFile(path string) {
	b.premises.open(path)
}

// ReadPremiseFile reads the premises another builder keeps at path, so
// the ones written here take other angles, and leaves the file alone:
// none of its unused premises is taken and nothing is written to it.
// An export uses it, since it may run while the radio plays. This
// builder's own premises live in memory only.
func (b *Builder) ReadPremiseFile(path string) {
	b.premises.read(path)
}

// premiseSource names what the session's premises are made from.
func (b *Builder) premiseSource(s *session.Session, r Rendered) premiseSource {
	src := premiseSource{Theme: s.LyricsTheme, Style: r.Caption}
	if s.Spec != nil {
		src.Genres = append(src.Genres, s.Spec.Genre...)
	}
	// The base prompt's first tag anchors the style, whether or not it
	// was ever parsed into the genre list. A prompt written as a
	// sentence has no tag to take.
	if first, _, _ := strings.Cut(s.BasePrompt, ","); len(strings.Fields(first)) >= 1 && len(strings.Fields(first)) <= 4 {
		src.Genres = append(src.Genres, strings.TrimSpace(first))
	}
	return src
}

// stockPremises tops the session's premise pool up so `want` songs
// each have a subject of their own waiting. It is part of writing the
// songs' words and runs in the same window; when no premise can be
// made the songs take the theme's facets in turn (see takePremise),
// and the writing goes on either way.
func (b *Builder) stockPremises(ctx context.Context, src premiseSource, want int, stop func() bool) {
	if want <= 0 || !b.helperUsable() {
		return
	}
	batch := premiseBatch
	if b.engineBusyNow() {
		batch = premiseBatchCrowded
	}
	b.logRefill(src, b.premises.stock(ctx, b.ollama, src, want, batch, stop))
}

// stockOpenerPremise is stockPremises for a round of one sheet: the
// song that waits for it is the one the listener is waiting for, so an
// empty pool gets a small batch inside a short budget (see
// premiseBatchOpener) and the full refill is left to the round after.
func (b *Builder) stockOpenerPremise(ctx context.Context, src premiseSource, stop func() bool) {
	if !b.helperUsable() {
		return
	}
	b.logRefill(src, b.premises.stockOpener(ctx, b.ollama, src, stop))
}

// logRefill writes the one log line a refill gets; a pool that was
// already stocked gets none.
func (b *Builder) logRefill(src premiseSource, res premiseRefill) {
	if res.Calls == 0 && res.Err == nil {
		return
	}
	ready, _ := b.premises.status(src.key())
	attrs := []any{"event", "premises_stocked", "count", res.Accepted, "rejected", res.Rejected,
		"model", b.ollama.Model(), "seconds", res.Seconds, "ready", ready}
	if res.Err != nil {
		attrs = append(attrs, "error", res.Err.Error())
	}
	b.log.Info("song premises written ahead", attrs...)
}

// takePremise is the subject for the next sheet: a premise from the
// session's pool, or - when the pool is bare - the next of the theme's
// own facets.
func (b *Builder) takePremise(src premiseSource) Premise {
	if pr, ok := b.premises.take(src.key()); ok {
		return pr
	}
	return b.premises.nextFacet(src.key(), src.Theme)
}

// returnPremise puts back the premise of a sheet that was never
// written - the call failed or came back empty - so the next sheet is
// written from it.
func (b *Builder) returnPremise(src premiseSource, pr Premise) {
	b.premises.giveBack(src.key(), pr)
}

// premiseDropped takes back the premise of a sheet that was written
// and dropped. It waits behind the premises not yet tried, and is set
// aside for good when a second sheet written from it is dropped too.
func (b *Builder) premiseDropped(src premiseSource, pr Premise) {
	if !b.premises.dropped(src.key(), pr) {
		b.log.Info("song premise set aside: the sheets written from it were dropped",
			"event", "premise_set_aside", "summary", pr.Summary, "dropped_sheets", pr.Drops+1)
	}
}
