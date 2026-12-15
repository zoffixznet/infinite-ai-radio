// Package engine defines the music generation interface implemented by the
// concrete engines (the ACE-Step sidecar and test doubles).
package engine

import (
	"context"
	"time"

	"iar/internal/audio"
)

// InstrumentalLyrics is the lyric value that forces an instrumental track.
const InstrumentalLyrics = "[Instrumental]"

// Spec describes one track to generate.
type Spec struct {
	// Prompt is the music description (genre, mood, instrumentation).
	Prompt string
	// Lyrics holds real lyrics for vocal tracks, or InstrumentalLyrics.
	Lyrics string
	// SampleQuery, when non-empty, asks the engine to invent both the
	// detailed caption and lyrics from this natural-language description.
	// Used for vocal tracks when no lyric writer is available locally.
	SampleQuery string
	// Seconds is the requested track duration.
	Seconds int
	// ExactSeconds asks for exactly Seconds of audio instead of
	// letting the engine's planner choose a length that suits the
	// material. It is for the rare caller that needs a specific
	// duration - the short first track that gets music playing
	// sooner - not for ordinary songs.
	ExactSeconds bool
	// Seed pins the random seed; -1 means random.
	Seed int64

	// Structured constraints the engine honours directly (all optional;
	// zero values leave the choice to the model).
	BPM           int
	KeyScale      string // "C major", "F# minor", ...
	TimeSignature string // "2", "3", "4" or "6"
	VocalLanguage string // ISO code for sung vocals
	// VocalLanguageName is the listener's own wording for that
	// language, kept for display: languages the engine has no tag for
	// are still sung, and only this field remembers which one it was.
	VocalLanguageName string
	// Title and Subtitle are the song's display names, decided when its
	// words were written and carried here so they reach the plan, the
	// rendered file and every interface without anything having to name
	// the song later. Empty for engine-invented words and instrumental
	// pieces, which take a deterministic name from the prompt instead.
	Title    string
	Subtitle string
	// Premise is the subject the song's words were written from, kept
	// with the song so what it is about can be traced afterwards. The
	// engine itself never sees it.
	Premise string
	// NegativePrompt lists what the music must avoid; it drives the
	// engine's planner-side negative conditioning.
	NegativePrompt string
	// LMCfgScale raises planner guidance when negatives are present
	// (0 keeps the engine default).
	LMCfgScale float64
}

// Vocal reports whether the spec asks for sung vocals.
func (s Spec) Vocal() bool {
	return s.SampleQuery != "" || (s.Lyrics != "" && s.Lyrics != InstrumentalLyrics)
}

// Track is one generated track in the internal PCM format.
type Track struct {
	// ID identifies the track for remote serving; the player assigns it
	// when the track enters the stream.
	ID string
	// Samples are interleaved s16le samples at 48 kHz stereo.
	Samples []int16
	// Spec is the request that produced the track.
	Spec Spec
	// Prompt and Lyrics are the values the engine actually used (it may
	// enhance or invent them).
	Prompt string
	Lyrics string
	// Title and Subtitle are the short display names shown on lock
	// screens and car displays (a 2-4 word name and a genre/mood line).
	// They are set once, before the track enters the stream, from the
	// name written with its words; nothing renames a track afterwards
	// except a listener asking for it.
	Title    string
	Subtitle string
	// Seed reports the seed(s) used, when known.
	Seed string
	// GenTime is how long generation took.
	GenTime time.Duration
}

// Duration reports the track's play time.
func (t *Track) Duration() time.Duration {
	frames := len(t.Samples) / audio.Channels
	return time.Duration(float64(frames) / audio.SampleRate * float64(time.Second))
}

// Engine produces tracks. Implementations must be safe for use from one
// goroutine at a time; callers serialize.
type Engine interface {
	// Name identifies the engine in logs and status displays.
	Name() string
	// Generate renders one track, blocking until done or ctx ends.
	Generate(ctx context.Context, spec Spec) (*Track, error)
	// Ready reports whether the engine can currently generate.
	Ready() bool
}

// Plan is a fully planned track that has not been rendered yet: the
// planner's metadata, the words, and the audio codes that are the
// song's score. Rendering a plan needs only the diffusion model.
type Plan struct {
	// Spec is the request the plan was made for.
	Spec Spec
	// Caption is the final music description the planner settled on.
	Caption string
	// Lyrics are the words that will be sung (or the instrumental
	// marker).
	Lyrics string
	// AudioCodes is the planner's audio-code string for the whole song.
	AudioCodes string
	// Seconds is the planned track length, derived from the song.
	Seconds float64
	// BPM, KeyScale and TimeSignature are the planner's final values.
	BPM           int
	KeyScale      string
	TimeSignature string
}
