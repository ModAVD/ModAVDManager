package adb

// The new engine's runtime file. Like the classic emulator it writes
// <LOCALAPPDATA>\Temp\avd\running\pid_<PID>.ini when it boots and removes it when it
// exits normally. Its LOCALAPPDATA is the per-root one B4 gives every process of the
// engine (engine.Spec.LocalAppDataRel), so a file in that directory belongs to that
// root; that is the only ownership evidence the new engine has (ENGINE-DESIGN §7.5).
//
// The file also holds grpc.token. Nothing here reads it: the token must never reach a
// log, a status, a problem package or an error message.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

// RuntimeFile is the part of pid_<PID>.ini the manager uses.
type RuntimeFile struct {
	AvdDir  string // avd.dir: the AVD directory the process runs
	AvdID   string // avd.id
	AvdName string // avd.name
	Console int    // port.serial: the console port
	Adb     int    // port.adb
	Grpc    int    // grpc.port
}

// NextDiscoveryDir is where the new engine's processes of root r write their runtime
// files: <root>\<LocalAppDataRel>\Temp\avd\running, the LOCALAPPDATA of B4's
// environment. "" without a root.
func NextDiscoveryDir(r *root.Root) string {
	if r == nil {
		return ""
	}
	spec, _ := engine.For(engine.Next)
	if spec.Process == engine.DarwinNextProcess {
		return filepath.Join(r.NextHome(), "Library", "Caches", "TemporaryItems", "avd", "running")
	}
	if spec.LocalAppDataRel == "" {
		return ""
	}
	return filepath.Join(r.Dir, spec.LocalAppDataRel, "Temp", "avd", "running")
}

// runtimeFilePath is p's runtime file in dir.
func runtimeFilePath(dir string, p host.Process) string {
	return filepath.Join(dir, "pid_"+strconv.FormatUint(uint64(p.PID), 10)+".ini")
}

// ReadRuntimeFile reads p's runtime file in dir. ok=false when it is missing,
// unreadable, not a regular file, older than p (a leftover of an earlier process with
// the same PID: a killed engine does not remove it), or names conflicting AVD
// directories. A process whose start time is unknown gets nothing: a leftover cannot
// be told from its own file.
func ReadRuntimeFile(dir string, p host.Process) (RuntimeFile, bool) {
	started := p.StartedAt()
	if dir == "" || p.PID == 0 || started.IsZero() {
		return RuntimeFile{}, false
	}
	path := runtimeFilePath(dir, p)
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.ModTime().Before(started) || st.Size() > 1<<20 {
		return RuntimeFile{}, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return RuntimeFile{}, false
	}
	return parseRuntimeFile(b)
}

func parseRuntimeFile(b []byte) (RuntimeFile, bool) {
	var rt RuntimeFile
	for _, line := range strings.Split(string(b), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "avd.dir":
			if rt.AvdDir != "" && rt.AvdDir != value && (root.CurrentPlatform().Linux() || !strings.EqualFold(rt.AvdDir, value)) {
				return RuntimeFile{}, false // two files in one: no ownership evidence
			}
			rt.AvdDir = value
		case "avd.id":
			rt.AvdID = value
		case "avd.name":
			rt.AvdName = value
		case "port.serial":
			rt.Console, _ = strconv.Atoi(value)
		case "port.adb":
			rt.Adb, _ = strconv.Atoi(value)
		case "grpc.port":
			rt.Grpc, _ = strconv.Atoi(value)
		}
	}
	return rt, true
}
