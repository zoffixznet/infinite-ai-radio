//go:build live

package prompting

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"iar/internal/session"
)

// TestVarietyLive writes a session's worth of sheets through the radio's
// own path - the Builder's wordsmith round, a premise pool in a scratch
// data directory, the imagery memory building up from sheet to sheet -
// against the real local Ollama daemon, and leaves everything a variety
// measurement needs in IAR_VARIETY_OUT:
//
//	sheets.jsonl  one line per sheet: language, premise, title, lyrics
//	events.jsonl  every log line the builder and the writer emitted
//	calls.jsonl   every chat call: what it was for, seconds, attempt
//	chats.jsonl   what each plan, section and premise call was asked and
//	              what it answered
//
// Run manually, with the music engine off the graphics card:
//
//	IAR_VARIETY_OUT=/tmp/iar-scratch/variety/run \
//	go test -tags live -run TestVarietyLive -v -timeout 180m ./internal/prompting/
//
// IAR_VARIETY_EN and IAR_VARIETY_TL set how many English and Tagalog
// sheets to write (default 30 and 12), IAR_VARIETY_ROUND the round size
// (default 10, the radio's batch), IAR_VARIETY_MODEL the writer model
// (default qwen3:4b-instruct), IAR_VARIETY_PRESET the preset (nu-metal).
func TestVarietyLive(t *testing.T) {
	outDir := os.Getenv("IAR_VARIETY_OUT")
	if outDir == "" {
		t.Skip("IAR_VARIETY_OUT not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envInt := func(name string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n >= 0 {
			return n
		}
		return def
	}
	envStr := func(name, def string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return def
	}
	wantEN, wantTL := envInt("IAR_VARIETY_EN", 30), envInt("IAR_VARIETY_TL", 12)
	round := envInt("IAR_VARIETY_ROUND", 10)
	model := envStr("IAR_VARIETY_MODEL", "qwen3:4b-instruct")

	calls := newCallRecorder(t, filepath.Join(outDir, "calls.jsonl"))
	defer calls.close()
	chats, err := os.Create(filepath.Join(outDir, "chats.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer chats.Close()
	calls.chats = json.NewEncoder(chats)
	proxy := httptest.NewServer(calls)
	defer proxy.Close()

	events, err := os.Create(filepath.Join(outDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Close()
	log := slog.New(slog.NewJSONHandler(io.MultiWriter(events, os.Stderr), nil))
	prev := slog.Default()
	slog.SetDefault(log) // the writer logs its plan fallbacks here
	defer slog.SetDefault(prev)

	b := NewBuilder(NewOllama(proxy.URL, model, 0), log)
	b.SetLanguages([]string{"English", "Tagalog"})
	b.SetPremiseFile(filepath.Join(t.TempDir(), "premises.json"))
	ctx := context.Background()
	awaitFreeCard(t)
	b.ProbeAsync(ctx)
	deadline := time.Now().Add(5 * time.Minute)
	for !b.helperUsable() {
		if time.Now().After(deadline) {
			t.Fatal("writer never became usable")
		}
		time.Sleep(200 * time.Millisecond)
	}

	preset, err := session.LookupPreset(envStr("IAR_VARIETY_PRESET", "nu-metal"))
	if err != nil {
		t.Fatal(err)
	}
	sheets, err := os.Create(filepath.Join(outDir, "sheets.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer sheets.Close()
	enc := json.NewEncoder(sheets)

	for _, part := range []struct {
		lang string
		want int
	}{{"English", wantEN}, {"Tagalog", wantTL}} {
		s := session.FromPreset(preset)
		s.Vocal = true
		s.SungLanguages = []string{part.lang}
		r := Render(s)
		key := b.lyricsKey(b.generatorFor(s), s, r)
		t.Logf("%s: theme %q, style %q", part.lang, s.LyricsTheme, r.Caption)
		got, empty := 0, 0
		for got < part.want && empty < 3 {
			awaitFreeCard(t)
			n := min(round, part.want-got)
			start := time.Now()
			rctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
			wrote := b.StockLyricsRound(rctx, s, n, nil)
			cancel()
			b.mu.Lock()
			ready := b.lyrReady[key]
			b.lyrReady[key] = nil
			b.mu.Unlock()
			t.Logf("%s round: asked %d, wrote %d in %s", part.lang, n, wrote,
				time.Since(start).Round(time.Second))
			if len(ready) == 0 {
				empty++
			}
			for _, st := range ready {
				got++
				_ = enc.Encode(map[string]any{
					"id": got, "language": st.Lang.Code, "language_name": st.Lang.Name,
					"premise": st.Premise, "title": st.Title, "lyrics": st.Text,
				})
			}
		}
		if got < part.want {
			t.Errorf("%s: %d of %d sheets written", part.lang, got, part.want)
		}
	}
}

// awaitFreeCard waits, up to half an hour, while the music engine is on
// the graphics card: the writer never runs beside it.
func awaitFreeCard(t *testing.T) {
	t.Helper()
	for i := 0; ; i++ {
		out, _ := exec.Command("pgrep", "-f", "[a]cestep-api").Output()
		if len(bytes.TrimSpace(out)) == 0 {
			return
		}
		if i >= 30 {
			t.Fatalf("music engine still running after 30 minutes: %s", out)
		}
		t.Logf("music engine running (%s); waiting", bytes.TrimSpace(out))
		time.Sleep(time.Minute)
	}
}

// callRecorder forwards every request to the local daemon, asking it to
// keep the model only 30 seconds, and records each chat call.
type callRecorder struct {
	t    *testing.T
	mu   sync.Mutex
	out  *os.File
	enc  *json.Encoder
	last string // base request of the previous section call
	try  int
	// chats, when set, receives the request and the answer of every
	// call that is not a caption or a title.
	chats *json.Encoder
}

func newCallRecorder(t *testing.T, path string) *callRecorder {
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	return &callRecorder{t: t, out: f, enc: json.NewEncoder(f)}
}

func (c *callRecorder) close() { c.out.Close() }

func (c *callRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	kind, attempt := "", 0
	if r.Method == http.MethodPost && json.Unmarshal(body, &req) == nil {
		req["keep_alive"] = "30s"
		if r.URL.Path == "/api/chat" {
			kind, attempt = c.classify(req)
		}
		body, _ = json.Marshal(req)
	}
	start := time.Now()
	up, err := http.NewRequestWithContext(r.Context(), r.Method,
		"http://127.0.0.1:11434"+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	up.Header = r.Header.Clone()
	resp, err := http.DefaultClient.Do(up)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(resp.Body)
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(reply)
	if kind != "" {
		c.mu.Lock()
		_ = c.enc.Encode(map[string]any{
			"at": start.Format(time.RFC3339Nano), "kind": kind, "attempt": attempt,
			"seconds": time.Since(start).Seconds(), "status": resp.StatusCode,
		})
		if c.chats != nil && kind != "caption" && kind != "title" {
			var answer struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			}
			_ = json.Unmarshal(reply, &answer)
			_ = c.chats.Encode(map[string]any{
				"kind": kind, "attempt": attempt, "user": lastUser(req), "reply": answer.Message.Content,
			})
		}
		c.mu.Unlock()
	}
}

// lastUser is the user message of a chat request.
func lastUser(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	for i := len(msgs) - 1; i >= 0; i-- {
		if m, _ := msgs[i].(map[string]any); m["role"] == "user" {
			s, _ := m["content"].(string)
			return s
		}
	}
	return ""
}

// classify names what a chat call is for and, for a lyric section, which
// of its tries this is.
func (c *callRecorder) classify(req map[string]any) (string, int) {
	msgs, _ := req["messages"].([]any)
	var system, user string
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		switch mm["role"] {
		case "system":
			system, _ = mm["content"].(string)
		case "user":
			user, _ = mm["content"].(string)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch system {
	case scribeSectionSystem:
		base, _, _ := strings.Cut(user, "\nYOUR PREVIOUS ATTEMPT:")
		if base == c.last {
			c.try++
		} else {
			c.last, c.try = base, 1
		}
		return "section", c.try
	case scribeBriefSystem:
		return "plan", 0
	case premiseSystem:
		return "premises", 0
	case premiseAngleSystem:
		return "premise_angles", 0
	case captionSystem:
		return "caption", 0
	case titleSongSystem:
		return "title", 0
	}
	c.last = ""
	first, _, _ := strings.Cut(system, "\n")
	if len(first) > 50 {
		first = first[:50]
	}
	return "other: " + first, 0
}
