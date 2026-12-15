package prompting

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// ferryPremise is a song's subject as the premise step hands it over.
const (
	ferryPremise = "Tomas, 52, pilots the last ferry across the harbor. At the dock at midnight, with the engine " +
		"already running. The company has ordered every boat to leave on the minute, and a nurse is still " +
		"running down the pier. He cuts the engine and waits, and takes the fine in the morning."
	ferryLine  = "A ferry pilot holds the last crossing for a late nurse"
	chainTheme = "inner fire, defiance, breaking chains, proving them wrong"
)

func ferryRequest() LyricsRequest {
	return LyricsRequest{Style: "nu-metal, heavy", Theme: chainTheme, Premise: ferryPremise, PremiseLine: ferryLine}
}

// The writer used to throw away any plan that did not carry half of
// the theme's words, which pinned every song of a session to them. A
// plan made from the song's premise, with none of the theme's words in
// it, is now simply the plan.
func TestAPlanWithoutAThemeWordIsAccepted(t *testing.T) {
	fake := newScribeFake()
	out, err := (&Scribe{}).Generate(context.Background(), fake, ferryRequest())
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if fake.briefCalls != 1 {
		t.Fatalf("the plan was asked for %d times; a plan without the theme's words is not a bad plan", fake.briefCalls)
	}
	// The hook comes from the plan and is stamped into every chorus.
	if n := strings.Count(out, "We are shopping at the mall"); n < 2 {
		t.Fatalf("the plan's hook is in %d choruses:\n%s", n, out)
	}
	// The plan is made from the premise, told to be sung from inside.
	plan := fake.requests[0]
	if !strings.Contains(plan, "SONG TOPIC: "+ferryPremise) || !strings.Contains(plan, sceneVoice) {
		t.Errorf("the premise did not reach the planner:\n%s", plan)
	}
	for i, req := range fake.requests {
		// The theme is what the premise was written from; its words are
		// not handed to the writer again.
		for _, word := range []string{"inner fire", "defiance", "chains", "proving"} {
			if strings.Contains(req, word) {
				t.Errorf("request %d carries the theme's %q:\n%s", i, word, req)
			}
		}
		if i == 0 {
			continue
		}
		// Sections are reminded of the subject in one line, and are
		// held to the plan's nouns - never to the theme's words.
		if !strings.Contains(req, "about "+ferryLine+".") {
			t.Errorf("section request %d lost the subject:\n%s", i, req)
		}
		if m := mentionRe.FindStringSubmatch(req); m != nil {
			for _, w := range strings.Split(m[1], ",") {
				if w = strings.TrimSpace(w); !strings.Contains("mall bags stores shoes coffee doors", w) {
					t.Errorf("section request %d must mention %q, which is not one of the plan's nouns", i, w)
				}
			}
		}
	}
}

// The hook anchors the chorus only when it is built from the plan's
// own material; the theme's words no longer qualify a hook, and the
// words a section must mention are the plan's nouns.
func TestTheHookComesFromThePlan(t *testing.T) {
	s := &Scribe{}
	plan := scribeBrief{
		Hook:   "We are shopping at the mall",
		Nouns:  []string{"mall", "bags", "stores", "shoes"},
		Verbs:  []string{"shop", "walk"},
		Images: []string{"bright lights down the hall"},
	}
	req := LyricsRequest{Theme: chainTheme}
	if got := s.usableHook(plan, req); got != plan.Hook {
		t.Fatalf("a hook made of the plan's nouns was refused: %q", got)
	}
	plan.Hook = "We walk away tonight"
	if got := s.usableHook(plan, req); got != plan.Hook {
		t.Fatalf("a hook made of the plan's verbs was refused: %q", got)
	}
	plan.Hook = "Under the bright lights"
	if got := s.usableHook(plan, req); got != plan.Hook {
		t.Fatalf("a hook made of the plan's images was refused: %q", got)
	}
	// A theme word does not make a hook: it has to come from the plan.
	plan.Hook = "Fire in my heart"
	if got := s.usableHook(plan, req); got != "" {
		t.Fatalf("a hook from the theme, not the plan, was kept: %q", got)
	}

	if got := s.topicMentions(plan, req, 3); strings.Join(got, ",") != "mall,bags,stores" {
		t.Fatalf("sections must mention %v; want the plan's first nouns", got)
	}
	// Nouns the recent songs wore out are the last a section is held to.
	req.AvoidWords = []string{"malls", "store"}
	if got := s.topicMentions(plan, req, 3); strings.Join(got, ",") != "bags,shoes,mall" {
		t.Fatalf("with mall and stores worn out, sections must mention %v", got)
	}
}

// With no plan from the model, the standard plan is built from the
// premise: its everyday words, not the theme's, and not the name of
// the person in it.
func TestFallbackPlanIsBuiltFromThePremise(t *testing.T) {
	b := fallbackBrief(ferryRequest())
	if b.Setting != ferryLine || b.Story != ferryPremise || b.Verses != 2 || !b.Bridge {
		t.Fatalf("fallback plan = %+v", b)
	}
	nouns := strings.Join(b.Nouns, " ")
	for _, want := range []string{"ferry", "harbor"} {
		if !strings.Contains(nouns, want) {
			t.Errorf("fallback nouns %q lack the premise's %q", nouns, want)
		}
	}
	for _, not := range []string{"tomas", "fire", "chains", "defiance"} {
		if strings.Contains(nouns, not) {
			t.Errorf("fallback nouns %q carry %q", nouns, not)
		}
	}
	// A song with no premise still falls back to its theme.
	b = fallbackBrief(LyricsRequest{Theme: "walking home in the rain at night"})
	if got := strings.Join(b.Nouns, " "); got != "walking home rain night" {
		t.Fatalf("theme-only fallback nouns = %q", got)
	}
}

// The other writers are given the premise as their topic too: the
// one-call path for languages other than English, and smoothbrain.
func TestThePremiseReachesEveryWriter(t *testing.T) {
	var user string
	llm := &fakeLLM{chatWith: func(_, u string, _ ChatOpts) (string, error) {
		user = u
		return "[Verse 1]\nisang linya", nil
	}}
	req := ferryRequest()
	req.Language, req.LanguageName = "tl", "Tagalog"
	req.AvoidWords = []string{"puso", "mundo"}
	if _, err := (&Scribe{}).Generate(context.Background(), llm, req); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"LYRICS TOPIC: " + ferryPremise,
		"the song itself is entirely in Tagalog",
		"Words worn out by recent songs, do not build this song on them: puso, mundo",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("the one-call request lacks %q:\n%s", want, user)
		}
	}
	if strings.Contains(user, "defiance") {
		t.Errorf("the one-call request carries the theme:\n%s", user)
	}

	if _, err := (&Smoothbrain{}).Generate(context.Background(), llm, req); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(user, "Lyrics theme: "+ferryPremise) || !strings.Contains(user, "puso, mundo") ||
		strings.Contains(user, "defiance") {
		t.Errorf("smoothbrain request:\n%s", user)
	}

	// A facet standing in for a premise is a topic like any theme: no
	// talk of a person's moment.
	facet := LyricsRequest{Style: "pop", Theme: chainTheme, Premise: "breaking chains"}
	(&Smoothbrain{}).Generate(context.Background(), llm, facet)
	if user != "Music style: pop\nLyrics theme: breaking chains" {
		t.Errorf("facet request = %q", user)
	}
}

// The planner is told which words the recent songs wore out. A plan
// built on two of them anyway is asked for once more - and the second
// answer is the plan, whatever it leans on: the song is not lost.
func TestAPlanLeaningOnWornWordsIsAskedForAgain(t *testing.T) {
	plan := func(nouns ...string) string {
		raw, _ := json.Marshal(scribeBrief{
			Title: "Dock Lights", Hook: "We hold the " + nouns[0], Setting: "a dock at night",
			Story: "verse one waits, verse two leaves", Verses: 2, Bridge: true,
			Nouns: nouns, Verbs: []string{"wait", "hold"}, Images: []string{"cold rope in the hand"},
			Moods: []string{"tense"},
		})
		return string(raw)
	}
	var asks []string
	serve := func(replies ...string) *fakeLLM {
		asks = nil
		return &fakeLLM{chatWith: func(_, user string, opts ChatOpts) (string, error) {
			if opts.Format == nil {
				return "", fmt.Errorf("only the plan is under test")
			}
			asks = append(asks, user)
			return replies[min(len(asks), len(replies))-1], nil
		}}
	}
	req := ferryRequest()
	req.AvoidWords = []string{"chains", "fire", "burn"}

	// Two worn words in the first plan: asked again, and the fresh
	// plan is taken.
	got := (&Scribe{}).brief(context.Background(), serve(plan("chain", "fire", "rope", "dock"), plan("rope", "dock", "engine")), req)
	if len(asks) != 2 || strings.Join(got.Nouns, ",") != "rope,dock,engine" {
		t.Fatalf("after %d asks the plan is %v", len(asks), got.Nouns)
	}
	if !strings.Contains(asks[0], "Words worn out by recent songs, do not build this song on them: chains, fire, burn") {
		t.Errorf("the planner was not told the worn words:\n%s", asks[0])
	}
	// Still leaning on them the second time: accepted, not thrown away.
	got = (&Scribe{}).brief(context.Background(), serve(plan("chain", "fire", "rope", "dock")), req)
	if len(asks) != 2 || got.Title != "Dock Lights" || got.Nouns[0] != "chain" {
		t.Fatalf("after %d asks the plan is %+v; the second answer must stand", len(asks), got)
	}
	// One worn word is chance, not a lean.
	got = (&Scribe{}).brief(context.Background(), serve(plan("rope", "fire", "dock")), req)
	if len(asks) != 1 || got.Nouns[1] != "fire" {
		t.Fatalf("a plan with one worn word was asked for %d times", len(asks))
	}
	if worn := wornInPlan(scribeBrief{Nouns: []string{"rope"}, Verbs: []string{"burning"}, Hook: "Break the chain"}, req.AvoidWords); strings.Join(worn, ",") != "burn,chains" {
		t.Fatalf("worn words in the plan = %v", worn)
	}
}
