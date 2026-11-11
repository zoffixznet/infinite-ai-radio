package prompting

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

// This file decides which installed model writes the radio's lyrics
// and names its songs, once, and keeps that decision. Leaving it to
// the order the daemon lists its models in made the writer whichever
// model was pulled last: installing a model for some unrelated purpose
// quietly replaced it, and a small model that answers a request for
// Tagalog in English half the time became the writer without a word in
// the log.

// Where the writer's model came from.
const (
	// ModelConfigured is a model named in the configuration
	// (ollama.model).
	ModelConfigured = "configured"
	// ModelRemembered is a model the radio chose on an earlier start
	// and kept.
	ModelRemembered = "remembered"
	// ModelChosen is a model chosen from the installed ones on this
	// start.
	ModelChosen = "chosen"
)

// ModelMemory keeps the writer model the radio chose for itself across
// restarts. The state directory implements it.
type ModelMemory interface {
	WriterModel() string
	SetWriterModel(name string) error
}

// ReadOnlyMemory reads a remembered choice but never stores one, for
// checks that must not change what the radio will do next.
func ReadOnlyMemory(m ModelMemory) ModelMemory { return readOnlyMemory{m} }

type readOnlyMemory struct{ m ModelMemory }

func (r readOnlyMemory) WriterModel() string              { return r.m.WriterModel() }
func (r readOnlyMemory) SetWriterModel(name string) error { return nil }

// ModelChoice says which model writes, where it came from, and what
// went missing on the way.
type ModelChoice struct {
	// Model is the model in use; Source is ModelConfigured,
	// ModelRemembered or ModelChosen.
	Model  string
	Source string
	// Missing names a configured or remembered model that is no longer
	// installed, and MissingSource says which of the two it was. The
	// run writes with Model instead: a configured name is never
	// overwritten, a remembered one is replaced by the new choice.
	Missing       string
	MissingSource string
	// RememberErr is set when a fresh choice could not be stored; the
	// next start then chooses again (by the same rule).
	RememberErr error
	// NoChatModel reports a daemon that answered but has no installed
	// model able to write.
	NoChatModel bool
}

// resolveLocked settles the model for this client, once (o.mu held):
// the configured model; else the one the radio chose before and
// remembered; else a fresh deterministic choice, which is remembered.
// A configured or remembered model that is no longer installed is not
// silently swapped: the choice records it as missing, and the caller
// says so where the listener looks.
func (o *Ollama) resolveLocked(models []installedModel) bool {
	var c ModelChoice
	switch {
	case o.configured != "":
		if name, ok := findInstalled(models, o.configured); ok {
			c.Model, c.Source = name, ModelConfigured
		} else {
			c.Missing, c.MissingSource = o.configured, ModelConfigured
		}
	case o.memory != nil:
		if prev := strings.TrimSpace(o.memory.WriterModel()); prev != "" {
			if name, ok := findInstalled(models, prev); ok {
				c.Model, c.Source = name, ModelRemembered
			} else {
				c.Missing, c.MissingSource = prev, ModelRemembered
			}
		}
	}
	if c.Model == "" {
		c.Model = chooseWriterModel(models)
		if c.Model == "" {
			o.choice = ModelChoice{NoChatModel: true, Missing: c.Missing, MissingSource: c.MissingSource}
			return false
		}
		c.Source = ModelChosen
		// Only the radio's own choice is remembered. A configured model
		// that has gone missing is the listener's decision: this run
		// borrows a fresh choice and leaves the configuration, and the
		// memory, as they were.
		if o.configured == "" && o.memory != nil {
			c.RememberErr = o.memory.SetWriterModel(c.Model)
		}
	}
	o.model, o.choice = c.Model, c
	return true
}

// findInstalled matches a model name against the installed ones, the
// way the daemon reads a name: without regard to case, with the
// default registry and namespace optional ("registry.ollama.ai/library/
// qwen3:8b" is "qwen3:8b"), and a name without a tag meaning its
// ":latest". The installed model's own name is returned.
func findInstalled(models []installedModel, want string) (string, bool) {
	key := modelKey(want)
	if key == "" {
		return "", false
	}
	for _, m := range models {
		if m.Name == want {
			return m.Name, true
		}
	}
	for _, m := range models {
		if modelKey(m.Name) == key {
			return m.Name, true
		}
	}
	return "", false
}

// modelKey is the form of a model name two spellings of the same model
// share: lowercased, the default registry and namespace dropped, and
// the default tag added.
func modelKey(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimPrefix(n, "registry.ollama.ai/")
	n = strings.TrimPrefix(n, "library/")
	if n == "" {
		return ""
	}
	if !strings.Contains(n[strings.LastIndex(n, "/")+1:], ":") {
		n += ":latest"
	}
	return n
}

// nonChatMarkers mark installed models that cannot write a song: text
// embedders and rerankers, safety classifiers ("llama-guard",
// "granite-guardian"), code models, vision and OCR models ("qwen3-vl",
// "llava"), and speech recognizers. A name is enough to tell them; the
// capabilities the daemon reports, when it reports them, rule out the
// rest (a model that cannot complete text cannot write).
var nonChatMarkers = []string{
	"embed", "rerank", "guard", "code", "vision", "whisper", "llava",
	"ocr", "-vl", "vl:",
}

// chatModel reports whether an installed model can write lyrics.
func chatModel(m installedModel) bool {
	name := strings.ToLower(m.Name)
	for _, marker := range nonChatMarkers {
		if strings.Contains(name, marker) {
			return false
		}
	}
	return len(m.Capabilities) == 0 || slices.Contains(m.Capabilities, "completion")
}

var (
	// qwen3Family matches the Qwen3 family itself, in the library's
	// name ("qwen3:4b") and in custom builds ("my-qwen3-4b-instruct"),
	// but not its later relatives ("qwen3.5", "qwen35").
	qwen3Family = regexp.MustCompile(`(^|[/:_-])qwen3([:_-]|$)`)
	// qwen3Size picks the 4B or 8B parameter count out of a name
	// ("4b-instruct", "-8b-") without mistaking 14B or 1.7B for them.
	qwen3Size = regexp.MustCompile(`(^|[^0-9.])([48])b([^a-z0-9]|$)`)
)

// writerTier ranks a chat model as a lyric writer; lower is better.
//
//	0  qwen3:4b-instruct - the model the writer's prompts were tuned
//	   on: it follows a language instruction (over a thousand Tagalog
//	   songs in the songbook, not one English sheet among them), keeps
//	   to the section format, and fits on a graphics card shared with
//	   the music engine.
//	1  other Qwen3 4B/8B instruct tags from the library
//	   ("qwen3:4b-instruct-2507-q8_0") - the same model, other builds.
//	2  Qwen3 4B/8B instruct builds under other names - the same
//	   weights, but a custom build may carry its own system prompt, so
//	   the library's own tags come first.
//	3  Qwen3 4B/8B from the library, the thinking variants: good
//	   writers with thinking switched off, which every call does.
//	4  other Qwen3 4B/8B builds.
//	5  everything else.
//
// Smaller Qwen3 models (1.7B, 0.6B) are deliberately not on the list:
// asked for Tagalog, the 1.7B model answered in English for 37 and 43
// of two 80-song batches.
func writerTier(name string) int {
	n := strings.ToLower(name)
	if n == "qwen3:4b-instruct" {
		return 0
	}
	if !qwen3Family.MatchString(n) || !qwen3Size.MatchString(n) {
		return 5
	}
	library := strings.HasPrefix(n, "qwen3:")
	switch instruct := strings.Contains(n, "instruct"); {
	case instruct && library:
		return 1
	case instruct:
		return 2
	case library:
		return 3
	default:
		return 4
	}
}

// writerSizeCap bounds the on-disk size of a model the radio picks
// for itself from outside the ranked list: a larger model rarely fits
// on a graphics card shared with the music engine, and on the
// processor it takes minutes per song. It is 8 GB the way "ollama
// list" counts (thousands, not 1024s), so a model listed there as
// 8.4 GB is over it.
const writerSizeCap = 8_000_000_000

// chooseWriterModel picks the writer from the installed models, the
// same way every time and never by when a model was installed: chat
// models only; the ranked list first (see writerTier), 4B before 8B
// within a rank and then by name; past the list, the largest model up
// to writerSizeCap (a bigger model writes better, and size is the one
// measure every model has), then models of unknown size, then the
// rest smallest first - each by name on a tie. "" when no installed
// model can write.
func chooseWriterModel(models []installedModel) string {
	var cands []installedModel
	for _, m := range models {
		if m.Name != "" && chatModel(m) {
			cands = append(cands, m)
		}
	}
	if len(cands) == 0 {
		return ""
	}
	fit := func(m installedModel) int {
		switch {
		case m.Size > 0 && m.Size <= writerSizeCap:
			return 0
		case m.Size <= 0:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		ta, tb := writerTier(a.Name), writerTier(b.Name)
		if ta != tb {
			return ta < tb
		}
		if ta < 5 {
			pa := qwen3Size.FindStringSubmatch(strings.ToLower(a.Name))
			pb := qwen3Size.FindStringSubmatch(strings.ToLower(b.Name))
			if len(pa) > 2 && len(pb) > 2 && pa[2] != pb[2] {
				return pa[2] < pb[2] // "4" before "8"
			}
			return a.Name < b.Name
		}
		if fa, fb := fit(a), fit(b); fa != fb {
			return fa < fb
		}
		switch {
		case fit(a) == 0 && a.Size != b.Size:
			return a.Size > b.Size
		case fit(a) == 2 && a.Size != b.Size:
			return a.Size < b.Size
		}
		return a.Name < b.Name
	})
	return cands[0].Name
}
