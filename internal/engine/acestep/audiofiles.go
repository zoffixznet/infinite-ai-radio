package acestep

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// The engine writes every finished song to a file of its own, some
// thirty megabytes of uncompressed audio, and serves it from there. Its
// own cleanup waits a day before it touches one and only runs while the
// engine does - and the radio stops the engine after every batch, so
// that day never comes. Nothing reads a file again once the radio has
// the song, so the radio removes them itself: each one as it is
// fetched, and whatever was left behind before the engine starts.

// engineAudioDir is the folder the engine writes finished songs to.
func engineAudioDir(engineDir string) string {
	if engineDir == "" {
		return ""
	}
	return filepath.Join(engineDir, ".cache", "acestep", "tmp", "api_audio")
}

// dropEngineAudio removes the file behind a song's download link. Only
// a WAV directly inside dir is ever touched: the path comes out of the
// engine's answer, and anything else in it is left alone. A file that
// cannot be removed is no reason to lose the song; the next sweep gets
// it.
func dropEngineAudio(dir, fileURL string) {
	if dir == "" {
		return
	}
	u, err := url.Parse(fileURL)
	if err != nil {
		return
	}
	path := u.Query().Get("path")
	if !filepath.IsAbs(path) || !isEngineAudio(path) || !sameDir(filepath.Dir(path), dir) {
		return
	}
	os.Remove(path)
}

// sameDir compares folders as the filesystem does: the engine reports
// its own resolved path, which differs from the radio's when the data
// directory is reached through a link.
func sameDir(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

// sweepEngineAudio removes every song left in dir, reporting how many
// and how much. It is only safe while no engine is running.
func sweepEngineAudio(dir string) (files int, size int64) {
	if dir == "" {
		return 0, 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !isEngineAudio(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || os.Remove(filepath.Join(dir, e.Name())) != nil {
			continue
		}
		files++
		size += info.Size()
	}
	return files, size
}

func isEngineAudio(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".wav")
}
