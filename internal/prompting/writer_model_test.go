package prompting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// installedSet is the kind of model list a machine shared with other
// projects ends up with: chat models of several sizes, custom builds,
// embedders, safety classifiers, a vision model and a coder.
func installedSet() []installedModel {
	gb := func(f float64) int64 { return int64(f * (1 << 30)) }
	return []installedModel{
		{Name: "qwen3:4b-q4_K_M", Size: gb(2.4), Capabilities: []string{"completion", "tools", "thinking"}},
		{Name: "qwen3:1.7b", Size: gb(1.3), Capabilities: []string{"completion", "tools", "thinking"}},
		{Name: "qwen3-vl:2b-instruct", Size: gb(1.8), Capabilities: []string{"completion", "vision"}},
		{Name: "custom-qwen3-4b-instruct:latest", Size: gb(2.3), Capabilities: []string{"completion"}},
		{Name: "qwen3:4b-instruct", Size: gb(2.3), Capabilities: []string{"completion", "tools"}},
		{Name: "nomic-embed-text:latest", Size: gb(0.26), Capabilities: []string{"embedding"}},
		{Name: "llama-guard3:1b", Size: gb(1.5), Capabilities: []string{"completion"}},
		{Name: "qwen3-embedding:0.6b", Size: gb(0.6), Capabilities: []string{"embedding"}},
		{Name: "qwen3:8b", Size: gb(4.9), Capabilities: []string{"completion", "tools", "thinking"}},
		{Name: "other-chat:9b", Size: gb(5.2), Capabilities: []string{"completion", "thinking"}},
		{Name: "qwen2.5-coder:7b", Size: gb(4.4), Capabilities: []string{"completion", "insert"}},
		{Name: "whisper-large:v3", Size: gb(3)},
	}
}

// without returns models minus the named ones.
func without(models []installedModel, names ...string) []installedModel {
	var out []installedModel
	for _, m := range models {
		drop := false
		for _, n := range names {
			drop = drop || m.Name == n
		}
		if !drop {
			out = append(out, m)
		}
	}
	return out
}

// The writer is chosen by a fixed preference, never by the order the
// daemon lists its models in: the list is newest-first, so taking its
// head made every pull by another program a change of writer.
func TestWriterModelRanking(t *testing.T) {
	all := installedSet()
	for _, tc := range []struct {
		why    string
		models []installedModel
		want   string
	}{
		{"the known-good instruct model wins", all, "qwen3:4b-instruct"},
		{"a library instruct build comes next",
			append(without(all, "qwen3:4b-instruct"),
				installedModel{Name: "qwen3:8b-instruct", Size: 5 << 30},
				installedModel{Name: "qwen3:4b-instruct-2507-q8_0", Size: 4 << 30}),
			"qwen3:4b-instruct-2507-q8_0"},
		{"a custom instruct build beats the thinking variants",
			without(all, "qwen3:4b-instruct"), "custom-qwen3-4b-instruct:latest"},
		{"4B before 8B among the thinking variants",
			without(all, "qwen3:4b-instruct", "custom-qwen3-4b-instruct:latest"), "qwen3:4b-q4_K_M"},
		{"8B when it is the only Qwen3 left",
			without(all, "qwen3:4b-instruct", "custom-qwen3-4b-instruct:latest", "qwen3:4b-q4_K_M"), "qwen3:8b"},
		{"past the list, the largest chat model that fits",
			without(all, "qwen3:4b-instruct", "custom-qwen3-4b-instruct:latest", "qwen3:4b-q4_K_M", "qwen3:8b"),
			"other-chat:9b"},
		{"a model too large for the card loses to one that fits",
			[]installedModel{{Name: "huge:70b", Size: 40 << 30}, {Name: "small:3b", Size: 2 << 30}}, "small:3b"},
		{"only too-large models: the smallest of them",
			[]installedModel{{Name: "huge:70b", Size: 40 << 30}, {Name: "big:32b", Size: 19 << 30}}, "big:32b"},
		{"8 GB as \"ollama list\" counts it: a model listed at 8.4 GB is over",
			[]installedModel{{Name: "big:12b", Size: 8_400_000_000}, {Name: "mid:8b", Size: 5_000_000_000}}, "mid:8b"},
		{"a model listed at 7.9 GB is under it, and the largest",
			[]installedModel{{Name: "big:12b", Size: 7_900_000_000}, {Name: "mid:8b", Size: 5_000_000_000}}, "big:12b"},
		{"equal sizes fall to the name",
			[]installedModel{{Name: "zeta:7b", Size: 4 << 30}, {Name: "alpha:7b", Size: 4 << 30}}, "alpha:7b"},
		{"Qwen3 relatives are not Qwen3",
			[]installedModel{{Name: "qwen3.5:4b", Size: 3 << 30}, {Name: "qwen3:14b", Size: 9 << 30},
				{Name: "mistral:7b", Size: 4 << 30}},
			"mistral:7b"},
		{"nothing that can write",
			[]installedModel{{Name: "nomic-embed-text:latest"}, {Name: "llama-guard3:1b"},
				{Name: "qwen3-vl:4b-instruct"}, {Name: "qwen2.5-coder:7b"},
				{Name: "mxbai:latest", Capabilities: []string{"embedding"}}},
			""},
	} {
		if got := chooseWriterModel(tc.models); got != tc.want {
			t.Errorf("%s: chose %q, want %q", tc.why, got, tc.want)
		}
		// The order the daemon lists them in changes nothing.
		for range 5 {
			shuffled := append([]installedModel(nil), tc.models...)
			rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
			if got := chooseWriterModel(shuffled); got != tc.want {
				t.Fatalf("%s: a reordered list chose %q, want %q", tc.why, got, tc.want)
			}
		}
	}
}

func TestChatModelFilter(t *testing.T) {
	for name, want := range map[string]bool{
		"qwen3:4b-instruct":         true,
		"nomic-embed-text:latest":   false,
		"qwen3-embedding:0.6b":      false,
		"llama-guard3:1b":           false,
		"granite3-guardian:2b":      false,
		"qwen2.5-coder:7b":          false,
		"codellama:7b":              false,
		"qwen3-vl:2b-instruct":      false,
		"qwen2.5vl:7b":              false,
		"llama3.2-vision:11b":       false,
		"llava:7b":                  false,
		"whisper-large:v3":          false,
		"bge-reranker-v2-m3:latest": false,
	} {
		if got := chatModel(installedModel{Name: name}); got != want {
			t.Errorf("chatModel(%q) = %v, want %v", name, got, want)
		}
	}
	if chatModel(installedModel{Name: "mystery:1b", Capabilities: []string{"embedding"}}) {
		t.Error("a model that cannot complete text was taken for a writer")
	}
}

// fakeMemory stands in for the state directory.
type fakeMemory struct {
	mu     sync.Mutex
	model  string
	writes int
	err    error
}

func (m *fakeMemory) WriterModel() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.model
}

func (m *fakeMemory) SetWriterModel(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes++
	if m.err != nil {
		return m.err
	}
	m.model = name
	return nil
}

// tagsServer lists models and answers every chat with "OK".
func tagsServer(t *testing.T, models []installedModel) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"models": models})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": "OK"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// resolved runs one Available against models and returns the choice.
func resolved(t *testing.T, models []installedModel, configured string, mem ModelMemory) ModelChoice {
	t.Helper()
	o := NewOllama(tagsServer(t, models).URL, configured, 0)
	if mem != nil {
		o.SetModelMemory(mem)
	}
	if !o.Available(context.Background()) {
		t.Fatal("Available = false")
	}
	if o.Model() != o.Choice().Model {
		t.Fatalf("Model() %q disagrees with the choice %q", o.Model(), o.Choice().Model)
	}
	return o.Choice()
}

// Configured, else remembered, else a fresh choice that is then
// remembered - and a configured or remembered model that has gone is
// reported rather than silently swapped.
func TestWriterModelPrecedence(t *testing.T) {
	all := installedSet()

	t.Run("configured wins and is never written to memory", func(t *testing.T) {
		mem := &fakeMemory{model: "qwen3:8b"}
		c := resolved(t, all, "qwen3:1.7b", mem)
		if c.Model != "qwen3:1.7b" || c.Source != ModelConfigured || c.Missing != "" {
			t.Fatalf("choice = %+v", c)
		}
		if mem.writes != 0 || mem.model != "qwen3:8b" {
			t.Fatalf("a configured model touched the memory: %+v", mem)
		}
	})

	t.Run("a configured name without a tag means latest", func(t *testing.T) {
		c := resolved(t, all, "custom-qwen3-4b-instruct", nil)
		if c.Model != "custom-qwen3-4b-instruct:latest" || c.Source != ModelConfigured {
			t.Fatalf("choice = %+v", c)
		}
	})

	t.Run("a configured name spelled another way is the same model", func(t *testing.T) {
		for _, name := range []string{
			"registry.ollama.ai/library/qwen3:8b", "library/qwen3:8b", "Qwen3:8B", "REGISTRY.OLLAMA.AI/library/Qwen3:8b",
		} {
			c := resolved(t, all, name, nil)
			if c.Model != "qwen3:8b" || c.Source != ModelConfigured || c.Missing != "" {
				t.Errorf("%q: choice = %+v", name, c)
			}
		}
		if c := resolved(t, all, "Custom-Qwen3-4B-Instruct", nil); c.Model != "custom-qwen3-4b-instruct:latest" || c.Missing != "" {
			t.Fatalf("an untagged mixed-case name: choice = %+v", c)
		}
		if c := resolved(t, all, "qwen3:8b-instruct", nil); c.Missing != "qwen3:8b-instruct" {
			t.Fatalf("a different tag matched: choice = %+v", c)
		}
	})

	t.Run("a remembered name spelled another way is the same model", func(t *testing.T) {
		mem := &fakeMemory{model: "library/Qwen3:8B"}
		if c := resolved(t, all, "", mem); c.Model != "qwen3:8b" || c.Source != ModelRemembered || mem.writes != 0 {
			t.Fatalf("choice = %+v, memory %+v", c, mem)
		}
	})

	t.Run("a missing configured model is reported and not overwritten", func(t *testing.T) {
		mem := &fakeMemory{model: "qwen3:8b"}
		c := resolved(t, all, "gone:7b", mem)
		if c.Missing != "gone:7b" || c.MissingSource != ModelConfigured {
			t.Fatalf("the missing configured model was not reported: %+v", c)
		}
		if c.Model != "qwen3:4b-instruct" || c.Source != ModelChosen {
			t.Fatalf("the run should borrow the deterministic choice: %+v", c)
		}
		if mem.writes != 0 || mem.model != "qwen3:8b" {
			t.Fatalf("a configured model's stand-in was remembered: %+v", mem)
		}
	})

	t.Run("remembered beats the ranking", func(t *testing.T) {
		mem := &fakeMemory{model: "qwen3:8b"}
		c := resolved(t, all, "", mem)
		if c.Model != "qwen3:8b" || c.Source != ModelRemembered || c.Missing != "" {
			t.Fatalf("choice = %+v", c)
		}
		if mem.writes != 0 {
			t.Fatal("a remembered model was written again")
		}
	})

	t.Run("a fresh choice is remembered", func(t *testing.T) {
		mem := &fakeMemory{}
		c := resolved(t, all, "", mem)
		if c.Model != "qwen3:4b-instruct" || c.Source != ModelChosen {
			t.Fatalf("choice = %+v", c)
		}
		if mem.model != "qwen3:4b-instruct" {
			t.Fatalf("remembered %q", mem.model)
		}
		// Next start: a newer model arrives at the head of the list and
		// changes nothing.
		newer := append([]installedModel{{Name: "qwen3:0.6b", Size: 1 << 29}}, all...)
		if again := resolved(t, newer, "", mem); again.Model != "qwen3:4b-instruct" || again.Source != ModelRemembered {
			t.Fatalf("the next start drifted: %+v", again)
		}
	})

	t.Run("a remembered model that is gone is replaced", func(t *testing.T) {
		mem := &fakeMemory{model: "deleted:4b"}
		c := resolved(t, all, "", mem)
		if c.Missing != "deleted:4b" || c.MissingSource != ModelRemembered {
			t.Fatalf("the missing remembered model was not reported: %+v", c)
		}
		if c.Model != "qwen3:4b-instruct" || mem.model != "qwen3:4b-instruct" {
			t.Fatalf("the replacement was not remembered: choice %+v memory %q", c, mem.model)
		}
	})

	t.Run("a choice that cannot be stored says so", func(t *testing.T) {
		mem := &fakeMemory{err: errors.New("read-only file system")}
		if c := resolved(t, all, "", mem); c.RememberErr == nil || c.Model != "qwen3:4b-instruct" {
			t.Fatalf("choice = %+v", c)
		}
	})

	t.Run("nothing that can write", func(t *testing.T) {
		o := NewOllama(tagsServer(t, []installedModel{{Name: "nomic-embed-text:latest"}}).URL, "", 0)
		if o.Available(context.Background()) {
			t.Fatal("an embedder was taken for a writer")
		}
		if !o.Choice().NoChatModel {
			t.Fatal("a daemon with no writer read as unreachable")
		}
	})
}

// logSink is a log written from goroutines and read by the test.
type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// events returns the logged records carrying event name.
func (l *logSink) events(name string) []map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(l.buf.String(), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["event"] == name {
			out = append(out, rec)
		}
	}
	return out
}

func sinkLogger(l *logSink) *slog.Logger {
	return slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// awaitUsable waits for a builder's probe to finish.
func awaitUsable(t *testing.T, b *Builder) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !b.helperUsable() {
		if time.Now().After(deadline) {
			t.Fatal("helper never became usable")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A model the listener configured that is no longer installed is said
// in the log and on the terminal, once; the model in use is logged
// with where it came from.
func TestMissingWriterModelIsReported(t *testing.T) {
	var logs logSink
	o := NewOllama(tagsServer(t, installedSet()).URL, "gone:7b", 0)
	b := NewBuilder(o, sinkLogger(&logs))
	b.ProbeAsync(context.Background())
	awaitUsable(t, b)

	missing := logs.events("writer_model_missing")
	if len(missing) != 1 || missing[0]["model"] != "gone:7b" || missing[0]["source"] != ModelConfigured ||
		missing[0]["using"] != "qwen3:4b-instruct" {
		t.Fatalf("writer_model_missing = %v", missing)
	}
	if replaced := logs.events("writer_model_replaced"); len(replaced) != 0 {
		t.Fatalf("a configured model was reported replaced: %v", replaced)
	}
	usable := logs.events("ollama_usable")
	if len(usable) != 1 || usable[0]["model"] != "qwen3:4b-instruct" || usable[0]["source"] != ModelChosen {
		t.Fatalf("ollama_usable = %v", usable)
	}

	// The terminal is wired after the probe may already have answered;
	// the notice waits for it.
	var notes []string
	b.SetNotify(func(s string) { notes = append(notes, s) })
	if len(notes) != 1 || !strings.Contains(notes[0], "gone:7b") || !strings.Contains(notes[0], "qwen3:4b-instruct") {
		t.Fatalf("terminal notices = %q", notes)
	}
}

// A remembered model that has gone is replaced, and the replacement is
// logged.
func TestReplacedWriterModelIsLogged(t *testing.T) {
	var logs logSink
	mem := &fakeMemory{model: "deleted:4b"}
	o := NewOllama(tagsServer(t, installedSet()).URL, "", 0)
	o.SetModelMemory(mem)
	b := NewBuilder(o, sinkLogger(&logs))
	var mu sync.Mutex
	var notes []string
	b.SetNotify(func(s string) {
		mu.Lock()
		notes = append(notes, s)
		mu.Unlock()
	})
	b.ProbeAsync(context.Background())
	awaitUsable(t, b)

	if m := logs.events("writer_model_missing"); len(m) != 1 || m[0]["source"] != ModelRemembered {
		t.Fatalf("writer_model_missing = %v", m)
	}
	if r := logs.events("writer_model_replaced"); len(r) != 1 || r[0]["from"] != "deleted:4b" || r[0]["to"] != "qwen3:4b-instruct" {
		t.Fatalf("writer_model_replaced = %v", r)
	}
	if mem.WriterModel() != "qwen3:4b-instruct" {
		t.Fatalf("remembered %q", mem.WriterModel())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 || !strings.Contains(notes[0], "deleted:4b") {
		t.Fatalf("terminal notices = %q", notes)
	}
}

// The read-only memory iar doctor checks with reads a remembered model
// but never stores one: a check that stored its choice would pin
// whatever happened to be installed when it ran.
func TestReadOnlyMemoryNeverStores(t *testing.T) {
	all := installedSet()
	mem := &fakeMemory{}
	if c := resolved(t, all, "", ReadOnlyMemory(mem)); c.Model != "qwen3:4b-instruct" || c.Source != ModelChosen {
		t.Fatalf("choice = %+v", c)
	}
	if mem.writes != 0 || mem.model != "" {
		t.Fatalf("a fresh choice was stored: %+v", mem)
	}
	mem = &fakeMemory{model: "deleted:4b"}
	if c := resolved(t, all, "", ReadOnlyMemory(mem)); c.Missing != "deleted:4b" || c.MissingSource != ModelRemembered {
		t.Fatalf("choice = %+v", c)
	}
	if mem.writes != 0 || mem.model != "deleted:4b" {
		t.Fatalf("a missing remembered model was replaced: %+v", mem)
	}
	mem = &fakeMemory{model: "qwen3:8b"}
	if c := resolved(t, all, "", ReadOnlyMemory(mem)); c.Model != "qwen3:8b" || c.Source != ModelRemembered {
		t.Fatalf("the remembered model was not read: %+v", c)
	}
}

// A probe that has to be tried again - the model answered slowly the
// first time - reports a missing model once, not once a try.
func TestModelChoiceIsReportedOnce(t *testing.T) {
	var chats atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"models": installedSet()})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		if chats.Add(1) == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": "OK"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var logs logSink
	b := NewBuilder(NewOllama(srv.URL, "gone:7b", 0), sinkLogger(&logs))
	var notes []string
	b.SetNotify(func(s string) { notes = append(notes, s) })
	if b.probeOnce(context.Background()) {
		t.Fatal("the first probe should have failed")
	}
	if !b.probeOnce(context.Background()) {
		t.Fatal("the second probe should have answered")
	}
	if m := logs.events("writer_model_missing"); len(m) != 1 {
		t.Fatalf("writer_model_missing logged %d times, want once", len(m))
	}
	if len(notes) != 1 {
		t.Fatalf("terminal notices = %q, want one", notes)
	}
}

// eventHook is a log handler that calls at for every record before
// writing it.
type eventHook struct {
	slog.Handler
	at func(event string)
}

func (h eventHook) Handle(ctx context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "event" {
			h.at(a.Value.String())
		}
		return true
	})
	return h.Handler.Handle(ctx, r)
}

func (h eventHook) WithAttrs(attrs []slog.Attr) slog.Handler {
	return eventHook{h.Handler.WithAttrs(attrs), h.at}
}

func (h eventHook) WithGroup(name string) slog.Handler {
	return eventHook{h.Handler.WithGroup(name), h.at}
}

// The ollama_usable line is in the log before anyone can see the
// helper usable: whoever waits for the helper finds the line written.
func TestOllamaUsableIsLoggedFirst(t *testing.T) {
	var logs logSink
	var b *Builder
	var usableAtLog []bool
	log := slog.New(eventHook{slog.NewJSONHandler(&logs, nil), func(event string) {
		if event == "ollama_usable" {
			usableAtLog = append(usableAtLog, b.helperUsable())
		}
	}})
	b = NewBuilder(NewOllama(tagsServer(t, installedSet()).URL, "", 0), log)
	if !b.probeOnce(context.Background()) {
		t.Fatal("the probe failed")
	}
	if len(usableAtLog) != 1 || usableAtLog[0] {
		t.Fatalf("usable when ollama_usable was logged: %v (want one record, logged before)", usableAtLog)
	}
	if !b.helperUsable() {
		t.Fatal("the helper is not usable after the probe")
	}
}
