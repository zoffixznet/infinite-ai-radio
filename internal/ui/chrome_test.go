package ui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"iar/internal/player"
)

// chromeShape returns the height of the chrome and the width of its
// widest line, which together are what the eye notices moving. Width is
// measured as rendered columns, so the styles' escape sequences do not
// count towards it.
func chromeShape(st player.Status) (lines, width int) {
	m := tuiModel{status: st, styles: newStyles(), width: 78}
	out := m.renderChrome()
	for _, l := range strings.Split(out, "\n") {
		if n := lipgloss.Width(l); n > width {
			width = n
		}
	}
	return strings.Count(out, "\n"), width
}

// The generation row used to be drawn only while a job was in flight,
// and the panel repeated "· generating" in its border. Under phased
// generation both flip several times a minute as the cycle moves
// between plan and render jobs, so the whole screen shifted up, down
// and sideways continuously. The chrome must hold its shape.
func TestChromeDoesNotMoveWhileGenerating(t *testing.T) {
	base := player.Status{
		State: "playing", Source: "nu-metal", Session: "drive", Phase: "playing",
		EngineName: "acestep", EngineReady: true,
		BufferedTracks: 11, BufferedSeconds: 2000,
		StoreLevel: 11, WakeBelow: 93, StoreTarget: 172, NextBatchIn: 45 * time.Minute, Volume: 80,
		Elapsed: 30 * time.Second, Duration: 200 * time.Second,
	}
	gen := base
	gen.Generating = true

	idleLines, idleWidth := chromeShape(base)
	genLines, genWidth := chromeShape(gen)
	if idleLines != genLines {
		t.Errorf("chrome is %d lines idle and %d generating", idleLines, genLines)
	}
	if idleWidth != genWidth {
		t.Errorf("chrome is %d columns idle and %d generating", idleWidth, genWidth)
	}

	// A long track title must not widen the panel either: titles change
	// every few minutes and the border would jump with them.
	long := base
	long.Source = "a very long track description that would otherwise stretch the panel border"
	longLines, longWidth := chromeShape(long)
	if longWidth != idleWidth {
		t.Errorf("a long title widened the chrome to %d columns, want %d", longWidth, idleWidth)
	}
	if longLines != idleLines {
		t.Errorf("a long title changed the chrome height to %d lines, want %d", longLines, idleLines)
	}
}

// Whatever the state, the generation row is present and says something.
func TestChromeAlwaysDrawsTheGenerationRow(t *testing.T) {
	for _, st := range []player.Status{
		{State: "playing", Phase: "playing"},
		{State: "playing", Phase: "playing", Generating: true},
		{State: "playing", Phase: "playing", EngineName: "acestep"},
		{State: "playing", Phase: "playing", Exporting: "10 min"},
	} {
		m := tuiModel{status: st, styles: newStyles(), width: 78}
		out := m.renderChrome()
		if !strings.Contains(out, "gen ") {
			t.Errorf("no generation row for %+v:\n%s", st, out)
		}
	}
}

// csiRe matches a terminal colour sequence.
var csiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

// headerLine renders the chrome's top line, and that line as plain text.
func headerLine(st player.Status) (styled, plain string) {
	m := tuiModel{status: st, styles: newStyles(), width: 78}
	styled, _, _ = strings.Cut(m.renderChrome(), "\n")
	return styled, csiRe.ReplaceAllString(styled, "")
}

// While the lyric writer's sheets come back in English and are dropped,
// the header says how many, in the warning colour of its other flags,
// and the status command says the same. With none dropped, neither
// mentions it.
func TestHeaderFlagsSheetsDroppedForTheWrongLanguage(t *testing.T) {
	base := player.Status{State: "playing", Volume: 80}
	if _, plain := headerLine(base); plain != "Infinite AI Radio  PLAYING   vol 80%   underruns 0" {
		t.Errorf("header without drops = %q", plain)
	}
	if got := statusText(base); strings.Contains(got, "wrong language") || !strings.HasPrefix(got, "state:    playing\n") {
		t.Errorf("status without drops:\n%s", got)
	}

	dropped := base
	dropped.WrongLanguageDrops = 5
	dropped.Paused = true
	styled, plain := headerLine(dropped)
	if want := "Infinite AI Radio  PLAYING  [paused]  [wrong language: 5 dropped]   vol 80%   underruns 0"; plain != want {
		t.Errorf("header with drops = %q, want %q", plain, want)
	}
	if flag := newStyles().warn.Render("[wrong language: 5 dropped]"); !strings.Contains(styled, flag) {
		t.Errorf("the flag is not drawn like the header's other flags: %q", styled)
	}
	if got := statusText(dropped); !strings.HasPrefix(got, "state:    playing  [wrong language: 5 dropped]\n") {
		t.Errorf("status with drops:\n%s", got)
	}
}
