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
// premises: short paragraphs, each one concrete scene from one
// particular person's life that carries the theme's feeling without
// naming it. Every song is written from a premise of its own.
//
// The premises are kept in a pool per theme that refills as songs use
// it up, and the pool lives on disk so a restart finds it stocked.

// Premise is one song's subject.
type Premise struct {
	// Summary is the premise in one line: who, where, what happens.
	Summary string `json:"summary,omitempty"`
	// Text is the paragraph the song is written from.
	Text string `json:"text"`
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
	// premiseSeedsPerCall is how many situations one seed call lists;
	// premiseSeedsMax caps the unused ones kept.
	premiseSeedsPerCall = 24
	premiseSeedsMax     = 48
	// A premise outside these word counts is thrown away: shorter is a
	// caption, longer is a story.
	premiseMinWords = 40
	premiseMaxWords = 130
	// premiseBodyAlike and premiseSummaryAlike are the shares of
	// shared content words (Jaccard) at which a premise repeats one
	// already written. Measured: lower rejects premises that read as
	// distinct, higher only catches word-for-word repeats.
	premiseBodyAlike    = 0.20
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

const premiseSystem = "You are a story editor for a songwriter. You turn a broad theme into song premises: " +
	"each one a single concrete scene from one particular person's life - who they are, where they are, " +
	"the moment it happens, and what changes for them. The theme is the feeling underneath; it is never named. " +
	"The stakes must be strong enough to carry the music's energy. A premise is about a life, not about music: " +
	"nobody in it sings, raps, plays an instrument or performs. Every premise must be a different life: " +
	"different kind of person, age, place, time and trouble. Write plain, specific English prose. Reply in JSON."

const premiseSeedSystem = "You help a songwriter find subjects. Reply in JSON."

// premiseSchema splits the paragraph into four fields. A single
// "premise" string ignores every word count it is given; four short
// fields come back at the right length.
var premiseSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"premises": {
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"summary": {"type": "string"},
					"person":  {"type": "string"},
					"place":   {"type": "string"},
					"trouble": {"type": "string"},
					"turn":    {"type": "string"}
				},
				"required": ["summary", "person", "place", "trouble", "turn"]
			}
		}
	},
	"required": ["premises"]
}`)

var premiseSeedSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"situations": {"type": "array", "items": {"type": "string"}}
	},
	"required": ["situations"]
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
	// name: the style keeps leaking into the subject otherwise.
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
	// Situations are the unused starting points, already shuffled.
	Situations []string `json:"situations,omitempty"`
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

// giveBack returns a premise whose sheet was never written, to be the
// next one handed out.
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

// deal hands out up to n unused situations.
func (st *premiseStore) deal(key string, n int) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(key)
	if n > len(p.Situations) {
		n = len(p.Situations)
	}
	out := append([]string(nil), p.Situations[:n]...)
	p.Situations = append([]string(nil), p.Situations[n:]...)
	return out
}

// addSituations shuffles fresh situations in behind the unused ones.
func (st *premiseStore) addSituations(key string, fresh []string) {
	rand.Shuffle(len(fresh), func(i, j int) { fresh[i], fresh[j] = fresh[j], fresh[i] })
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(key)
	p.Situations = append(p.Situations, fresh...)
	if len(p.Situations) > premiseSeedsMax {
		p.Situations = p.Situations[:premiseSeedsMax]
	}
}

// situationCount reports how many unused situations the pool holds.
func (st *premiseStore) situationCount(key string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	if p := st.pools[key]; p != nil {
		return len(p.Situations)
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
	body := contentStems(pr.Summary + " " + pr.Text)
	summary := contentStems(pr.Summary)
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.poolLocked(src.key())
	for _, have := range p.Recent {
		if jaccard(body, contentStems(have.Summary+" "+have.Text)) >= premiseBodyAlike {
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

// premiseFault applies the rules that need no pool: a premise must be
// whole, the right length, and must not restate the theme in the
// theme's own words. One theme word is allowed - "she drives the coast
// road" is a fair premise for a theme about late-night drives - two
// mean the theme was copied instead of shown.
func premiseFault(src premiseSource, pr Premise) string {
	if pr.Summary == "" || pr.Text == "" {
		return "incomplete"
	}
	if n := len(strings.Fields(pr.Text)); n < premiseMinWords || n > premiseMaxWords {
		return "wrong length"
	}
	if theme := contentStems(src.Theme); len(theme) > 0 {
		hits := 0
		for stem := range contentStems(pr.Summary + " " + pr.Text) {
			if theme[stem] {
				hits++
			}
		}
		if hits >= 2 {
			return "restates the theme"
		}
	}
	return ""
}

// premiseMusicWords are what a premise about someone making music is
// made of. The prompt forbids it and it still happens in a share of
// premises: the style of the music leaks into the subject.
var premiseMusicWords = wordList("song sing music guitar band synth melody rap drum")

// premiseMusicFault rejects a premise that turned the music into its
// subject: it names the session's genre, or leans on music words.
func premiseMusicFault(src premiseSource, pr Premise) string {
	flat := " " + flattenWords(pr.Summary+" "+pr.Text) + " "
	hits := map[string]bool{}
	for _, w := range strings.Fields(flat) {
		if stem := wordStem(w); premiseMusicWords[stem] {
			hits[stem] = true
		}
	}
	if len(hits) >= 2 {
		return "is about music"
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
// country road in it.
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
// sentence, and a capitalised opener followed by a comma ("Tomas, 52,
// pilots ..."). The dictionary knows most first names as ordinary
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
// becomes "X refuses to ..." - and naming the worn words is what moves
// it on. They are taken from the summaries only: taken from whole
// premises they come out as filler the model ignores.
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

// themeWords lists the theme's own words as the premise call is told
// not to copy them: the content words longer than three letters.
func themeWords(theme string) []string {
	var out []string
	for _, w := range contentWordsPlain(theme) {
		if len(w) > 3 {
			out = append(out, w)
		}
	}
	return out
}

// premisePrompt is the request for one batch of premises.
func premisePrompt(src premiseSource, recent, situations []string, n int) string {
	var b strings.Builder
	theme := strings.TrimSpace(src.Theme)
	if theme != "" {
		fmt.Fprintf(&b, "Theme (the feeling underneath, never named): %s\n", theme)
	} else {
		b.WriteString("There is no theme: draw the feeling from the music's mood alone.\n")
	}
	fmt.Fprintf(&b, "Music: %s\n\n", src.Style)
	if len(recent) > 0 {
		b.WriteString("Already written - do not repeat any of these people, places or situations, go somewhere else:\n")
		for _, s := range recent {
			b.WriteString("- " + s + "\n")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Write %d new premises.\n", n)
	b.WriteString("For each give: summary (one line: who, where, what happens, under 15 words); " +
		"person (first name, age, what they do, one sentence); place (the exact place and moment, one sentence); " +
		"trouble (what pushes against them, one or two sentences); " +
		"turn (what they do and what changes, one or two sentences).\n")
	if len(situations) > 0 {
		b.WriteString("Start each premise from its own situation, one per premise, in this order:\n")
		for i, s := range situations {
			fmt.Fprintf(&b, "%d. %s\n", i+1, s)
		}
	}
	b.WriteString("Each premise is plainly about the feeling of the theme - a reader feels it without being told - " +
		"and carries it at its true weight: hard music gets hard stakes, gentle music gets quiet moments.\n")
	if words := themeWords(theme); len(words) > 0 {
		fmt.Fprintf(&b, "Do not copy the theme's words (%s) into the premises; show the feeling through what happens.\n",
			strings.Join(words, ", "))
	}
	if worn := wornWords(recent); len(worn) > 0 {
		fmt.Fprintf(&b, "The premises above lean too hard on these words: %s. "+
			"Build none of the new ones on them; find other actions and other places.\n", strings.Join(worn, ", "))
	}
	return b.String()
}

// premiseSeedPrompt asks for the situations premises start from. They
// come from the model, for this theme: a fixed list of life's
// occasions gives variety, but it overrides any theme gentler or more
// particular than the list.
func premiseSeedPrompt(src premiseSource) string {
	feel := "the mood of this music"
	if theme := strings.TrimSpace(src.Theme); theme != "" {
		feel = "the feeling of this theme: " + theme
	}
	return fmt.Sprintf("Music: %s\nList %d different situations in which a person would feel %s. "+
		"Each is a short phrase naming a kind of person and a place, like 'a night nurse on a children's ward'. "+
		"Make them as different from each other as you can: ages, men and women, jobs, city and country, "+
		"home and work. Do not use the theme's own words.", src.Style, premiseSeedsPerCall, feel)
}

// parsePremises reads one batch, joining each premise's four parts
// into its paragraph. ok is false for a reply that is not a batch at
// all.
func parsePremises(raw string) (out []Premise, ok bool) {
	var reply struct {
		Premises []struct {
			Summary string `json:"summary"`
			Person  string `json:"person"`
			Place   string `json:"place"`
			Trouble string `json:"trouble"`
			Turn    string `json:"turn"`
		} `json:"premises"`
	}
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		return nil, false
	}
	for _, p := range reply.Premises {
		pr := Premise{Summary: strings.TrimRight(sanitizeLine(p.Summary, 200), ". ")}
		parts := []string{p.Person, p.Place, p.Trouble, p.Turn}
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

// parseSituations reads one seed list, dropping what is not a short
// phrase.
func parseSituations(raw string) []string {
	var reply struct {
		Situations []string `json:"situations"`
	}
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range reply.Situations {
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

// stock tops the pool for src up to want unused premises, a batch per
// call. The work is bounded: the calls the size needs plus a couple to
// spare, and it stops at the first call that fails or answers with no
// batch at all. A refill that produces nothing rests the pool.
func (st *premiseStore) stock(ctx context.Context, llm LLM, src premiseSource, want, batch int, stop func() bool) premiseRefill {
	var res premiseRefill
	key := src.key()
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
	noThink := false
	for res.Calls < maxCalls && ctx.Err() == nil && (stop == nil || !stop()) {
		if have, _ := st.status(key); have >= want {
			break
		}
		if st.situationCount(key) < batch {
			callCtx, cancel := context.WithTimeout(ctx, chatTimeout)
			raw, err := llm.ChatWith(callCtx, premiseSeedSystem, premiseSeedPrompt(src), ChatOpts{
				Format: premiseSeedSchema, Temperature: 1, Think: &noThink,
				NumCtx: 8192, NumPredict: 1200, KeepAliveSeconds: scribeKeepAlive,
			})
			cancel()
			if err != nil {
				res.Err = err
				break
			}
			st.addSituations(key, parseSituations(raw))
		}
		// Without situations the call still works, it only drifts
		// sooner; with fewer than a batch, the batch is as many as
		// there are.
		situations := st.deal(key, batch)
		n := batch
		if len(situations) > 0 {
			n = len(situations)
		}
		recent := st.recentSummaries(key, premiseRecentShown)
		res.Calls++
		callCtx, cancel := context.WithTimeout(ctx, chatTimeout)
		raw, err := llm.ChatWith(callCtx, premiseSystem, premisePrompt(src, recent, situations, n), ChatOpts{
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
	// A refill cut short by its caller - a steer, the round's budget -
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
// in memory only.
func (b *Builder) SetPremiseFile(path string) {
	b.premises.open(path)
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
	res := b.premises.stock(ctx, b.ollama, src, want, batch, stop)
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

// returnPremise puts back the premise of a sheet that failed or was
// dropped, so the next sheet is written from it.
func (b *Builder) returnPremise(src premiseSource, pr Premise) {
	b.premises.giveBack(src.key(), pr)
}
