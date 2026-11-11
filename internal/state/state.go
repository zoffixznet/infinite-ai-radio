// Package state manages the small runtime state files shared between the
// player's processes: the engine daemon's state file, advisory locks, the client
// heartbeat that keeps the daemon alive, and rolling phase-duration
// measurements used for progress estimates.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Dir wraps the state directory under the data dir.
type Dir struct {
	path string
}

// NewDir returns the state directory handle, creating the directory.
func NewDir(dataDir string) (Dir, error) {
	p := filepath.Join(dataDir, "state")
	if err := os.MkdirAll(p, 0o755); err != nil {
		return Dir{}, err
	}
	return Dir{path: p}, nil
}

// Path returns the directory path.
func (d Dir) Path() string { return d.path }

func (d Dir) engineFile() string    { return filepath.Join(d.path, "engine.json") }
func (d Dir) heartbeatFile() string { return filepath.Join(d.path, "heartbeat") }

// beatsDir holds one heartbeat file per live client, named by process
// id. The single shared heartbeat above answers "is anyone still
// using the daemon" for the daemon's own idle timer; only per-client
// files can answer "is anyone ELSE using it", which is what a client
// about to stop the daemon needs to know.
func (d Dir) beatsDir() string { return filepath.Join(d.path, "heartbeats") }

// EngineState describes a running (or starting) engine daemon.
type EngineState struct {
	// PID is the daemon process id.
	PID int `json:"pid"`
	// Port is the localhost port the engine API listens on.
	Port int `json:"port"`
	// EngineDir is the engine install the daemon serves.
	EngineDir string `json:"engine_dir"`
	// Started is when the daemon started.
	Started time.Time `json:"started"`
}

// WriteEngineState atomically records the daemon state.
func (d Dir) WriteEngineState(st EngineState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := d.enginePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, d.enginePath())
}

func (d Dir) enginePath() string { return d.engineFile() }

// ReadEngineState returns the recorded daemon state, or ok=false when none
// exists or it is unreadable.
func (d Dir) ReadEngineState() (EngineState, bool) {
	data, err := os.ReadFile(d.enginePath())
	if err != nil {
		return EngineState{}, false
	}
	var st EngineState
	if err := json.Unmarshal(data, &st); err != nil {
		return EngineState{}, false
	}
	return st, st.PID > 0 && st.Port > 0
}

// RemoveEngineState deletes the daemon state file unconditionally. Only
// a caller that has just verified ownership should use it; everything
// else wants RemoveEngineStateIf.
func (d Dir) RemoveEngineState() { os.Remove(d.enginePath()) }

// RemoveEngineStateIf unlinks the daemon state only when it still
// describes pid, or when the recorded daemon is dead so the file is
// stale anyway. Without the check a departing daemon deletes its
// SUCCESSOR's record, leaving a live engine that no client can find and
// no command can stop - and its several gigabytes of GPU memory pinned
// until the machine is rebooted.
func (d Dir) RemoveEngineStateIf(pid int) {
	st, ok := d.ReadEngineState()
	if !ok || st.PID == pid || !PIDAlive(st.PID) {
		os.Remove(d.enginePath())
	}
}

func (d Dir) writerModelFile() string { return filepath.Join(d.path, "writer-model") }

// WriterModel returns the lyric writer's model the radio chose for
// itself on an earlier start, or "" when it has not chosen one. A
// model named in the configuration never lands here: this is only the
// radio's own choice, kept so that a model installed later for some
// other purpose cannot quietly become the writer.
func (d Dir) WriterModel() string {
	data, err := os.ReadFile(d.writerModelFile())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// SetWriterModel remembers the lyric writer's model the radio chose,
// atomically, so the next start uses the same one.
func (d Dir) SetWriterModel(name string) error {
	tmp := d.writerModelFile() + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.TrimSpace(name)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, d.writerModelFile())
}

func (d Dir) sessionFile() string { return filepath.Join(d.path, "session.json") }

// CurrentSession records which session a player is playing.
type CurrentSession struct {
	// Name is the session name.
	Name string `json:"name"`
	// PID is the player process.
	PID int `json:"pid"`
	// Since is when the session started playing.
	Since time.Time `json:"since"`
}

// WriteCurrentSession atomically records the playing session.
func (d Dir) WriteCurrentSession(cs CurrentSession) error {
	data, err := json.MarshalIndent(cs, "", "  ")
	if err != nil {
		return err
	}
	tmp := d.sessionFile() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, d.sessionFile())
}

// ReadCurrentSession returns the last recorded playing session; Playing
// reports whether that player process is still alive.
func (d Dir) ReadCurrentSession() (cs CurrentSession, playing bool) {
	data, err := os.ReadFile(d.sessionFile())
	if err != nil {
		return CurrentSession{}, false
	}
	if err := json.Unmarshal(data, &cs); err != nil || cs.Name == "" {
		return CurrentSession{}, false
	}
	return cs, PIDAlive(cs.PID)
}

// ForgetSession clears the recorded playing session when it names name.
func (d Dir) ForgetSession(name string) {
	cs, _ := d.ReadCurrentSession()
	if cs.Name == name {
		os.Remove(d.sessionFile())
	}
}

// PIDAlive reports whether a process with the given pid exists.
func PIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return pidAlive(pid)
}

// Heartbeat updates this process's heartbeat, both in the shared file
// the daemon's idle timer reads and in this client's own file, so
// other clients can tell this one apart from themselves.
func (d Dir) Heartbeat() error {
	if err := os.MkdirAll(d.beatsDir(), 0o755); err == nil {
		touch(filepath.Join(d.beatsDir(), strconv.Itoa(os.Getpid())))
	}
	return touch(d.heartbeatFile())
}

// HeartbeatShared updates only the shared heartbeat, without claiming
// to be a client. The daemon uses it for the grace period before its
// first real client arrives: a daemon that counted as its own client
// would forbid every player from ever stopping it.
func (d Dir) HeartbeatShared() error {
	return touch(d.heartbeatFile())
}

// touch creates the file if needed and stamps it with the current time.
func touch(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	f.Close()
	now := time.Now()
	return os.Chtimes(path, now, now)
}

// OtherClientBeat reports whether some OTHER live process has used the
// engine daemon within fresh. A client that is about to stop the
// daemon asks this first: the daemon is shared, and stopping one that
// another process is generating on kills that generation outright.
// Heartbeats left by processes that have since died are cleaned up
// here rather than keeping a daemon alive for nobody.
func (d Dir) OtherClientBeat(fresh time.Duration) bool {
	entries, err := os.ReadDir(d.beatsDir())
	if err != nil {
		return false
	}
	self := os.Getpid()
	// The daemon is what is being kept alive, never a reason to keep
	// it alive.
	daemon := 0
	if st, ok := d.ReadEngineState(); ok {
		daemon = st.PID
	}
	other := false
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self || (daemon != 0 && pid == daemon) {
			continue
		}
		if !PIDAlive(pid) {
			os.Remove(filepath.Join(d.beatsDir(), e.Name()))
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if time.Since(info.ModTime()) <= fresh {
			other = true
		}
	}
	return other
}

// DropHeartbeat removes this process's heartbeat, so a client that
// exits cleanly stops counting as a reason to keep the daemon up.
func (d Dir) DropHeartbeat() {
	os.Remove(filepath.Join(d.beatsDir(), strconv.Itoa(os.Getpid())))
}

// HeartbeatAge reports how long ago a client last heartbeat. Returns a
// large value when no heartbeat exists.
func (d Dir) HeartbeatAge() time.Duration {
	fi, err := os.Stat(d.heartbeatFile())
	if err != nil {
		return 24 * time.Hour
	}
	return time.Since(fi.ModTime())
}

// Lock is a held advisory file lock.
type Lock struct {
	f *os.File
}

// ErrLocked reports that another process holds the lock.
var ErrLocked = errors.New("already locked by another process")

// AcquireLock takes an exclusive advisory lock on name inside the state
// dir. When block is false and the lock is held elsewhere, ErrLocked is
// returned immediately.
func (d Dir) AcquireLock(name string, block bool) (*Lock, error) {
	f, err := os.OpenFile(filepath.Join(d.path, name), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := flock(f, block); err != nil {
		f.Close()
		return nil, err
	}
	// Record the holder for friendly error messages.
	f.Truncate(0)
	fmt.Fprintf(f, "%d %s\n", os.Getpid(), time.Now().Format(time.RFC3339))
	return &Lock{f: f}, nil
}

// Release drops the lock.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	funlock(l.f)
	l.f.Close()
	l.f = nil
}

// FreePort asks the kernel for a free localhost TCP port.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
