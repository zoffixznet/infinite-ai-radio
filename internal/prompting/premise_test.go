package prompting

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"iar/internal/session"
)

// madeUpWords returns n words no other seed shares, so two test
// premises built from different seeds have nothing in common.
func madeUpWords(seed, n int) string {
	letters := func(v int) string {
		out := ""
		for {
			out = string(rune('a'+v%26)) + out
			if v /= 26; v == 0 {
				return out
			}
		}
	}
	words := make([]string, n)
	for i := range words {
		words[i] = "zo" + letters(seed) + "qu" + letters(i) + "x"
	}
	return strings.Join(words, " ")
}

// testPremise is one well-formed premise as the model would send it:
// a summary and three parts of a dozen words each.
func testPremise(seed int) map[string]string {
	return map[string]string{
		"summary": "A " + madeUpWords(seed*10, 5),
		"about":   madeUpWords(seed*10+1, 12),
		"mood":    madeUpWords(seed*10+2, 12) + ".",
		"dwells":  madeUpWords(seed*10+3, 12) + "!",
	}
}

// testPremiseText is the paragraph testPremise(seed) is joined into:
// its three parts, each ending in a full stop.
func testPremiseText(seed int) string {
	p := testPremise(seed)
	return p["about"] + ". " + p["mood"] + " " + p["dwells"]
}

// premiseBatchJSON is a reply holding the premises with these seeds.
func premiseBatchJSON(seeds ...int) string {
	var list []map[string]string
	for _, s := range seeds {
		list = append(list, testPremise(s))
	}
	return premiseReply(list...)
}

func premiseReply(list ...map[string]string) string {
	raw, _ := json.Marshal(map[string]any{"premises": list})
	return string(raw)
}

// anglesJSON is a reply holding n starting points.
func anglesJSON(n int) string {
	var list []string
	for i := 0; i < n; i++ {
		list = append(list, fmt.Sprintf("the night lighthouse %d went dark", i))
	}
	raw, _ := json.Marshal(map[string]any{"angles": list})
	return string(raw)
}

// premiseLLM is a model that writes premises: batch after batch of
// fresh ones, unless told otherwise. It keeps what it was asked.
type premiseLLM struct {
	seedCalls int
	calls     int
	asks      []string
	opts      []ChatOpts
	// reply, when set, answers premise call n (from 1).
	reply func(n int) string
	fail  bool
}

func (m *premiseLLM) llm() *fakeLLM {
	return &fakeLLM{chatWith: func(system, user string, opts ChatOpts) (string, error) {
		if system == premiseAngleSystem {
			m.seedCalls++
			return anglesJSON(premiseAnglesPerCall), nil
		}
		if system != premiseSystem {
			return "", fmt.Errorf("unexpected call: %q", system)
		}
		m.calls++
		m.asks = append(m.asks, user)
		m.opts = append(m.opts, opts)
		if m.fail {
			return "", fmt.Errorf("boom")
		}
		if m.reply != nil {
			return m.reply(m.calls), nil
		}
		seeds := make([]int, premiseBatch)
		for i := range seeds {
			seeds[i] = m.calls*100 + i
		}
		return premiseBatchJSON(seeds...), nil
	}}
}

var nuMetal = premiseSource{
	Theme:  "inner fire, defiance, breaking chains, proving them wrong",
	Style:  "nu-metal, aggressive, heavy groove",
	Genres: []string{"nu-metal"},
}

// The pool is topped up to one unused premise per sheet wanted, a
// batch per call, and the later calls are told what the earlier ones
// wrote so they go somewhere else.
func TestPremisePoolRefillsToOnePerSheet(t *testing.T) {
	st := newPremiseStore(nil)
	m := &premiseLLM{}
	res := st.stock(context.Background(), m.llm(), nuMetal, 10, premiseBatch, nil)
	if res.Accepted != 16 || res.Rejected != 0 || res.Calls != 2 || res.Err != nil {
		t.Fatalf("refill = %+v, want 16 accepted in 2 calls", res)
	}
	if have, _ := st.status(nuMetal.key()); have < 10 {
		t.Fatalf("pool holds %d premises, want one per sheet (10)", have)
	}
	// One angle call covers both batches: 24 angles, dealt 8 and 8.
	if m.seedCalls != 1 {
		t.Fatalf("%d seed calls, want 1", m.seedCalls)
	}
	first, second := m.asks[0], m.asks[1]
	if strings.Contains(first, "Already written") {
		t.Errorf("the first call was given premises to avoid before any existed:\n%s", first)
	}
	if !strings.Contains(second, "Already written - take a different angle") ||
		!strings.Contains(second, "- "+testPremise(100)["summary"]) {
		t.Errorf("the second call was not told what the first wrote:\n%s", second)
	}
	for _, want := range []string{
		"Theme: inner fire, defiance",
		"Music: nu-metal, aggressive, heavy groove",
		"Write 8 new premises.",
		"about (what this song is about",
		"mood (the feeling of the song",
		"dwells (what the song dwells on",
		"1. the night lighthouse",
		"8. the night lighthouse",
		"a bigger, fuller version of the theme seen from its angle",
		"hard music gets hard feelings, gentle music gets gentle ones",
	} {
		if !strings.Contains(first, want) {
			t.Errorf("the premise request lacks %q:\n%s", want, first)
		}
	}
	// A premise is a fuller take on the theme and no more: the request
	// sets no rule about who is in the song, where it happens or whose
	// voice it is in, and neither bans nor demands the theme's words.
	for _, not := range []string{
		"person", "first name", " age", "place", "who they are", "never named", "theme's words", "Do not",
		"voice", "first-person", "narrat", "character", "nobody",
	} {
		if strings.Contains(first, not) || strings.Contains(premiseSystem, not) {
			t.Errorf("the premise request sets a rule about %q:\n%s\n%s", not, premiseSystem, first)
		}
	}
	if o := m.opts[0]; o.Temperature != 1 || o.NumPredict != 200*premiseBatch+200 || o.NumCtx != 8192 ||
		o.Think == nil || *o.Think || o.Format == nil || o.KeepAliveSeconds != scribeKeepAlive {
		t.Errorf("premise call options = %+v", o)
	}
	// A pool that is already stocked asks for nothing.
	if res := st.stock(context.Background(), m.llm(), nuMetal, 10, premiseBatch, nil); res.Calls != 0 {
		t.Fatalf("a stocked pool was refilled: %+v", res)
	}
	// A premise is the three parts joined, each ending in a full stop.
	pr, ok := st.take(nuMetal.key())
	if !ok || pr.Summary != testPremise(100)["summary"] {
		t.Fatalf("first premise = %+v", pr)
	}
	if joined := testPremiseText(100); pr.Text != joined {
		t.Fatalf("premise text = %q\nwant %q", pr.Text, joined)
	}
}

// Code throws away a premise that repeats one already written, that
// only gives the theme back, that is too short or too long, that is
// missing a part, or that describes the music instead of the song.
func TestPremisesThatBreakTheRulesAreRejected(t *testing.T) {
	good := testPremise(1)
	with := func(change func(p map[string]string)) map[string]string {
		p := testPremise(2)
		change(p)
		return p
	}
	for _, tc := range []struct {
		name   string
		p      map[string]string
		reason string
	}{
		{"a repeat", testPremise(1), "repeats a premise"},
		{"a missing part", with(func(p map[string]string) { p["dwells"] = " " }), "incomplete"},
		{"too short", with(func(p map[string]string) { p["mood"], p["dwells"] = "here", "gone" }), "wrong length"},
		{"too long", with(func(p map[string]string) { p["dwells"] = madeUpWords(77, 120) }), "wrong length"},
		{"the theme given back", map[string]string{
			"summary": "Inner fire and defiance",
			"about": "Inner fire and defiance, breaking chains and proving them wrong: the inner fire of defiance, " +
				"breaking every chain and proving them wrong again.",
			"mood":   "Defiance and fire, chains breaking, proving them all wrong with inner fire.",
			"dwells": "Breaking chains, inner fire, defiance, proving them wrong.",
		}, "adds nothing to the theme"},
		{"the sound described", with(func(p map[string]string) { p["mood"] += " Heavy guitars over a slap bass." }), "describes the sound"},
		{"the genre named", with(func(p map[string]string) { p["mood"] += " a nu-metal hum fills the hall" }), "names the genre"},
		{"the same summary", with(func(p map[string]string) { p["summary"] = good["summary"] }), "repeats a summary"},
	} {
		st := newPremiseStore(nil)
		list, _ := parsePremises(premiseReply(good, tc.p))
		if len(list) != 2 {
			t.Fatalf("%s: parsed %d premises", tc.name, len(list))
		}
		if reason := st.accept(nuMetal, list[0]); reason != "" {
			t.Fatalf("%s: the good premise was rejected: %s", tc.name, reason)
		}
		if reason := st.accept(nuMetal, list[1]); reason != tc.reason {
			t.Errorf("%s: rejected for %q, want %q", tc.name, reason, tc.reason)
		}
		if have, _ := st.status(nuMetal.key()); have != 1 {
			t.Errorf("%s: pool holds %d premises, want only the good one", tc.name, have)
		}
	}
	// The theme's own words are welcome in a premise that adds to
	// them, a song may be about singing, and an everyday word that
	// happens to be a genre is not the genre named.
	st := newPremiseStore(nil)
	one := with(func(p map[string]string) {
		p["dwells"] += " Breaking chains and the inner fire of defiance, a song sung in the house by the country road."
	})
	list, _ := parsePremises(premiseReply(one))
	if reason := st.accept(premiseSource{Theme: nuMetal.Theme, Genres: []string{"country", "house"}}, list[0]); reason != "" {
		t.Errorf("a premise that uses the theme's words was rejected: %s", reason)
	}
	// Two premises of one theme are not alike for sharing its words.
	a := with(func(p map[string]string) {
		p["about"] = "Inner fire, defiance, breaking chains, proving them wrong. " + p["about"]
	})
	b := testPremise(3)
	b["about"] = "Inner fire, defiance, breaking chains, proving them wrong. " + b["about"]
	st = newPremiseStore(nil)
	list, _ = parsePremises(premiseReply(a, b))
	for _, pr := range list {
		if reason := st.accept(nuMetal, pr); reason != "" {
			t.Errorf("a premise was rejected for sharing the theme's words with another: %s", reason)
		}
	}
	// A theme about the instruments makes their names fair.
	st = newPremiseStore(nil)
	loud := with(func(p map[string]string) { p["mood"] += " Heavy guitars over a slap bass." })
	list, _ = parsePremises(premiseReply(loud))
	if reason := st.accept(premiseSource{Theme: "loud guitars, slap bass and good times"}, list[0]); reason != "" {
		t.Errorf("a premise about the theme's own guitars was rejected: %s", reason)
	}
}

// A model whose every premise is rejected is asked a bounded number of
// times, and then left alone for a while: the songs go on without.
func TestPremiseRefillIsBounded(t *testing.T) {
	st := newPremiseStore(nil)
	m := &premiseLLM{reply: func(int) string {
		// Every premise is a line, not a paragraph.
		p := testPremise(3)
		p["mood"], p["dwells"] = "here", "gone"
		return premiseReply(p, p, p)
	}}
	res := st.stock(context.Background(), m.llm(), nuMetal, 5, premiseBatch, nil)
	if want := 1 + premiseSpareCalls; res.Calls != want || res.Accepted != 0 || res.Rejected != 3*want {
		t.Fatalf("refill = %+v, want %d calls and nothing accepted", res, want)
	}
	if _, resting := st.status(nuMetal.key()); !resting {
		t.Fatal("a pool whose refill produced nothing is not resting")
	}
	if res := st.stock(context.Background(), m.llm(), nuMetal, 5, premiseBatch, nil); res.Calls != 0 {
		t.Fatalf("a resting pool was refilled: %+v", res)
	}

	// A helper that fails is asked once, not three times.
	st = newPremiseStore(nil)
	m = &premiseLLM{fail: true}
	if res := st.stock(context.Background(), m.llm(), nuMetal, 5, premiseBatch, nil); res.Calls != 1 || res.Err == nil {
		t.Fatalf("refill against a failing helper = %+v", res)
	}
	// So is one that answers with no batch at all.
	st = newPremiseStore(nil)
	m = &premiseLLM{reply: func(int) string { return `{"title":"Not A Batch"}` }}
	if res := st.stock(context.Background(), m.llm(), nuMetal, 5, premiseBatch, nil); res.Calls != 1 || res.Err == nil {
		t.Fatalf("refill against a helper that writes no premises = %+v", res)
	}
	// A refill cut short by its caller is not the model's failure: the
	// pool is not rested for it.
	st = newPremiseStore(nil)
	ctx, cancel := context.WithCancel(context.Background())
	m = &premiseLLM{reply: func(int) string { cancel(); return `{"premises":[]}` }}
	st.stock(ctx, m.llm(), nuMetal, 5, premiseBatch, nil)
	if _, resting := st.status(nuMetal.key()); resting {
		t.Fatal("a refill its caller cut short rested the pool")
	}
	// A round that is no longer wanted asks for nothing.
	st = newPremiseStore(nil)
	m = &premiseLLM{}
	if res := st.stock(context.Background(), m.llm(), nuMetal, 5, premiseBatch, func() bool { return true }); res.Calls != 0 {
		t.Fatalf("a stopped round still asked: %+v", res)
	}
}

// What the recent summaries lean on is named in the next request, so
// the model moves on from the shape it keeps copying.
func TestWornWordsComeFromTheSummaries(t *testing.T) {
	summaries := []string{
		"Mara refuses to leave the flooded farm",
		"A welder refuses the night shift at the yard",
		"Tomas refuses to sign the eviction papers",
		"A nurse says goodbye after the last ward round",
		"A driver says nothing after the crash",
		"A cook says no after the fire",
	}
	worn := wornWords(summaries)
	if len(worn) != 1 || worn[0] != "refuses" {
		t.Fatalf("worn words = %v, want [refuses] (\"says\" and \"after\" are how any summary is told)", worn)
	}
	src := premiseSource{Style: "lo-fi chill, mellow"}
	ask := premisePrompt(src, summaries, nil, 8)
	if !strings.Contains(ask, "lean too hard on these words: refuses. Build none of the new ones on them") {
		t.Errorf("the worn words did not reach the request:\n%s", ask)
	}
	// A session without a theme draws its premises from the music.
	if !strings.Contains(ask, "There is no theme: the songs follow the mood of the music.") ||
		strings.Contains(ask, "version of the theme") || strings.Contains(ask, "Start each premise from") {
		t.Errorf("themeless request:\n%s", ask)
	}
	if seed := premiseAnglePrompt(src); !strings.Contains(seed, "List 24 different things a song with this music's mood could be about") {
		t.Errorf("themeless angle request: %s", seed)
	}
	if seed := premiseAnglePrompt(nuMetal); !strings.Contains(seed, "Theme: inner fire") ||
		!strings.Contains(seed, "List 24 different angles a song could take on this theme") {
		t.Errorf("themed angle request: %s", seed)
	}
	// The theme's own words wear out like any other: a theme about fire
	// is not eight premises about fire, batch after batch.
	fires := []string{"The fire that never left", "A fire behind the eyes", "Fire in an empty house", "The last quiet morning"}
	if worn := wornWords(fires); len(worn) != 1 || worn[0] != "fire" {
		t.Fatalf("worn words = %v, want [fire]", worn)
	}
}

// The pool is kept per theme and survives a restart: what was unused
// is still there, and what was written is still steered away from.
func TestPremisePoolSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "premises.json")
	st := newPremiseStore(nil)
	st.open(path)
	m := &premiseLLM{}
	st.stock(context.Background(), m.llm(), nuMetal, 3, premiseBatch, nil)
	first, _ := st.take(nuMetal.key())
	// Another theme has a pool of its own.
	other := premiseSource{Theme: "the open road", Style: "hard rock"}
	if have, _ := st.status(other.key()); have != 0 {
		t.Fatalf("a different theme shares the pool: %d", have)
	}

	again := newPremiseStore(nil)
	again.open(path)
	if have, _ := again.status(nuMetal.key()); have != premiseBatch-1 {
		t.Fatalf("restarted pool holds %d premises, want %d", have, premiseBatch-1)
	}
	next, ok := again.take(nuMetal.key())
	if !ok || next.Text == first.Text || next.Summary != testPremise(101)["summary"] {
		t.Fatalf("restarted pool handed out %+v after %+v", next, first)
	}
	if got := again.recentSummaries(nuMetal.key(), premiseRecentShown); len(got) != premiseBatch || got[0] != first.Summary {
		t.Fatalf("restarted pool remembers %d summaries, first %q", len(got), got)
	}
	if n := again.angleCount(nuMetal.key()); n != premiseAnglesPerCall-premiseBatch {
		t.Fatalf("restarted pool holds %d angles, want the %d not yet used", n, premiseAnglesPerCall-premiseBatch)
	}
	// A restarted pool that is full enough is not written again.
	m2 := &premiseLLM{}
	if res := again.stock(context.Background(), m2.llm(), nuMetal, 3, premiseBatch, nil); res.Calls != 0 {
		t.Fatalf("a restart regenerated the pool: %+v", res)
	}
}

// What is stored is capped: the premises compared against, and the
// themes remembered.
func TestPremiseStoreIsCapped(t *testing.T) {
	st := newPremiseStore(nil)
	for i := 0; i < premisePoolsMax+5; i++ {
		src := premiseSource{Theme: fmt.Sprintf("theme number %d", i)}
		st.nextFacet(src.key(), src.Theme)
	}
	if n := len(st.pools); n != premisePoolsMax {
		t.Fatalf("%d pools kept, want %d", n, premisePoolsMax)
	}
	src := premiseSource{Style: "ambient"}
	for i := 0; i < premiseRecentKept+premiseUnusedMax; i++ {
		list, _ := parsePremises(premiseBatchJSON(1000 + i))
		st.accept(src, list[0])
		if i%2 == 0 {
			st.take(src.key())
		}
	}
	p := st.pools[src.key()]
	if len(p.Recent) != premiseRecentKept || len(p.Unused) > premiseUnusedMax {
		t.Fatalf("pool keeps %d recent and %d unused premises", len(p.Recent), len(p.Unused))
	}
}

// The builder stocks premises before it writes sheets, gives each
// sheet one of its own, and the premise travels with the song.
func TestEachSheetIsWrittenFromItsOwnPremise(t *testing.T) {
	f := &fakeOllama{
		reply:  "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		angles: anglesJSON(premiseAnglesPerCall),
		premises: func(n int) string {
			return premiseBatchJSON(n*100, n*100+1, n*100+2, n*100+3, n*100+4, n*100+5, n*100+6, n*100+7)
		},
	}
	srv := f.server(t)
	defer srv.Close()
	logs := &logSink{}
	b := NewBuilder(NewOllama(srv.URL, "", 0), sinkLogger(logs))
	b.SetPremiseFile(filepath.Join(t.TempDir(), "premises.json"))
	b.ProbeAsync(context.Background())
	awaitUsable(t, b)
	s := wordsmithSession()
	s.LyricsTheme = nuMetal.Theme

	if wrote := b.StockLyrics(context.Background(), s, 3, nil); wrote != 3 {
		t.Fatalf("wrote %d sheets, want 3", wrote)
	}
	if n := f.premiseCalls.Load(); n != 1 {
		t.Fatalf("%d premise calls for 3 sheets, want one batch", n)
	}
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		spec := b.BuildSpec(context.Background(), s, 150)
		if spec.Premise == "" || seen[spec.Premise] {
			t.Fatalf("song %d: premise %q is missing or was used before", i+1, spec.Premise)
		}
		seen[spec.Premise] = true
	}
	if !seen[testPremiseText(100)] {
		t.Fatalf("the first batch's first premise was not used: %v", seen)
	}
	// One line in the log per refill.
	stocked := logs.events("premises_stocked")
	if len(stocked) != 1 {
		t.Fatalf("%d premises_stocked lines, want 1", len(stocked))
	}
	rec := stocked[0]
	if rec["count"] != float64(8) || rec["rejected"] != float64(0) || rec["model"] != "test-model" || rec["seconds"] == nil {
		t.Fatalf("premises_stocked = %v", rec)
	}
	// The next round finds five premises waiting and asks for none.
	b.StockLyrics(context.Background(), s, 4, nil)
	if n := f.premiseCalls.Load(); n != 1 {
		t.Fatalf("a stocked pool was refilled: %d premise calls", n)
	}
}

// A round that uses the pool up part-way has it topped up again, so
// its later sheets still get premises of their own and not the theme.
func TestADeepRoundTopsThePoolUpAgain(t *testing.T) {
	f := &fakeOllama{
		reply:  "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		angles: anglesJSON(premiseAnglesPerCall),
		// A model that only ever gets one premise through per call.
		premises: func(n int) string { return premiseBatchJSON(n * 100) },
	}
	srv := f.server(t)
	defer srv.Close()
	b := probedBuilder(t, srv)
	s := wordsmithSession()
	s.LyricsTheme = nuMetal.Theme

	if wrote := b.StockLyrics(context.Background(), s, 5, nil); wrote != 5 {
		t.Fatalf("wrote %d sheets, want 5", wrote)
	}
	seen := map[string]bool{}
	for i := 0; i < 5; i++ {
		premise := b.BuildSpec(context.Background(), s, 150).Premise
		if len(strings.Fields(premise)) < premiseMinWords || seen[premise] {
			t.Fatalf("song %d was written from %q", i+1, premise)
		}
		seen[premise] = true
	}
	// Three calls before the round (the one its size needs and two to
	// spare), then one for each sheet that found the pool dry.
	if n := f.premiseCalls.Load(); n != 5 {
		t.Fatalf("%d premise calls, want 5", n)
	}

	// However deep the round, no more is stocked than the pool holds.
	st := newPremiseStore(nil)
	m := &premiseLLM{}
	res := st.stock(context.Background(), m.llm(), nuMetal, 1000, premiseBatch, nil)
	if have, _ := st.status(nuMetal.key()); have != premiseUnusedMax || res.Rejected != 0 || res.Calls != premiseUnusedMax/premiseBatch {
		t.Fatalf("a round of 1000 stocked %d premises in %d calls with %d rejected", have, res.Calls, res.Rejected)
	}
}

// When no premise can be made the songs take the theme's facets in
// turn, one per song, and the writing is not held up.
func TestThemeFacetsStandInWhenNoPremiseCanBeMade(t *testing.T) {
	f := &fakeOllama{reply: "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line"}
	srv := f.server(t)
	defer srv.Close()
	b := probedBuilder(t, srv)
	s := wordsmithSession()
	s.LyricsTheme = "inner fire, defiance; breaking chains"

	if wrote := b.StockLyrics(context.Background(), s, 4, nil); wrote != 4 {
		t.Fatalf("wrote %d sheets, want 4", wrote)
	}
	var got []string
	for i := 0; i < 4; i++ {
		got = append(got, b.BuildSpec(context.Background(), s, 150).Premise)
	}
	if want := "inner fire|defiance|breaking chains|inner fire"; strings.Join(got, "|") != want {
		t.Fatalf("stand-in subjects = %q, want %q", strings.Join(got, "|"), want)
	}
	// One attempt was made, and the pool is then left alone.
	if n := f.premiseCalls.Load(); n != 1 {
		t.Fatalf("%d premise calls, want 1", n)
	}
	b.StockLyrics(context.Background(), s, 4, nil)
	if n := f.premiseCalls.Load(); n != 1 {
		t.Fatalf("a pool that just failed was asked again: %d premise calls", n)
	}
	// A session without a theme has no facets: its songs follow the
	// music's mood, as they always did.
	plain := wordsmithSession()
	plain.BasePrompt = "lo-fi chill, mellow"
	b.StockLyrics(context.Background(), plain, 1, nil)
	if spec := b.BuildSpec(context.Background(), plain, 150); spec.Premise != "" || spec.Lyrics == "" {
		t.Fatalf("themeless stand-in: premise %q lyrics %q", spec.Premise, firstLine(spec.Lyrics))
	}
}

// A session without a theme gets premises drawn from its music.
func TestThemelessSessionGetsPremisesFromItsMusic(t *testing.T) {
	f := &fakeOllama{
		reply:    "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		angles:   anglesJSON(premiseAnglesPerCall),
		premises: func(n int) string { return premiseBatchJSON(n*100, n*100+1) },
	}
	srv := f.server(t)
	defer srv.Close()
	b := probedBuilder(t, srv)
	s := wordsmithSession()

	if wrote := b.StockLyrics(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets", wrote)
	}
	if spec := b.BuildSpec(context.Background(), s, 150); spec.Premise == "" {
		t.Fatal("a themeless session's song has no premise")
	}
	f.premiseMu.Lock()
	ask := f.premiseAsks[0]
	f.premiseMu.Unlock()
	if !strings.Contains(ask, "There is no theme") || !strings.Contains(ask, "Music: nu-metal, aggressive, heavy groove") {
		t.Fatalf("themeless premise request:\n%s", ask)
	}
}

// A sheet that fails or is dropped gives its premise back, and the
// next sheet is written from it.
func TestADroppedSheetReturnsItsPremise(t *testing.T) {
	f := &langFake{sheets: []string{englishSheet}, names: []string{`{"title":"Apoy","subtitle":"nu-metal"}`}}
	logs := &logSink{}
	b := langBuilder(t, f, logs)
	s := tagalogSession(b)
	s.LyricsTheme = nuMetal.Theme
	src := b.premiseSource(s, Render(s))
	list, _ := parsePremises(premiseBatchJSON(1, 2))
	for _, pr := range list {
		if reason := b.premises.accept(src, pr); reason != "" {
			t.Fatal(reason)
		}
	}

	// Every sheet comes back in English and is dropped.
	if wrote := b.StockLyricsRound(context.Background(), s, 2, nil); wrote != 0 {
		t.Fatalf("wrote %d sheets, want none", wrote)
	}
	if have, _ := b.premises.status(src.key()); have != 2 {
		t.Fatalf("pool holds %d premises after two dropped sheets, want both back", have)
	}
	if pr, _ := b.premises.take(src.key()); pr.Summary != list[0].Summary && pr.Summary != list[1].Summary {
		t.Fatalf("an unknown premise came back: %+v", pr)
	}
}

// A premise whose sheet was never written is the next one handed out.
// One whose sheet was written and dropped waits behind the premises
// not yet tried, and is not kept when a second sheet written from it
// is dropped too.
func TestADroppedPremiseGoesToTheBackAndIsSetAsideTheSecondTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "premises.json")
	st := newPremiseStore(nil)
	st.open(path)
	list, _ := parsePremises(premiseBatchJSON(1, 2, 3))
	for _, pr := range list {
		if reason := st.accept(nuMetal, pr); reason != "" {
			t.Fatal(reason)
		}
	}
	key := nuMetal.key()
	first, _ := st.take(key)
	// The call failed: nothing says the premise had a part in it.
	st.giveBack(key, first)
	if again, _ := st.take(key); again.Text != first.Text {
		t.Fatalf("after a failed write the next premise is %q, want the one given back", again.Summary)
	}
	// The sheet was dropped: the premise waits behind the others.
	if !st.dropped(key, first) {
		t.Fatal("a premise was thrown away at its first dropped sheet")
	}
	for i, want := range []string{list[1].Text, list[2].Text} {
		if next, _ := st.take(key); next.Text != want {
			t.Fatalf("take %d after a drop handed out %q", i+1, next.Summary)
		}
	}
	// The count of its drops survives a restart with it.
	again := newPremiseStore(nil)
	again.open(path)
	back, ok := again.take(key)
	if !ok || back.Text != first.Text || back.Drops != 1 {
		t.Fatalf("the dropped premise came back as %+v", back)
	}
	if again.dropped(key, back) {
		t.Fatal("a premise is kept after its second dropped sheet")
	}
	if have, _ := again.status(key); have != 0 {
		t.Fatalf("pool holds %d premises, want none", have)
	}
	// A stand-in facet belongs to no pool.
	if !again.dropped(key, Premise{Text: "inner fire", facet: true}) {
		t.Fatal("a facet was reported as set aside")
	}
	if have, _ := again.status(key); have != 0 {
		t.Fatal("a facet was put in the pool")
	}
}

// One premise that sets the writer looping does not hold the pool: the
// premises behind it are written from, the writer is not rested over
// it, and its second dropped sheet is its last.
func TestALoopingPremiseDoesNotHoldThePool(t *testing.T) {
	good := "[Verse]\nSteel in the water\n\n[Chorus]\nWe hold the line tonight"
	bad := testPremiseText(1)
	f := &langFake{names: []string{`{"title":"Levee","subtitle":"rock"}`}, sheetFor: func(user string) string {
		if strings.Contains(user, bad) {
			return loopedSheet
		}
		return good
	}}
	logs := &logSink{}
	b := langBuilder(t, f, logs)
	s := wordsmithSession()
	s.LyricsTheme = "the flood, the levee"
	r := Render(s)
	src := b.premiseSource(s, r)
	list, _ := parsePremises(premiseBatchJSON(1, 2, 3))
	for _, pr := range list {
		if reason := b.premises.accept(src, pr); reason != "" {
			t.Fatal(reason)
		}
	}
	shelfKey := b.lyricsKey(b.generatorFor(s), s, r)
	shelf := func() []string {
		b.mu.Lock()
		defer b.mu.Unlock()
		var out []string
		for _, st := range b.lyrReady[shelfKey] {
			out = append(out, st.Premise)
		}
		return out
	}

	// The first sheet is dropped; the round goes on to the other two.
	if wrote := b.StockLyricsRound(context.Background(), s, 3, nil); wrote != 2 {
		t.Fatalf("wrote %d sheets, want the 2 whose premises do not loop", wrote)
	}
	if got := shelf(); len(got) != 2 || got[0] != list[1].Text || got[1] != list[2].Text {
		t.Fatalf("sheets were written from %q", got)
	}
	if !b.helperUsable() {
		t.Fatal("the writer is resting over one premise")
	}
	if len(logs.events("premise_set_aside")) != 0 {
		t.Fatal("a premise was set aside at its first dropped sheet")
	}
	// The round after finds only that premise: its second sheet is
	// dropped, and the premise with it.
	if wrote := b.StockLyricsRound(context.Background(), s, 3, nil); wrote != 0 {
		t.Fatalf("wrote %d sheets from the looping premise", wrote)
	}
	aside := logs.events("premise_set_aside")
	if len(aside) != 1 || aside[0]["summary"] != list[0].Summary || aside[0]["dropped_sheets"] != float64(premiseMaxDrops) {
		t.Fatalf("premise_set_aside = %v", aside)
	}
	if have, _ := b.premises.status(src.key()); have != 0 {
		t.Fatalf("pool holds %d premises, want none", have)
	}
	// With it gone the next song is written, from the theme's own words.
	if wrote := b.StockLyricsRound(context.Background(), s, 3, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets once the looping premise was gone", wrote)
	}
	if got := shelf(); len(got) != 3 || got[2] != "the flood" {
		t.Fatalf("the shelf holds sheets written from %q", got)
	}
	if n := len(logs.events("lyrics_repeats_dropped")); n != 2 {
		t.Fatalf("%d sheets dropped, want 2", n)
	}
}

// A sheet that was never written - the call failed, or came back with
// nothing - gives its premise back, and the next sheet is written from
// it.
func TestAFailedWriteReturnsItsPremise(t *testing.T) {
	for name, f := range map[string]*fakeOllama{
		"a failed call":  {failFills: true},
		"an empty sheet": {reply: ""},
	} {
		srv := f.server(t)
		b := probedBuilder(t, srv)
		s := wordsmithSession()
		s.LyricsTheme = nuMetal.Theme
		src := b.premiseSource(s, Render(s))
		list, _ := parsePremises(premiseBatchJSON(1, 2))
		for _, pr := range list {
			if reason := b.premises.accept(src, pr); reason != "" {
				t.Fatal(reason)
			}
		}
		if wrote := b.StockLyricsRound(context.Background(), s, 2, nil); wrote != 0 {
			t.Fatalf("%s: wrote %d sheets", name, wrote)
		}
		if n := len(f.order()); n == 0 {
			t.Fatalf("%s: the writer was never asked", name)
		}
		if have, _ := b.premises.status(src.key()); have != 2 {
			t.Fatalf("%s: pool holds %d premises, want both", name, have)
		}
		if next, _ := b.premises.take(src.key()); next.Text != list[0].Text || next.Drops != 0 {
			t.Fatalf("%s: the next premise is %+v, want the one whose sheet was not written", name, next)
		}
		srv.Close()
	}
}

// A round of one sheet is the song the listener is waiting for. An
// empty pool does not hold it for the angles and a full batch: it asks
// for a few premises, once, and the round after does the rest.
func TestTheOpenerIsNotHeldForAFullBatchOfPremises(t *testing.T) {
	f := &fakeOllama{
		reply:  "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		angles: anglesJSON(premiseAnglesPerCall),
		premises: func(n int) string {
			if n == 1 {
				return premiseBatchJSON(100, 101, 102)
			}
			return premiseBatchJSON(n*100, n*100+1, n*100+2, n*100+3, n*100+4, n*100+5, n*100+6, n*100+7)
		},
	}
	srv := f.server(t)
	defer srv.Close()
	b := probedBuilder(t, srv)
	s := wordsmithSession()
	s.LyricsTheme = nuMetal.Theme
	r := Render(s)
	src := b.premiseSource(s, r)

	if wrote := b.StockLyricsRound(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets, want the opener", wrote)
	}
	order := f.order()
	if len(order) < 2 || order[0] != "premises" || order[1] != "fill" || slices.Contains(order, "angles") {
		t.Fatalf("the opener's calls were %v, want one premise call and then the sheet", order)
	}
	f.premiseMu.Lock()
	ask := f.premiseAsks[0]
	f.premiseMu.Unlock()
	if !strings.Contains(ask, fmt.Sprintf("Write %d new premises.", premiseBatchOpener)) || strings.Contains(ask, "Start each premise from") {
		t.Fatalf("the opener's premise request:\n%s", ask)
	}
	if !strings.Contains(f.asked(0), testPremiseText(100)) {
		t.Fatalf("the opener was not written from its premise:\n%s", f.asked(0))
	}
	if have, _ := b.premises.status(src.key()); have != premiseBatchOpener-1 {
		t.Fatalf("pool holds %d premises after the opener", have)
	}
	// The round that follows fills the pool the usual way: angles, and
	// a full batch.
	before := len(order)
	if wrote := b.StockLyricsRound(context.Background(), s, 6, nil); wrote != 5 {
		t.Fatalf("the round after the opener wrote %d sheets, want 5", wrote)
	}
	if order = f.order(); order[before] != "angles" || order[before+1] != "premises" {
		t.Fatalf("the round after the opener began with %v", order[before:before+2])
	}
	f.premiseMu.Lock()
	ask = f.premiseAsks[1]
	f.premiseMu.Unlock()
	if !strings.Contains(ask, fmt.Sprintf("Write %d new premises.", premiseBatch)) {
		t.Fatalf("the full refill's request:\n%s", ask)
	}
}

// A helper too slow to write the opener's premises inside its budget
// does not hold the opener: the song is written from the theme's first
// facet, and the pool is not rested, so the next round fills it.
func TestASlowHelperDoesNotHoldTheOpener(t *testing.T) {
	budget := premiseOpenerBudget
	premiseOpenerBudget = 40 * time.Millisecond
	t.Cleanup(func() { premiseOpenerBudget = budget })
	f := &fakeOllama{
		reply:  "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		angles: anglesJSON(premiseAnglesPerCall),
		premises: func(n int) string {
			if n == 1 {
				time.Sleep(400 * time.Millisecond)
			}
			return premiseBatchJSON(n*100, n*100+1, n*100+2, n*100+3, n*100+4, n*100+5, n*100+6, n*100+7)
		},
	}
	srv := f.server(t)
	defer srv.Close()
	b := probedBuilder(t, srv)
	s := wordsmithSession()
	s.LyricsTheme = "inner fire, defiance"
	r := Render(s)
	src := b.premiseSource(s, r)

	start := time.Now()
	if wrote := b.StockLyricsRound(context.Background(), s, 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets, want the opener", wrote)
	}
	if took := time.Since(start); took > 350*time.Millisecond {
		t.Fatalf("the opener waited %s for premises past its budget", took)
	}
	if n := f.premiseCalls.Load(); n != 1 {
		t.Fatalf("%d premise calls for the opener, want 1", n)
	}
	if !strings.Contains(f.asked(0), "Lyrics theme: inner fire") {
		t.Fatalf("the opener was not written from the theme's first facet:\n%s", f.asked(0))
	}
	if _, resting := b.premises.status(src.key()); resting {
		t.Fatal("the pool is resting because the opener ran out of time")
	}
	if wrote := b.StockLyricsRound(context.Background(), s, 4, nil); wrote != 3 {
		t.Fatalf("the round after wrote %d sheets, want 3", wrote)
	}
	if !strings.Contains(f.asked(2), testPremiseText(200)) {
		t.Fatalf("the round after the opener was not written from fresh premises:\n%s", f.asked(2))
	}
}

// The genres a premise must not name are the session's own: its genre
// list, and the first tag of the prompt it was started from.
func TestThePremisesOfASessionDoNotNameItsGenre(t *testing.T) {
	for name, set := range map[string]func(s *session.Session){
		"the prompt's first tag": func(s *session.Session) { s.BasePrompt = "synthwave, neon, night drive" },
		"the genre list": func(s *session.Session) {
			s.BasePrompt = "neon and a night drive, slow and warm and wide"
			s.Spec = &session.PromptSpec{Genre: []string{"synthwave"}}
		},
	} {
		named := testPremise(5)
		named["mood"] += " A synthwave hum fills the hall."
		f := &fakeOllama{
			reply:    "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
			angles:   anglesJSON(premiseAnglesPerCall),
			premises: func(n int) string { return premiseReply(named, testPremise(n*100+1), testPremise(n*100+2)) },
		}
		srv := f.server(t)
		logs := &logSink{}
		b := NewBuilder(NewOllama(srv.URL, "", 0), sinkLogger(logs))
		b.ProbeAsync(context.Background())
		awaitUsable(t, b)
		s := wordsmithSession()
		s.LyricsTheme = "late nights"
		set(s)

		if wrote := b.StockLyrics(context.Background(), s, 2, nil); wrote != 2 {
			t.Fatalf("%s: wrote %d sheets", name, wrote)
		}
		stocked := logs.events("premises_stocked")
		if len(stocked) != 1 || stocked[0]["count"] != float64(2) || stocked[0]["rejected"] != float64(1) {
			t.Fatalf("%s: premises_stocked = %v, want the premise that names the genre rejected", name, stocked)
		}
		for i := 0; i < 2; i++ {
			if ask := f.asked(i * 2); strings.Contains(ask, "synthwave hum") || !strings.Contains(ask, testPremiseText(101+i)) {
				t.Fatalf("%s: sheet %d was asked for with:\n%s", name, i+1, ask)
			}
		}
		srv.Close()
	}
}

// Beside the music engine the writer runs on the processor, where a
// full batch takes minutes: the batch is the small one.
func TestPremiseBatchIsSmallerBesideTheEngine(t *testing.T) {
	f := &fakeOllama{
		angles:   anglesJSON(premiseAnglesPerCall),
		premises: func(n int) string { return premiseBatchJSON(n*100, n*100+1, n*100+2, n*100+3) },
	}
	srv := f.server(t)
	defer srv.Close()
	b := probedBuilder(t, srv)
	b.SetEngineBusy(true)
	defer b.SetEngineBusy(false)
	b.stockPremises(context.Background(), nuMetal, 2, nil)
	f.premiseMu.Lock()
	defer f.premiseMu.Unlock()
	if len(f.premiseAsks) != 1 || !strings.Contains(f.premiseAsks[0], fmt.Sprintf("Write %d new premises.", premiseBatchCrowded)) {
		t.Fatalf("premise requests beside the engine: %q", f.premiseAsks)
	}
}

// The unused angles kept for a theme are capped.
func TestStoredAnglesAreCapped(t *testing.T) {
	st := newPremiseStore(nil)
	var fresh []string
	for i := 0; i < premiseAnglesMax+20; i++ {
		fresh = append(fresh, fmt.Sprintf("the night lighthouse %d went dark", i))
	}
	st.addAngles(nuMetal.key(), fresh)
	if n := st.angleCount(nuMetal.key()); n != premiseAnglesMax {
		t.Fatalf("%d angles kept, want the cap of %d", n, premiseAnglesMax)
	}
}

// A round's premises are written before its first sheet, not one call
// at a time between the sheets.
func TestARoundsPremisesAreWrittenAheadOfItsSheets(t *testing.T) {
	f := &fakeOllama{
		reply:  "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		angles: anglesJSON(premiseAnglesPerCall),
		premises: func(n int) string {
			return premiseBatchJSON(n*100, n*100+1, n*100+2, n*100+3, n*100+4, n*100+5, n*100+6, n*100+7)
		},
	}
	srv := f.server(t)
	defer srv.Close()
	b := probedBuilder(t, srv)
	s := wordsmithSession()
	s.LyricsTheme = nuMetal.Theme
	if wrote := b.StockLyricsRound(context.Background(), s, 10, nil); wrote != 10 {
		t.Fatalf("wrote %d sheets, want 10", wrote)
	}
	order := f.order()
	ahead := 0
	for _, kind := range order[:slices.Index(order, "fill")] {
		if kind == "premises" {
			ahead++
		}
	}
	if ahead != 2 || f.premiseCalls.Load() != 2 {
		t.Fatalf("%d of %d premise calls came before the first sheet, want both of 2: %v",
			ahead, f.premiseCalls.Load(), order[:min(len(order), 6)])
	}
}

// A builder that runs beside the one the premise file belongs to reads
// what was written, to take other angles, and no more: it takes none
// of the file's premises and never writes to it.
func TestASecondBuilderLeavesThePremiseFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "premises.json")
	radio := newPremiseStore(nil)
	radio.open(path)
	m := &premiseLLM{}
	radio.stock(context.Background(), m.llm(), nuMetal, 12, premiseBatch, nil)
	key := nuMetal.key()
	if have, _ := radio.status(key); have != 2*premiseBatch {
		t.Fatalf("the radio's pool holds %d premises", have)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	export := newPremiseStore(nil)
	export.read(path)
	if have, _ := export.status(key); have != 0 {
		t.Fatalf("the export sees %d of the radio's unused premises as its own", have)
	}
	// It writes its own, told what the radio's were.
	em := &premiseLLM{reply: func(n int) string { return premiseBatchJSON(900, 901, 902, 903, 904, 905, 906, 907) }}
	export.stock(context.Background(), em.llm(), nuMetal, 3, premiseBatch, nil)
	if em.calls != 1 || !strings.Contains(em.asks[0], "- "+testPremise(100)["summary"]) {
		t.Fatalf("the export's premise request was not told the radio's premises:\n%s", strings.Join(em.asks, "\n"))
	}
	mine := map[string]bool{}
	for i := 0; i < 3; i++ {
		pr, ok := export.take(key)
		if !ok {
			t.Fatalf("the export has no premise for song %d", i+1)
		}
		mine[pr.Text] = true
	}
	for i := 0; i < 2*premiseBatch; i++ {
		if pr, ok := radio.take(key); !ok || mine[pr.Text] {
			t.Fatalf("radio premise %d (%q) was also the export's", i+1, pr.Summary)
		}
	}
	// The radio stops, and the export goes on to its last song: what a
	// restart finds is what the radio left, nothing the export wrote.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	export.take(key)
	export.giveBack(key, Premise{Summary: "A stray", Text: testPremiseText(7)})
	export.stock(context.Background(), em.llm(), nuMetal, 20, premiseBatch, nil)
	if now, _ := os.ReadFile(path); string(now) != string(after) || string(after) == string(before) {
		t.Fatal("the export wrote to the radio's premise file")
	}
	restarted := newPremiseStore(nil)
	restarted.open(path)
	if have, _ := restarted.status(key); have != 0 {
		t.Fatalf("a restart finds %d premises the radio already used", have)
	}
}
