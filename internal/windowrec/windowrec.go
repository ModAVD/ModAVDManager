// Package windowrec identifies the manager's window program of a new-engine
// instance: the per-root record <root>\avd\.mas_<i>.window and the process it
// names. The manager writes the record next to the instance; emu (starting,
// settling, showing) and keymap (which process may serve the instance's key
// mapping) both read it, so it lives below both.
package windowrec

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

// ProgramName is the window program's executable name. It ships next to the
// classic engine, in <sdk>\emulator.
const ProgramName = "fishtank.exe"

// Record is the content of Path.
type Record struct {
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"`
	Engine  string `json:"engine"`
	// The engine boot it belongs to, named as the setup marker names one:
	// qemu's identity, or the launcher's before qemu is known.
	QemuPID         uint32 `json:"qemu_pid,omitempty"`
	QemuCreated     uint64 `json:"qemu_created,omitempty"`
	EmulatorPID     uint32 `json:"emulator_pid,omitempty"`
	EmulatorCreated uint64 `json:"emulator_created,omitempty"`
}

// Path is <root>\avd\.mas_<i>.window.
func Path(r *root.Root, i int) string {
	return filepath.Join(r.AvdHome(), "."+root.AvdName(i)+".window")
}

// Read reads instance i's window record. ok is false when there is none, it
// cannot be read, or it is not a usable one (no PID).
func Read(r *root.Root, i int) (Record, bool) {
	f, err := root.OpenShared(Path(r, i))
	if err != nil {
		return Record{}, false
	}
	defer f.Close()
	const maxBytes = 1024
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var rec Record
	if err != nil || len(b) > maxBytes || json.Unmarshal(b, &rec) != nil || rec.PID == 0 {
		return Record{}, false
	}
	return rec, true
}

// Exe is the window program of this installation: <sdk>\emulator\fishtank.exe.
func Exe(r *root.Root) string {
	return filepath.Join(r.RuntimeSDK(), "emulator", ProgramName)
}

// SamePath: a and b name the same executable. Compared case-insensitively
// (Windows); when that fails, by file identity (the root may be reached through
// a junction). An identity that cannot be read is not the same.
func SamePath(a, b string) bool {
	same, _ := SamePathKnown(a, b)
	return same
}

// SamePathKnown is SamePath with the reason it is false: known is false when
// the two paths differ but a file identity cannot be read, so they may still be
// one file through a junction. A caller then stays uncertain instead of taking
// it for another installation.
func SamePathKnown(a, b string) (same, known bool) {
	if a == "" || b == "" {
		return false, false
	}
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true, true
	}
	stA, errA := os.Stat(a)
	stB, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false, false
	}
	return os.SameFile(stA, stB), true
}

// NamesInstance reports whether args name instance i's window program: @mas_<i>.
func NamesInstance(args []string, i int) bool {
	return slices.Contains(args, "@"+root.AvdName(i))
}

// Queries are the process reads the identification needs; tests replace them.
type Queries struct {
	Image   func(host.Process) (string, error)
	Command func(host.Process) ([]string, error)
}

// Verdict is what a record says about one process.
type Verdict int

const (
	// NoMatch: no record, a record of another process, or a process known to
	// be something else (another installation's window, another instance).
	NoMatch Verdict = iota
	// Match: the process is the recorded window program of the instance.
	Match
	// Uncertain: the record names the process, but its identity cannot be
	// confirmed (an unreadable image path or command line, or a command line
	// that fails argsMatch). It is not known to be another root's.
	Uncertain
)

// Check identifies p as the window program of instance i recorded in rec (ok:
// Read found a record): a record of the new engine with p's PID and creation
// time, p's image is this root's window program, and its command line names
// @mas_<i> and passes argsMatch (when not nil; emu checks the console port
// there). It does not check what only a caller knows, like a start time.
func Check(r *root.Root, i int, rec Record, ok bool, p host.Process, q Queries, argsMatch func([]string) bool) Verdict {
	if !ok || rec.Engine != string(engine.Next) || p.PID == 0 || p.PID != rec.PID {
		return NoMatch
	}
	if rec.Created == 0 || p.Created == 0 {
		return Uncertain // an identity that was never written, or cannot be read
	}
	if p.Created != rec.Created {
		return NoMatch // the PID names another process now
	}
	exe, err := q.Image(p)
	if err != nil || exe == "" {
		return Uncertain
	}
	same, known := SamePathKnown(exe, Exe(r))
	if !known {
		return Uncertain // maybe this installation through a junction
	}
	if !same {
		return NoMatch // another installation's window
	}
	args, err := q.Command(p)
	if err != nil {
		return Uncertain
	}
	if !NamesInstance(args, i) || (argsMatch != nil && !argsMatch(args)) {
		return NoMatch
	}
	return Match
}
