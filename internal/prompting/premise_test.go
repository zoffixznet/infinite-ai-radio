package prompting

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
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
// a summary and four parts of a dozen words each.
func testPremise(seed int) map[string]string {
	return map[string]string{
		"summary": "A " + madeUpWords(seed*10, 5),
		"person":  madeUpWords(seed*10+1, 12),
		"place":   madeUpWords(seed*10+2, 12) + ".",
		"trouble": madeUpWords(seed*10+3, 12),
		"turn":    madeUpWords(seed*10+4, 12) + "!",
	}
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

// situationsJSON is a reply holding n starting points.
func situationsJSON(n int) string {
	var list []string
	for i := 0; i < n; i++ {
		list = append(list, fmt.Sprintf("a keeper of lighthouse %d on a rock", i))
	}
	raw, _ := json.Marshal(map[string]any{"situations": list})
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
		if system == premiseSeedSystem {
			m.seedCalls++
			return situationsJSON(premiseSeedsPerCall), nil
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
	// One seed call covers both batches: 24 situations, dealt 8 and 8.
	if m.seedCalls != 1 {
		t.Fatalf("%d seed calls, want 1", m.seedCalls)
	}
	first, second := m.asks[0], m.asks[1]
	if strings.Contains(first, "Already written") {
		t.Errorf("the first call was given premises to avoid before any existed:\n%s", first)
	}
	if !strings.Contains(second, "Already written - do not repeat") ||
		!strings.Contains(second, "- "+testPremise(100)["summary"]) {
		t.Errorf("the second call was not told what the first wrote:\n%s", second)
	}
	for _, want := range []string{
		"Theme (the feeling underneath, never named): inner fire, defiance",
		"Music: nu-metal, aggressive, heavy groove",
		"Write 8 new premises.",
		"1. a keeper of lighthouse",
		"8. a keeper of lighthouse",
		"hard music gets hard stakes, gentle music gets quiet moments",
		"Do not copy the theme's words (inner, fire, defiance, breaking, chains, proving, wrong)",
	} {
		if !strings.Contains(first, want) {
			t.Errorf("the premise request lacks %q:\n%s", want, first)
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
	// A premise is the four parts joined, each ending in a full stop.
	pr, ok := st.take(nuMetal.key())
	if !ok || pr.Summary != testPremise(100)["summary"] {
		t.Fatalf("first premise = %+v", pr)
	}
	want := testPremise(100)
	if joined := want["person"] + ". " + want["place"] + " " + want["trouble"] + ". " + want["turn"]; pr.Text != joined {
		t.Fatalf("premise text = %q\nwant %q", pr.Text, joined)
	}
}

// Code throws away a premise that repeats one already written, that
// restates the theme in the theme's own words, that is too short or
// too long, that is missing a part, or that is about making music.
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
		{"a missing part", with(func(p map[string]string) { p["turn"] = " " }), "incomplete"},
		{"too short", with(func(p map[string]string) { p["place"], p["trouble"], p["turn"] = "here", "now", "gone" }), "wrong length"},
		{"too long", with(func(p map[string]string) { p["turn"] = madeUpWords(77, 120) }), "wrong length"},
		{"the theme restated", with(func(p map[string]string) { p["trouble"] += " the chains hold and the fire dies" }), "restates the theme"},
		{"making music", with(func(p map[string]string) { p["place"] += " his band tunes a guitar" }), "is about music"},
		{"singing", with(func(p map[string]string) { p["turn"] = "She sings her songs to the " + p["turn"] }), "is about music"},
		{"the genre named", with(func(p map[string]string) { p["place"] += " a nu-metal hum fills the hall" }), "names the genre"},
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
	// One theme word is not the theme restated, and an everyday word
	// that happens to be a genre is not the genre named.
	st := newPremiseStore(nil)
	one := with(func(p map[string]string) { p["trouble"] += " a fire in the house by the country road" })
	list, _ := parsePremises(premiseReply(one))
	if reason := st.accept(premiseSource{Theme: nuMetal.Theme, Genres: []string{"country", "house"}}, list[0]); reason != "" {
		t.Errorf("a premise with one theme word was rejected: %s", reason)
	}
}

// A model whose every premise is rejected is asked a bounded number of
// times, and then left alone for a while: the songs go on without.
func TestPremiseRefillIsBounded(t *testing.T) {
	st := newPremiseStore(nil)
	m := &premiseLLM{reply: func(int) string {
		// Every premise copies the theme.
		p := testPremise(3)
		p["trouble"] += " breaking chains with inner fire"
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
	if !strings.Contains(ask, "There is no theme: draw the feeling from the music's mood alone.") ||
		strings.Contains(ask, "Do not copy the theme's words") || strings.Contains(ask, "Start each premise from") {
		t.Errorf("themeless request:\n%s", ask)
	}
	if seed := premiseSeedPrompt(src); !strings.Contains(seed, "would feel the mood of this music") {
		t.Errorf("themeless seed request: %s", seed)
	}
	if seed := premiseSeedPrompt(nuMetal); !strings.Contains(seed, "List 24 different situations in which a person would feel the feeling of this theme: inner fire") {
		t.Errorf("themed seed request: %s", seed)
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
	if n := again.situationCount(nuMetal.key()); n != premiseSeedsPerCall-premiseBatch {
		t.Fatalf("restarted pool holds %d situations, want the %d not yet used", n, premiseSeedsPerCall-premiseBatch)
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
		reply:      "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		situations: situationsJSON(premiseSeedsPerCall),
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
	if !seen[testPremise(100)["person"]+". "+testPremise(100)["place"]+" "+testPremise(100)["trouble"]+". "+testPremise(100)["turn"]] {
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
		reply:      "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		situations: situationsJSON(premiseSeedsPerCall),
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
		reply:      "[Verse]\nsteel in the water\n\n[Chorus]\nhold the line",
		situations: situationsJSON(premiseSeedsPerCall),
		premises:   func(n int) string { return premiseBatchJSON(n*100, n*100+1) },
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
