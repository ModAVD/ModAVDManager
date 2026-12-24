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

// ProgramName is the executable's name in either supported window layout.
const ProgramName = root.WindowProgramName

// Record is the content of Path.
type Record struct {
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"`
	Engine  string `json:"engine"`
	// Identifies this managed keymap launch even if the guest stays up.
	KeymapSession string `json:"keymap_session,omitempty"`
	// Optional NextDisplay v1 control journal. Never stores credentials.
	WindowSessionID string `json:"window_session_id,omitempty"`
	Rendezvous      string `json:"rendezvous,omitempty"`
	LaunchID        string `json:"launch_id,omitempty"`
	BootID          string `json:"boot_id,omitempty"`
	State           string `json:"state,omitempty"`
	Protocol        int    `json:"protocol,omitempty"`
	GrantRequestID  string `json:"grant_request_id,omitempty"`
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

// Exe is the window program selected by this installation's layout.
func Exe(r *root.Root) string {
	return r.WindowProgramLayout().Exe()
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
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b || (!root.CurrentPlatform().Linux() && strings.EqualFold(a, b)) {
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

// Step is the check that decided a Result.
type Step int

const (
	// StepMatch: every check passed.
	StepMatch Step = iota
	// StepNoRecord: there is no usable record.
	StepNoRecord
	// StepEngine: the record belongs to another engine.
	StepEngine
	// StepRecordCreated: the record has no creation time.
	StepRecordCreated
	// StepProcess: p is not the process the record names.
	StepProcess
	// StepProcessCreated: p's creation time cannot be read or is not the
	// record's.
	StepProcessCreated
	// StepImageRead: p's image path could not be read.
	StepImageRead
	// StepImageSame: p's image is another executable.
	StepImageSame
	// StepImageUnknown: p's image may or may not be this installation's (a
	// path that differs but whose file identity cannot be read).
	StepImageUnknown
	// StepCommandRead: p's command line could not be read.
	StepCommandRead
	// StepArgs: p's command line is not the instance's window program.
	StepArgs
)

// Result is Check's answer with the step that decided it, for callers that
// report the mismatch. Err is the read error of StepImageRead or
// StepCommandRead; Path is the image path read at StepImageSame or
// StepImageUnknown.
type Result struct {
	Verdict Verdict
	Step    Step
	Err     error
	Path    string
}

// Check is CheckResult's verdict.
func Check(r *root.Root, i int, rec Record, ok bool, p host.Process, q Queries, argsMatch func([]string) bool) Verdict {
	return CheckResult(r, i, rec, ok, p, q, argsMatch).Verdict
}

// CheckResult identifies p as the window program of instance i recorded in rec
// (ok: Read found a record): a record of the new engine with p's PID and
// creation time, p's image is this root's window program, and its command line
// names @mas_<i> and passes argsMatch (when not nil; emu checks the console port
// there). It does not check what only a caller knows, like a start time.
func CheckResult(r *root.Root, i int, rec Record, ok bool, p host.Process, q Queries, argsMatch func([]string) bool) Result {
	if !ok {
		return Result{Verdict: NoMatch, Step: StepNoRecord}
	}
	if rec.Engine != string(engine.Next) {
		return Result{Verdict: NoMatch, Step: StepEngine}
	}
	if p.PID == 0 || p.PID != rec.PID {
		return Result{Verdict: NoMatch, Step: StepProcess}
	}
	if rec.Created == 0 {
		return Result{Verdict: Uncertain, Step: StepRecordCreated} // an identity that was never written
	}
	if p.Created == 0 {
		return Result{Verdict: Uncertain, Step: StepProcessCreated} // an identity that cannot be read
	}
	if p.Created != rec.Created {
		return Result{Verdict: NoMatch, Step: StepProcessCreated} // the PID names another process now
	}
	exe, err := q.Image(p)
	if err != nil {
		return Result{Verdict: Uncertain, Step: StepImageRead, Err: err}
	}
	if exe == "" {
		return Result{Verdict: Uncertain, Step: StepImageUnknown}
	}
	same, known := SamePathKnown(exe, Exe(r))
	if !known {
		return Result{Verdict: Uncertain, Step: StepImageUnknown, Path: exe} // maybe this installation through a junction
	}
	if !same {
		return Result{Verdict: NoMatch, Step: StepImageSame, Path: exe} // another installation's window
	}
	args, err := q.Command(p)
	if err != nil {
		return Result{Verdict: Uncertain, Step: StepCommandRead, Err: err}
	}
	if !NamesInstance(args, i) || (argsMatch != nil && !argsMatch(args)) {
		return Result{Verdict: NoMatch, Step: StepArgs}
	}
	return Result{Verdict: Match, Step: StepMatch}
}

// NamesBoot compares a recorded engine or launcher identity without accepting a reused PID.
func NamesBoot(qpid uint32, qcreated uint64, lpid uint32, lcreated uint64, q host.Process) bool {
	if q.PID == 0 || q.Created == 0 {
		return false
	}
	if qpid != 0 {
		return qpid == q.PID && qcreated == q.Created
	}
	return lpid != 0 && lcreated != 0 && q.PPID == lpid && q.Created >= lcreated
}
