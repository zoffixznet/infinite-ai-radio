package ui

import (
	"fmt"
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

// headerLine renders the chrome's top line on a terminal width columns
// wide, and that line as plain text.
func headerLine(st player.Status, width int) (styled, plain string) {
	m := tuiModel{status: st, styles: newStyles(), width: width}
	styled, _, _ = strings.Cut(m.renderChrome(), "\n")
	return styled, csiRe.ReplaceAllString(styled, "")
}

// While the lyric writer's sheets come back in English and are dropped,
// the header says how many, in the warning colour of its other flags,
// and the status command says the same. With none dropped, neither
// mentions it.
func TestHeaderFlagsSheetsDroppedForTheWrongLanguage(t *testing.T) {
	base := player.Status{State: "playing", Volume: 80}
	if _, plain := headerLine(base, 78); plain != "Infinite AI Radio  PLAYING   vol 80%   underruns 0" {
		t.Errorf("header without drops = %q", plain)
	}
	if got := statusText(base); strings.Contains(got, "wrong language") || !strings.HasPrefix(got, "state:    playing\n") {
		t.Errorf("status without drops:\n%s", got)
	}

	dropped := base
	dropped.WrongLanguageDrops = 5
	styled, plain := headerLine(dropped, 80)
	if want := "Infinite AI Radio  PLAYING  [wrong language: 5 dropped]   vol 80%   underruns 0"; plain != want {
		t.Errorf("header with drops = %q, want %q", plain, want)
	}
	if flag := newStyles().warn.Render("[wrong language: 5 dropped]"); !strings.Contains(styled, flag) {
		t.Errorf("the flag is not drawn like the header's other flags: %q", styled)
	}
	if got := statusText(dropped); !strings.HasPrefix(got, "state:    playing  [wrong language: 5 dropped]\n") {
		t.Errorf("status with drops:\n%s", got)
	}

	// Paused, on a terminal with room to spare, the header has it all.
	paused := dropped
	paused.State, paused.Paused = "paused", true
	if _, plain := headerLine(paused, 120); plain != "Infinite AI Radio  PAUSED  [paused]  [wrong language: 5 dropped]   vol 80%   underruns 0" {
		t.Errorf("paused header on a wide terminal = %q", plain)
	}
	// On 80 columns the whole of it would not fit: the flag that repeats
	// the badge goes, and the count stays, shorter.
	styled, plain = headerLine(paused, 80)
	if want := "Infinite AI Radio  PAUSED  [wrong language: 5]   vol 80%   underruns 0"; plain != want {
		t.Errorf("paused header on 80 columns = %q, want %q", plain, want)
	}
	if flag := newStyles().warn.Render("[wrong language: 5]"); !strings.Contains(styled, flag) {
		t.Errorf("the short flag is not drawn like the header's other flags: %q", styled)
	}
}

// The renderer cuts a line off at the terminal's edge, so the header
// never runs past it - and on an ordinary 80-column terminal the
// volume and the underruns, at the end of the line, are still there to
// read whatever the flags in front of them.
func TestHeaderFitsTheTerminal(t *testing.T) {
	type flags struct {
		state           string
		paused, stopped bool
	}
	for _, width := range []int{80, 78, 60, 40} {
		for _, f := range []flags{
			{"playing", false, false}, {"starting", false, false}, {"preparing", false, false},
			{"paused", true, false}, {"stopped", false, true}, {"stopped", true, true},
			{"waiting for engine", false, false},
		} {
			for _, drops := range []int{0, 5, 12, 999} {
				for _, underruns := range []int64{0, 3, 999} {
					st := player.Status{
						State: f.state, Paused: f.paused, Stopped: f.stopped,
						WrongLanguageDrops: drops, Volume: 100, Underruns: underruns,
					}
					styled, plain := headerLine(st, width)
					if n := lipgloss.Width(styled); n > width {
						t.Errorf("%d columns on a %d-column terminal: %q", n, width, plain)
					}
					// Everything a running radio can show at once fits
					// 80 columns whole: one flag beside the badge, the
					// wrong-language count, the volume and the underruns.
					if width < 80 || f.stopped && f.paused || f.state == "waiting for engine" {
						continue
					}
					if !strings.HasSuffix(plain, fmt.Sprintf("   vol 100%%   underruns %d", underruns)) {
						t.Errorf("the end of the header was cut: %q", plain)
					}
					if drops > 0 && !strings.Contains(plain, fmt.Sprintf("[wrong language: %d", drops)) {
						t.Errorf("the drops are missing: %q", plain)
					}
				}
			}
		}
	}
}
