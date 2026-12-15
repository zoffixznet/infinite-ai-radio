package main

import (
	"context"
	"fmt"
	"iar/internal/config"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"iar/internal/audio"
	"iar/internal/mpris"
	"iar/internal/player"
	"iar/internal/remote"
	"iar/internal/session"
	"iar/internal/snippets"
	"iar/internal/songbook"
	"iar/internal/state"
	"iar/internal/telemetry"
	"iar/internal/trackbuffer"
	"iar/internal/ui"
)

// runPlay starts the stream and the interactive interface.
func runPlay(pf playFlags) error {
	a, err := newApp(pf.verbose)
	if err != nil {
		return err
	}
	defer a.close()
	if pf.engine != "" {
		a.cfg.Engine = pf.engine
		if a.cfg.Engine == "noise" {
			// The noise engine of older versions, spelled on the command
			// line; the config file's value is mapped the same way.
			a.cfg.Engine = "tone"
		}
	}
	if pf.player != "" {
		a.cfg.Player = pf.player
	}

	// Only one player instance at a time; a second one would fight over
	// the session and the stream.
	playerLock, err := a.stateD.AcquireLock("player.lock", false)
	if err != nil {
		if err == state.ErrLocked {
			return fmt.Errorf("another Infinite AI Radio player is already running; steer the music there, or stop it first")
		}
		return err
	}
	defer playerLock.Release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sess, err := a.initialSessionPrompt(pf.preset, pf.session, pf.prompt)
	if err != nil {
		return err
	}
	// Sessions saved before languages were part of the session say only
	// which of the then-configured ones were switched OFF; read that
	// against today's catalogue and turn it into the list the session
	// sings in.
	sess.AdoptLanguages(a.cfg.VocalLanguages, a.cfg.VocalLanguagesOff)
	// The engine starts dormant: with a healthy store the radio plays
	// without touching the graphics card, and the first cycle wakes the
	// engine only when work is actually due.
	eng, _, engineNote := a.buildEngine(ctx, a.cfg.Engine == "acestep")
	builder := a.buildBuilder(ctx, pf.noLLM)

	pl, err := audio.NewPlayer(audio.PlayerOptions{
		Kind:      a.cfg.Player,
		FilePath:  pf.playerFile,
		LatencyMS: a.cfg.PipeLatencyMS,
	})
	if err != nil {
		return err
	}
	a.log.Info("player selected", "event", "player_selected", "backend", pl.Name())

	store := session.NewStore(a.paths.SessionsDir())
	orch := player.New(a.cfg, eng, builder, store, sess, pl, a.log)
	orch.Timings = a.timings
	// What the lyric writer needs the listener to know - its model
	// missing, or writing the wrong language - shows on the terminal.
	builder.SetNotify(orch.Notice)
	// Which build is running: the buffer is stamped with it, the status
	// display shows it, and the phone shows the same string in its
	// settings.
	orch.BuildStamp = version
	orch.Buffer = trackbuffer.New(filepath.Join(a.paths.DataDir, "buffer"), a.cfg.MP3Quality, a.log)
	if pf.telemetry {
		// Phased generation's whole point is an empty card between
		// cycles; this is the window onto whether it is actually so.
		// The writer is a service of its own, so the sampler is told
		// when it is writing the radio's songs and counts it as the
		// radio's while it is.
		orch.Telemetry = telemetry.New(a.daemonLogFile(), func() int {
			st, ok := a.stateD.ReadEngineState()
			if !ok || !state.PIDAlive(st.PID) {
				return 0
			}
			return st.PID
		}, builder.WriterWorking)
	}
	orch.SnippetsDir = a.snippetsDir()
	// What the radio has made, by hash: a song's record outlives its
	// audio here, so a copy a phone still holds can be saved after the
	// buffer, a steer or a restart has let the file go.
	orch.Songbook = songbook.Open(filepath.Join(a.paths.DataDir, "songbook.jsonl"), a.log)
	// The lyric writer steers each song away from the words the last
	// ones wore out; the book is how it knows them after a restart.
	rememberRecentSongs(builder, orch.Songbook)
	// The build, beside the paths: a rebuild clears the buffer and
	// reloads the page, and this is the string to check the phone's
	// settings against when something looks like it came from the
	// version before.
	fmt.Fprintf(os.Stderr, "iar: Infinite AI Radio %s\n", version)
	// Saves land here; say so up front instead of making the listener
	// dig the path out of a save acknowledgment or the docs.
	fmt.Fprintf(os.Stderr, "iar: saved tracks go to %s\n", orch.SnippetsDir)
	// An explicit --remote means this machine is the station, not the
	// listening room: its own player starts switched off, taking
	// nothing from the store, instead of playing the first song into
	// whatever room the server sits in. `play` in its terminal switches
	// it on any time. Remote enabled via the config file changes nothing
	// - plain `iar` stays a normal local player.
	orch.Idle = pf.remote
	orch.Retention = time.Duration(a.cfg.Sessions.AutoRetentionDays) * 24 * time.Hour
	orch.LegacyLanguagesOff = a.cfg.VocalLanguagesOff
	orch.StateDir = &a.stateD
	orch.SetLanguageStore(func(names []string) error {
		return config.SetVocalLanguages(a.paths, names)
	})
	// Saved tracks from before tags existed move into the untagged
	// folder once.
	if moved, err := snippets.Migrate(orch.SnippetsDir); err != nil {
		a.log.Warn("snippet migration failed", "event", "snippets_migrate_failed", "error", err.Error())
	} else if moved > 0 {
		a.log.Info("snippets migrated", "event", "snippets_migrated", "moved", moved)
		fmt.Fprintf(os.Stderr, "iar: moved %d saved track(s) into %s\n", moved, filepath.Join(orch.SnippetsDir, snippets.Untagged))
	}

	orch.Start(ctx)
	defer orch.Close()

	if pf.remote || a.cfg.Remote.Enabled {
		rs, err := remote.Start(ctx, a.remoteConfig(orch.SnippetsDir), orch, a.log)
		switch {
		case err != nil:
			fmt.Fprintln(os.Stderr, "iar: remote could not start:", err)
		case rs.TailnetIP != "":
			fmt.Fprintf(os.Stderr, "iar: remote at http://%s:%d (phone) and http://127.0.0.1:%d\n",
				rs.TailnetIP, a.cfg.Remote.Port, a.cfg.Remote.Port)
		default:
			fmt.Fprintf(os.Stderr, "iar: remote at http://127.0.0.1:%d (no Tailscale interface found; see 'iar doctor')\n",
				a.cfg.Remote.Port)
		}
		if err == nil && rs.NeedsSetup() {
			fmt.Fprintln(os.Stderr, "iar: the remote has no accounts yet; run 'iar remote setup' to create the first admin")
		}
	}

	// Desktop integration: optional, never fatal (headless setups have
	// no session bus).
	if mp, err := mpris.Start(ctx, orch, a.log); err != nil {
		a.log.Info("mpris unavailable", "event", "mpris_unavailable", "error", err.Error())
	} else {
		defer mp.Close()
	}

	ctrl := &ui.Controller{O: orch, ExportsDir: a.paths.ExportsDir()}
	if engineNote != "" {
		fmt.Fprintln(os.Stderr, "iar:", engineNote)
	}
	if pf.plain || !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
		return ui.RunPlain(ctx, ctrl, os.Stdin, os.Stdout)
	}
	return ui.RunTUI(ctx, ctrl)
}
