package acestep

import (
	"context"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"iar/internal/state"
)

func writeFile(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Once the radio has a song, the engine's own copy goes; a song it
// could not read stays, and so does every other file.
func TestTheEnginesCopyGoesOnceTheSongIsFetched(t *testing.T) {
	for _, tc := range []struct {
		name string
		wav  []byte
		kept bool
	}{
		{"fetched", testWAV(4800), false},
		{"unreadable", []byte("not a wav"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := t.TempDir()
			song := writeFile(t, filepath.Join(engineAudioDir(engine), "one.wav"), []byte("x"))
			other := writeFile(t, filepath.Join(engineAudioDir(engine), "two.wav"), []byte("x"))
			srv := httptest.NewServer((&fakeServer{t: t, wavBytes: tc.wav, file: song}).handler())
			defer srv.Close()
			c := NewClient(srv.URL)
			c.PollInterval = time.Millisecond
			c.AudioDir = engineAudioDir(engine)

			_, err := c.Generate(context.Background(), GenerateRequest{Prompt: "lofi"})
			if (err != nil) != tc.kept {
				t.Fatalf("generate: %v", err)
			}
			if exists(song) != tc.kept {
				t.Fatalf("the engine's copy exists = %v, want %v", exists(song), tc.kept)
			}
			if !exists(other) {
				t.Fatal("a song that was not fetched was removed")
			}
		})
	}
}

// The path comes out of the engine's answer, so only a WAV directly in
// the engine's own folder is ever removed.
func TestOnlyTheEnginesOwnAudioIsRemoved(t *testing.T) {
	root := t.TempDir()
	dir := engineAudioDir(filepath.Join(root, "engine"))
	link := func(p string) string { return "/v1/audio?path=" + url.QueryEscape(p) }

	outside := writeFile(t, filepath.Join(root, "music", "keep.wav"), []byte("x"))
	nested := writeFile(t, filepath.Join(dir, "sub", "keep.wav"), []byte("x"))
	notAudio := writeFile(t, filepath.Join(dir, "keep.txt"), []byte("x"))
	for _, p := range []string{outside, nested, notAudio} {
		dropEngineAudio(dir, link(p))
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
	climbing := dir + "/../../../../../music/keep.wav"
	dropEngineAudio(dir, link(climbing))
	if !exists(outside) {
		t.Error("a path climbing out of the folder was followed")
	}

	song := writeFile(t, filepath.Join(dir, "song.wav"), []byte("x"))
	dropEngineAudio("", link(song))
	if !exists(song) {
		t.Error("a song was removed though the folder is unknown")
	}
	// The engine reports its resolved path; the data directory may be
	// reached through a link.
	linked := filepath.Join(root, "linked")
	if err := os.Symlink(filepath.Join(root, "engine"), linked); err != nil {
		t.Fatal(err)
	}
	dropEngineAudio(engineAudioDir(linked), link(song))
	if exists(song) {
		t.Error("the engine's copy stayed behind a linked data directory")
	}
}

func TestLeftoverEngineAudioIsSwept(t *testing.T) {
	dir := engineAudioDir(t.TempDir())
	if n, _ := sweepEngineAudio(dir); n != 0 {
		t.Fatalf("swept %d files from a folder that does not exist", n)
	}
	a := writeFile(t, filepath.Join(dir, "a.wav"), []byte("1234"))
	b := writeFile(t, filepath.Join(dir, "b.WAV"), []byte("12"))
	keep := writeFile(t, filepath.Join(dir, "notes.txt"), []byte("x"))
	nested := writeFile(t, filepath.Join(dir, "sub", "c.wav"), []byte("x"))
	n, size := sweepEngineAudio(dir)
	if n != 2 || size != 6 {
		t.Fatalf("swept %d files, %d bytes; want 2 and 6", n, size)
	}
	if exists(a) || exists(b) || !exists(keep) || !exists(nested) {
		t.Fatal("the sweep removed the wrong files")
	}
}

// A remote knows its engine's folder from the daemon's own record, so
// the client it builds cleans up after itself.
func TestTheRemotesClientKnowsTheEnginesFolder(t *testing.T) {
	dir, err := state.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := NewRemote(dir, "iar", filepath.Join(t.TempDir(), "d.log"), quietLogger())
	r.setState(state.EngineState{PID: 1, Port: 1, EngineDir: "/opt/engine"}, false)
	if want := engineAudioDir("/opt/engine"); r.client.AudioDir != want {
		t.Fatalf("client's folder = %q, want %q", r.client.AudioDir, want)
	}
}
