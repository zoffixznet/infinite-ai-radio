package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"iar/internal/config"
	"iar/internal/prompting"
	"iar/internal/state"
)

// fakeOllama lists models and answers every chat with "OK".
func fakeOllama(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	var list []map[string]any
	for _, m := range models {
		list = append(list, map[string]any{"name": m, "size": 2 << 30, "capabilities": []string{"completion"}})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"models": list})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": "OK"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// doctorLine is one line the doctor printed.
type doctorLine struct {
	ok     bool
	detail string
}

// runCheckOllama runs the doctor's Ollama check and returns its lines
// by name.
func runCheckOllama(t *testing.T, cfg config.Ollama, mem prompting.ModelMemory) map[string]doctorLine {
	t.Helper()
	lines := map[string]doctorLine{}
	checkOllama(context.Background(), cfg, mem, func(name string, ok bool, detail string) {
		lines[name] = doctorLine{ok, detail}
	})
	return lines
}

// iar doctor shows the writer's model and where it came from, and never
// stores a choice: the radio makes that on its own start.
func TestDoctorNeverStoresAChoice(t *testing.T) {
	srv := fakeOllama(t, "qwen3:8b", "qwen3:4b-instruct")
	dir, err := state.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	lines := runCheckOllama(t, config.Ollama{URL: srv.URL}, dir)
	if w := lines["writer model"]; !w.ok || !strings.Contains(w.detail, "qwen3:4b-instruct") || !strings.Contains(w.detail, "chosen") {
		t.Fatalf("writer model line = %+v", w)
	}
	if got := dir.WriterModel(); got != "" {
		t.Fatalf("the doctor stored %q as the writer", got)
	}

	if err := dir.SetWriterModel("gone:4b"); err != nil {
		t.Fatal(err)
	}
	lines = runCheckOllama(t, config.Ollama{URL: srv.URL}, dir)
	if w := lines["writer model"]; !w.ok || !strings.Contains(w.detail, "gone:4b") || !strings.Contains(w.detail, "qwen3:4b-instruct") {
		t.Fatalf("writer model line for a remembered model that is gone = %+v", w)
	}
	if got := dir.WriterModel(); got != "gone:4b" {
		t.Fatalf("the doctor replaced the remembered model with %q", got)
	}

	lines = runCheckOllama(t, config.Ollama{URL: srv.URL, Model: "gone:7b"}, dir)
	if w := lines["writer model"]; w.ok || !strings.Contains(w.detail, "gone:7b") || !strings.Contains(w.detail, "ollama.model") {
		t.Fatalf("writer model line for a configured model that is gone = %+v", w)
	}
	if got := dir.WriterModel(); got != "gone:4b" {
		t.Fatalf("the doctor touched the remembered model: %q", got)
	}
}

func TestWriterModelDetail(t *testing.T) {
	for _, tc := range []struct {
		c    prompting.ModelChoice
		want []string
	}{
		{prompting.ModelChoice{Model: "a:1b", Source: prompting.ModelConfigured}, []string{"a:1b", "set by ollama.model"}},
		{prompting.ModelChoice{Model: "a:1b", Source: prompting.ModelRemembered}, []string{"a:1b", "chosen by the radio and kept", "ollama.model"}},
		{prompting.ModelChoice{Model: "a:1b", Source: prompting.ModelChosen}, []string{"a:1b", "chosen from the installed models", "ollama.model"}},
		{prompting.ModelChoice{Model: "a:1b", Source: prompting.ModelChosen, Missing: "b:2b", MissingSource: prompting.ModelConfigured},
			[]string{"b:2b (ollama.model) is not installed", "written with a:1b"}},
		{prompting.ModelChoice{Model: "a:1b", Source: prompting.ModelChosen, Missing: "b:2b", MissingSource: prompting.ModelRemembered},
			[]string{"b:2b, chosen earlier, is no longer installed", "switches to a:1b", "ollama.model"}},
	} {
		got := writerModelDetail(tc.c)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("writerModelDetail(%+v) = %q, missing %q", tc.c, got, w)
			}
		}
	}
}

// syncBuffer is a buffer written from goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// iar export prints what the lyric writer needs the listener to know -
// here, a configured model that is not installed - among its progress
// lines; the log alone is a file nobody is watching.
func TestExportShowsWriterNotices(t *testing.T) {
	srv := fakeOllama(t, "qwen3:4b-instruct")
	dir, err := state.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{
		cfg:    config.Config{Ollama: config.Ollama{Enabled: true, URL: srv.URL, Model: "gone:7b"}},
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		stateD: dir,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out syncBuffer
	b := a.exportBuilder(ctx, false, &out)
	if !b.AwaitHelper(ctx, 10*time.Second) {
		t.Fatal("the helper never answered")
	}
	if got := out.String(); !strings.Contains(got, "gone:7b") || !strings.Contains(got, "qwen3:4b-instruct") {
		t.Fatalf("export printed %q", got)
	}
}
