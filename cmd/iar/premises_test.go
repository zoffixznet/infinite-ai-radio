package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"iar/internal/config"
	"iar/internal/prompting"
	"iar/internal/session"
	"iar/internal/songbook"
	"iar/internal/state"
)

// writerFake is a helper daemon that writes song premises and lyric
// sheets, and keeps what it was asked for each.
type writerFake struct {
	mu          sync.Mutex
	premiseAsks []string
	lyricAsks   []string
}

// plainWords returns n made-up words no other seed shares.
func plainWords(seed, n int) string {
	words := make([]string, n)
	for i := range words {
		words[i] = fmt.Sprintf("zo%cqu%c%cx", 'a'+seed%26, 'a'+(seed/26)%26, 'a'+i%26)
	}
	return strings.Join(words, " ")
}

func (f *writerFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{
			{"name": "qwen3:4b-instruct", "size": 2 << 30, "capabilities": []string{"completion"}},
		}})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
			Format json.RawMessage `json:"format"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		user := ""
		if n := len(req.Messages); n > 0 {
			user = req.Messages[n-1].Content
		}
		reply := "OK"
		f.mu.Lock()
		switch {
		case bytes.Contains(req.Format, []byte(`"premises"`)):
			f.premiseAsks = append(f.premiseAsks, user)
			var list []map[string]string
			for i := 0; i < 8; i++ {
				seed := len(f.premiseAsks)*40 + i*3
				list = append(list, map[string]string{
					"summary": "A " + plainWords(seed, 5),
					"about":   plainWords(seed+1, 12) + ".",
					"mood":    plainWords(seed+2, 12) + ".",
					"dwells":  plainWords(seed+3, 12) + ".",
				})
			}
			raw, _ := json.Marshal(map[string]any{"premises": list})
			reply = string(raw)
		case bytes.Contains(req.Format, []byte(`"angles"`)):
			reply = `{"angles":[]}`
		case len(req.Format) > 0:
			reply = `{"title":"Harbor Light","subtitle":"rock"}`
		case strings.HasPrefix(user, "Music style:"):
			f.lyricAsks = append(f.lyricAsks, user)
			reply = "[verse]\nA lantern over the reef\n\n[chorus]\nThe lantern turns"
		}
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": reply}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func (f *writerFake) asks() (premises, lyrics []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.premiseAsks...), append([]string(nil), f.lyricAsks...)
}

// writerApp is an app whose writer is the fake and whose data lives in
// a scratch directory.
func writerApp(t *testing.T, f *writerFake) *app {
	t.Helper()
	dir, err := state.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &app{
		cfg: config.Config{
			Ollama:          config.Ollama{Enabled: true, URL: f.server(t).URL},
			LyricsGenerator: "smoothbrain",
		},
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		stateD: dir,
		paths:  config.Paths{DataDir: t.TempDir()},
	}
}

// roadSession is a vocal session with a theme.
func roadSession() *session.Session {
	s := session.New()
	s.Vocal = true
	s.BasePrompt = "hard rock, driving"
	s.LyricsTheme = "the open road"
	return s
}

func awaitWriter(t *testing.T, b *prompting.Builder) {
	t.Helper()
	if !b.AwaitHelper(context.Background(), 10*time.Second) {
		t.Fatal("the helper never answered")
	}
}

// After a restart the lyric writer knows what the songs before it wore
// out: the radio's songbook is read into its memory as the book is
// opened, each song under the language it was sung in.
func TestTheWriterRemembersTheSongbookAfterARestart(t *testing.T) {
	f := &writerFake{}
	a := writerApp(t, f)
	book := songbook.Open(filepath.Join(a.paths.DataDir, "songbook.jsonl"), a.log)
	for i := 0; i < 5; i++ {
		err := book.Record(songbook.Song{
			ID: fmt.Sprintf("en-%d", i), Language: "en", Created: time.Now(),
			// The title holds a word the lyrics do not: it is the
			// lyrics that are remembered.
			Title:  "Gravel Kingdom",
			Lyrics: fmt.Sprintf("[Verse 1]\nAn anchor in the harbor mud\nNumber %d on the chain\n\n[Chorus]\nThe anchor drags", i),
		})
		if err != nil {
			t.Fatal(err)
		}
		err = book.Record(songbook.Song{
			ID: fmt.Sprintf("tl-%d", i), Language: "tl", Created: time.Now(),
			Lyrics: "[Verse 1]\nTumatakbo sa dilim ng gabi\n\n[Chorus]\nTumatakbo, tumatakbo",
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := a.buildBuilder(ctx, false)
	if got := a.openSongbook(b); got.Len() != 10 {
		t.Fatalf("the reopened songbook holds %d songs, want 10", got.Len())
	}
	awaitWriter(t, b)
	if wrote := b.StockLyricsRound(ctx, roadSession(), 1, nil); wrote != 1 {
		t.Fatalf("wrote %d sheets", wrote)
	}
	_, lyrics := f.asks()
	if len(lyrics) == 0 {
		t.Fatal("the writer was never asked for a sheet")
	}
	worn := ""
	for _, line := range strings.Split(lyrics[0], "\n") {
		if strings.HasPrefix(line, "Words worn out by recent songs") {
			worn = line
		}
	}
	for _, want := range []string{"anchor", "harbor", "chain"} {
		if !strings.Contains(worn, want) {
			t.Fatalf("the first sheet after a restart was not told %q is worn:\n%s", want, lyrics[0])
		}
	}
	for _, not := range []string{"tumatakbo", "dilim", "gravel", "kingdom"} {
		if strings.Contains(worn, not) {
			t.Fatalf("the worn words of an English song include %q:\n%s", not, worn)
		}
	}
}

// The radio keeps each theme's premises in the data directory, so a
// restart finds them and writes none again. An export, which may run
// while the radio plays, reads that file to take other angles and
// leaves it exactly as it was.
func TestPremisesAreKeptInTheDataDirectory(t *testing.T) {
	f := &writerFake{}
	a := writerApp(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := roadSession()

	b := a.buildBuilder(ctx, false)
	awaitWriter(t, b)
	if wrote := b.StockLyricsRound(ctx, s, 2, nil); wrote != 2 {
		t.Fatalf("wrote %d sheets", wrote)
	}
	premises, lyrics := f.asks()
	if len(premises) != 1 || len(lyrics) != 2 {
		t.Fatalf("%d premise calls and %d lyric calls for two sheets", len(premises), len(lyrics))
	}
	path := filepath.Join(a.paths.DataDir, "premises.json")
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the premises were not kept in the data directory: %v", err)
	}
	var file struct {
		Pools []struct {
			Unused []struct {
				Summary string `json:"summary"`
				Text    string `json:"text"`
			} `json:"unused"`
		} `json:"pools"`
	}
	if err := json.Unmarshal(kept, &file); err != nil || len(file.Pools) != 1 || len(file.Pools[0].Unused) != 6 {
		t.Fatalf("premises.json holds %+v (%v), want one pool of six unused premises", file, err)
	}
	waiting := file.Pools[0].Unused

	// A restart: the next two sheets come from the premises that were
	// waiting, and nothing is asked of the model for them.
	again := a.buildBuilder(ctx, false)
	awaitWriter(t, again)
	if wrote := again.StockLyricsRound(ctx, s, 2, nil); wrote != 2 {
		t.Fatalf("after a restart wrote %d sheets", wrote)
	}
	premises, lyrics = f.asks()
	if len(premises) != 1 {
		t.Fatalf("a restart wrote the premises again: %d premise calls", len(premises))
	}
	if !strings.Contains(lyrics[2], waiting[0].Text) || !strings.Contains(lyrics[3], waiting[1].Text) {
		t.Fatalf("after a restart the sheets were not written from the premises kept:\n%s", lyrics[2])
	}
	kept, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// An export beside the radio writes premises of its own, told what
	// the radio's were, and takes none of the four still waiting.
	export := a.exportBuilder(ctx, false, io.Discard)
	awaitWriter(t, export)
	if wrote := export.StockLyrics(ctx, s, 2, nil); wrote != 2 {
		t.Fatalf("the export wrote %d sheets", wrote)
	}
	premises, lyrics = f.asks()
	if len(premises) != 2 || !strings.Contains(premises[1], "- "+waiting[0].Summary) {
		t.Fatalf("the export did not write its own premises, steered away from the radio's (%d premise calls)", len(premises))
	}
	for _, ask := range lyrics[4:] {
		for _, pr := range waiting {
			if strings.Contains(ask, pr.Text) {
				t.Fatalf("an export's song was written from a premise the radio is keeping: %s", pr.Summary)
			}
		}
	}
	if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, kept) {
		t.Fatalf("the export changed the radio's premise file (%v)", err)
	}
}
