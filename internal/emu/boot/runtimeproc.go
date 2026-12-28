// Package runtimeproc reads emulator identities without mutating any process.
package boot

import (
	"fmt"
	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// CommandNamesInstance: "-avd <name>" and "-ports <console>,..." both present (AUTO-MAS _cmdline_matches). Neither alone
// is enough (an emulator started by another tool may use our ports under another name, or a mas_<i> name on other
// ports), and both together still do not tell roots apart: every root has the same names, and roots without portBase
// the same port plan. adb.QemuBelongsTo does that.
func CommandNamesInstance(cmdline []string, avdName string, console int) bool {
	hasAvd, hasPort := false, false
	want := strconv.Itoa(console)
	for k := 0; k+1 < len(cmdline); k++ {
		next := cmdline[k+1]
		switch cmdline[k] {
		case "-avd":
			if next == avdName {
				hasAvd = true
			}
		case "-ports":
			if first, _, _ := strings.Cut(next, ","); first == want {
				hasPort = true
			}
		}
	}
	return hasAvd && hasPort
}

func IsQemu(name string) bool {
	n := strings.ToLower(name)
	q := strings.TrimSuffix(strings.ToLower(root.CurrentPlatform().QEMU), ".exe")
	return strings.HasPrefix(n, q) || strings.HasPrefix(n, "qemu-system")
}

// Scan finds, with one process snapshot, the qemu process (qemu-system-x86_64[-headless].exe) of each of the
// indexes whose command line matches (in the port plan of the root it belongs to) and that adb.QemuBelongsTo one of
// roots. The same-numbered instance of another root is not found: it is not ours to stop, re-register or adopt (a
// start then fails on its busy ports).
// Ordinary snapshot/command-line failures remain best effort; unsupported must reach the caller.
//
// SDK launchers use the command line and the AVD lock. Packaged launchers
// use registration files. Resolve this once per instance before scanning.
func Scan(roots []*root.Root, indexes []int, list func() ([]host.Process, error)) (map[int]host.Process, error) {
	found := map[int]host.Process{}
	if len(indexes) == 0 || len(roots) == 0 {
		return found, nil
	}
	procs, err := list()
	if err != nil {
		if errs.CodeOf(err) == errs.Unsupported {
			return nil, err
		}
		return found, nil
	}
	if !adb.OwnershipSupported || !root.CurrentPlatform().Supported() {
		return nil, errs.New(errs.Unsupported, "当前平台尚不支持模拟器进程归属核验")
	}
	if len(procs) == 0 {
		return found, nil
	}
	plans := make([]root.PortPlan, len(roots))
	launchers := make([]map[int]engine.LaunchMode, len(roots))
	for k, r := range roots {
		plans[k] = r.Ports()
		launchers[k] = make(map[int]engine.LaunchMode, len(indexes))
		instances := r.MetadataLoose().Obj().Get("instances").Obj()
		for _, i := range indexes {
			launchers[k][i] = engine.InstanceLauncher(instances.Get(strconv.Itoa(i)).Obj())
		}
	}
	for _, p := range procs {
		if !IsQemu(p.Name) {
			continue
		}
		var cmdline []string
		var cmdlineErr error
		cmdlineRead := false
		cmdlineOK := func() bool {
			if !cmdlineRead {
				cmdline, cmdlineErr = p.CommandLine()
				cmdlineRead = true
			}
			return cmdlineErr == nil
		}
		for _, i := range indexes {
			for k, r := range roots {
				launch := launchers[k][i]
				if launch == engine.NoLauncher {
					continue
				}
				if launch == engine.LaunchPackage {
					if adb.QemuBelongsToNext(r, p, i) {
						found[i] = p
						break
					}
					continue
				}
				if !cmdlineOK() {
					if errs.CodeOf(cmdlineErr) == errs.Unsupported {
						return nil, cmdlineErr
					}
					continue
				}
				if CommandNamesInstance(cmdline, root.AvdName(i), plans[k].Console(i)) && adb.QemuBelongsTo(r, p, i) {
					found[i] = p
					break
				}
			}
		}
	}
	return found, nil
}

// otherRootInstance is the process listening on one of instance i's ports in plan (console, adb, gRPC) when it is the
// same-numbered instance of another root on the same ports: a qemu-system* whose command line has "-avd mas_<i>" and
// "-ports <console>,..." (CommandNamesInstance) that adb.QemuBelongsTo does not give to m.Root. where names that instance:
// the avd.dir of its emulator runtime file (in adb.EmulatorDiscoveryDir, where qemu writes it and adb.QemuBelongsTo
// reads it), else its executable. found=false also when the listener table or a process cannot be read: the port
// check after the host checks still reports busy ports.
func OtherRootInstance(plan root.PortPlan, i int, ours func(host.Process) bool, discoveryDir func() string) (p host.Process, where string, found bool) {
	console := plan.Console(i)
	ls, err := host.Listeners()
	if err != nil {
		return host.Process{}, "", false
	}
	seen := map[uint32]bool{}
	for _, l := range ls {
		if l.Port < console || l.Port > console+2 || l.PID == 0 || seen[l.PID] {
			continue
		}
		seen[l.PID] = true
		q, ok := host.FindProcess(l.PID)
		if !ok {
			continue
		}
		cmdline, err := q.CommandLine()
		if err != nil {
			continue
		}
		if otherRootQemu(q, cmdline, i, console, ours) {
			return q, qemuWhere(RuntimeAvdDir(discoveryDir(), q), cmdline), true
		}
	}
	return host.Process{}, "", false
}

// otherRootQemu: q (with its command line) is instance i of some root by name and console port, and ours says it is
// not ours.
func otherRootQemu(q host.Process, cmdline []string, i, console int, ours func(host.Process) bool) bool {
	return IsQemu(q.Name) && CommandNamesInstance(cmdline, root.AvdName(i), console) && !ours(q)
}

// OtherRootBusy is the error of a start whose ports the same-numbered instance of another root holds.
func OtherRootBusy(i int, p host.Process, where string) *errs.Error {
	return errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 的端口被另一个根目录的同编号实例占用", i).WithOutput(fmt.Sprintf("pid %d, %s", p.PID, where)).
		WithAdvice("请先在另一套 ModAVD 中正常关闭同编号实例"), map[string]string{errs.Reason: "port_other_root"})
}

// qemuWhere names a qemu for the messages: avdDir when known, else its executable (argv[0]), else "路径读不到".
func qemuWhere(avdDir string, cmdline []string) string {
	if avdDir != "" {
		return avdDir
	}
	if len(cmdline) > 0 && cmdline[0] != "" {
		return cmdline[0]
	}
	return "路径读不到"
}

// RuntimeAvdDir is the avd.dir= of q's runtime file pid_<pid>.ini in dir; "" when there is no current one (missing,
// unreadable, without that line, or older than q: a leftover of an earlier process with that PID).
func RuntimeAvdDir(dir string, q host.Process) string {
	path := filepath.Join(dir, "pid_"+strconv.FormatUint(uint64(q.PID), 10)+".ini")
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	if started := q.StartedAt(); !started.IsZero() && st.ModTime().Before(started) {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range contract.OutputLines(string(b)) {
		if key, value, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(key), "avd.dir") {
			if v := strings.TrimSpace(value); v != "" {
				return v
			}
		}
	}
	return ""
}
