package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"iar/internal/export"
	"iar/internal/prompting"
	"iar/internal/session"
	"iar/internal/state"
)

// exportCommand renders an MP3 headlessly (no playback).
func exportCommand() *cobra.Command {
	var (
		minutes     int
		songs       int
		out         string
		presetName  string
		sessionName string
		language    string
		noLLM       bool
		verbose     bool
	)
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Render whole songs to an MP3 file",
		Long: `Renders music matching a preset or saved session into an MP3 file
without playing anything, on the same path the radio itself uses: the
lyric writer pens each vocal song's words first, and every song is
planned and rendered whole - its length follows its lyrics, and nothing
is cut mid-song. --minutes keeps adding songs until at least that much
music exists; --songs renders an exact count. The engine daemon is
started (or reused) as needed.`,
		Example: `  iar export --minutes 20 --preset sleep
  iar export --songs 1 --preset nu-metal --out banger.mp3
  iar export --songs 3 --preset hard-rock --language es
  iar export --minutes 30 --session gym-grind --out ~/Music/grind.mp3`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if minutes < 1 && songs < 1 {
				return fmt.Errorf("--minutes or --songs is required")
			}
			if minutes > 0 && songs > 0 {
				return fmt.Errorf("ask for --minutes or --songs, not both")
			}
			a, err := newApp(verbose)
			if err != nil {
				return err
			}
			defer a.close()

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			sess, err := a.initialSession(presetName, sessionName)
			if err != nil {
				return err
			}
			// A session saved before the languages it sings in were
			// part of it says only which were switched off; read that
			// against the configured list.
			sess.AdoptLanguages(a.cfg.VocalLanguages, a.cfg.VocalLanguagesOff)
			if err := pinLanguage(sess, language); err != nil {
				return err
			}

			bld := a.exportBuilder(ctx, noLLM, os.Stdout)
			r := &export.Renderer{
				Builder:          bld,
				TrackSeconds:     a.cfg.TrackSeconds,
				CrossfadeSeconds: a.cfg.CrossfadeSeconds,
				MP3Quality:       a.cfg.MP3Quality,
				Log:              a.log,
				Progress:         func(line string) { fmt.Println(line) },
			}
			{
				// The radio's own order: the writer gets the card to
				// itself for every song, and only then does the engine
				// wake to plan and render them.
				want := songs
				if want == 0 {
					want = minutes*60/a.cfg.TrackSeconds + 1
				}
				if bld.AwaitHelper(ctx, 90*time.Second) {
					if sess.Vocal {
						fmt.Printf("writing the words for %d song(s) before the engine starts\n", want)
						if wrote := bld.StockLyrics(ctx, sess, want, nil); wrote == 0 {
							fmt.Println("the lyric writer wrote nothing; the engine will write its own words")
						}
					} else {
						fmt.Printf("describing %d instrumental track(s) before the engine starts\n", want)
						bld.StockInstrumentalCaptions(ctx, sess, want, nil)
					}
				} else if sess.Vocal {
					fmt.Println("no lyric writer available; the engine will write its own words")
				}
				eng, remote, note := a.buildEngine(ctx, false)
				if eng == nil {
					if note == "" {
						note = "music engine unavailable"
					}
					return fmt.Errorf("%s", note)
				}
				if err := waitEngineReady(ctx, remote, a.timings); err != nil {
					return err
				}
				// Any mid-render lyric top-up runs beside the engine,
				// so the helper keeps off the card from here on.
				bld.SetEngineBusy(true)
				r.Engine = eng
			}

			outPath := out
			if outPath == "" {
				outPath = export.DefaultPath(a.paths.ExportsDir(), sess.Name, minutes, songs)
			}
			req := export.Request{Minutes: minutes, Songs: songs, OutPath: outPath}
			if err := r.Render(ctx, sess, req); err != nil {
				return err
			}
			fmt.Println(outPath)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.IntVarP(&minutes, "minutes", "m", 0, "render whole songs until at least this many minutes")
	fl.IntVarP(&songs, "songs", "n", 0, "render exactly this many whole songs")
	fl.StringVar(&language, "language", "", "sing in this language (a name like Spanish, or a code like es)")
	fl.StringVarP(&out, "out", "o", "", "output MP3 path (default: exports directory)")
	fl.StringVar(&presetName, "preset", "", "render a built-in preset (see 'iar presets')")
	fl.StringVar(&sessionName, "session", "", "render a saved session")
	fl.BoolVar(&noLLM, "no-llm", false, "disable Ollama-assisted prompt rewriting")
	fl.BoolVarP(&verbose, "verbose", "v", false, "mirror logs to stderr")
	return cmd
}

// exportBuilder is the export's prompt builder. What the lyric writer
// needs the listener to know - its model missing, or writing English
// for a song in another language - is printed to out among the
// export's progress lines; nothing else would show it, the log being
// a file.
//
// An export may run while the radio plays, so it does not share the
// radio's premise pools: it reads what the radio's songs were about,
// to write its own about something else, and takes no premise from
// the file and writes nothing to it.
func (a *app) exportBuilder(ctx context.Context, noLLM bool, out io.Writer) *prompting.Builder {
	b := a.newBuilder(noLLM)
	b.ReadPremiseFile(a.premiseFile())
	b.SetNotify(func(text string) { fmt.Fprintln(out, text) })
	b.ProbeAsync(ctx)
	return b
}

// pinLanguage sets the session's sung language from a --language
// value, pinned exactly as naming one by hand while listening is:
// without the pin the lyric writer goes on drawing from the configured
// language list, so the export comes back in the wrong language.
func pinLanguage(sess *session.Session, language string) error {
	if language == "" {
		return nil
	}
	code, err := resolveLanguage(language)
	if err != nil {
		return err
	}
	// A preset that steers nothing of its own carries no spec at all,
	// so make one before writing to it.
	prompting.EnsureSpec(sess)
	sess.Spec.VocalLanguage = code
	sess.Spec.LanguagePinned = true
	return nil
}

// resolveLanguage turns a language name or code into the engine's tag.
// Codes the engine does not list pass through as written: the tag is
// advisory and the lyric writer follows it either way.
func resolveLanguage(v string) (string, error) {
	in := strings.TrimSpace(v)
	for _, l := range prompting.EngineLanguages {
		if strings.EqualFold(l.Name, in) || strings.EqualFold(l.Code, in) {
			return l.Code, nil
		}
	}
	if len(in) > 0 && len(in) <= 3 {
		return strings.ToLower(in), nil
	}
	return "", fmt.Errorf("unknown language %q; use a name like Spanish or a code like es", v)
}

// engineWaiter is the readiness surface exports wait on.
type engineWaiter interface {
	Ready() bool
	Phase() string
	Adopted() bool
}

// waitEngineReady blocks until the engine is ready, printing progress.
func waitEngineReady(ctx context.Context, w engineWaiter, timings *state.Timings) error {
	if w.Ready() {
		fmt.Println("engine ready (reusing the running engine)")
		return nil
	}
	fmt.Println("starting the music engine (reused across runs; stop with 'iar engine stop')")
	start := time.Now()
	deadline := time.Now().Add(engineWaitBudget)
	lastLine := time.Time{}
	for time.Now().Before(deadline) {
		if w.Ready() {
			fmt.Printf("engine ready after %s\n", time.Since(start).Round(time.Second))
			return nil
		}
		if time.Since(lastLine) >= 2*time.Second {
			phase := w.Phase()
			expected := timings.Expected(phaseKey(phase))
			fmt.Printf("engine: %s... %s (usually ~%s)\n",
				phase, time.Since(start).Round(time.Second), expected.Round(time.Second))
			lastLine = time.Now()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("engine did not become ready; check 'iar doctor'")
}

// phaseKey maps a display phase to its timings key.
func phaseKey(phase string) string {
	switch phase {
	case "loading models":
		return state.PhaseModelLoad
	default:
		return state.PhaseEngineStart
	}
}
