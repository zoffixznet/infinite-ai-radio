package prompting

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"iar/internal/engine"
	"iar/internal/session"
)

// Builder turns a session's steering context into generation specs.
//
// The deterministic path is always used immediately and is complete on
// its own; an optional Ollama helper writes lyrics, describes and names
// each song, and proposes structured spec refinements. Building a spec
// never waits for it: refinements land in the background and are used
// only when they are already there, and the words - with the
// description and the name written from them in the same round - come
// off a shelf stocked ahead, in the window where the helper has the
// graphics card to itself.
type Builder struct {
	ollama *Ollama
	log    *slog.Logger

	// rounds counts the wordsmith rounds under way - the helper writing
	// the radio's songs: their words or descriptions, and their names -
	// and wroteAt is when the last one ended (unix nanoseconds; zero
	// before any has). Between them they say whether the writer is
	// working for the radio - see WriterWorking. The health check and
	// a steer's refinement go to the same daemon but are not counted:
	// they write no song.
	rounds  atomic.Int32
	wroteAt atomic.Int64

	mu sync.Mutex
	// pending marks the lyric-context keys with a background write in
	// flight, so two callers never start the same one twice.
	pending map[string]bool
	// defaultGen names the lyric generator used when the session does
	// not pick one (set from configuration; empty falls back to the
	// built-in default).
	defaultGen string
	// languages is the configured vocal-language catalogue; each track
	// draws at random from the ones a session has switched on. An empty
	// catalogue leaves the language to the engine.
	languages []Language
	// lyrReady queues finished lyrics per steering context, consumed
	// one track at a time so consecutive tracks get fresh words.
	// lyrLast keeps the last lyrics actually used per context (reused
	// when no fresh write finished in time: stale beats
	// machine-invented). lyrHooks remembers recent hook lines per
	// context so follow-up writes avoid repeating a chorus.
	// instReady holds per-song descriptions, and the names written from
	// them, for instrumental tracks,
	// keyed like the lyric shelf. An instrumental has no words to
	// describe it, so without these every instrumental of a session
	// reaches the engine under the identical terse tag list while
	// every vocal song arrives with a description of its own.
	instReady map[string][]StockedCaption
	lyrReady  map[string][]StockedLyrics
	lyrLast   map[string]StockedLyrics
	// phased records whether generation is phased: only then does a
	// busy engine suppress background lyric writing (see buildLyrics).
	phased bool
	// lyrLastUses counts how many songs the lyrLast sheet has been
	// given to, so reuse stays a hiccup-bridge and never a habit.
	lyrLastUses map[string]int
	lyrHooks    map[string][]string
	usable      bool // set after a successful background probe
	failures    int  // consecutive helper failures
	// restAfter is when the helper may be consulted again. A run of
	// failures rests the helper rather than retiring it: the graphics
	// card is shared, and a model that timed out while something else
	// had the card is busy, not broken. restEarnedIdle marks a rest
	// whose failures happened on a free card - that one is the model's
	// own fault and survives the card being handed back.
	restAfter      time.Time
	restEarnedIdle bool
	runCtx         context.Context
	// wrongLang records the sheets dropped for coming back in English
	// and the wait before the writer is asked again.
	wrongLang wrongLanguage
	// choiceNoted records that the writer model's choice has been
	// reported, so a probe that retries does not report it again.
	choiceNoted bool
	// notify shows a message where the listener looks (the terminal);
	// notices raised before it is installed wait in pendingNotices.
	notify         func(string)
	pendingNotices []string
	// premises holds each theme's song premises: the subject every
	// sheet is written from (see premise.go).
	premises *premiseStore
	// imagery remembers what the recent sheets were made of, so the
	// next one is built on something else (see imagery.go).
	imagery *imagery
}

// maxOllamaFailures is how many consecutive failed helper calls rest the
// helper.
const maxOllamaFailures = 2

// helperRest is how long the helper is left alone after a run of
// failures. Retiring it for the whole run instead means one busy minute
// costs a night of engine-invented lyrics, which is how a configured
// language quietly stops being sung.
const helperRest = 4 * time.Minute

// chatTimeout bounds each background helper call. It is far longer than
// the work needs because the helper degrades instead of failing: with
// the graphics card full, the daemon runs the model on the CPU, where a
// cold load plus a short reply is minutes, not seconds. A slow call is
// slow, not broken; treating it as broken stands the lyric writer down
// for the rest of the run.
const chatTimeout = 3 * time.Minute

// probeTimeout bounds one usability probe: a real chat round-trip with
// the target model, not just a daemon ping. It is generous because the
// first call also loads the model - minutes on the CPU when the
// graphics card has no room - and may be queued behind whatever else
// is using the model.
const probeTimeout = 3 * time.Minute

// probeRetry is the first wait before probing again, doubling up to
// probeRetryMax. A daemon that was cold or busy at startup is worth
// asking again; giving up once means no written lyrics all run.
const (
	probeRetry    = 2 * time.Minute
	probeRetryMax = 15 * time.Minute
)

// NewBuilder returns a Builder. ollama may be nil to disable the helper.
func NewBuilder(ollama *Ollama, log *slog.Logger) *Builder {
	if log == nil {
		log = slog.Default()
	}
	return &Builder{
		ollama:      ollama,
		log:         log,
		pending:     map[string]bool{},
		instReady:   map[string][]StockedCaption{},
		lyrReady:    map[string][]StockedLyrics{},
		lyrLast:     map[string]StockedLyrics{},
		lyrLastUses: map[string]int{},
		lyrHooks:    map[string][]string{},
		runCtx:      context.Background(),
		premises:    newPremiseStore(log),
		imagery:     newImagery(),
	}
}

// ProbeAsync verifies in the background that the helper model actually
// answers a chat within a reasonable time. Until it succeeds, the helper
// is not consulted at all. Never blocks.
func (b *Builder) ProbeAsync(ctx context.Context) {
	b.mu.Lock()
	b.runCtx = ctx
	b.mu.Unlock()
	if b.ollama == nil {
		return
	}
	go func() {
		for wait := probeRetry; ; wait = min(2*wait, probeRetryMax) {
			if b.probeOnce(ctx) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}

// SetNotify installs where the builder shows a message the listener
// should see - the terminal. Notices raised before it is installed are
// delivered now.
func (b *Builder) SetNotify(fn func(string)) {
	b.mu.Lock()
	b.notify = fn
	pending := b.pendingNotices
	b.pendingNotices = nil
	b.mu.Unlock()
	if fn != nil {
		for _, text := range pending {
			fn(text)
		}
	}
}

// notice shows text to the listener, or keeps it until SetNotify.
func (b *Builder) notice(text string) {
	b.mu.Lock()
	fn := b.notify
	if fn == nil && len(b.pendingNotices) < 8 {
		b.pendingNotices = append(b.pendingNotices, text)
	}
	b.mu.Unlock()
	if fn != nil {
		fn(text)
	}
}

// probeOnce runs one usability probe, reporting whether the helper
// answered.
func (b *Builder) probeOnce(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if !b.ollama.Available(probeCtx) {
		if b.ollama.Choice().NoChatModel {
			b.log.Warn("no installed helper model can write, using deterministic prompts",
				"event", "ollama_no_model")
			return false
		}
		b.log.Info("helper model daemon not reachable, using deterministic prompts", "event", "ollama_unavailable")
		return false
	}
	b.noteModelChoice()
	start := time.Now()
	if _, err := b.ollama.Chat(probeCtx, "You are a health check.", "Reply with exactly: OK"); err != nil {
		b.log.Info("helper model too slow or failing, using deterministic prompts",
			"event", "ollama_unusable", "error", err.Error(), "waited_seconds", time.Since(start).Seconds())
		return false
	}
	// Said before it is so: whoever sees the helper usable finds the
	// line already in the log.
	b.log.Info("helper model usable", "event", "ollama_usable",
		"model", b.ollama.Model(), "source", b.ollama.Choice().Source,
		"roundtrip_seconds", time.Since(start).Seconds())
	b.mu.Lock()
	b.usable = true
	b.mu.Unlock()
	return true
}

// noteModelChoice reports, once, a writer model that is not the one
// asked for: a configured or remembered model that is no longer
// installed is said out loud - in the log and on the terminal - rather
// than swapped in silence, which is how the writer used to change
// under a listener four times in a month.
func (b *Builder) noteModelChoice() {
	b.mu.Lock()
	noted := b.choiceNoted
	b.choiceNoted = true
	b.mu.Unlock()
	if noted {
		return
	}
	c := b.ollama.Choice()
	if c.RememberErr != nil {
		b.log.Warn("could not remember the lyric writer's model; the next start chooses again",
			"event", "writer_model_remember_failed", "model", c.Model, "error", c.RememberErr.Error())
	}
	switch c.MissingSource {
	case ModelConfigured:
		b.log.Warn("the configured lyric writer model is not installed; writing with another until it is",
			"event", "writer_model_missing", "model", c.Missing, "source", c.MissingSource, "using", c.Model)
		b.notice(fmt.Sprintf("the lyric writer's model %s (ollama.model in the config) is not installed; "+
			"songs are written with %s until it is installed again or ollama.model is changed", c.Missing, c.Model))
	case ModelRemembered:
		b.log.Warn("the lyric writer's model is no longer installed; another was chosen",
			"event", "writer_model_missing", "model", c.Missing, "source", c.MissingSource, "using", c.Model)
		b.log.Info("lyric writer model replaced", "event", "writer_model_replaced",
			"from", c.Missing, "to", c.Model)
		b.notice(fmt.Sprintf("the lyric writer's model %s is no longer installed; songs are now written with %s, "+
			"which the radio keeps from here on (set ollama.model in the config to choose another)", c.Missing, c.Model))
	}
}

// BuildSpec produces the spec for the session's next track from the
// structured steering state. This is the single choke point between
// steering and the engine; it never blocks on the helper model.
func (b *Builder) BuildSpec(ctx context.Context, s *session.Session, seconds int) engine.Spec {
	_ = ctx
	r := Render(s)
	spec := engine.Spec{
		Seconds:        seconds,
		Seed:           -1,
		Prompt:         r.Caption,
		BPM:            r.BPM,
		KeyScale:       r.KeyScale,
		TimeSignature:  r.TimeSignature,
		VocalLanguage:  r.VocalLanguage,
		NegativePrompt: r.NegativePrompt,
		LMCfgScale:     r.LMCfgScale,
	}
	if !s.Vocal {
		spec.Lyrics = engine.InstrumentalLyrics
		if d := b.takeInstrumentalCaption(s, r); d.Text != "" {
			spec.Prompt = d.Text
			spec.Title, spec.Subtitle = d.Title, d.Subtitle
		}
		return spec
	}
	// A language steered in by hand ("sing in french") pins the session
	// to it; otherwise one of the languages this session sings in is
	// drawn at random, and a session that names none leaves the choice
	// to the engine.
	if st, ok := b.buildLyrics(s, r); ok {
		spec.Lyrics = st.Text
		spec.VocalLanguage = st.Lang.Code
		spec.VocalLanguageName = st.Lang.Name
		spec.Title, spec.Subtitle = st.Title, st.Subtitle
		spec.Premise = st.Premise
		if st.Caption != "" {
			spec.Prompt = st.Caption
		}
		return spec
	}
	lang := b.chooseLanguage(s, r)
	spec.VocalLanguage = lang.Code
	spec.VocalLanguageName = lang.Name
	// No lyrics ready: the engine's own planner invents caption and
	// lyrics from the rendered description (sample mode). The
	// structured constraints above still apply as user metadata, so
	// steering reaches vocal tracks too.
	query := r.Caption + ", with sung vocals"
	if s.LyricsTheme != "" {
		query += " about " + s.LyricsTheme
	}
	if lang.Name != "" {
		// The planner reads the query, not the request fields, so the
		// language has to be said in words as well.
		query += ", sung in " + lang.Name
	}
	spec.Prompt = ""
	spec.SampleQuery = query
	return spec
}

// lyricsReadyTarget is how many unused lyric sheets the builder keeps
// written ahead per steering context.
const lyricsReadyTarget = 1

// maxSheetReuse is how many extra songs the last consumed sheet may be
// given to when no fresh sheet is ready: each sheet is sung at most
// twice in total.
const maxSheetReuse = 1

// maxAvoidHooks caps the remembered hook lines per steering context
// and language. Sized for batch writing: a deep cycle pens dozens of
// songs of one context back to back, and each should steer clear of
// the recent choruses. Wider would cover even longer batches, but the
// whole list rides every lyric prompt, so this is a balance between
// repetition at the tail of a very deep batch and prompt bloat on
// every call; per-song captions and sampling temperature carry the
// rest of the variety.
const maxAvoidHooks = 24

// maxLyricsBytes caps a generator's output defensively.
const maxLyricsBytes = 4000

// captionSystem instructs the helper to describe one specific song for
// the music generator's conditioning. The description must stay inside
// the style the listener steered - it rephrases and enriches, never
// contradicts.
const captionSystem = `You describe songs for a music generator. Given
a STYLE tag list and the song's LYRICS, reply with one vivid sentence
(25-45 words) describing this specific track: its instruments, energy,
texture and mood, echoing the song's imagery. Stay strictly inside the
STYLE - every tag holds; add color, never contradictions. Plain prose,
no quotes, no artist names, no mention of prompts or AI.`

// instrumentalSystem instructs the helper to describe one specific
// instrumental piece. It has no lyrics to work from, so the brief is
// the arrangement itself: what the piece does over its length.
const instrumentalSystem = `You describe instrumental pieces for a music
generator. Given a STYLE tag list, reply with one vivid sentence (25-45
words) describing one specific instrumental track in that style: its
instruments, its groove, and how it moves from its opening through a
middle to its ending. No singing, no vocals, no lyrics - this piece has
none. Stay strictly inside the STYLE - every tag holds; add color,
never contradictions. Plain prose, no quotes, no artist names, no
mention of prompts or AI.`

// instrumentalKey names the shelf slot for a session's instrumental
// descriptions: the steering context they were written for.
func (b *Builder) instrumentalKey(r Rendered) string { return "inst:" + r.Caption }

// StockInstrumentalCaptions writes per-song descriptions ahead for an
// instrumental session, the way StockLyrics writes words for a vocal
// one, and returns how many it wrote. Synchronous: the caller owns the
// timing, and means to spend the freed graphics card on it.
func (b *Builder) StockInstrumentalCaptions(ctx context.Context, s *session.Session, want int, stop func(wrote int) bool) int {
	if s == nil || s.Vocal || !b.helperUsable() {
		return 0
	}
	defer b.songWork()()
	r := Render(s)
	key := b.instrumentalKey(r)
	wrote := 0
	for ctx.Err() == nil && b.helperUsable() && (stop == nil || !stop(wrote)) {
		b.mu.Lock()
		have := len(b.instReady[key])
		b.mu.Unlock()
		if have >= want {
			break
		}
		callCtx, cancel := context.WithTimeout(ctx, captionTimeout)
		out, err := b.ollama.ChatWith(callCtx, instrumentalSystem, "STYLE: "+r.Caption, ChatOpts{
			Temperature: 0.9, KeepAliveSeconds: scribeKeepAlive,
		})
		cancel()
		line := sanitizeLine(out, 400)
		if err != nil || line == "" {
			b.noteFailure(fmt.Errorf("instrumental description: %w", err))
			return wrote
		}
		// Named from that description in the same breath, on the same
		// free card, for the same reason a song with words is: nothing
		// gets to name it afterwards.
		nameCtx, nameCancel := context.WithTimeout(ctx, songNameBudget)
		title, subtitle := b.titleInstrumental(nameCtx, line)
		nameCancel()
		b.mu.Lock()
		b.instReady[key] = append(b.instReady[key], StockedCaption{Text: line, Title: title, Subtitle: subtitle})
		b.mu.Unlock()
		wrote++
		b.log.Info("instrumental description stocked ahead",
			"event", "instrumental_stocked", "ready", have+1)
	}
	return wrote
}

// AwaitingInstrumentalCaptions reports that an instrumental session has
// no description left to hand out, so planning should pause and let the
// writer refill rather than sending the terse tag list again.
func (b *Builder) AwaitingInstrumentalCaptions(s *session.Session) bool {
	if s == nil || s.Vocal || !b.helperUsable() {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.instReady[b.instrumentalKey(Render(s))]) == 0
}

// takeInstrumentalCaption pops one stocked description, or returns
// empty when the shelf is bare - in which case the terse steering
// caption stands, exactly as it always did.
func (b *Builder) takeInstrumentalCaption(s *session.Session, r Rendered) StockedCaption {
	key := b.instrumentalKey(r)
	b.mu.Lock()
	defer b.mu.Unlock()
	shelf := b.instReady[key]
	if len(shelf) == 0 {
		return StockedCaption{}
	}
	out := shelf[0]
	b.instReady[key] = shelf[1:]
	return out
}

// StockedCaption is one instrumental piece's description and the name
// written from it, both before the piece exists.
type StockedCaption struct {
	Text     string
	Title    string
	Subtitle string
}

// captionTimeout bounds one description call.
const captionTimeout = 90 * time.Second

// songNameBudget bounds one naming call in the window where the helper
// has the graphics card. It sits between the description's budget and
// the lyric writer's: the answer is two short strings, but it is the
// song's only chance at a name, and there is a retry inside it.
const songNameBudget = 90 * time.Second

// captionSong asks the helper to describe one song, synchronously; the
// caller owns the timing. Empty on any failure - the terse steering
// caption is the fallback, never a blocker.
func (b *Builder) captionSong(ctx context.Context, style, lyrics string) string {
	if !b.helperUsable() {
		return ""
	}
	user := "STYLE: " + style + "\nLYRICS:\n" + lyricExcerpt(lyrics, 10)
	out, err := b.ollama.ChatWith(ctx, captionSystem, user, ChatOpts{
		KeepAliveSeconds: scribeKeepAlive,
	})
	if err != nil {
		return ""
	}
	return sanitizeLine(out, 400)
}

// StockLyrics writes lyric sheets ahead for the session's steering
// context until `want` sit ready or the context ends, returning how
// many it wrote. It runs synchronously - the caller owns the timing -
// and is meant for the window when the music engine is hibernated and
// the helper has the whole graphics card: each sheet is written there
// in seconds, and its song is named in the same breath. Languages are
// drawn per sheet exactly as they would be at consumption time.
//
// A sheet dropped for coming back in English is asked for again, until
// roundGivesUpAfter are dropped in a row. This is for a caller with no
// later round on the card - an export stocks its songs once, before
// its engine starts - where a sheet not written now is written on the
// processor beside the engine, or not at all. The radio's own rounds
// use StockLyricsRound.
func (b *Builder) StockLyrics(ctx context.Context, s *session.Session, want int, stop func(wrote int) bool) int {
	return b.stockLyrics(ctx, s, want, stop, false)
}

// StockLyricsRound is StockLyrics for the radio's wordsmith round: each
// sheet the shelf is missing is asked for once, a sheet that comes back
// in English is dropped and the round moves on to the next, and the
// round gives up after roundGivesUpAfter drops with nothing written.
// The radio's next round asks again, after the wait that follows a
// round in which every sheet was dropped.
func (b *Builder) StockLyricsRound(ctx context.Context, s *session.Session, want int, stop func(wrote int) bool) int {
	return b.stockLyrics(ctx, s, want, stop, true)
}

// stockLyrics is StockLyrics, or with askOnce StockLyricsRound.
func (b *Builder) stockLyrics(ctx context.Context, s *session.Session, want int, stop func(wrote int) bool, askOnce bool) int {
	if s == nil || !s.Vocal || !b.helperUsable() {
		return 0
	}
	defer b.songWork()()
	gen := b.generatorFor(s)
	r := Render(s)
	key := b.lyricsKey(gen, s, r)
	acceptable := b.langAcceptable(s, r)
	// Sheets in languages no longer wanted are stale steering context:
	// drop them up front, so they neither count toward the target nor
	// get sung.
	b.mu.Lock()
	kept := b.lyrReady[key][:0]
	for _, st := range b.lyrReady[key] {
		if acceptable(st.Lang) {
			kept = append(kept, st)
		}
	}
	b.lyrReady[key] = kept
	b.mu.Unlock()
	langs := languagesKey(s, r)
	wrote := 0
	// A wordsmith round (askOnce) asks for each sheet it is missing
	// once. A sheet that comes back in English is dropped and the round
	// moves on to the next; it is not asked for again until the next
	// round.
	need, asked := want-len(kept), 0
	// Sheets dropped for coming back in English are counted for the
	// round and reported once at its end, however many there were;
	// inARow is the drops since the last sheet written.
	dropped := map[string]int{}
	drops, inARow := 0, 0
	defer func() { b.reportDrops(dropped, wrote) }()
	// Every sheet is written from a premise of its own, so the pool is
	// topped up first: one unused premise per sheet the round is short.
	// A round of one sheet is the opener - the song the listener is
	// waiting for - and is not held for a full batch of premises: it
	// gets a small one, quickly, or one of the theme's facets.
	src := b.premiseSource(s, r)
	stopped := func() bool { return stop != nil && stop(wrote) }
	opener := need == 1
	if opener {
		b.stockOpenerPremise(ctx, src, stopped)
	} else {
		b.stockPremises(ctx, src, need, stopped)
	}
	for ctx.Err() == nil && b.helperUsable() && (stop == nil || !stop(wrote)) {
		lang := b.chooseLanguage(s, r)
		b.mu.Lock()
		have := len(b.lyrReady[key])
		inFlight := b.pending[key]
		hooks := append([]string(nil), b.lyrHooks[hooksKey(key, lang)]...)
		b.mu.Unlock()
		if have >= want {
			break
		}
		var over bool
		if askOnce {
			over = asked >= need || (wrote == 0 && drops >= roundGivesUpAfter)
		} else {
			over = inARow >= roundGivesUpAfter
		}
		if over {
			if wrote == 0 && len(dropped) > 0 {
				// Every sheet the round asked for came back in English:
				// the writer is asked again only after a wait.
				b.noteRoundDropped(langs, dropped)
			}
			break
		}
		if inFlight {
			// A background fill from the previous cycle is mid-write;
			// running a second call against the same helper buys
			// nothing. Let it land and count it.
			select {
			case <-ctx.Done():
				return wrote
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		// A round deeper than the pool runs it dry part-way: it is
		// topped up again here, and is left alone when it is stocked.
		if !opener {
			b.stockPremises(ctx, src, 1, stopped)
		}
		premise := b.takePremise(src)
		req := LyricsRequest{
			Style:        r.Caption,
			Theme:        s.LyricsTheme,
			Premise:      premise.Text,
			PremiseLine:  premise.Summary,
			Language:     lang.Code,
			LanguageName: lang.Name,
			AvoidHooks:   hooks,
			AvoidWords:   b.wornWords(lang),
		}
		asked++
		out, drop, err := b.writeSheet(ctx, gen, req)
		b.settlePremise(src, premise, out, drop, err)
		if drop == sheetRepeats {
			// The sheet was one line over and over, twice running. No
			// song is made from it and the round goes on to the next
			// one. It counts against the writer like any failed write,
			// so a model that does nothing else is rested and not asked
			// round after round.
			b.noteFailure(fmt.Errorf("%s wrote one line over and over", gen.Name()))
			drops++
			inARow++
			continue
		}
		if drop == sheetWrongLanguage {
			// The song is not made from this sheet, and not from words
			// the music engine invents either: it waits for a sheet in
			// its language. The round goes on to the next one.
			dropped[req.WriteIn()]++
			drops++
			inARow++
			b.noteWrongLanguage(langs)
			continue
		}
		if err != nil || out == "" {
			if ctx.Err() != nil {
				// The phase's own budget ended mid-call; that is the
				// caller's clock running out, not the helper failing.
				return wrote
			}
			if err == nil {
				err = fmt.Errorf("%s wrote empty lyrics", gen.Name())
			}
			b.noteFailure(err)
			return wrote
		}
		b.noteSuccess()
		b.noteAccepted(langs, checksLanguage(req))
		b.noteSheet(lang, out)
		inARow = 0
		st := StockedLyrics{Lang: lang, Text: out, Premise: premise.Text}
		// The model is warm from the lyric write: describe the song and
		// name it in the same breath, both before the sheet counts as
		// written. The name has to exist now - this is the only window
		// where the helper has the graphics card.
		capCtx, capCancel := context.WithTimeout(ctx, captionTimeout)
		st.Caption = b.captionSong(capCtx, r.Caption, out)
		capCancel()
		nameCtx, nameCancel := context.WithTimeout(ctx, songNameBudget)
		st.Title, st.Subtitle = b.titleSong(nameCtx, r.Caption, out, lang)
		nameCancel()
		b.mu.Lock()
		b.lyrReady[key] = append(b.lyrReady[key], st)
		b.recordHookLocked(key, st)
		b.mu.Unlock()
		wrote++
		b.log.Info("lyrics stocked ahead", "event", "lyrics_stocked",
			"language", lang.Name, "ready", have+1)
	}
	return wrote
}

// SetLanguages installs the configured vocal-language catalogue. An
// empty list leaves every track's language to the music engine.
func (b *Builder) SetLanguages(names []string) {
	langs := ParseLanguages(names)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.languages = langs
}

// Languages reports the configured vocal-language catalogue.
func (b *Builder) Languages() []Language {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Language(nil), b.languages...)
}

// SetDefaultGenerator picks the lyric generator used when the session
// does not name one. The caller validates the name.
func (b *Builder) SetDefaultGenerator(name string) {
	b.mu.Lock()
	b.defaultGen = strings.ToLower(strings.TrimSpace(name))
	b.mu.Unlock()
}

// generatorFor resolves the session's effective lyric generator:
// session choice, then configured default, then the built-in default.
func (b *Builder) generatorFor(s *session.Session) LyricsGenerator {
	b.mu.Lock()
	def := b.defaultGen
	b.mu.Unlock()
	for _, name := range []string{s.LyricsGenerator, def, DefaultGeneratorName} {
		if g, ok := GeneratorByName(name); ok {
			return g
		}
	}
	return registry[0]
}

// GeneratorName reports the effective lyric generator for a session.
func (b *Builder) GeneratorName(s *session.Session) string {
	return b.generatorFor(s).Name()
}

// buildLyrics returns lyrics for the next track when any are ready and
// keeps background writes running so upcoming tracks get fresh words.
// It never blocks: the first vocal track in a new steering context
// falls back to the engine's own planner while the first write runs,
// and when a later write has not finished in time the previous lyrics
// are reused once more.
// StockedLyrics is one written-ahead lyric sheet together with the
// language it was written in - the language is chosen when the words
// are written, so a stocked sheet is always usable as-is.
type StockedLyrics struct {
	Lang Language
	Text string
	// Title and Subtitle are the song's display names, written from
	// these very words in the same round. They travel with the sheet
	// into the spec, the plan and the rendered file, so a song can
	// never reach a listener without a name of its own - and never has
	// to be renamed under one who is already hearing it.
	Title    string
	Subtitle string
	// Premise is the subject the words were written from (see
	// premise.go). It travels with the sheet into the songbook, so a
	// song's subject can be traced afterwards.
	Premise string
	// Caption is a rich one-line description of this specific song,
	// written by the helper from the style and the song's own words.
	// The music generator is conditioned on the caption text, so a
	// unique caption per song is a large share of what makes tracks
	// from one station sound different from each other; every song
	// sharing one terse tag list is a large share of what makes them
	// blur together. Empty falls back to the steering caption.
	Caption string
}

// lyricsKey names a steering context's lyric queue. The language is
// not part of the key: it travels with each stocked sheet instead.
func (b *Builder) lyricsKey(gen LyricsGenerator, s *session.Session, r Rendered) string {
	return "l|" + gen.Name() + "|" + r.Caption + "|" + s.LyricsTheme
}

// chooseLanguage picks the language for one song: the one steered in by
// hand if there is one, otherwise a draw from the languages this session
// sings in. A session that lists none sings in whatever the engine
// picks, which is what an empty language is.
func (b *Builder) chooseLanguage(s *session.Session, r Rendered) Language {
	if r.LanguagePinned {
		return Language{Code: r.VocalLanguage, Name: LanguageName(r.VocalLanguage)}
	}
	drawn, ok := pickLanguage(ParseLanguages(s.SungLanguages))
	if !ok {
		return Language{}
	}
	return drawn
}

// langAcceptable returns a predicate for whether a stocked sheet's
// language is still wanted: a pinned language must match, a configured
// catalogue must have it switched on, and with neither anything goes.
func (b *Builder) langAcceptable(s *session.Session, r Rendered) func(Language) bool {
	if r.LanguagePinned {
		return func(l Language) bool { return l.Code == r.VocalLanguage }
	}
	enabled := ParseLanguages(s.SungLanguages)
	if len(enabled) == 0 {
		// The session names no language: the listener left the choice
		// to the engine, and sheets written under that choice (an empty
		// language) are exactly what fits.
		return func(l Language) bool { return l == Language{} }
	}
	return func(lang Language) bool {
		for _, l := range enabled {
			if l.Code != "" && lang.Code != "" {
				if l.Code == lang.Code {
					return true
				}
				continue
			}
			if l.Name == lang.Name {
				return true
			}
		}
		return false
	}
}

func (b *Builder) buildLyrics(s *session.Session, r Rendered) (StockedLyrics, bool) {
	if !b.helperUsable() {
		return StockedLyrics{}, false
	}
	gen := b.generatorFor(s)
	key := b.lyricsKey(gen, s, r)
	acceptable := b.langAcceptable(s, r)
	var out StockedLyrics
	got := false
	b.mu.Lock()
	for len(b.lyrReady[key]) > 0 && !got {
		cand := b.lyrReady[key][0]
		b.lyrReady[key] = b.lyrReady[key][1:]
		if acceptable(cand.Lang) {
			out, got = cand, true
		}
		// A sheet in a language no longer wanted is stale steering
		// context; drop it.
	}
	if got {
		b.lyrLast[key] = out
		b.lyrLastUses[key] = 1
		b.recordHookLocked(key, out)
	} else if last := b.lyrLast[key]; last.Text != "" && acceptable(last.Lang) &&
		b.lyrLastUses[key] <= maxSheetReuse {
		// Reuse bridges a helper hiccup - once. A batch that outruns
		// the supply of fresh sheets falls through to sample mode,
		// where the engine invents different words for every song;
		// endless re-renders of one sheet is what made a whole day of
		// radio sound like the same song. The reused sheet also obeys
		// the same language rules a fresh one would.
		b.lyrLastUses[key]++
		out, got = last, true
	}
	needFill := len(b.lyrReady[key]) < lyricsReadyTarget
	phased := b.phased
	b.mu.Unlock()
	// Under phased generation, a busy engine means the card is taken
	// and a background write would land on the CPU - minutes per song
	// on a machine whose owner is using it. Phased cycles get their
	// words from wordsmith rounds on the free card instead, so the
	// fill waits for the card. The fused path never releases the card
	// at all and has always paid the CPU price for its lyrics; it
	// keeps doing so.
	if needFill && !(phased && b.engineBusyNow()) {
		b.fillLyricsAsync(key, gen, s, r)
	}
	return out, got
}

// SetPhased tells the builder whether generation is phased, which is
// what decides if a busy engine should pause background lyric writing.
func (b *Builder) SetPhased(v bool) {
	b.mu.Lock()
	b.phased = v
	b.mu.Unlock()
}

// engineBusyNow reports whether the music engine currently holds the
// graphics card.
func (b *Builder) engineBusyNow() bool {
	return b.ollama != nil && b.ollama.engineBusy.Load()
}

// AwaitingLyrics reports whether the next vocal song would have to fall
// back to engine-invented words: the helper is usable but has no sheet
// stocked and no reuse left. A planner that sees true should stop and
// let a wordsmith round refill the shelf on the free card, rather than
// planning songs the writer never got to.
func (b *Builder) AwaitingLyrics(s *session.Session) bool {
	if s == nil || !s.Vocal || !b.helperUsable() {
		return false
	}
	gen := b.generatorFor(s)
	r := Render(s)
	key := b.lyricsKey(gen, s, r)
	acceptable := b.langAcceptable(s, r)
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, st := range b.lyrReady[key] {
		if acceptable(st.Lang) {
			return false
		}
	}
	if last := b.lyrLast[key]; last.Text != "" && acceptable(last.Lang) &&
		b.lyrLastUses[key] <= maxSheetReuse {
		return false
	}
	return true
}

// hooksKey buckets remembered hook lines per language within a
// steering context, so one language's chorus does not evict another's
// and a lyric prompt only ever sees its own language's lines.
func hooksKey(key string, lang Language) string {
	return key + "|" + lang.Code + "|" + lang.Name
}

// recordHookLocked remembers a sheet's hook line (b.mu held). Already
// remembered lines are not re-added, so recording at write time and at
// consumption time cannot double up.
func (b *Builder) recordHookLocked(key string, st StockedLyrics) {
	h := hookLine(st.Text)
	if h == "" {
		return
	}
	hk := hooksKey(key, st.Lang)
	for _, have := range b.lyrHooks[hk] {
		if have == h {
			return
		}
	}
	hooks := append(b.lyrHooks[hk], h)
	if len(hooks) > maxAvoidHooks {
		hooks = hooks[len(hooks)-maxAvoidHooks:]
	}
	b.lyrHooks[hk] = hooks
}

// fillLyricsAsync runs one lyric generator call in the background and
// queues its result. At most one write per context is in flight. The
// language is chosen here, at write time, and the finished words are
// handed straight to the namer - the helper model is already loaded,
// so the song's title costs one more short call on the same card.
func (b *Builder) fillLyricsAsync(key string, gen LyricsGenerator, s *session.Session, r Rendered) {
	b.mu.Lock()
	if b.pending[key] {
		b.mu.Unlock()
		return
	}
	b.pending[key] = true
	runCtx := b.runCtx
	b.mu.Unlock()
	lang := b.chooseLanguage(s, r)
	b.mu.Lock()
	hooks := append([]string(nil), b.lyrHooks[hooksKey(key, lang)]...)
	b.mu.Unlock()
	src := b.premiseSource(s, r)
	theme := s.LyricsTheme
	langs := languagesKey(s, r)
	go func() {
		// The song's subject first: a premise from the pool, topped up
		// here when it has run dry.
		b.stockPremises(runCtx, src, 1, nil)
		premise := b.takePremise(src)
		req := LyricsRequest{
			Style:        r.Caption,
			Theme:        theme,
			Premise:      premise.Text,
			PremiseLine:  premise.Summary,
			Language:     lang.Code,
			LanguageName: lang.Name,
			AvoidHooks:   hooks,
			AvoidWords:   b.wornWords(lang),
		}
		out, drop, err := b.writeSheet(runCtx, gen, req)
		b.settlePremise(src, premise, out, drop, err)
		if drop != sheetKept {
			b.mu.Lock()
			delete(b.pending, key)
			b.mu.Unlock()
			if drop == sheetWrongLanguage {
				b.noteWrongLanguage(langs)
			} else {
				b.noteFailure(fmt.Errorf("%s wrote one line over and over", gen.Name()))
			}
			return
		}
		// One critical section clears pending AND stores the result, so
		// no buildLyrics call can slip between them and start a
		// duplicate write for the same context.
		var caption, title, subtitle string
		if err == nil && out != "" {
			capCtx, capCancel := context.WithTimeout(runCtx, captionTimeout)
			caption = b.captionSong(capCtx, r.Caption, out)
			capCancel()
			// The fused path writes while the engine holds the card, so
			// this call runs on the processor: slow, but the name has
			// to come from here or from nowhere.
			nameCtx, nameCancel := context.WithTimeout(runCtx, chatTimeout)
			title, subtitle = b.titleSong(nameCtx, r.Caption, out, lang)
			nameCancel()
		}
		b.mu.Lock()
		delete(b.pending, key)
		if err == nil && out != "" {
			if len(b.lyrReady) > 64 {
				// The steering context changed many times; drop stale
				// queues wholesale.
				b.lyrReady = map[string][]StockedLyrics{}
				b.lyrLast = map[string]StockedLyrics{}
				b.lyrLastUses = map[string]int{}
				b.lyrHooks = map[string][]string{}
			}
			st := StockedLyrics{Lang: lang, Text: out, Caption: caption, Title: title, Subtitle: subtitle,
				Premise: premise.Text}
			b.lyrReady[key] = append(b.lyrReady[key], st)
			b.recordHookLocked(key, st)
		}
		b.mu.Unlock()
		if err == nil && out == "" {
			err = fmt.Errorf("%s wrote empty lyrics", gen.Name())
		}
		if err != nil {
			b.noteFailure(err)
			return
		}
		b.noteSuccess()
		b.noteAccepted(langs, checksLanguage(req))
		b.noteSheet(lang, out)
		lines, words := 0, 0
		for _, l := range strings.Split(out, "\n") {
			l = strings.TrimSpace(l)
			if l == "" || strings.HasPrefix(l, "[") {
				continue
			}
			lines++
			words += len(strings.Fields(l))
		}
		b.log.Info("lyrics ready", "event", "lyrics_ready",
			"generator", gen.Name(), "sung_lines", lines, "words", words)
	}()
}

// maxLanguageRetries is how many more times a sheet that came back in
// English is asked for, the instruction stricter each time, before it
// is dropped.
const maxLanguageRetries = 2

// roundGivesUpAfter is how many sheets a wordsmith round drops for
// coming back in English, before writing a single one, until it stops
// asking - and how many in a row StockLyrics drops, written ones or
// not. A model that cannot write the language would otherwise spend a
// deep batch's whole round failing at it, three calls a song.
const roundGivesUpAfter = 3

// After a round in which every sheet asked for came back in English,
// the writer is asked again only after a wait: wrongLanguageWaitFirst
// the first time, doubling after every such round up to
// wrongLanguageWaitMax, and gone with the first sheet accepted. The
// songs the round was for wait meanwhile; only the opener of a fresh
// context may have the music engine invent its words.
const (
	wrongLanguageWaitFirst = time.Minute
	wrongLanguageWaitMax   = 15 * time.Minute
)

// wrongLanguage is the builder's record of sheets dropped for coming
// back in English.
type wrongLanguage struct {
	// langs names the languages the session sang in when they were
	// dropped (see languagesKey). A session that has since moved to
	// other languages starts over with nothing dropped and no wait.
	langs string
	// drops counts the sheets dropped since the last one accepted in a
	// language other than English.
	drops int
	// wait is the current wait between rounds (zero for none) and
	// until when it ends.
	wait  time.Duration
	until time.Time
}

// languagesKey names the languages a session sings in: the one steered
// in by hand, or the set it draws from.
func languagesKey(s *session.Session, r Rendered) string {
	if r.LanguagePinned {
		return "pinned:" + r.VocalLanguage
	}
	var names []string
	for _, l := range ParseLanguages(s.SungLanguages) {
		names = append(names, l.Code+"/"+l.Name)
	}
	slices.Sort(names)
	return strings.Join(names, "|")
}

// wrongLanguageLocked is the record for the languages langs. A record
// made while the session sang other languages is over: the session
// moved on - a steer, a switch - and the count and the wait start
// again from nothing (b.mu held).
func (b *Builder) wrongLanguageLocked(langs string) *wrongLanguage {
	if b.wrongLang.langs != langs {
		b.wrongLang = wrongLanguage{langs: langs}
	}
	return &b.wrongLang
}

// WrongLanguageDrops is how many lyric sheets for the session have
// been dropped for coming back in English since the last one accepted
// in a language other than English. Zero for a session that sings no
// words; a session that has moved to other languages starts over.
func (b *Builder) WrongLanguageDrops(s *session.Session) int {
	if s == nil || !s.Vocal {
		return 0
	}
	langs := languagesKey(s, Render(s))
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.wrongLanguageLocked(langs).drops
}

// WrongLanguageWait is how long the writer is still left alone after a
// round for the session in which every sheet came back in English;
// zero when the next round may start now. The songs keep waiting for
// its words meanwhile (AwaitingLyrics stays true): the wait slows the
// asking down, it does not hand the words to the music engine. A
// session that has moved to other languages has no wait.
func (b *Builder) WrongLanguageWait(s *session.Session) time.Duration {
	if s == nil || !s.Vocal {
		return 0
	}
	langs := languagesKey(s, Render(s))
	b.mu.Lock()
	defer b.mu.Unlock()
	return max(time.Until(b.wrongLanguageLocked(langs).until), 0)
}

// settlePremise puts a premise back when no song came of it. A sheet
// that was never written - the call failed, or came back empty - says
// nothing against its premise, which is the next one handed out. A
// sheet written and dropped may have been set off by it: that premise
// waits behind the others, and is not kept past its second drop.
func (b *Builder) settlePremise(src premiseSource, premise Premise, out string, drop sheetDrop, err error) {
	switch {
	case drop != sheetKept:
		b.premiseDropped(src, premise)
	case err != nil || out == "":
		b.returnPremise(src, premise)
	}
}

// sheetDrop says why writeSheet returned no sheet.
type sheetDrop int

const (
	// sheetKept: the sheet was written, or the call failed (see err).
	sheetKept sheetDrop = iota
	// sheetWrongLanguage: every answer came back in English.
	sheetWrongLanguage
	// sheetRepeats: every answer was one line repeated and little else.
	sheetRepeats
)

// writeSheet asks gen for one lyric sheet. Two things are checked on
// what comes back, whatever the generator and the language.
//
// Runaway repeats are trimmed (see trimRepeats). A sheet that was
// mostly the repeats - degenerate - is asked for once more, and one
// that is degenerate again is dropped.
//
// A sheet asked for in a language other than English that comes back
// in English is asked for again, at most maxLanguageRetries times,
// with the language restated and English lines forbidden; one still in
// English is dropped.
//
// A sheet built on the words the recent songs wore out (see
// maxWornInSheet) is asked for once more, and of the two the one that
// uses fewer of them is sung. This is for the writers that write a
// sheet in one pass; one that keeps those words out of its own lines
// (see wornKeeper) is not checked again.
//
// A dropped sheet comes back as an empty out and the reason in drop.
// Each call gets the generator's own time budget.
func (b *Builder) writeSheet(ctx context.Context, gen LyricsGenerator, req LyricsRequest) (out string, drop sheetDrop, err error) {
	check := checksLanguage(req)
	languageAsks, repeatAsks := 0, 0
	// held is a sheet good enough to sing, kept while a better one is
	// asked for; heldWorn the worn words it uses.
	held, heldWorn := "", []string(nil)
	for {
		callCtx, cancel := context.WithTimeout(ctx, gen.Timeout())
		out, err = gen.Generate(callCtx, b.ollama, req)
		cancel()
		out = strings.TrimSpace(out)
		if len(out) > maxLyricsBytes {
			out = out[:maxLyricsBytes]
		}
		if held != "" {
			return b.fresherSheet(gen, req, held, heldWorn, out, err), sheetKept, nil
		}
		if err != nil || out == "" {
			return out, sheetKept, err
		}
		if trim := trimRepeats(out); trim.trimmed() {
			attrs := []any{"generator", gen.Name(), "language", req.WriteIn(), "model", b.ollama.Model(),
				"words_cut", trim.WordsCut, "lines_cut", trim.LinesCut, "longest_run", trim.LongestRun}
			if trim.degenerate() {
				if repeatAsks >= maxRepeatRetries {
					b.log.Info("lyric sheet dropped: it was one line over and over",
						append([]any{"event", "lyrics_repeats_dropped", "attempts", 1 + maxRepeatRetries}, attrs...)...)
					return "", sheetRepeats, nil
				}
				repeatAsks++
				b.log.Info("lyric sheet was one line over and over; asking again",
					append([]any{"event", "lyrics_repeats_retry"}, attrs...)...)
				continue
			}
			b.log.Info("runaway repeats trimmed from a lyric sheet",
				append([]any{"event", "lyrics_repeats_trimmed"}, attrs...)...)
			out = trim.Text
		}
		reading := sheetReading{}
		if check {
			reading = readSheet(out)
		}
		if !check || !reading.readsAsEnglish() {
			worn := b.wornInSheet(gen, req, out)
			if len(worn) < maxWornInSheet {
				return out, sheetKept, nil
			}
			held, heldWorn = out, worn
			req.Overused = worn
			b.log.Info("lyric sheet leans on words the recent songs wore out; asking again",
				"event", "lyrics_worn_retry", "generator", gen.Name(), "language", req.WriteIn(),
				"model", b.ollama.Model(), "words", strings.Join(worn, ", "))
			continue
		}
		if languageAsks >= maxLanguageRetries {
			b.log.Info("lyric sheet dropped: it came back in English", "event", "lyrics_wrong_language",
				"language", req.WriteIn(), "model", b.ollama.Model(), "attempts", 1+maxLanguageRetries,
				"english_confidence", reading.Confidence, "english_lines", reading.lineShare())
			return "", sheetWrongLanguage, nil
		}
		languageAsks++
		b.log.Info("lyric sheet came back in English; asking again", "event", "lyrics_wrong_language_retry",
			"language", req.WriteIn(), "model", b.ollama.Model(), "attempt", languageAsks+1,
			"english_confidence", reading.Confidence, "english_lines", reading.lineShare())
		req.Strict = true
	}
}

// maxWornInSheet is how many of the words the recent songs wore out
// make a finished sheet one that leans on them. A sheet is some sixty
// words to the plan's dozen, so it takes one more than a plan does
// (maxWornInPlan): half of the longest list the writer is ever handed.
const maxWornInSheet = 3

// wornInSheet lists the worn words of req that a finished sheet uses,
// for the writers nothing else holds to them. None while the music
// engine has the card: the writer is on the processor then, and a
// second sheet would cost a song its words altogether.
func (b *Builder) wornInSheet(gen LyricsGenerator, req LyricsRequest, lyrics string) []string {
	if len(req.AvoidWords) == 0 || b.engineBusyNow() {
		return nil
	}
	if k, ok := gen.(wornKeeper); ok && k.keepsWornOut(req) {
		return nil
	}
	english := req.English()
	have := sheetImagery(english, lyrics)
	var out []string
	for _, w := range req.AvoidWords {
		key := strings.ToLower(w)
		if english {
			key = wordStem(w)
		}
		if _, ok := have[key]; ok {
			out = append(out, w)
		}
	}
	return out
}

// fresherSheet chooses between a sheet that leaned on worn words
// (held) and the one asked for in its place (again, with the error its
// call returned). The second is sung only when it is a song in its own
// right - written, not a loop, in the right language - and uses fewer
// of the worn words; otherwise the first is, which was good enough to
// sing before anything better was asked for.
func (b *Builder) fresherSheet(gen LyricsGenerator, req LyricsRequest, held string, heldWorn []string, again string, err error) string {
	attrs := []any{"event", "lyrics_worn_kept", "generator", gen.Name(), "language", req.WriteIn(),
		"model", b.ollama.Model(), "worn_first", len(heldWorn)}
	usable := err == nil && again != ""
	trim := repeatTrim{}
	if usable {
		trim = trimRepeats(again)
		usable = !trim.degenerate() && !(checksLanguage(req) && readSheet(trim.Text).readsAsEnglish())
		again = trim.Text
	}
	if !usable {
		b.log.Info("the second lyric sheet was no song; singing the first", append(attrs, "kept", "first")...)
		return held
	}
	worn := b.wornInSheet(gen, req, again)
	attrs = append(attrs, "worn_second", len(worn))
	if len(worn) < len(heldWorn) {
		b.log.Info("the second lyric sheet leans less on worn words; singing it", append(attrs, "kept", "second")...)
		if trim.trimmed() {
			b.log.Info("runaway repeats trimmed from a lyric sheet", "event", "lyrics_repeats_trimmed",
				"generator", gen.Name(), "language", req.WriteIn(), "model", b.ollama.Model(),
				"words_cut", trim.WordsCut, "lines_cut", trim.LinesCut, "longest_run", trim.LongestRun)
		}
		return again
	}
	b.log.Info("the second lyric sheet leans on worn words as much; singing the first", append(attrs, "kept", "first")...)
	return held
}

// noteWrongLanguage counts a sheet dropped for coming back in English
// while the session sang the languages langs. The writer stays the
// writer: nothing rests it, and no song falls to words the music
// engine invents.
func (b *Builder) noteWrongLanguage(langs string) {
	b.mu.Lock()
	b.wrongLanguageLocked(langs).drops++
	b.mu.Unlock()
}

// noteAccepted records a sheet accepted while the session sang the
// languages langs: any wait between rounds is over, and a sheet that
// was checked for English - written in another language - ends the
// count of drops.
func (b *Builder) noteAccepted(langs string, checked bool) {
	b.mu.Lock()
	w := b.wrongLanguageLocked(langs)
	if checked {
		w.drops = 0
	}
	waited := w.wait
	w.wait, w.until = 0, time.Time{}
	b.mu.Unlock()
	if waited > 0 {
		b.log.Info("the lyric writer answered in the song's language again; rounds no longer wait",
			"event", "lyrics_wrong_language_backoff", "minutes", 0.0, "model", b.ollama.Model())
	}
}

// noteRoundDropped starts or doubles the wait before the next round
// after one in which every sheet came back in English (dropped counts
// them per language), and says so once per change of the wait: in the
// log every time, and where the listener looks when the waiting
// begins.
func (b *Builder) noteRoundDropped(langs string, dropped map[string]int) {
	b.mu.Lock()
	w := b.wrongLanguageLocked(langs)
	was := w.wait
	w.wait = min(max(2*w.wait, wrongLanguageWaitFirst), wrongLanguageWaitMax)
	w.until = time.Now().Add(w.wait)
	wait, total := w.wait, w.drops
	b.mu.Unlock()
	if wait == was {
		return
	}
	names := make([]string, 0, len(dropped))
	for lang := range dropped {
		names = append(names, lang)
	}
	slices.Sort(names)
	lang := strings.Join(names, ", ")
	model := b.ollama.Model()
	b.log.Warn("every lyric sheet of the round came back in English; the songs wait for the writer, asked again after a pause",
		"event", "lyrics_wrong_language_backoff", "minutes", wait.Minutes(), "dropped", total,
		"language", lang, "model", model)
	if was == 0 {
		b.notice(fmt.Sprintf("the lyric writer (%s) keeps writing English instead of %s; "+
			"those sheets are dropped and never sung", model, lang))
	}
}

// reportDrops says once, at the end of a wordsmith round, how many of
// its sheets came back in English and were dropped.
func (b *Builder) reportDrops(dropped map[string]int, wrote int) {
	total := 0
	var langs []string
	for lang, n := range dropped {
		total += n
		langs = append(langs, lang)
	}
	if total == 0 {
		return
	}
	slices.Sort(langs)
	b.log.Warn("lyric sheets came back in English and were dropped", "event", "lyrics_wrong_language_batch",
		"dropped", total, "wrote", wrote, "languages", strings.Join(langs, ", "), "model", b.ollama.Model())
}

// hookLine extracts a song's hook: the first sung line of the first
// chorus, or the first sung line at all. The builder remembers it so
// consecutive tracks don't share a chorus.
func hookLine(lyrics string) string {
	var first string
	inChorus := false
	for _, line := range strings.Split(lyrics, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inChorus = strings.Contains(strings.ToLower(line), "chorus")
			continue
		}
		if first == "" {
			first = line
		}
		if inChorus {
			return line
		}
	}
	return first
}

// AwaitHelper blocks until the background usability probe has
// answered (true) or the budget runs out (false). Short-lived CLI runs
// that want the lyric writer call this before deciding; the radio
// itself never waits on the helper.
func (b *Builder) AwaitHelper(ctx context.Context, budget time.Duration) bool {
	if b.ollama == nil {
		return false
	}
	deadline := time.Now().Add(budget)
	for {
		if b.helperUsable() {
			return true
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// helperUsable reports whether the helper should be consulted.
func (b *Builder) helperUsable() bool {
	if b.ollama == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.usable && time.Now().After(b.restAfter)
}

// noteFailure records a failed helper call and rests the helper after
// too many in a row.
func (b *Builder) noteFailure(err error) {
	b.log.Debug("helper call failed", "event", "ollama_fallback", "error", err.Error())
	b.mu.Lock()
	b.failures++
	rest := b.failures >= maxOllamaFailures && time.Now().After(b.restAfter)
	if rest {
		b.failures = 0
		b.restAfter = time.Now().Add(helperRest)
		b.restEarnedIdle = !b.engineBusyNow()
	}
	b.mu.Unlock()
	if rest {
		b.log.Info("helper model resting after repeated failures", "event", "ollama_resting",
			"minutes", helperRest.Minutes())
	}
}

// noteSuccess resets the consecutive failure counter.
func (b *Builder) noteSuccess() {
	b.mu.Lock()
	b.failures = 0
	b.mu.Unlock()
}

// SetEngineBusy tells the helper whether the music engine currently
// holds the graphics card. Going idle also ends any rest the helper
// was serving: its timeouts were the crowded card's fault, and the
// card is free now.
func (b *Builder) SetEngineBusy(busy bool) {
	if b.ollama == nil {
		return
	}
	b.ollama.SetEngineBusy(busy)
	if !busy {
		b.mu.Lock()
		if !b.restEarnedIdle {
			b.restAfter = time.Time{}
		}
		b.mu.Unlock()
	}
}

// writerLinger is how long after a wordsmith round ends the writer
// still counts as working. Its model stays on the card for a while
// after the last sheet, and a resource readout that moved that memory
// from "radio" to "shared" the moment the round closed would flicker
// over the same fact.
const writerLinger = 30 * time.Second

// WriterWorking reports whether the lyric writer is writing the
// radio's songs right now: a wordsmith round is under way, or one
// ended within the last half minute. The resource readout folds the
// writer's processes into the radio's own figures while it is. Other
// requests to the helper - the health check at startup, a steer's
// refinement - write no song and never count: a radio with nothing to
// make does not read as writing because the helper answered a ping.
func (b *Builder) WriterWorking() bool {
	if b == nil {
		return false
	}
	if b.rounds.Load() > 0 {
		return true
	}
	last := b.wroteAt.Load()
	return last > 0 && time.Since(time.Unix(0, last)) < writerLinger
}

// songWork brackets one wordsmith round for WriterWorking.
func (b *Builder) songWork() (done func()) {
	b.rounds.Add(1)
	return func() {
		b.wroteAt.Store(time.Now().UnixNano())
		b.rounds.Add(-1)
	}
}

// SpecUpdate is a helper-proposed structured update to the steering
// spec, produced as schema-constrained JSON so it can be validated and
// merged mechanically.
type SpecUpdate struct {
	Genre         []string       `json:"genre"`
	Instruments   map[string]int `json:"instruments"`
	Mood          []string       `json:"mood"`
	BPM           int            `json:"bpm"`
	KeyScale      string         `json:"key_scale"`
	TimeSignature string         `json:"time_signature"`

	Production []string `json:"production"`
	// Reduce lists things to dial DOWN but keep (the soft "less"
	// path); Negatives lists what the music must completely avoid.
	Reduce    []string `json:"reduce"`
	Negatives []string `json:"negatives"`
}

// specUpdateSchema constrains the helper model's JSON output.
var specUpdateSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"genre":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"instruments":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
		"mood":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"bpm":            map[string]any{"type": "integer"},
		"key_scale":      map[string]any{"type": "string"},
		"time_signature": map[string]any{"type": "string"},
		"production":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"reduce":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"negatives":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
}

const refineSystem = `You refine steering for a music-generation model.
Given the current structured description and one user adjustment, output a
JSON update: only fields the adjustment affects, everything else empty.
Weights are 1-3. "reduce" lists things to dial DOWN but keep (use it for
"less"/"fewer" requests). "negatives" lists what the music must
completely AVOID (use it only for "no"/"without"/"remove" requests;
never for a mere "less"). Never put a negated thing in a positive
field. bpm 0 means unchanged.`

const expandSystem = `You expand a short music description into structured
fields for a music-generation model: genre (1-3 tags), instruments with
weight 1, mood words, production words, bpm (or 0), key_scale like
"C major" (or empty). Leave "negatives" empty unless the description
excludes something. Output JSON only.`

// RefineAsync asks the helper model to interpret one steering input as
// a structured update, delivering the validated result to apply when it
// is ready. Never blocks; does nothing when the helper is unusable.
func (b *Builder) RefineAsync(snap *session.Session, raw string, apply func(SpecUpdate)) {
	if !b.helperUsable() {
		return
	}
	specJSON, _ := json.Marshal(snap.Spec)
	user := "Base description: " + snap.BasePrompt +
		"\nCurrent spec: " + string(specJSON) +
		"\nUser adjustment: " + raw
	b.updateAsync("r|"+raw+"|"+string(specJSON), refineSystem, user, apply)
}

// ExpandAsync asks the helper model to enrich a vague seed prompt into
// structured fields (background, best-effort).
func (b *Builder) ExpandAsync(snap *session.Session, apply func(SpecUpdate)) {
	if !b.helperUsable() {
		return
	}
	b.updateAsync("e|"+snap.BasePrompt, expandSystem, "Music description: "+snap.BasePrompt, apply)
}

// updateAsync runs one schema-constrained helper call in the background.
func (b *Builder) updateAsync(key, system, user string, apply func(SpecUpdate)) {
	b.mu.Lock()
	if b.pending[key] {
		b.mu.Unlock()
		return
	}
	b.pending[key] = true
	runCtx := b.runCtx
	b.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(runCtx, chatTimeout)
		defer cancel()
		out, err := b.ollama.ChatWith(ctx, system, user, ChatOpts{
			Format: specUpdateSchema, KeepAliveSeconds: scribeKeepAlive,
		})
		b.mu.Lock()
		delete(b.pending, key)
		b.mu.Unlock()
		if err != nil {
			b.noteFailure(err)
			return
		}
		var u SpecUpdate
		if err := json.Unmarshal([]byte(out), &u); err != nil {
			b.noteFailure(err)
			return
		}
		b.noteSuccess()
		sanitizeUpdate(&u)
		b.log.Info("helper spec update ready", "event", "helper_spec_update", "kind", key[:1])
		apply(u)
	}()
}

// validLanguages are the vocal language codes the engine accepts.
var validLanguages = map[string]bool{}

func init() {
	for _, code := range []string{
		"ar", "az", "bg", "bn", "ca", "cs", "da", "de", "el", "en",
		"es", "fa", "fi", "fr", "he", "hi", "hr", "ht", "hu", "id",
		"is", "it", "ja", "ko", "la", "lt", "ms", "ne", "nl", "no",
		"pa", "pl", "pt", "ro", "ru", "sa", "sk", "sr", "sv", "sw",
		"ta", "te", "th", "tl", "tr", "uk", "ur", "vi", "yue", "zh",
	} {
		validLanguages[code] = true
	}
}

var keyScaleRe = regexp.MustCompile(`^[A-Ga-g][#b]? (major|minor)$`)

// sanitizeUpdate clamps and validates everything a helper model
// proposed before it can touch the session.
func sanitizeUpdate(u *SpecUpdate) {
	clampList := func(list []string) []string {
		var out []string
		for _, v := range list {
			v = sanitizeLine(strings.ToLower(v), 40)
			if v != "" && len(out) < 8 {
				out = append(out, v)
			}
		}
		return out
	}
	u.Genre = clampList(u.Genre)
	u.Mood = clampList(u.Mood)
	u.Production = clampList(u.Production)
	u.Reduce = clampList(u.Reduce)
	u.Negatives = clampList(u.Negatives)
	clean := map[string]int{}
	for k, w := range u.Instruments {
		k = sanitizeLine(strings.ToLower(k), 40)
		if k == "" || len(clean) >= 8 {
			continue
		}
		switch {
		case w <= 0:
			// A zero-or-negative weight dials the instrument down; only
			// an explicit negative eliminates it.
			if len(u.Reduce) < 8 {
				u.Reduce = append(u.Reduce, k)
			}
		case w > 3:
			clean[k] = 3
		default:
			clean[k] = w
		}
	}
	u.Instruments = clean
	if u.BPM != 0 {
		u.BPM = clampBPM(u.BPM)
	}
	u.KeyScale = strings.TrimSpace(u.KeyScale)
	if u.KeyScale != "" {
		if keyScaleRe.MatchString(u.KeyScale) {
			u.KeyScale = strings.ToUpper(u.KeyScale[:1]) + u.KeyScale[1:]
		} else {
			u.KeyScale = ""
		}
	}
	switch u.TimeSignature {
	case "2", "3", "4", "6":
	default:
		u.TimeSignature = ""
	}
}

// MergeUpdate folds a sanitized helper update into the session's spec,
// reporting whether anything changed. Values the user set explicitly
// (bpm, key, time signature, language) are never overridden.
func MergeUpdate(s *session.Session, u SpecUpdate) bool {
	EnsureSpec(s)
	spec := s.Spec
	before := spec.Clone()
	for _, g := range u.Genre {
		if !negated(spec, g) && len(spec.Genre) < 8 {
			addWord(&spec.Genre, g)
		}
	}
	for k, w := range u.Instruments {
		if negated(spec, k) {
			continue
		}
		if spec.Instruments == nil {
			spec.Instruments = map[string]int{}
		}
		if w > spec.Instruments[k] {
			spec.Instruments[k] = w
		}
	}
	for _, m := range u.Mood {
		if !negated(spec, m) && len(spec.Mood) < 8 {
			addWord(&spec.Mood, m)
		}
	}
	for _, p := range u.Production {
		if !negated(spec, p) && len(spec.Production) < 8 {
			addWord(&spec.Production, p)
		}
	}
	for _, n := range u.Reduce {
		applyLessen(spec, n)
	}
	for _, n := range u.Negatives {
		removeMatching(spec, n)
		addNegative(spec, n)
	}
	if spec.BPM == 0 {
		spec.BPM = u.BPM
	}
	if spec.KeyScale == "" {
		spec.KeyScale = u.KeyScale
	}
	if spec.TimeSignature == "" {
		spec.TimeSignature = u.TimeSignature
	}
	// The language is deliberately not merged: it is the one spec field
	// with a control of its own, and a background guess installing one
	// is invisible and outlives every list the listener edits.
	return !before.Equal(spec)
}

// sanitizeLine flattens an LLM reply to one trimmed line of at most max
// bytes.
func sanitizeLine(s string, max int) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"'`)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max]
	}
	return s
}
