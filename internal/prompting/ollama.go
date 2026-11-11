package prompting

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Ollama is a minimal client for a local Ollama daemon, used only to polish
// prompts and write short lyrics. The application works fully without it.
type Ollama struct {
	url string
	// configured is the model named in the configuration, empty when
	// the radio chooses for itself.
	configured string
	// memory keeps the radio's own choice across restarts; nil keeps
	// nothing (a fresh choice every run).
	memory ModelMemory
	http   *http.Client
	// mu guards the resolved model, where it came from, and thinkOK.
	mu     sync.Mutex
	model  string
	choice ModelChoice
	// gpuLayers governs the num_gpu sent with every call: positive
	// values put that many layers on the graphics card, -1 lets the
	// daemon place the model, and 0 - the default - is phase-aware:
	// the helper stays entirely on the CPU while the music engine
	// holds the card (a helper load grabbing leftover video memory
	// mid-generation is what pushes the card into out-of-memory), and
	// the daemon places it freely the moment the engine gives the
	// card up for the writer and it empties.
	gpuLayers int
	// engineBusy mirrors whether the music engine currently occupies
	// the graphics card (see gpuLayers).
	engineBusy atomic.Bool
	// thinkOK records whether the resolved model advertises the
	// thinking capability (set by Available).
	thinkOK bool
}

// NewOllama returns a client for the daemon at url. model names the
// writer's model; empty lets the radio choose one from the installed
// models (see chooseWriterModel) and keep it, through the memory set
// with SetModelMemory. gpuLayers pins the model's
// GPU placement (see Ollama.gpuLayers); 0 keeps it entirely off the
// graphics card, which the music engine and the speech-to-text model
// already fill - a helper load grabbing leftover VRAM between generation
// peaks is exactly what pushes the card into out-of-memory.
// SetEngineBusy tells the client whether the music engine currently
// holds the graphics card, which is what the default gpuLayers setting
// keys the helper's placement off. Going busy also asks the daemon to
// unload the helper model right away: its keep-alive is short, but a
// generation cycle spawning against a still-resident helper is exactly
// the out-of-memory the placement rules exist to prevent.
func (o *Ollama) SetEngineBusy(busy bool) {
	if o == nil {
		return
	}
	was := o.engineBusy.Swap(busy)
	if busy && !was && o.gpuLayers == 0 {
		go o.unload()
	}
}

// unload asks the daemon to drop the helper model from memory now,
// best-effort: a keep-alive of zero with no messages is Ollama's
// unload request.
func (o *Ollama) unload() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	model := o.Model()
	if model == "" {
		return
	}
	body, err := json.Marshal(map[string]any{
		"model": model, "messages": []any{}, "keep_alive": 0,
		"stream": false,
	})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(req)
	if err != nil {
		return
	}
	resp.Body.Close()
}

func NewOllama(url, model string, gpuLayers int) *Ollama {
	return &Ollama{
		url:        strings.TrimRight(url, "/"),
		configured: strings.TrimSpace(model),
		gpuLayers:  gpuLayers,
		// A backstop only: every call site passes a context with its
		// own deadline, and those deadlines are the real budgets. Keep
		// it far above any of them, or it silently caps a caller that
		// is patiently waiting out a CPU-bound model.
		http: &http.Client{Timeout: 10 * time.Minute},
	}
}

// SetModelMemory installs where the radio keeps the writer model it
// chose for itself. Call it before the first Available.
func (o *Ollama) SetModelMemory(m ModelMemory) {
	o.mu.Lock()
	o.memory = m
	o.mu.Unlock()
}

// Available checks the daemon is reachable, resolves the model once
// (see resolveLocked) and records whether the model supports thinking.
// It reports false when the daemon cannot be reached or has no model
// that can write.
func (o *Ollama) Available(ctx context.Context) bool {
	models, ok := o.installed(ctx)
	if !ok {
		return false
	}
	o.mu.Lock()
	if o.model == "" && !o.resolveLocked(models) {
		o.mu.Unlock()
		return false
	}
	model, think := o.model, o.thinkOK
	o.mu.Unlock()
	for _, m := range models {
		if m.Name == model && slices.Contains(m.Capabilities, "thinking") {
			think = true
		}
	}
	if !think {
		// Older daemons omit capabilities from /api/tags; /api/show
		// has carried them longer.
		think = o.showSupportsThinking(ctx, model)
	}
	o.mu.Lock()
	o.thinkOK = think
	o.mu.Unlock()
	return true
}

// installedModel is one model the daemon lists.
type installedModel struct {
	Name         string   `json:"name"`
	Size         int64    `json:"size"`
	Capabilities []string `json:"capabilities"`
}

// installed lists the daemon's models, reporting false when it cannot
// be asked.
func (o *Ollama) installed(ctx context.Context) ([]installedModel, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.url+"/api/tags", nil)
	if err != nil {
		return nil, false
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var tags struct {
		Models []installedModel `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return nil, false
	}
	return tags.Models, true
}

// showSupportsThinking asks /api/show whether the resolved model
// advertises the thinking capability (best-effort).
func (o *Ollama) showSupportsThinking(ctx context.Context, model string) bool {
	body, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url+"/api/show", bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var show struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&show); err != nil {
		return false
	}
	for _, c := range show.Capabilities {
		if c == "thinking" {
			return true
		}
	}
	return false
}

// Model reports the resolved model name ("" before Available has
// resolved one).
func (o *Ollama) Model() string {
	if o == nil {
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.model
}

// Choice reports which model writes and where it came from.
func (o *Ollama) Choice() ModelChoice {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.choice
}

// ChatOpts tunes one chat call. Zero values keep the defaults the
// simple Chat call has always used.
type ChatOpts struct {
	// Format is a JSON schema constraint on the reply.
	Format any
	// Temperature overrides the default 0.7 when non-zero.
	Temperature float64
	// TopP, MinP and RepeatPenalty are passed through when non-zero.
	TopP          float64
	MinP          float64
	RepeatPenalty float64
	// NumPredict caps the reply length; NumCtx sets the context window.
	NumPredict int
	NumCtx     int
	// Think toggles the model's thinking phase; nil leaves the model's
	// default. Ignored for models without the capability.
	Think *bool
	// KeepAliveSeconds keeps the model loaded after the call, so a
	// pipeline of calls avoids a reload each time. Zero unloads
	// immediately, which is kindest to the music engine's VRAM.
	KeepAliveSeconds int
}

// ChatJSON sends one exchange with a JSON schema constraint on the
// reply (Ollama's format parameter), returning the raw JSON text.
func (o *Ollama) ChatJSON(ctx context.Context, system, user string, schema any) (string, error) {
	return o.ChatWith(ctx, system, user, ChatOpts{Format: schema})
}

// Chat sends one system+user exchange and returns the reply text.
func (o *Ollama) Chat(ctx context.Context, system, user string) (string, error) {
	return o.ChatWith(ctx, system, user, ChatOpts{})
}

// ChatWith sends one exchange with per-call options.
func (o *Ollama) ChatWith(ctx context.Context, system, user string, opts ChatOpts) (string, error) {
	if o.Model() == "" && !o.Available(ctx) {
		return "", fmt.Errorf("ollama unavailable")
	}
	o.mu.Lock()
	model, thinkOK := o.model, o.thinkOK
	o.mu.Unlock()
	stream := false
	options := map[string]any{"temperature": 0.7}
	switch {
	case o.gpuLayers > 0:
		options["num_gpu"] = o.gpuLayers
	case o.gpuLayers == 0 && o.engineBusy.Load():
		options["num_gpu"] = 0
		// gpuLayers 0 with the engine off the card, and -1 always: no
		// num_gpu at all, the daemon places the model itself.
	}
	if opts.Temperature != 0 {
		options["temperature"] = opts.Temperature
	}
	if opts.TopP != 0 {
		options["top_p"] = opts.TopP
	}
	if opts.MinP != 0 {
		options["min_p"] = opts.MinP
	}
	if opts.RepeatPenalty != 0 {
		options["repeat_penalty"] = opts.RepeatPenalty
	}
	if opts.NumPredict != 0 {
		options["num_predict"] = opts.NumPredict
	}
	if opts.NumCtx != 0 {
		options["num_ctx"] = opts.NumCtx
	}
	payload := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"stream":     &stream,
		"keep_alive": opts.KeepAliveSeconds,
		"options":    options,
	}
	if thinkOK {
		// Thinking is strictly opt-in. Left to the model's default, a
		// thinking model spends its entire num_predict budget on the
		// thinking channel and returns EMPTY content - measured on this
		// machine's model: 150/150 tokens of "Thinking Process:" and
		// zero reply, where the same call with think:false returned
		// full lyrics. That single omission read as "ollama: empty
		// reply" on every helper call and kept the lyric writer
		// delivering nothing while looking merely flaky.
		think := false
		if opts.Think != nil {
			think = *opts.Think
		}
		payload["think"] = think
	}
	if opts.Format != nil {
		payload["format"] = opts.Format
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	reply := strings.TrimSpace(out.Message.Content)
	if reply == "" {
		return "", fmt.Errorf("ollama: empty reply")
	}
	return reply, nil
}
