package prompting

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"iar/internal/prosody"
)

// Scribe is the craft-aware lyric writer. It splits the job the way the
// research says a small local model needs: the model only ever proposes
// words while Go owns everything checkable - the song's structure, the
// rhyme plan (which lines rhyme, checked against the pronouncing
// dictionary, with concrete end-word candidates handed over when a
// pair misses), syllable discipline, repetition budgets and topic
// grounding. Sections are written one call at a time,
// validated deterministically, and rewritten with specific numeric
// feedback (a bounded number of tries) before the best attempt is
// kept: small models cannot judge their own writing, but they follow
// concrete corrections.
type Scribe struct {
	mu sync.Mutex
	// thinkingDuds counts planning calls where the model was asked to
	// think and answered nothing at all. Some models never finish that
	// call, and it costs minutes of the card's time per song, so past
	// the limit the thinking attempt is skipped for the rest of the
	// run and planning goes straight to the answer.
	thinkingDuds int
	// rhymeRetries, when set, replaces scribeRhymeRetries (tests).
	rhymeRetries *int
}

// Name implements LyricsGenerator.
func (*Scribe) Name() string { return "scribe" }

// Blurb implements LyricsGenerator.
func (*Scribe) Blurb() string {
	return "plans, drafts and revises; varied rhyme, controlled repetition"
}

// Timeout implements LyricsGenerator. The pipeline runs several model
// calls (plus repairs) strictly in the background, so the bound is
// generous; a slow write only delays how soon fresh words replace the
// previous track's.
func (*Scribe) Timeout() time.Duration { return 5 * time.Minute }

// keepsWornOut implements wornKeeper: an English song is planned and
// written section by section, each held to the worn words in turn. A
// song in any other language is written in one pass, and nothing here
// looks at what comes back.
func (*Scribe) keepsWornOut(req LyricsRequest) bool { return req.English() }

// scribeBrief is the concept the planning call produces: the topic
// pinned down to concrete, singable material.
type scribeBrief struct {
	Title   string   `json:"title"`
	Hook    string   `json:"hook"`
	Setting string   `json:"setting"`
	Story   string   `json:"story"`
	Verses  int      `json:"verses"`
	Bridge  bool     `json:"bridge"`
	Nouns   []string `json:"nouns"`
	Verbs   []string `json:"verbs"`
	Images  []string `json:"images"`
	Moods   []string `json:"moods"`
}

// scribeBriefSchema is a raw ordered schema: constrained decoding emits
// keys in schema order, so the brainstorm fields (setting, story,
// nouns, verbs, images) come before the hook and title that should be
// distilled FROM them. A Go map would marshal alphabetically and force
// the hook out first, unbrainstormed.
var scribeBriefSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"setting": {"type": "string"},
		"story":   {"type": "string"},
		"verses":  {"type": "integer"},
		"bridge":  {"type": "boolean"},
		"nouns":   {"type": "array", "items": {"type": "string"}},
		"verbs":   {"type": "array", "items": {"type": "string"}},
		"images":  {"type": "array", "items": {"type": "string"}},
		"moods":   {"type": "array", "items": {"type": "string"}},
		"hook":    {"type": "string"},
		"title":   {"type": "string"}
	},
	"required": ["setting", "story", "verses", "bridge", "nouns", "verbs", "images", "moods", "hook", "title"]
}`)

const scribeBriefSystem = `You are planning a song. Reply with JSON only.
Ground every field in the SONG TOPIC. Use plain, everyday, concrete
words a person can picture: real things, places, actions. No fantasy
imagery; never use neon, shadows, echoes, embers or twilight.
Fill the fields in this order:
"setting": where the song happens, one phrase.
"story": one short sentence per verse, in order, saying what that verse
shows.
"verses": how many verses this story needs - usually 2; 1 for a single
still scene; 3 only when the story truly has three stages.
"bridge": true when the song wants a turn before the last chorus - a
step back or a look ahead; false for a song that just rides its groove.
"nouns": 6-10 single common nouns you would actually see in the scene.
"verbs": 4-8 simple actions happening there.
"images": 3-5 short concrete phrases from the scene, 3-5 words each.
"moods": 2-4 feeling words that fit the music style.
"hook": one short singable line of 3 to 7 simple words that names the
topic plainly, built from the best of your nouns (it becomes the first
chorus line).
"title": 2-4 words.`

const scribeSectionSystem = `You write song lyrics one short section at a time, to order.
Output ONLY the section's lyric lines: one line per output line, no
numbering, no [tags], no quotes, no commentary.
House style: concrete everyday words (things you can see, hold, do);
one clear thought per line; short lines that sing; verbs over
adjectives; plain speech beats a forced rhyme; never use these words:
neon, shadows, echoes, whispers, embers, twilight, symphony, tapestry,
shimmering.
Follow every RULE in the request exactly.`

// scribeKeepAlive keeps the model loaded briefly after each helper
// call, so the calls that cluster around one track - the lyric write
// and the title that follows seconds later - share a single model load
// instead of paying a full load each (5+ GB moved twice per track,
// and minutes instead of seconds when the model runs on the CPU). It
// is also the total exposure after the cluster, or after an abandoned
// pipeline: the daemon evicts the model by itself this many seconds
// after the last call, giving the memory back to the music engine
// without an explicit unload racing the next caller.
const scribeKeepAlive = 30

// Generate implements LyricsGenerator.
func (s *Scribe) Generate(ctx context.Context, llm LLM, req LyricsRequest) (string, error) {
	if !req.English() {
		return s.simple(ctx, llm, req)
	}
	brief := s.brief(ctx, llm, req)
	// The plan decides the song's shape; the track is later sized to
	// the words (the engine derives a duration from lyric requests
	// that carry none), so no duration is consulted anywhere here.
	verses := clampVerses(brief.Verses)
	form := scribeFormFromPlan(verses, brief.Bridge)

	topic := req.subjectLine()
	if topic == "" {
		topic = "a scene matching the mood of the music"
	}

	// The rhyme plan: which lines of each section rhyme, each pair on
	// its own vowel sound so no two sections rhyme on the same sound
	// (the mono-rhyme failure). The writer finds the rhyme in its own
	// words first; a pair that misses is handed end-word candidates
	// from the dictionary for the word it already chose (see
	// rhymeProblem).
	usedEnds := map[string]bool{}
	usedSounds := map[string]string{}
	hook := s.usableHook(brief, req)
	// The words the recent songs wore out stay out of this one's
	// lines, except the ones its hook and title are made of: a song
	// called after a chain says "chain".
	worn := sectionWorn(brief, hook, req)

	written := make([][]string, len(form))
	var summary []string
	// Write the chorus first (it carries the hook and gets stamped into
	// every repeat), then the rest in song order.
	var order []int
	for i, sec := range form {
		if sec.CopyOf == -1 && sec.Kind == "chorus" {
			order = append(order, i)
		}
	}
	for i, sec := range form {
		if sec.CopyOf == -1 && sec.Kind != "chorus" {
			order = append(order, i)
		}
	}
	for _, idx := range order {
		sec := form[idx]
		spec := sectionSpec{kind: sec.Kind, lines: sec.Lines, pairs: sectionRhyme(sec.Kind, sec.Lines)}
		var rules []string
		rules = append(rules, fmt.Sprintf("exactly %d lines", sec.Lines))
		rules = append(rules, fmt.Sprintf("%d-%d syllables per line (aim for 7 or 8)", scribeSyllableMin, scribeSyllableMax))

		spec.fixed = map[int]string{}
		spec.usedSounds = usedSounds
		// Rhyme rules go LAST in the rule list: small models weight the
		// end of the prompt most, and rhyme is the hardest rule.
		var rhymeRules []string
		switch sec.Kind {
		case "chorus":
			if hook != "" {
				spec.fixed[0] = hook
				rules = append(rules, "line 1 must be exactly: "+hook)
			}
			spec.mentions = s.topicMentions(brief, req, 3)
			if hook == "" && len(spec.mentions) > 0 {
				rules = append(rules, "mention at least one of: "+strings.Join(spec.mentions, ", "))
			}
			rhymeRules = append(rhymeRules, pairRule(&spec, rhymePair{0, 1}), pairRule(&spec, rhymePair{2, 3}))
		case "verse":
			spec.mentions = s.verseMentions(brief, sec.Tag, verses)
			if len(spec.mentions) > 0 {
				rules = append(rules, "mention at least one of: "+strings.Join(spec.mentions, ", "))
			}
			spec.avoidWords = contentWordsOf(flattenLines(written))
			spec.avoidLines = flattenLines(written)
			rhymeRules = append(rhymeRules, pairRule(&spec, rhymePair{1, 3}),
				"lines 1 and 3 must not rhyme with anything")
		case "bridge":
			rules = append(rules, "a shift in perspective: step back or look ahead", "no rhyme needed")
			spec.mentions = s.topicMentions(brief, req, 2)
			spec.avoidWords = contentWordsOf(flattenLines(written))
			spec.avoidLines = flattenLines(written)
		}
		rules = append(rules, "end each line on a different word")
		// The words a section is told to mention are its own to use,
		// worn or not.
		spec.worn = withoutStems(worn, spec.mentions)
		if len(spec.worn) > 0 {
			rules = append(rules, "do not use these words, the last songs wore them out: "+strings.Join(sortedValues(spec.worn), ", "))
		}
		rules = append(rules, rhymeRules...)

		lines := s.writeSection(ctx, llm, req, withoutWorn(brief, spec.worn), topic, sec, spec, rules, summary, usedEnds)
		written[idx] = lines
		for _, l := range lines {
			if e := prosody.EndWord(l); e != "" {
				usedEnds[e] = true
			}
		}
		// The sound each of this section's pairs rhymed on is spent: the
		// sections still to come rhyme on others.
		for _, p := range spec.pairs {
			if p[0] >= len(lines) || p[1] >= len(lines) {
				continue
			}
			a, b := prosody.EndWord(lines[p[0]]), prosody.EndWord(lines[p[1]])
			if prosody.Rhymes(a, b) {
				usedSounds[prosody.Nucleus(a)] = a + "/" + b
			}
		}
		summary = append(summary, sec.Tag+"\n  "+strings.Join(lines, "\n  "))
	}

	// Assemble: Title Case tags, blank-line separated, [Intro] to
	// [Outro], chorus repeats stamped verbatim - the trained-on shape
	// of the engine's own example corpus.
	var b strings.Builder
	empty := 0
	b.WriteString("[Intro]\n")
	for i, sec := range form {
		lines := written[i]
		if sec.CopyOf >= 0 {
			lines = written[sec.CopyOf]
		}
		if len(lines) == 0 {
			empty++
			continue
		}
		b.WriteString("\n" + sec.Tag + "\n")
		for _, l := range lines {
			b.WriteString(polishLine(l) + "\n")
		}
	}
	b.WriteString("\n[Outro]\n")
	// A mostly-empty song means the model calls failed; erroring here
	// lets the builder count the failure and keep the previous sheet
	// (or the engine's planner) instead of singing a skeleton.
	if empty*2 > len(form) {
		return "", fmt.Errorf("scribe wrote only %d of %d sections", len(form)-empty, len(form))
	}
	return b.String(), nil
}

// pairRule holds two lines of a section to rhyme and renders the rule.
// It names no end words. A small model handed a menu of them ends the
// line on one whether or not the line then means anything ("Dreams
// keep their socks"); left to rhyme in its own words it writes the
// line first, and the dictionary's candidates wait for the pair that
// missed.
func pairRule(spec *sectionSpec, pair rhymePair) string {
	spec.pairs = appendPair(spec.pairs, pair)
	if _, fixed := spec.fixed[pair[0]]; fixed {
		return fmt.Sprintf("line %d must rhyme with line %d (a near rhyme is fine)", pair[1]+1, pair[0]+1)
	}
	return fmt.Sprintf("lines %d and %d must rhyme with each other (a near rhyme is fine)", pair[0]+1, pair[1]+1)
}

func appendPair(pairs []rhymePair, p rhymePair) []rhymePair {
	for _, have := range pairs {
		if have == p {
			return pairs
		}
	}
	return append(pairs, p)
}

// brief runs the planning call, retrying once, and falls back to a
// Go-built brief from the song's subject so the pipeline always has
// something concrete to write from. The plan is made from the song's
// own premise, which takes the theme's place as the topic; the
// session's theme rides along as what the whole album is about.
func (s *Scribe) brief(ctx context.Context, llm LLM, req LyricsRequest) scribeBrief {
	topic := req.subject()
	if topic == "" {
		topic = "no set topic: invent one plain, everyday scene that fits the music's mood, and name it in the hook"
	}
	user := "MUSIC STYLE: " + req.Style
	if theme := req.background(); theme != "" {
		user += "\nALBUM THEME: " + theme
	}
	user += "\nSONG TOPIC: " + topic
	if len(req.AvoidHooks) > 0 {
		user += "\nHooks already used recently, do not reuse or echo them: " + strings.Join(req.AvoidHooks, " | ")
	}
	if note := req.wornWordsNote(); note != "" {
		user += "\n" + note
	}
	// Planning is the one call where thinking earns its keep, but a
	// thinking model can spend the whole budget reasoning and answer
	// with nothing at all - and a plan that never lands costs the song
	// its shape, not just its words. So the first attempt thinks with
	// room to finish, and the retry turns thinking off entirely. Once
	// thinking has proved to be a dud on this model, it is not asked
	// for again.
	for attempt, a := range s.briefAttempts() {
		think := a.think
		// Each attempt gets its own slice of the budget. A thinking
		// model can burn minutes and still answer nothing, and an
		// unbounded first attempt leaves the retry with an already
		// expired context - both attempts then fail at once and the
		// song loses its plan.
		attemptCtx, cancel := context.WithTimeout(ctx, briefAttemptBudget(ctx, attempt))
		raw, err := llm.ChatWith(attemptCtx, scribeBriefSystem, user, ChatOpts{
			Format: scribeBriefSchema, Temperature: a.temp, Think: &think,
			NumCtx: 8192, NumPredict: a.predict, KeepAliveSeconds: scribeKeepAlive,
		})
		cancel()
		if err != nil {
			// Logged per attempt so a night of failing plans is
			// countable from the log (the planning call is the one
			// place thinking is asked for, and a model that burns its
			// budget on it surfaces here as an empty reply).
			slog.Default().Info("lyric plan call failed",
				"event", "scribe_brief_failed", "attempt", attempt+1, "error", err.Error())
			if think {
				s.noteThinkingDud()
			}
			continue
		}
		var b scribeBrief
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			slog.Default().Info("lyric plan unparseable",
				"event", "scribe_brief_failed", "attempt", attempt+1, "error", err.Error())
			continue
		}
		sanitizeBrief(&b)
		if briefUsable(b, req) || attempt == 1 {
			return b
		}
		if worn := wornInPlan(b, req.AvoidWords); len(worn) >= maxWornInPlan {
			slog.Default().Info("lyric plan leans on words the recent songs wore out; asking again",
				"event", "scribe_brief_worn", "words", strings.Join(worn, ", "))
		}
	}
	slog.Default().Info("lyric plan fell back to the standard shape",
		"event", "scribe_brief_fallback", "theme", req.Theme)
	return fallbackBrief(req)
}

// briefAttempt is one planning call's shape.
type briefAttempt struct {
	temp    float64
	think   bool
	predict int
}

// briefAttempts is the plan-then-retry pair, with the thinking attempt
// dropped once thinking has proved fruitless on this model.
func (s *Scribe) briefAttempts() []briefAttempt {
	if s.thinkingIsADud() {
		return []briefAttempt{
			{temp: 0.4, think: false, predict: 900},
			{temp: 0.8, think: false, predict: 700},
		}
	}
	return []briefAttempt{
		{temp: 0.4, think: true, predict: 2000},
		{temp: 0.8, think: false, predict: 700},
	}
}

// maxThinkingDuds is how many fruitless thinking attempts it takes to
// stop asking for thinking. Two rules out a single unlucky call.
const maxThinkingDuds = 2

func (s *Scribe) noteThinkingDud() {
	s.mu.Lock()
	s.thinkingDuds++
	n := s.thinkingDuds
	s.mu.Unlock()
	if n == maxThinkingDuds {
		slog.Default().Info("planning stops asking this model to think; it answers nothing when it does",
			"event", "scribe_thinking_disabled")
	}
}

func (s *Scribe) thinkingIsADud() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.thinkingDuds >= maxThinkingDuds
}

// briefAttemptBudget splits what is left of the caller's budget so the
// first attempt cannot spend all of it: half for the first, the
// remainder for the retry. Without a deadline to divide, each attempt
// gets the writer's own per-call ceiling.
func briefAttemptBudget(ctx context.Context, attempt int) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return briefAttemptCeiling
	}
	left := time.Until(deadline)
	if left <= 0 {
		return time.Second
	}
	if attempt == 0 {
		left /= 2
	}
	if left > briefAttemptCeiling {
		left = briefAttemptCeiling
	}
	return left
}

// briefAttemptCeiling caps a single planning call.
const briefAttemptCeiling = 3 * time.Minute

// sanitizeBrief trims and filters the model's plan to real, common
// words.
func sanitizeBrief(b *scribeBrief) {
	b.Title = sanitizeLine(b.Title, 48)
	b.Hook = sanitizeLine(strings.Trim(b.Hook, `."!?`), 64)
	b.Setting = sanitizeLine(b.Setting, 80)
	b.Story = sanitizeLine(b.Story, 160)
	clean := func(list []string, max int) []string {
		var out []string
		for _, w := range list {
			w = prosody.Normalize(w)
			if w != "" && prosody.Known(w) && len(out) < max {
				out = append(out, w)
			}
		}
		return out
	}
	b.Nouns = clean(b.Nouns, 10)
	b.Verbs = clean(b.Verbs, 8)
	b.Moods = clean(b.Moods, 4)
	var images []string
	for _, im := range b.Images {
		im = sanitizeLine(im, 48)
		if im != "" && len(images) < 5 {
			images = append(images, im)
		}
	}
	b.Images = images
}

// briefUsable checks the plan can carry a song: it has things to sing
// about, its hook is a real singable line, and it is not built on the
// words the recent songs wore out. It does not ask for the theme's own
// words: a plan held to them makes every song of a session the same
// song.
func briefUsable(b scribeBrief, req LyricsRequest) bool {
	if len(b.Nouns) < 3 || b.Hook == "" {
		return false
	}
	hw := prosody.Words(b.Hook)
	if len(hw) < 2 || len(hw) > 8 {
		return false
	}
	for _, w := range hw {
		if !prosody.Known(w) {
			return false
		}
	}
	return len(wornInPlan(b, req.AvoidWords)) < maxWornInPlan
}

// maxWornInPlan is how many worn words make a plan one that leans on
// them. One is chance; two is the same song again.
const maxWornInPlan = 2

// wornInPlan lists the worn words a plan is built on: the ones among
// its nouns, verbs and images, or in its hook or title.
func wornInPlan(b scribeBrief, avoid []string) []string {
	if len(avoid) == 0 {
		return nil
	}
	worn := map[string]string{}
	for _, w := range avoid {
		worn[wordStem(w)] = w
	}
	text := strings.Join(b.Nouns, " ") + " " + strings.Join(b.Verbs, " ") + " " +
		strings.Join(b.Images, " ") + " " + b.Hook + " " + b.Title
	var out []string
	for _, w := range prosody.Words(text) {
		if word, ok := worn[wordStem(w)]; ok && !slices.Contains(out, word) {
			out = append(out, word)
		}
	}
	return out
}

// sectionWorn is what the worn words come to for one song's lines:
// each worn word by its stem, without the ones the song's hook and
// title are made of.
func sectionWorn(b scribeBrief, hook string, req LyricsRequest) map[string]string {
	if len(req.AvoidWords) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, w := range req.AvoidWords {
		out[wordStem(w)] = w
	}
	return withoutStems(out, prosody.Words(hook+" "+b.Title))
}

// withoutStems returns the worn words less the ones among words.
func withoutStems(worn map[string]string, words []string) map[string]string {
	if len(worn) == 0 {
		return nil
	}
	skip := map[string]bool{}
	for _, w := range words {
		skip[wordStem(prosody.Normalize(w))] = true
	}
	out := map[string]string{}
	for stem, w := range worn {
		if !skip[stem] {
			out[stem] = w
		}
	}
	return out
}

// withoutWorn is the plan as a section is shown it: the words to draw
// from, less the ones the section is told not to use.
func withoutWorn(b scribeBrief, worn map[string]string) scribeBrief {
	if len(worn) == 0 {
		return b
	}
	keep := func(list []string) []string {
		var out []string
		for _, w := range list {
			if _, is := worn[wordStem(w)]; !is {
				out = append(out, w)
			}
		}
		return out
	}
	b.Nouns, b.Verbs = keep(b.Nouns), keep(b.Verbs)
	var images []string
	for _, im := range b.Images {
		clean := true
		for _, w := range prosody.Words(im) {
			if _, is := worn[wordStem(w)]; is {
				clean = false
				break
			}
		}
		if clean {
			images = append(images, im)
		}
	}
	b.Images = images
	return b
}

// sortedValues lists a lookup's values in order, so a prompt built
// from it reads the same every time.
func sortedValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// wornStems is the lookup for the words a request says are worn out.
func wornStems(req LyricsRequest) map[string]bool {
	worn := map[string]bool{}
	for _, w := range req.AvoidWords {
		worn[wordStem(w)] = true
	}
	return worn
}

// fallbackBrief builds a minimal plan from the song's subject alone -
// its premise, or the theme when it has none - so a failed planning
// call still yields grounded, on-topic writing.
func fallbackBrief(req LyricsRequest) scribeBrief {
	subject := req.subject()
	// The standard shape when no plan exists: two verses and a bridge.
	b := scribeBrief{Setting: req.subjectLine(), Story: subject, Verses: 2, Bridge: true}
	// A premise may name someone, and a name is nothing to hang a
	// chorus on; neither is a word the recent songs wore out.
	worn, names := wornStems(req), properNames(subject)
	words := contentWordsPlain(subject)
	for _, everyday := range []bool{true, false} {
		for _, w := range words {
			if len(b.Nouns) >= 8 || slices.Contains(b.Nouns, w) || worn[wordStem(w)] || names[w] {
				continue
			}
			if prosody.Known(w) && (!everyday || prosody.Common(w)) {
				b.Nouns = append(b.Nouns, w)
			}
		}
		if len(b.Nouns) >= 3 {
			break
		}
	}
	return b
}

// usableHook returns the brief's hook when it can anchor the chorus:
// singable length, and built from the plan's own material - one of
// its nouns, verbs or images. A hook from nowhere is not the song the
// plan describes.
func (s *Scribe) usableHook(b scribeBrief, req LyricsRequest) string {
	if b.Hook == "" {
		return ""
	}
	n, unknown := prosody.LineSyllables(b.Hook)
	if len(unknown) > 0 || n < 3 || n > scribeSyllableMax {
		return ""
	}
	if e := prosody.EndWord(b.Hook); e == "" || prosody.FunctionWord(e) || !prosody.Known(e) {
		return ""
	}
	material := append(append([]string{}, b.Nouns...), b.Verbs...)
	material = append(material, prosody.ContentWords(strings.Join(b.Images, " "))...)
	if len(material) > 0 && !mentionsAny([]string{b.Hook}, material) {
		return ""
	}
	return b.Hook
}

// topicMentions picks the words a section must ground itself in: the
// plan's own nouns, the ones the recent songs have not worn out first.
// The theme's words are not among them - held to those, every chorus
// of a session mentions the same three words.
func (s *Scribe) topicMentions(b scribeBrief, req LyricsRequest, n int) []string {
	worn := wornStems(req)
	var words, late []string
	for _, w := range b.Nouns {
		switch {
		case slices.Contains(words, w) || slices.Contains(late, w):
		case worn[wordStem(w)]:
			late = append(late, w)
		default:
			words = append(words, w)
		}
	}
	words = append(words, late...)
	if len(words) > n {
		words = words[:n]
	}
	return words
}

// verseMentions spreads the brief's nouns across the song's verses so
// each verse reaches for different furniture than the ones before it.
func (s *Scribe) verseMentions(b scribeBrief, tag string, total int) []string {
	if len(b.Nouns) == 0 {
		return nil
	}
	total = clampVerses(total)
	n := 1
	switch {
	case strings.Contains(tag, "2"):
		n = 2
	case strings.Contains(tag, "3"):
		n = 3
	}
	if n > total {
		n = total
	}
	lo := (n - 1) * len(b.Nouns) / total
	hi := n * len(b.Nouns) / total
	part := b.Nouns[lo:hi]
	if len(part) == 0 {
		part = b.Nouns
	}
	if len(part) > 3 {
		part = part[:3]
	}
	return part
}

// flattenLines joins every already-written section's lines.
func flattenLines(written [][]string) []string {
	var out []string
	for _, sec := range written {
		out = append(out, sec...)
	}
	return out
}

// contentWordsOf collects the distinct content words of written lines.
func contentWordsOf(lines []string) []string {
	return prosody.ContentWords(strings.Join(lines, " "))
}

// scribeRhymeRetries is how many times a section that keeps every
// other rule is sent back for a rhyme that missed. When they run out
// before the section's four tries do, the rest are not spent and the
// section's first attempt that kept every rule but the rhyme is sung,
// even if a later try rhymed more of its pairs; a rewrite sent back for
// another rule then no longer asks for the rhyme either. Misses of the
// other hard rules keep all four tries. At 3 the retries never run out
// early, so a section always gets its four tries and the best-scoring
// attempt is sung.
//
// Rewrites that chase a rhyme are where a line's ending gets swapped
// for a word that rhymes and means nothing there ("I shout until the
// silence care"), so fewer of them looked like the cure. Measured with
// qwen3:8b on ten nu-metal songs per setting, it was not: 3 retries
// rhymed 35 of 45 required pairs at 27 s a song, 1 retry 33 of 46 at
// 22 s, none 20 of 44 at 24 s, and 9, 8 and 9 of the ten sheets carried
// a senseless ending either way - the model writes those on its first
// try as readily as on a rewrite. Fewer retries cost rhymes and bought
// no sense, so a section keeps every try.
const scribeRhymeRetries = 3

// writeSection runs the write-validate-repair loop for one section and
// returns the best attempt's lines (possibly imperfect: the radio never
// stalls on a stubborn section).
func (s *Scribe) writeSection(ctx context.Context, llm LLM, req LyricsRequest, brief scribeBrief, topic string, sec scribeSection, spec sectionSpec, rules []string, summary []string, usedEnds map[string]bool) []string {
	var b strings.Builder
	fmt.Fprintf(&b, "MUSIC STYLE: %s\n", req.Style)
	fmt.Fprintf(&b, "SONG: %q - about %s.", brief.Title, topic)
	if brief.Setting != "" {
		fmt.Fprintf(&b, " Setting: %s.", brief.Setting)
	}
	if brief.Story != "" {
		fmt.Fprintf(&b, " Story: %s", brief.Story)
	}
	b.WriteString("\n")
	if len(brief.Nouns)+len(brief.Verbs) > 0 {
		fmt.Fprintf(&b, "WORDS TO DRAW FROM: %s\n", strings.Join(append(append([]string{}, brief.Nouns...), brief.Verbs...), ", "))
	}
	if len(brief.Images) > 0 {
		fmt.Fprintf(&b, "IMAGES TO DRAW FROM: %s\n", strings.Join(brief.Images, "; "))
	}
	if len(brief.Moods) > 0 {
		fmt.Fprintf(&b, "MOOD: %s\n", strings.Join(brief.Moods, ", "))
	}
	if len(summary) > 0 {
		fmt.Fprintf(&b, "ALREADY WRITTEN:\n%s\n", strings.Join(summary, "\n"))
	}
	fmt.Fprintf(&b, "SECTION TO WRITE: %s - %s\n", strings.Trim(sec.Tag, "[]"), sectionJob(sec))
	b.WriteString("RULES:\n")
	for _, r := range rules {
		b.WriteString("- " + r + "\n")
	}
	request := b.String()

	limit := scribeRhymeRetries
	if s.rhymeRetries != nil {
		limit = *s.rhymeRetries
	}
	var bestLines, firstPass []string
	bestPenalty := 1 << 30
	rhymeRetries, cutShort := 0, false
	prompt := request
	// Four tries: write, repair with specific problems, roll fresh,
	// repair once more; then the best-scoring attempt ships (an
	// endless radio never stalls on a stubborn section). A section that
	// keeps every rule but a rhyme is sent back at most limit times; if
	// that stops it before its fourth try, the first such attempt ships.
	const tries = 4
	for attempt := 0; attempt < tries; attempt++ {
		// Thinking stays OFF for writing: num_predict counts thinking
		// tokens too, and a reasoning phase eats the whole budget
		// before a single lyric line comes out (measured: sections
		// came back empty). The brief keeps thinking; the writes rely
		// on concrete rules plus the validators instead.
		noThink := false
		// min-p with top-p off is the measured best creative sampler
		// combination; repetition control stays in the validators.
		opts := ChatOpts{
			Temperature: 1.0, MinP: 0.08, RepeatPenalty: 1.05,
			NumPredict: 300, NumCtx: 8192, Think: &noThink, KeepAliveSeconds: scribeKeepAlive,
		}
		if attempt%2 == 1 {
			opts.Temperature = 0.6
		}
		if attempt == 2 {
			prompt = request
		}
		raw, err := llm.ChatWith(ctx, scribeSectionSystem, prompt, opts)
		if err != nil {
			break
		}
		lines := parseSectionLines(raw, sec.Lines)
		res := checkSection(lines, spec, usedEnds)
		if p := res.penalty(); p < bestPenalty {
			bestPenalty, bestLines = p, lines
		}
		if res.ok() {
			break
		}
		// While rhyme retries remain, a rewrite asks for the rhyme too.
		chase := rhymeRetries < limit
		if res.rulesMet() {
			if firstPass == nil {
				firstPass = lines
			}
			if !chase {
				cutShort = attempt < tries-1
				break
			}
			rhymeRetries++
		}
		prompt = request + "\nYOUR PREVIOUS ATTEMPT:\n" + strings.Join(lines, "\n") +
			"\nPROBLEMS TO FIX:\n" + res.problems(chase) +
			"Rewrite the whole section, fixing every problem and keeping what worked."
	}
	if cutShort {
		// The rhyme retries ran out with tries to spare. The first
		// attempt that missed only a rhyme ships: its lines are as the
		// writer meant them, where a rewrite chasing the rhyme tends to
		// swap a line's last word for one that rhymes and means nothing
		// there.
		bestLines = firstPass
	}
	if len(bestLines) == 0 && len(spec.fixed) > 0 {
		// Salvage: at least the pinned hook line survives.
		bestLines = []string{spec.fixed[0]}
	}
	return bestLines
}

// sectionJob names what each section is for, so verses advance instead
// of restating.
func sectionJob(sec scribeSection) string {
	switch {
	case sec.Kind == "chorus":
		return "the emotional center; plain, memorable, singable"
	case strings.Contains(sec.Tag, "2"):
		return "move the story forward in time with new details; do not restate verse 1"
	case sec.Kind == "bridge":
		return "a short shift: step back or look ahead"
	default:
		return "set the scene: who, where, what is happening"
	}
}

// parseSectionLines extracts up to n lyric lines from a model reply,
// dropping numbering, tags, fences and commentary.
func parseSectionLines(raw string, n int) []string {
	var out []string
	raw = strings.ReplaceAll(raw, " / ", "\n")
	for _, line := range strings.Split(raw, "\n") {
		line = strings.ReplaceAll(line, "\u2019", "'")
		line = stripBrackets(line)
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "```")
		if line == "" || strings.HasPrefix(line, "[") || strings.HasPrefix(line, "#") ||
			strings.HasSuffix(line, ":") {
			// Tags, fences and "Here are the lyrics:" commentary.
			continue
		}
		// Strip list markers and "Line 1:" style prefixes.
		line = strings.TrimLeft(line, "-*• \t")
		for i := 0; i < len(line); i++ {
			if line[i] >= '0' && line[i] <= '9' {
				continue
			}
			if (line[i] == '.' || line[i] == ')' || line[i] == ':') && i > 0 && i < 4 {
				line = strings.TrimSpace(line[i+1:])
			}
			break
		}
		line = strings.Trim(line, `"'`)
		if line == "" {
			continue
		}
		out = append(out, line)
		if len(out) == n {
			break
		}
	}
	return out
}

// stripBrackets removes inline [bracketed] fragments; the model must
// never write a structure tag - Go owns those. A line that is ONLY a
// tag becomes empty and is dropped by the caller.
func stripBrackets(line string) string {
	if !strings.ContainsRune(line, '[') {
		return line
	}
	var b strings.Builder
	depth := 0
	for _, r := range line {
		switch {
		case r == '[':
			depth++
		case r == ']':
			if depth > 0 {
				depth--
			}
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// asciiMap folds typographic punctuation to the ASCII the engine's
// lyric tokenizer was trained on.
var asciiMap = strings.NewReplacer(
	"\u2019", "'", "\u2018", "'", "\u201c", `"`, "\u201d", `"`,
	"\u2014", "-", "\u2013", "-", "\u2026", "...",
)

// polishLine normalizes a lyric line for the engine: ASCII punctuation
// only, leading capital (also dodging the engine's lowercase-n bug), no
// trailing period.
func polishLine(line string) string {
	line = asciiMap.Replace(line)
	var clean strings.Builder
	for _, r := range line {
		if r < 128 {
			clean.WriteRune(r)
		}
	}
	line = strings.TrimSpace(clean.String())
	line = strings.TrimRight(line, " .;")
	if line == "" {
		return line
	}
	r := []rune(line)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] = r[0] - 'a' + 'A'
	}
	return string(r)
}

// simple is the one-call path for non-English lyrics, where the
// English phonetic machinery does not apply; structure and density
// guidance still follow the engine's conventions.
func (s *Scribe) simple(ctx context.Context, llm LLM, req LyricsRequest) (string, error) {
	// No length prescription: the words should be a complete song on
	// their own terms, and the track's duration is derived from them
	// afterwards (the engine plans a fitting length when the request
	// carries lyrics and no duration). Telling the model how many
	// lines to write is how every song ends up the same shape.
	system := fmt.Sprintf(`You write song lyrics for a music model. Output ONLY the lyrics.
Format: section tags in Title Case on their own lines - like [Intro],
[Verse 1], [Chorus], [Verse 2], [Bridge], [Outro] - with a blank line
between sections and no other markup. Write a complete song, with as
many sections and lines as this song needs; 5-10 syllables per sung
line; the chorus appears at least twice with identical words; every
other line is fresh (never repeat one sentence over and over).
Write the lyrics entirely in %s - every sung line, in that language's
own script. Simple concrete words; stay strictly on the given topic.`, req.WriteIn())
	system += req.strictLanguage()
	topic := req.subject()
	if topic == "" {
		topic = "matching the mood of the music"
	}
	user := "MUSIC STYLE: " + req.Style
	if theme := req.background(); theme != "" {
		user += "\nALBUM THEME: " + theme
	}
	user += "\nLYRICS TOPIC: " + topic
	if strings.TrimSpace(req.Premise) != "" {
		// A premise is always written in English, and a small model
		// copies an English paragraph into the song word for word
		// unless it is told the topic is not the song.
		user += "\nThe topic is described in English; the song itself is entirely in " + req.WriteIn() + "."
	}
	if note := req.wornWordsNote(); note != "" {
		user += "\n" + note
	}
	if req.Strict {
		user += "\nLANGUAGE: " + req.WriteIn() + " only - no English lines."
	}
	return llm.ChatWith(ctx, system, user, ChatOpts{
		// The reply cap is a safety net, not a length rule: generous
		// enough for a full song in scripts that tokenize heavily
		// (Cyrillic runs 2-3 tokens a word), because a sheet cut off
		// mid-line reads as a broken song, not a shorter one.
		Temperature: 0.85, NumCtx: 8192, NumPredict: 1100,
		KeepAliveSeconds: scribeKeepAlive,
	})
}
