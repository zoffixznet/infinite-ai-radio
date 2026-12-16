package prompting

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"iar/internal/prosody"
)

// scribeFake plays an obedient model: it reads the rules out of the
// request and follows them, rhyming the pairs it is told to rhyme each
// on a sound of its own. Driving Scribe with it proves the prompts and
// the validators agree about what a good section is.
type scribeFake struct {
	briefErr   bool
	briefCalls int
	writeCalls int
	requests   []string
	freeEnds   []string
	prefixAt   int
	pairAt     int
}

// fakeRhymes are the pairs the fake rhymes with, each on its own vowel
// sound and none on the sound of its hook ("mall").
var fakeRhymes = [][2]string{
	{"train", "rain"}, {"road", "load"}, {"town", "down"}, {"hill", "still"},
	{"street", "feet"}, {"night", "fight"}, {"sun", "run"}, {"bed", "head"}, {"moon", "tune"},
}

func newScribeFake() *scribeFake {
	return &scribeFake{freeEnds: []string{
		"paper", "morning", "corner", "window", "table", "coffee",
		"pocket", "summer", "winter", "garden", "market", "shoulder",
		"butter", "copper", "dinner", "ladder", "mirror", "carpet",
		"jacket", "kitchen", "engine", "hammer", "harbor", "meadow",
	}}
}

func (f *scribeFake) nextFree() string {
	w := f.freeEnds[0]
	f.freeEnds = append(f.freeEnds[1:], w+"x")
	return w
}

// nextPrefix generates a distinct 4-word line opener each call (mixed
// radix over subject x verb x preposition), so the near-copy validator
// stays happy the way a real writer varying phrasing would.
func (f *scribeFake) nextPrefix() string {
	subjects := []string{"We", "They", "You"}
	verbs := []string{"walk", "ride", "wait", "stand", "lean", "look", "stop", "sit", "run", "turn"}
	preps := []string{"beside", "behind", "below", "around", "before", "against"}
	i := f.prefixAt
	f.prefixAt++
	return subjects[i%3] + " " + verbs[(i/3)%10] + " " + preps[(i/30)%6] + " the"
}

var (
	linesRe   = regexp.MustCompile(`exactly (\d+) lines`)
	fixedRe   = regexp.MustCompile(`line 1 must be exactly: (.+)`)
	partnerRe = regexp.MustCompile(`line (\d+) must rhyme with line (\d+)`)
	bareRe    = regexp.MustCompile(`lines (\d+) and (\d+) must rhyme with each other`)
	mentionRe = regexp.MustCompile(`mention at least one of: (.+)`)
)

func (f *scribeFake) Chat(_ context.Context, system, user string) (string, error) {
	return f.ChatWith(context.Background(), system, user, ChatOpts{})
}

func (f *scribeFake) ChatJSON(_ context.Context, system, user string, schema any) (string, error) {
	return f.ChatWith(context.Background(), system, user, ChatOpts{Format: schema})
}

func (f *scribeFake) ChatWith(_ context.Context, system, user string, opts ChatOpts) (string, error) {
	f.requests = append(f.requests, user)
	if opts.Format != nil {
		f.briefCalls++
		if f.briefErr {
			return "", fmt.Errorf("brief boom")
		}
		b := scribeBrief{
			Title:   "Mall Day",
			Hook:    "We are shopping at the mall",
			Setting: "a busy shopping mall",
			Story:   "verse one arrives at the mall, verse two heads home with bags",
			Verses:  2,
			Bridge:  true,
			Nouns:   []string{"mall", "bags", "stores", "shoes", "coffee", "doors"},
			Verbs:   []string{"shop", "walk", "laugh", "buy"},
			Images:  []string{"bright lights down the hall"},
			Moods:   []string{"happy", "light"},
		}
		out, _ := json.Marshal(b)
		return string(out), nil
	}
	f.writeCalls++
	n := 4
	if m := linesRe.FindStringSubmatch(user); m != nil {
		fmt.Sscanf(m[1], "%d", &n)
	}
	lines := make([]string, n)
	used := map[int]bool{}
	if m := fixedRe.FindStringSubmatch(user); m != nil {
		lines[0] = strings.TrimSpace(m[1])
		used[0] = true
	}
	mention := ""
	if m := mentionRe.FindStringSubmatch(user); m != nil {
		mention = strings.TrimSpace(strings.Split(m[1], ",")[0])
	}
	takeMention := func() string {
		if mention == "" {
			return ""
		}
		w := mention
		mention = ""
		return w + " "
	}
	// The hook's partner ends on the dictionary's first rhyme for the
	// hook's last word.
	for _, m := range partnerRe.FindAllStringSubmatch(user, -1) {
		var idx, with int
		fmt.Sscanf(m[1], "%d", &idx)
		fmt.Sscanf(m[2], "%d", &with)
		w := "road"
		if c := prosody.FindRhymes(prosody.EndWord(lines[with-1]), nil).Candidates(1); len(c) > 0 {
			w = c[0]
		}
		lines[idx-1] = f.nextPrefix() + " " + takeMention() + w
		used[idx-1] = true
	}
	for _, m := range bareRe.FindAllStringSubmatch(user, -1) {
		var i, j int
		fmt.Sscanf(m[1], "%d", &i)
		fmt.Sscanf(m[2], "%d", &j)
		pair := fakeRhymes[f.pairAt%len(fakeRhymes)]
		f.pairAt++
		lines[i-1] = f.nextPrefix() + " " + takeMention() + pair[0]
		lines[j-1] = f.nextPrefix() + " " + pair[1]
		used[i-1], used[j-1] = true, true
	}
	for i := range lines {
		if used[i] {
			continue
		}
		if m := takeMention(); m != "" {
			lines[i] = f.nextPrefix() + " " + m + f.nextFree()
			continue
		}
		lines[i] = f.nextPrefix() + " " + f.nextFree()
	}
	return strings.Join(lines, "\n"), nil
}

func TestScribeFullPipeline(t *testing.T) {
	fake := newScribeFake()
	out, err := (&Scribe{}).Generate(context.Background(), fake, LyricsRequest{
		Style: "upbeat pop, bright, energetic",
		Theme: "going to the mall to do some shopping",
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	for _, tag := range []string{"[Intro]", "[Verse 1]", "[Chorus]", "[Verse 2]", "[Bridge]", "[Outro]"} {
		if !strings.Contains(out, tag) {
			t.Errorf("missing %s in:\n%s", tag, out)
		}
	}
	if n := strings.Count(out, "[Chorus]"); n != 2 {
		t.Errorf("chorus tag count = %d", n)
	}
	if n := strings.Count(out, "We are shopping at the mall"); n < 2 {
		t.Errorf("hook must be stamped into every chorus, found %d:\n%s", n, out)
	}
	// The chorus repeats are verbatim.
	blocks := sectionBodies(out)
	if len(blocks["[Chorus]"]) != 2 || blocks["[Chorus]"][0] != blocks["[Chorus]"][1] {
		t.Errorf("chorus repeats differ:\n%s", out)
	}
	// Assembled sung lines are clean and pass the song check.
	sung := sungLines(out)
	if len(sung) < 14 {
		t.Errorf("only %d sung lines:\n%s", len(sung), out)
	}
	for _, l := range sung {
		if l[0] >= 'a' && l[0] <= 'z' {
			t.Errorf("line not capitalized: %q", l)
		}
		if strings.HasSuffix(l, ".") {
			t.Errorf("trailing period kept: %q", l)
		}
	}
	if probs := checkSong(sung); len(probs) != 0 {
		t.Errorf("song check: %v\n%s", probs, out)
	}
	if fake.briefCalls != 1 {
		t.Errorf("brief calls = %d", fake.briefCalls)
	}
	// Unique sections for the planned two-verse-with-bridge form:
	// chorus, V1, V2, bridge = 4 writes when every first attempt
	// passes.
	if fake.writeCalls > 8 {
		t.Errorf("too many write calls: %d", fake.writeCalls)
	}
}

func TestScribeFallsBackWithoutBrief(t *testing.T) {
	fake := newScribeFake()
	fake.briefErr = true
	out, err := (&Scribe{}).Generate(context.Background(), fake, LyricsRequest{
		Style: "lofi chill",
		Theme: "walking home in the rain at night",
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if !strings.Contains(out, "[Chorus]") || !strings.Contains(out, "[Verse 1]") {
		t.Fatalf("fallback lost structure:\n%s", out)
	}
	if fake.briefCalls != 2 {
		t.Errorf("brief should be retried once, calls = %d", fake.briefCalls)
	}
}

// A thinking model can spend its whole num_predict budget reasoning
// and answer with nothing at all. When that happens the plan must
// still land - a song that falls back to the standard shape loses the
// verse count and bridge its story asked for, and comes out short.
func TestScribeBriefSurvivesAThinkingModelThatAnswersNothing(t *testing.T) {
	var thinkFlags []bool
	brief := scribeBrief{
		Title: "Mall Day", Hook: "We are shopping at the mall",
		Setting: "a busy shopping mall",
		Story:   "verse one arrives, verse two heads home, verse three unpacks",
		Verses:  3, Bridge: true,
		Nouns:  []string{"mall", "bags", "stores", "shoes", "coffee", "doors"},
		Verbs:  []string{"shop", "walk", "laugh", "buy"},
		Images: []string{"bright lights down the hall"},
		Moods:  []string{"happy", "light"},
	}
	encoded, _ := json.Marshal(brief)
	llm := &fakeLLM{chatWith: func(system, user string, opts ChatOpts) (string, error) {
		if opts.Format == nil {
			return "[Verse 1]\nwe walk the hall", nil
		}
		think := opts.Think != nil && *opts.Think
		thinkFlags = append(thinkFlags, think)
		if think {
			// Exactly what a thinking model does when its budget goes
			// entirely to the thinking channel.
			return "", fmt.Errorf("ollama: empty reply")
		}
		return string(encoded), nil
	}}

	got := (&Scribe{}).brief(context.Background(), llm, LyricsRequest{
		Style: "pop-punk", Theme: "summer nights with friends",
	})
	if got.Title != "Mall Day" || got.Verses != 3 || !got.Bridge {
		t.Fatalf("the plan did not land: %+v", got)
	}
	if len(thinkFlags) != 2 || !thinkFlags[0] || thinkFlags[1] {
		t.Fatalf("attempts asked for thinking %v; want [true false]", thinkFlags)
	}
}

// A first attempt that runs long must not leave the retry with an
// expired context: both attempts then fail at once ("context deadline
// exceeded" twice in the same second) and the song loses its plan.
func TestScribeBriefKeepsBudgetForTheRetry(t *testing.T) {
	var deadlines []time.Duration
	llm := &fakeLLM{chatWith: func(system, user string, opts ChatOpts) (string, error) {
		return "[Verse 1]\nwe walk the hall", nil
	}}
	llm.chatWithCtx = func(ctx context.Context, opts ChatOpts) (string, error) {
		if opts.Format == nil {
			return "[Verse 1]\nwe walk the hall", nil
		}
		d, ok := ctx.Deadline()
		if !ok {
			t.Error("a planning attempt ran with no deadline of its own")
			return "", fmt.Errorf("no deadline")
		}
		deadlines = append(deadlines, time.Until(d).Round(time.Second))
		return "", fmt.Errorf("ollama: empty reply")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	(&Scribe{}).brief(ctx, llm, LyricsRequest{Style: "pop", Theme: "rain"})

	if len(deadlines) != 2 {
		t.Fatalf("attempt deadlines = %v, want two", deadlines)
	}
	// The first attempt may claim at most half, so the retry keeps a
	// usable window rather than inheriting an exhausted context.
	if deadlines[0] > 2*time.Minute+30*time.Second {
		t.Errorf("first attempt claimed %v of a 5m budget", deadlines[0])
	}
	if deadlines[1] < time.Minute {
		t.Errorf("retry was left only %v", deadlines[1])
	}
}

// The thinking attempt needs room to both reason and answer; the
// budget that only fits an answer is what starved it.
func TestScribeBriefGivesTheThinkingAttemptRoom(t *testing.T) {
	var predicts []int
	llm := &fakeLLM{chatWith: func(system, user string, opts ChatOpts) (string, error) {
		if opts.Format == nil {
			return "[Verse 1]\nwe walk the hall", nil
		}
		predicts = append(predicts, opts.NumPredict)
		return "", fmt.Errorf("ollama: empty reply")
	}}
	(&Scribe{}).brief(context.Background(), llm, LyricsRequest{Style: "pop", Theme: "rain"})
	if len(predicts) != 2 || predicts[0] <= 700 {
		t.Fatalf("thinking attempt budget = %v; the thinking attempt needs more than the answer alone", predicts)
	}
}

func TestScribeNonEnglishUsesSimplePath(t *testing.T) {
	var gotSystem string
	llm := &fakeLLM{chatWith: func(system, user string, opts ChatOpts) (string, error) {
		gotSystem = system
		return "[Intro]\n\n[Verse 1]\nZeile eins\n\n[Outro]", nil
	}}
	out, err := (&Scribe{}).Generate(context.Background(), llm, LyricsRequest{
		Style: "schlager", Theme: "der Sommer", Language: "de",
	})
	if err != nil || !strings.Contains(out, "[Verse 1]") {
		t.Fatalf("simple path: %v %q", err, out)
	}
	if !strings.Contains(gotSystem, "German") {
		t.Errorf("language missing from system prompt: %q", gotSystem)
	}
}

// A language the engine has no tag for still reaches the writer by
// name: the words get written in it and the engine sings them untagged.
func TestScribeUntaggedLanguageReachesTheWriter(t *testing.T) {
	var gotSystem string
	llm := &fakeLLM{chatWith: func(system, user string, opts ChatOpts) (string, error) {
		gotSystem = system
		return "[Intro]\n\n[Verse 1]\nUsa ka linya\n\n[Outro]", nil
	}}
	_, err := (&Scribe{}).Generate(context.Background(), llm, LyricsRequest{
		Style: "island pop", LanguageName: "Bisaya (Cebuano)",
	})
	if err != nil {
		t.Fatalf("simple path: %v", err)
	}
	if !strings.Contains(gotSystem, "Bisaya (Cebuano)") {
		t.Errorf("language missing from system prompt: %q", gotSystem)
	}
}

func TestScribeFormFromPlan(t *testing.T) {
	cases := []struct {
		verses   int
		bridge   bool
		sections int
		sung     int
		choruses int
	}{
		{1, false, 3, 12, 2}, // closing chorus stamped to land twice
		{1, true, 4, 14, 2},
		{2, false, 4, 16, 2},
		{2, true, 5, 18, 2},
		{3, false, 6, 24, 3},
		{3, true, 7, 26, 3},
		{0, true, 5, 18, 2}, // nonsense plans fall back to two verses
		{9, false, 4, 16, 2},
	}
	for _, c := range cases {
		form := scribeFormFromPlan(c.verses, c.bridge)
		if len(form) != c.sections {
			t.Errorf("form(%d,%v) has %d sections, want %d", c.verses, c.bridge, len(form), c.sections)
		}
		sung, choruses := 0, 0
		for _, s := range form {
			sung += s.Lines
			if s.Kind == "chorus" {
				choruses++
			}
		}
		if sung != c.sung {
			t.Errorf("form(%d,%v) sings %d lines, want %d", c.verses, c.bridge, sung, c.sung)
		}
		if choruses != c.choruses {
			t.Errorf("form(%d,%v) has %d choruses, want %d", c.verses, c.bridge, choruses, c.choruses)
		}
		if last := form[len(form)-1]; last.Kind != "chorus" {
			t.Errorf("form(%d,%v) does not close on a chorus", c.verses, c.bridge)
		}
	}
}

// sectionBodies maps tag -> the joined body of each occurrence.
func sectionBodies(lyrics string) map[string][]string {
	out := map[string][]string{}
	var tag string
	var body []string
	flush := func() {
		if tag != "" && len(body) > 0 {
			out[tag] = append(out[tag], strings.Join(body, "\n"))
		}
		body = nil
	}
	for _, line := range strings.Split(lyrics, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			flush()
			tag = line
			continue
		}
		if line != "" {
			body = append(body, line)
		}
	}
	flush()
	return out
}

// sungLines lists all non-tag, non-empty lines.
func sungLines(lyrics string) []string {
	var out []string
	for _, line := range strings.Split(lyrics, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "[") {
			out = append(out, line)
		}
	}
	return out
}

func TestCheckSectionRejectsMonoRhyme(t *testing.T) {
	spec := sectionSpec{kind: "verse", lines: 4, pairs: []rhymePair{{1, 3}}}
	res := checkSection([]string{
		"I went to read a book",
		"It was on a nook",
		"I put my coat there on a hook",
		"And gave that book a look",
	}, spec, map[string]bool{})
	if res.ok() {
		t.Fatal("book/nook/hook/look must be rejected")
	}
	found := false
	for _, h := range res.hard {
		if strings.Contains(h, "must not rhyme") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a mono-rhyme violation, got %v", res.hard)
	}
}

func TestCheckSectionRejectsGibberishAndLongLines(t *testing.T) {
	spec := sectionSpec{kind: "verse", lines: 2}
	res := checkSection([]string{
		"My name is Mandu",
		"This line has entirely too many syllables to ever be sung by anyone",
	}, spec, map[string]bool{})
	if res.ok() {
		t.Fatal("gibberish and overlong lines must be rejected")
	}
	joined := strings.Join(res.hard, " | ")
	if !strings.Contains(joined, "mandu") {
		t.Errorf("mandu not flagged: %s", joined)
	}
	if !strings.Contains(joined, "syllables") {
		t.Errorf("syllables not flagged: %s", joined)
	}
}

func TestCheckSectionRejectsBannedRhymesAndCliches(t *testing.T) {
	spec := sectionSpec{kind: "chorus", lines: 2, pairs: []rhymePair{{0, 1}}}
	res := checkSection([]string{
		"We dance into the night",
		"Everything will be light",
	}, spec, map[string]bool{})
	if res.ok() {
		t.Fatal("night/light must be rejected")
	}
	res = checkSection([]string{
		"The neon signs are humming",
		"A better day is coming",
	}, spec, map[string]bool{})
	if res.ok() {
		t.Fatal("neon must be rejected")
	}
	// Clichés match whole words and phrases, not parts of words.
	for line, want := range map[string]bool{
		"Embers glow along the floor":  true,
		"In the dance of empty floors": true,
		"The bed remembers my floor":   false,
		"A romance of empty floors":    false,
	} {
		res = checkSection([]string{line}, sectionSpec{kind: "bridge", lines: 1}, map[string]bool{})
		got := strings.Contains(strings.Join(res.hard, "\n"), "cliché")
		if got != want {
			t.Errorf("%q: cliché flagged %v, want %v (%q)", line, got, want, res.hard)
		}
	}
}

func TestCheckSectionEndWordDiscipline(t *testing.T) {
	spec := sectionSpec{kind: "verse", lines: 2}
	res := checkSection([]string{
		"We walk along the road",
		"We carry down the road",
	}, spec, map[string]bool{})
	if res.ok() {
		t.Fatal("repeated end word must be rejected")
	}
	res = checkSection([]string{
		"We walk along the road",
		"The morning sun is warm",
	}, spec, map[string]bool{"road": true})
	if res.ok() {
		t.Fatal("end word used elsewhere in the song must be rejected")
	}
}

func TestCheckSectionRequiresMentions(t *testing.T) {
	spec := sectionSpec{kind: "verse", lines: 2, mentions: []string{"mall", "shopping"}}
	res := checkSection([]string{
		"We are in California",
		"Singing all day long",
	}, spec, map[string]bool{})
	if res.ok() {
		t.Fatal("off-topic section must be rejected")
	}
	res = checkSection([]string{
		"We are at the shopping mall",
		"Singing all day long",
	}, spec, map[string]bool{})
	for _, h := range res.hard {
		if strings.Contains(h, "mention") {
			t.Fatalf("on-topic section flagged: %v", res.hard)
		}
	}
}

func TestParseSectionLines(t *testing.T) {
	raw := "Here are the lyrics:\n```\n1. First line here\n2) Second line here\n- Third line here\n[Chorus]\n\"Fourth line here\"\nextra line beyond\n```"
	got := parseSectionLines(raw, 4)
	want := []string{"First line here", "Second line here", "Third line here", "Fourth line here"}
	if len(got) != 4 {
		t.Fatalf("parsed %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q want %q", i, got[i], want[i])
		}
	}
}

func TestPolishLine(t *testing.T) {
	if got := polishLine("never let it go. "); got != "Never let it go" {
		t.Errorf("polishLine = %q", got)
	}
}

func TestCheckSong(t *testing.T) {
	if probs := checkSong([]string{"Same line", "Same line", "Same line"}); len(probs) == 0 {
		t.Error("triple repeat must be reported")
	}
	lines := make([]string, 17)
	for i := range lines {
		lines[i] = fmt.Sprintf("A different line number %d here", i)
	}
	if probs := checkSong(lines); len(probs) != 0 {
		t.Errorf("healthy song flagged: %v", probs)
	}
}

func TestScribeSectionsPassValidatorsFirstTime(t *testing.T) {
	// The obedient fake rhymes where it is told to; every section
	// should pass on the first attempt, so write calls == unique
	// sections.
	fake := newScribeFake()
	_, err := (&Scribe{}).Generate(context.Background(), fake, LyricsRequest{
		Style: "pop", Theme: "a good day in the sun",
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if fake.writeCalls != 4 {
		reqs := strings.Join(fake.requests, "\n=====\n")
		t.Errorf("write calls = %d (repairs happened); requests:\n%s", fake.writeCalls, reqs)
	}
}

func TestScribeAvoidHooksReachBrief(t *testing.T) {
	fake := newScribeFake()
	(&Scribe{}).Generate(context.Background(), fake, LyricsRequest{
		Style: "pop", Theme: "shopping",
		AvoidHooks: []string{"We are shopping at the mall"},
	})
	if len(fake.requests) == 0 || !strings.Contains(fake.requests[0], "do not reuse") {
		t.Error("avoid-hooks must reach the planning call")
	}
	_ = prosody.Known
}

// The engine sang "Dumdam dumdam dumdam" through the [Intro], [Bridge]
// and [Outro] of every track for a day. The filler check only knew a
// fixed list of vocables (oh, ooh, na, la, ...), and an invented
// syllable is not on any list - the tell is that the line is one token
// repeated, which reads the same in every language.
func TestChantLine(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"Dumdam dumdam dumdam", true},
		{"Dumdam dumdam dumdam dumdam", true},
		{"doo doo doo", true},
		{"oh oh oh yeah", true},
		{"la la la", true},
		// Two of a word is a hook, not filler.
		{"Run, run", false},
		{"go go", false},
		// Real lines, in the languages the radio actually sings in.
		{"Tumakbo ako, sumira sa mga kadena", false},
		{"I break the chains they welded shut", false},
		{"Ang apoy sa dibdib ko ay laging", false},
		{"", false},
		// A repeated word among others is ordinary emphasis.
		{"run run into the light", false},
	} {
		if got := chantLine(tc.line); got != tc.want {
			t.Errorf("chantLine(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

// Asking a model to think costs minutes of the card's time per song.
// When a model answers nothing every time it is asked to, the writer
// stops asking rather than paying that toll for every song of a batch.
func TestScribeStopsAskingAModelThatCannotThink(t *testing.T) {
	brief := scribeBrief{
		Title: "Mall Day", Hook: "We are shopping at the mall",
		Setting: "a busy shopping mall", Story: "verse one arrives, verse two leaves",
		Verses: 2, Bridge: true,
		Nouns:  []string{"mall", "bags", "stores", "shoes", "coffee", "doors"},
		Verbs:  []string{"shop", "walk", "laugh", "buy"},
		Images: []string{"bright lights down the hall"}, Moods: []string{"happy"},
	}
	encoded, _ := json.Marshal(brief)
	var asked []bool
	llm := &fakeLLM{chatWith: func(system, user string, opts ChatOpts) (string, error) {
		if opts.Format == nil {
			return "[Verse 1]\nwe walk the hall", nil
		}
		think := opts.Think != nil && *opts.Think
		asked = append(asked, think)
		if think {
			return "", fmt.Errorf("ollama: empty reply")
		}
		return string(encoded), nil
	}}

	s := &Scribe{}
	req := LyricsRequest{Style: "pop-punk", Theme: "summer nights"}
	for i := 0; i < 4; i++ {
		if got := s.brief(context.Background(), llm, req); got.Title != "Mall Day" {
			t.Fatalf("song %d got no plan: %+v", i+1, got)
		}
	}
	// The first two songs each pay for one fruitless thinking call;
	// after that the writer goes straight to the answer.
	thinking := 0
	for _, t := range asked {
		if t {
			thinking++
		}
	}
	if thinking != maxThinkingDuds {
		t.Fatalf("asked for thinking %d times across four songs; want %d", thinking, maxThinkingDuds)
	}
	// A fresh writer has learned nothing and tries thinking again.
	if (&Scribe{}).thinkingIsADud() {
		t.Fatal("a new writer started out refusing to think")
	}
}

// A pair that misses its rhyme is handed end words for the line the
// writer keeps: ordinary words - the menu for "way" once opened on
// "aaa, aba, ae" - none already spent in the song. A word with no real
// rhyme gets no menu, so no line is bent around one that only shares
// a vowel.
func TestAMissedRhymeIsOfferedOrdinaryWords(t *testing.T) {
	verse := func(second, fourth string) []string {
		return []string{
			"We walk beside the paper", "They ride behind the " + second,
			"You wait below the corner", "We stand around the " + fourth,
		}
	}
	spec := sectionSpec{kind: "verse", lines: 4, pairs: []rhymePair{{1, 3}}, fixed: map[int]string{}}
	problem := func(spec sectionSpec, lines []string, used map[string]bool) string {
		res := checkSection(lines, spec, used)
		for _, m := range res.hard {
			if strings.Contains(m, "must rhyme") {
				return m
			}
		}
		return ""
	}
	menuRe := regexp.MustCompile(`keep line (\d) and end line (\d) on a word that rhymes with "(\w+)" - (.+) - whichever makes sense there`)

	got := problem(spec, verse("way", "garden"), map[string]bool{"say": true})
	m := menuRe.FindStringSubmatch(got)
	if m == nil || m[1] != "2" || m[2] != "4" || m[3] != "way" {
		t.Fatalf("the missed rhyme was reported as %q", got)
	}
	offered := strings.Split(m[4], ", ")
	if len(offered) < minRhymeMenu {
		t.Fatalf("only %v offered", offered)
	}
	for _, w := range offered {
		if !prosody.RhymeWord(w) || !prosody.Rhymes("way", w) || w == "say" {
			t.Errorf("%q offered as an end word for way", w)
		}
	}
	// The first line has nothing to rhyme with: the second is kept.
	if m := menuRe.FindStringSubmatch(problem(spec, verse("window", "town"), nil)); m == nil || m[1] != "4" || m[2] != "2" || m[3] != "town" {
		t.Errorf("a pair whose first end word has no rhymes: %v", m)
	}
	// Neither has: the pair is asked to rhyme, and no menu is made up.
	if got := problem(spec, verse("window", "silence"), nil); got == "" || strings.Contains(got, "keep line") {
		t.Errorf("a pair with no rhymes to offer: %q", got)
	}
	// The hook is never the line to change.
	chorus := sectionSpec{kind: "chorus", lines: 4, pairs: []rhymePair{{0, 1}}, fixed: map[int]string{0: "We are shopping at the mall"}}
	lines := []string{"We are shopping at the mall", "They ride behind the garden", "You wait below the corner", "We stand around the window"}
	if m := menuRe.FindStringSubmatch(problem(chorus, lines, nil)); m == nil || m[1] != "1" || m[2] != "2" || m[3] != "mall" {
		t.Errorf("the hook's partner: %v", m)
	}
	// A sound an earlier section rhymed on is spent: a pair that rhymes
	// on it is sent back, and it is not offered again.
	spec.usedSounds = map[string]string{prosody.Nucleus("way"): "day/stay"}
	res := checkSection(verse("way", "play"), spec, nil)
	if len(res.hard) != 1 || !strings.Contains(res.hard[0], "rhyme on the sound an earlier section already rhymed on (day/stay)") {
		t.Errorf("a pair on a spent sound: %v", res.hard)
	}
	if m := menuRe.FindStringSubmatch(problem(spec, verse("way", "town"), nil)); m == nil || m[3] != "town" {
		t.Errorf("a missed rhyme whose first word is on a spent sound: %v", m)
	}
}

// Lines that must rhyme are first asked for in the writer's own words:
// no section is handed end words before it has written a line, since a
// line written towards a listed word is bent around it.
func TestSectionsRhymeInTheWritersOwnWordsFirst(t *testing.T) {
	fake := newScribeFake()
	if _, err := (&Scribe{}).Generate(context.Background(), fake, LyricsRequest{
		Style: "pop", Theme: "a good day in the sun",
	}); err != nil {
		t.Fatalf("generate: %v", err)
	}
	chorus, verses := 0, 0
	for _, ask := range fake.requests[1:] {
		for _, menu := range []string{"must end with one of", "end with a different word from", "that rhymes with"} {
			if strings.Contains(ask, menu) {
				t.Errorf("a first request names end words (%q):\n%s", menu, ask)
			}
		}
		switch {
		case strings.Contains(ask, "SECTION TO WRITE: Chorus"):
			chorus++
			for _, want := range []string{
				"line 2 must rhyme with line 1 (a near rhyme is fine)",
				"lines 3 and 4 must rhyme with each other (a near rhyme is fine)",
			} {
				if !strings.Contains(ask, want) {
					t.Errorf("the chorus request lacks %q:\n%s", want, ask)
				}
			}
		case strings.Contains(ask, "SECTION TO WRITE: Verse"):
			verses++
			if !strings.Contains(ask, "lines 2 and 4 must rhyme with each other (a near rhyme is fine)") ||
				!strings.Contains(ask, "lines 1 and 3 must not rhyme with anything") {
				t.Errorf("the verse request lost its rhyme scheme:\n%s", ask)
			}
		}
	}
	if chorus != 1 || verses != 2 {
		t.Fatalf("%d chorus and %d verse requests", chorus, verses)
	}
}

// writeVerse drives writeSection for one four-line verse (lines 2 and 4
// rhyme) against answers handed out in order, the last one repeating,
// with the rhyme retries at scribeRhymeRetries, and reports the lines
// that shipped and how many calls it took.
func writeVerse(t *testing.T, answers ...[]string) ([]string, int) {
	t.Helper()
	got, prompts := writeVerseLimited(t, nil, answers...)
	return got, len(prompts)
}

// writeVerseLimited is writeVerse with the rhyme retries at *limit (nil
// keeps scribeRhymeRetries); it reports every prompt the writer sent.
func writeVerseLimited(t *testing.T, limit *int, answers ...[]string) ([]string, []string) {
	t.Helper()
	var prompts []string
	llm := &fakeLLM{chatWith: func(_, prompt string, _ ChatOpts) (string, error) {
		a := answers[min(len(prompts), len(answers)-1)]
		prompts = append(prompts, prompt)
		return strings.Join(a, "\n"), nil
	}}
	sec := scribeSection{Tag: "[Verse 1]", Kind: "verse", Lines: 4, CopyOf: -1}
	spec := sectionSpec{kind: "verse", lines: 4, pairs: []rhymePair{{1, 3}}, fixed: map[int]string{}}
	got := (&Scribe{rhymeRetries: limit}).writeSection(context.Background(), llm, LyricsRequest{Style: "rock"},
		scribeBrief{Title: "Paper"}, "a walk", sec, spec, nil, nil, map[string]bool{})
	return got, prompts
}

// verseEnding is a verse that keeps every rule; its pair rhymes only
// when fourth rhymes with "way".
func verseEnding(fourth string) []string {
	return []string{"We walk beside the paper", "They ride behind the way", "You wait below the corner", "We stand around the " + fourth}
}

// A section that misses only its rhyme is sent back at most limit
// times; when that stops it before its fourth try, the first such
// attempt is sung even where a later one scored better.
func TestARhymeMissSpendsOnlyTheRhymeRetries(t *testing.T) {
	// The first attempt also starts a line on "n", a soft problem the
	// rewrites fix, so on score alone a rewrite would win.
	first := verseEnding("garden")
	first[0] = "Now walk beside the paper"
	misses := [][]string{first, verseEnding("window"), verseEnding("forest"), verseEnding("silence")}
	for limit := 0; limit < 3; limit++ {
		got, prompts := writeVerseLimited(t, &limit, misses...)
		if len(prompts) != 1+limit {
			t.Errorf("limit %d: %d calls for a section that only missed its rhyme, want %d", limit, len(prompts), 1+limit)
		}
		if strings.Join(got, "\n") != strings.Join(first, "\n") {
			t.Errorf("limit %d: shipped %q, want the first attempt %q", limit, got, first)
		}
	}
	// A rewrite that rhymes is taken while retries remain.
	one := 1
	fixed := verseEnding("play")
	if got, prompts := writeVerseLimited(t, &one, first, fixed); len(prompts) != 2 || strings.Join(got, "\n") != strings.Join(fixed, "\n") {
		t.Errorf("a rewrite that rhymes: %d calls, shipped %q", len(prompts), got)
	}
	// At scribeRhymeRetries the retries never run out before the four
	// tries do, and the best-scoring attempt is sung, earliest on ties.
	got, calls := writeVerse(t, misses...)
	if calls != 4 {
		t.Errorf("%d calls at scribeRhymeRetries, want 4", calls)
	}
	if want := verseEnding("window"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("shipped %q at scribeRhymeRetries, want the best-scoring attempt %q", got, want)
	}
}

// Misses of the other hard rules keep all four tries and do not spend
// rhyme retries.
func TestHardRuleMissesKeepTheirRetries(t *testing.T) {
	short := []string{"We walk beside the paper", "They ride behind the way"}
	ok := verseEnding("play")
	if got, calls := writeVerse(t, short, short, short, ok); calls != 4 || strings.Join(got, "\n") != strings.Join(ok, "\n") {
		t.Errorf("three short answers then a good one: %d calls, shipped %q", calls, got)
	}
	if _, calls := writeVerse(t, short); calls != 4 {
		t.Errorf("a section that never keeps the rules: %d calls, want 4", calls)
	}
	zero, one := 0, 1
	if got, prompts := writeVerseLimited(t, &zero, short, short, short, ok); len(prompts) != 4 || strings.Join(got, "\n") != strings.Join(ok, "\n") {
		t.Errorf("no rhyme retries, three short answers then a good one: %d calls, shipped %q", len(prompts), got)
	}
	first := verseEnding("garden")
	if got, prompts := writeVerseLimited(t, &zero, short, first, verseEnding("window")); len(prompts) != 2 || strings.Join(got, "\n") != strings.Join(first, "\n") {
		t.Errorf("no rhyme retries, a short answer then a rhyme miss: %d calls, shipped %q", len(prompts), got)
	}
	// Two short answers spend no rhyme retry, so with one the third try
	// is sent back and the fourth is the last; both miss the rhyme and
	// tie, so the earlier ships.
	if got, prompts := writeVerseLimited(t, &one, short, short, first, verseEnding("window")); len(prompts) != 4 || strings.Join(got, "\n") != strings.Join(first, "\n") {
		t.Errorf("one rhyme retry, two short answers then rhyme misses: %d calls, shipped %q", len(prompts), got)
	}
}

// Once the rhyme retries are spent, a rewrite sent back for another
// rule no longer asks for the rhyme or offers rhyming words.
func TestASpentRhymeLeavesTheRewritePrompt(t *testing.T) {
	both := verseEnding("garden")
	both[0] = "We walk beside the paper 2"
	problemsOf := func(prompt string) string {
		_, after, _ := strings.Cut(prompt, "PROBLEMS TO FIX:")
		return after
	}
	zero := 0
	_, prompts := writeVerseLimited(t, &zero, both, verseEnding("play"))
	if len(prompts) != 2 {
		t.Fatalf("%d calls, want 2", len(prompts))
	}
	if p := problemsOf(prompts[1]); !strings.Contains(p, "digits") || strings.Contains(p, "rhyme") {
		t.Errorf("with no rhyme retries the rewrite asks for:\n%s", p)
	}
	_, prompts = writeVerseLimited(t, nil, both, verseEnding("play"))
	if p := problemsOf(prompts[1]); !strings.Contains(p, "digits") || !strings.Contains(p, "must rhyme") {
		t.Errorf("with rhyme retries left the rewrite asks for:\n%s", p)
	}
}
