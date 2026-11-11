package player

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iar/internal/prompting"
	"iar/internal/session"
)

// englishLyrics is what a small model hands back for a Tagalog song.
const englishLyrics = `[Verse 1]
We walk the streets when the night is cold
Holding on to all the dreams we had
The fire in my heart will never fade
And I will rise above it all

[Chorus]
We are the flame, we are the light
We break the chains and win the fight`

// englishWordsmith is an Ollama stand-in whose lyric writer answers in
// English whatever language it is asked for. lyrics counts its lyric
// calls.
func englishWordsmith(t *testing.T, lyrics *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]string{{"name": "test-model"}},
		})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
			Format json.RawMessage `json:"format"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		reply := "A driving track with heavy guitars."
		switch {
		case len(req.Messages) > 1 && strings.Contains(req.Messages[1].Content, "Reply with exactly"):
			reply = "OK"
		case len(req.Format) > 0:
			reply = `{"title":"The Flame","subtitle":"nu-metal"}`
		case len(req.Messages) > 1 && strings.Contains(req.Messages[1].Content, "Music style:"):
			lyrics.Add(1)
			reply = englishLyrics
		}
		json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": reply},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// A writer that answers every Tagalog song in English never gets a
// song made from words the music engine invents, past the opener: its
// round ends after a few dropped sheets, the engine is not woken for a
// batch with no words, the next round waits - without a single call to
// the writer while it does - and the planner refuses to plan without
// the writer's words even with the engine awake. The header counts the
// drops; a steer ends the wait at once, and a switch to another
// language clears the count.
func TestAWriterThatAnswersInEnglishIsWaitedFor(t *testing.T) {
	var lyrics atomic.Int32
	srv := englishWordsmith(t, &lyrics)
	builder := prompting.NewBuilder(prompting.NewOllama(srv.URL, "", 0), testLogger())
	builder.ProbeAsync(context.Background())
	if !builder.AwaitHelper(context.Background(), 5*time.Second) {
		t.Fatal("the helper never became usable")
	}
	builder.SetLanguages([]string{"Tagalog", "Spanish"})
	sess := session.New()
	sess.Vocal = true
	sess.LyricsGenerator = "smoothbrain"
	sess.SungLanguages = []string{"Tagalog"}
	eng := &pausableMock{}
	o := heldOrchestrator(t, eng, builder, sess) // past the opener
	o.builder.SetPhased(true)

	// The cycle loop as it runs: one round, then nothing for the wait.
	ctx, cancel := context.WithCancel(context.Background())
	looped := make(chan struct{})
	go func() {
		o.cycleLoop(ctx)
		close(looped)
	}()
	o.kickGen()
	perRound := int32(3 * 3) // three sheets, each asked for three times
	waitFor(t, 10*time.Second, "the first round", func() bool { return lyrics.Load() >= perRound })
	time.Sleep(2500 * time.Millisecond) // past the loop's own tick
	cancel()
	<-looped
	if n := lyrics.Load(); n != perRound {
		t.Fatalf("%d lyric calls; the round should end after %d and the next wait", n, perRound)
	}
	if eng.plans.Load() != 0 || eng.wakes.Load() != 0 {
		t.Fatalf("the engine was woken %d times and planned %d songs for a batch with no words",
			eng.wakes.Load(), eng.plans.Load())
	}
	st := o.Status()
	if st.WrongLanguageDrops != 3 {
		t.Fatalf("status counts %d drops, want 3", st.WrongLanguageDrops)
	}
	_, snap := o.snapshotSession()
	if wait := builder.WrongLanguageWait(snap); wait <= 0 || wait > time.Minute {
		t.Fatalf("wait before the next round = %v", wait)
	}
	if !builder.AwaitingLyrics(snap) {
		t.Fatal("the songs are no longer waiting for the writer")
	}

	// An engine left awake with no words for the next song plans
	// nothing: the songs wait for the writer, they are not handed to
	// the engine's own planner.
	o.setEngineActive(true)
	failures, oomStreak := 0, 0
	cycleCtx, cycleCancel := context.WithTimeout(context.Background(), 10*time.Second)
	o.runCycle(cycleCtx, &failures, &oomStreak)
	cycleCancel()
	if got := eng.plans.Load(); got != 0 {
		t.Fatalf("the awake engine planned %d songs without the writer's words", got)
	}
	if lyrics.Load() != perRound {
		t.Fatal("the writer was asked again during its wait")
	}

	// The wait holds the next round, reads as the words being written,
	// and a steer ends it at once.
	ended := make(chan struct{})
	go func() {
		o.wordsmithPhase(context.Background())
		close(ended)
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-ended:
		t.Fatal("the round did not wait")
	default:
	}
	if st := o.Status(); st.WordsmithWant == 0 || st.WrongLanguageDrops != 3 {
		t.Fatalf("while waiting: %d words wanted, %d drops", st.WordsmithWant, st.WrongLanguageDrops)
	}
	o.mu.Lock()
	o.epoch++
	o.mu.Unlock()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("a steer did not end the wait")
	}
	if lyrics.Load() != perRound {
		t.Fatal("the writer was asked again during its wait")
	}

	// Another language starts over: no drops in the header, no wait.
	o.SetSungLanguages([]string{"Spanish"})
	if st := o.Status(); st.WrongLanguageDrops != 0 {
		t.Fatalf("after a switch to Spanish the status counts %d drops", st.WrongLanguageDrops)
	}
	_, snap = o.snapshotSession()
	if builder.WrongLanguageWait(snap) != 0 {
		t.Fatal("Tagalog's wait followed the session to Spanish")
	}
}
