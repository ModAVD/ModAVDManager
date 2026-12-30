package update

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// linuxUser are files that belong to the user of the root.
var linuxUser = map[string]string{
	"mas-avd.json": `{"instances":{},"sdkRoot":"/opt/sdk"}`, "sdk/emulator/emulator": "engine", "sdk/platform-tools/adb": "adb", "avd/mas_0.avd/userdata.img": "data",
	"avd/mas_0.avd/modavd.toml": "settings", "downloads/x.apk": "apk", "logs/modavd.log": "log", "ui/mine/run": "another front end", "notes.txt": "mine",
}

// installLinuxPackage is a root with the old package and the user's own files, which must stay as they are.
func installLinuxPackage(t *testing.T) *root.Root {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "root")
	if _, err := unpackLinuxPackage(t.Context(), bytes.NewReader(linuxArchive(t, oldLinux, linuxFixture(oldLinux))), dir, oldLinux); err != nil {
		t.Fatal(errs.LogText(err))
	}
	for name, content := range linuxUser {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &root.Root{Dir: dir}
}

// checkLinuxRoot: the root has exactly the package of v, the user's files, and what else is named.
func checkLinuxRoot(t *testing.T, r *root.Root, v Version, also ...string) {
	t.Helper()
	m, err := readLinuxManifest(r.Dir)
	if err != nil || m.version != v {
		t.Fatalf("manifest %+v: %v", m, err)
	}
	if err := verifyLinuxPackage(t.Context(), r.Dir, m); err != nil {
		t.Fatal(err)
	}
	want := linuxFixture(v)
	maps.Copy(want, linuxUser)
	for name, content := range tree(t, r.Dir) {
		content = strings.TrimSuffix(content, " (executable)")
		top, _, _ := strings.Cut(name, "/")
		if slices.Contains(also, top) {
			continue
		}
		if strings.HasPrefix(top, ".modavd-") {
			t.Errorf("%s is left over", name)
		}
		// the updater's own folder, and the locks of the instances
		if content == "folder" || name == manifestName || top == updateDirName || strings.HasPrefix(name, "avd/.mas_") {
			continue
		}
		if want[name] != content {
			t.Errorf("%s is %q, want %q", name, content, want[name])
		}
		delete(want, name)
	}
	for name := range want {
		t.Errorf("%s is missing", name)
	}
}

type linuxHarness struct {
	*LinuxUpdate
	source *linuxSource
	id     string
	procs  []linuxProcess
}

// newLinuxHarness has a release with the new package on GitHub, which a check has offered.
func newLinuxHarness(t *testing.T) *linuxHarness {
	t.Helper()
	needsExchange(t)
	asLinuxPackage(t)
	raw := linuxArchive(t, newLinux, linuxFixture(newLinux))
	h := &linuxHarness{LinuxUpdate: NewLinuxUpdate(installLinuxPackage(t), nil), source: &linuxSource{t: t, archive: raw, releases: []any{linuxReleaseOf(newLinux, raw, nil)}}}
	h.configure = h.source.configure
	h.processes = func() ([]linuxProcess, error) { return h.procs, nil }
	h.readyWait, h.helpers = 5*time.Second, 200*time.Millisecond
	st, err := h.Check(t.Context())
	if err != nil || !st.UpdateAvailable || st.PackageID == "" {
		t.Fatalf("check: %+v %v", st, err)
	}
	h.id = st.PackageID
	return h
}

func (h *linuxHarness) prepare(t *testing.T) error {
	t.Helper()
	version, finish, err := h.Prepare(t.Context(), h.id, func(Progress) {})
	if err != nil {
		return err
	}
	if version != "v0.71.0" || h.Prepared() {
		t.Fatalf("version %q, prepared %v", version, h.Prepared())
	}
	finish(true)
	if !h.Prepared() {
		t.Fatal("not prepared")
	}
	return nil
}

// linuxChild stands for the manager that Finish starts.
type linuxChild struct {
	alive  bool
	killed bool
	stuck  bool
}

func (c *linuxChild) Alive() bool { return c.alive }
func (c *linuxChild) Kill() error {
	c.killed = true
	c.alive = c.stuck
	return nil
}
func (c *linuxChild) Wait(time.Duration) bool { return !c.alive }

func TestLinuxUpdateFinish(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first func(t *testing.T, h *linuxHarness, id HandoffID) (ManagerProcess, error)
		want  Version
	}{
		{"ready", func(t *testing.T, h *linuxHarness, id HandoffID) (ManagerProcess, error) {
			checkLinuxRoot(t, h.root, newLinux, linuxSwapDir, linuxOldDir)
			next := NewLinuxUpdate(h.root, nil)
			next.processes = h.processes
			if !LinuxSuccessor(h.root, id) || LinuxSuccessor(h.root, testHandoffID) {
				t.Error("the new manager is not recognized")
			}
			if action, err := next.Start(testHandoffID); action != LinuxWait || err != nil {
				t.Errorf("another start meanwhile: %v %v", action, err)
			}
			if action, err := next.Start(id); action != LinuxGo || err != nil {
				t.Errorf("start: %v %v", action, err)
			}
			if again, err := next.Abort(); again || err != nil {
				t.Errorf("abort leaves it to the manager that waits: %v %v", again, err)
			}
			if err := next.Ready(); err != nil {
				t.Error(err)
			}
			return &linuxChild{alive: true}, next.Ready()
		}, newLinux},
		{"does not start", func(*testing.T, *linuxHarness, HandoffID) (ManagerProcess, error) {
			return &linuxChild{}, errors.New("exec format error")
		}, oldLinux},
		{"ends at once", func(*testing.T, *linuxHarness, HandoffID) (ManagerProcess, error) { return &linuxChild{}, nil }, oldLinux},
		{"never ready", func(t *testing.T, h *linuxHarness, _ HandoffID) (ManagerProcess, error) {
			h.readyWait = 100 * time.Millisecond
			c := &linuxChild{alive: true}
			t.Cleanup(func() {
				if !c.killed {
					t.Error("the new manager still runs")
				}
			})
			return c, nil
		}, oldLinux},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newLinuxHarness(t)
			if err := h.prepare(t); err != nil {
				t.Fatal(errs.LogText(err))
			}
			checkLinuxRoot(t, h.root, oldLinux)
			released := false
			var ids []HandoffID
			err := h.Finish(func() { released = true }, func(id HandoffID) (ManagerProcess, error) {
				if !released {
					t.Error("started before the lock was free")
				}
				ids = append(ids, id)
				if len(ids) == 1 {
					return tc.first(t, h, id)
				}
				return &linuxChild{alive: true}, nil
			})
			if err != nil {
				t.Fatal(errs.LogText(err))
			}
			// the old version's files wait for the next start
			if action, err := h.Start(""); action != LinuxGo || err != nil {
				t.Errorf("next start: %v %v", action, err)
			}
			checkLinuxRoot(t, h.root, tc.want)
			result := TakeHandoff(h.root, ids[len(ids)-1], time.Now())
			if result == nil {
				t.Fatal("no result for the manager that was started")
			}
			if tc.want == newLinux {
				if len(ids) != 1 || !result.OK || !result.Updated || result.Version != "v0.71.0" || !strings.Contains(result.Message, "0.71.0") {
					t.Errorf("%d starts, %+v", len(ids), result)
				}
				if lexists(h.l.download()) {
					t.Error("the download is still there")
				}
				return
			}
			if len(ids) != 2 || ids[0] == ids[1] || result.OK || result.Error == nil || result.Error.Code != errs.LaunchFailed || result.Version != "v0.70.0" {
				t.Errorf("%d starts, %+v", len(ids), result)
			}
			if TakeHandoff(h.root, ids[0], time.Now()) != nil {
				t.Error("a result for the version that was taken back")
			}
			if f := New(h.root, nil, Options{}).LastManagerFailure(h.Status()); f == nil || f.Code != errs.LaunchFailed {
				t.Errorf("last failure %+v", f)
			}
		})
	}
}

const linuxChildEnv = "MODAVD_TEST_LINUX_MANAGER"

// TestLinuxManagerProcess is the manager that TestLinuxUpdateWithProcesses starts.
func TestLinuxManagerProcess(t *testing.T) {
	mode, dir, id := os.Getenv(linuxChildEnv), os.Getenv(linuxChildEnv+"_ROOT"), HandoffID(os.Getenv(linuxChildEnv+"_ID"))
	if mode == "" {
		t.Skip("subprocess helper")
	}
	asLinuxPackage(t)
	p := NewLinuxUpdate(&root.Root{Dir: dir}, nil)
	action, err := p.Start(id)
	if action != LinuxGo || err != nil {
		t.Fatal(action, err)
	}
	switch mode {
	case "hangs":
		time.Sleep(time.Minute)
	case "ready":
		if err := p.Ready(); err != nil {
			t.Fatal(err)
		}
	}
}

// Two processes with the real locks between them: the old manager waits, the new one confirms, fails or hangs.
func TestLinuxUpdateWithProcesses(t *testing.T) {
	for mode, want := range map[string]Version{"ready": newLinux, "fails": oldLinux, "hangs": oldLinux} {
		t.Run(mode, func(t *testing.T) {
			h := newLinuxHarness(t)
			if err := h.prepare(t); err != nil {
				t.Fatal(errs.LogText(err))
			}
			if h.readyWait = 30 * time.Second; mode == "hangs" {
				h.readyWait = 2 * time.Second
			}
			var procs []host.Process
			err := h.Finish(func() {}, func(id HandoffID) (ManagerProcess, error) {
				run := mode
				if len(procs) > 0 {
					run = "old"
				}
				p, err := host.StartDetached(os.Args[0], []string{"-test.run=^TestLinuxManagerProcess$"}, host.StartOptions{Dir: t.TempDir(),
					OutputPath: filepath.Join(t.TempDir(), "output"),
					Env:        append(os.Environ(), linuxChildEnv+"="+run, linuxChildEnv+"_ROOT="+h.root.Dir, linuxChildEnv+"_ID="+string(id))})
				procs = append(procs, p)
				return p, err
			})
			if err != nil {
				t.Fatal(errs.LogText(err))
			}
			for _, p := range procs {
				if !p.Wait(30 * time.Second) {
					t.Errorf("process %d still runs", p.PID)
				}
			}
			if (len(procs) == 1) != (want == newLinux) {
				t.Errorf("%d managers were started", len(procs))
			}
			if _, err := h.Start(""); err != nil {
				t.Error(err)
			}
			checkLinuxRoot(t, h.root, want)
		})
	}
}

// A manager that cannot be ended keeps its files; nothing is moved under it.
func TestLinuxUpdateKeepsSwapUnderStuckManager(t *testing.T) {
	h := newLinuxHarness(t)
	if err := h.prepare(t); err != nil {
		t.Fatal(err)
	}
	h.readyWait = 50 * time.Millisecond
	starts := 0
	err := h.Finish(func() {}, func(HandoffID) (ManagerProcess, error) { starts++; return &linuxChild{alive: true, stuck: true}, nil })
	if err == nil || starts != 1 {
		t.Fatalf("%v, %d starts", err, starts)
	}
	checkLinuxRoot(t, h.root, newLinux, linuxSwapDir, linuxOldDir)
}

// Wherever a crash or a power cut stops the swap, forward or on the way back, the next start restores the old version.
func TestLinuxSwapRecoversFromEveryStep(t *testing.T) {
	steps := len(linuxUnits(linuxListOf(oldLinux), linuxListOf(newLinux)))
	if steps != 14 {
		t.Fatalf("%d units: the fixture lost the units that only one version has", steps)
	}
	for _, back := range []bool{false, true} {
		for done := 0; done <= steps; done++ {
			t.Run(fmt.Sprintf("back=%v/%d", back, done), func(t *testing.T) {
				h := newLinuxHarness(t)
				plan := h.plan(t, 1, "")
				if back {
					h.step(t, plan, true, steps)
				}
				h.step(t, plan, !back, done)
				// between two steps every program is there, old or new
				if !isFile(filepath.Join(h.root.Dir, "modavd")) || !isFile(filepath.Join(h.root.Dir, linuxManagerFile)) {
					t.Error("a program is missing")
				}
				action, err := h.Start("")
				if err != nil || action != LinuxRestart {
					t.Fatalf("%v %v", action, err)
				}
				if f := New(h.root, nil, Options{}).LastManagerFailure(h.Status()); f == nil {
					t.Error("the user is not told")
				}
				if action, err := h.Start(""); action != LinuxGo || err != nil { // the old manager
					t.Fatalf("%v %v", action, err)
				}
				checkLinuxRoot(t, h.root, oldLinux)
			})
		}
	}
}

func linuxListOf(v Version) *linuxManifest {
	m := &linuxManifest{}
	if err := json.Unmarshal(linuxManifestOf(v, linuxFixture(v)), m); err != nil {
		panic(err)
	}
	return m
}

// plan is startLinuxSwap up to the first exchange, by process pid.
func (h *linuxHarness) plan(t *testing.T, pid int, id HandoffID) *linuxSwap {
	t.Helper()
	next, err := unpackLinuxPackage(t.Context(), bytes.NewReader(h.source.archive), h.l.pkg(), newLinux)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := h.l.checkInstalled(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := h.l.linuxPlan(h.l.pkg(), installed, next)
	if err != nil {
		t.Fatal(err)
	}
	plan.PID, plan.ID = pid, id
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(filepath.Join(h.l.pkg(), linuxSwapRecord), raw, 0o600), rename(h.l.pkg(), h.l.linuxSwapDir())); err != nil {
		t.Fatal(err)
	}
	return plan
}

func (h *linuxHarness) step(t *testing.T, plan *linuxSwap, forward bool, n int) {
	t.Helper()
	for _, name := range plan.order(forward)[:n] {
		if err := h.l.switchUnit(h.l.linuxSwapDir(), name, plan.Units[name], forward); err != nil {
			t.Fatal(err)
		}
	}
}

// A preparation that was cut off, and a deletion of the old version that was, are finished by the next start.
func TestLinuxStartCleansUp(t *testing.T) {
	h := newLinuxHarness(t)
	old := filepath.Join(h.root.Dir, linuxOldDir, "1", "ui", "flutter")
	for _, dir := range []string{filepath.Join(h.l.pkg(), "ui"), old, filepath.Join(h.root.Dir, linuxOldDir, "2")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// a FlutterUI of the old version is still open
	h.procs = []linuxProcess{{pid: 7, exe: filepath.Join(realOrSame(old), "modavd_fluent")}}
	if action, err := h.Start(""); action != LinuxGo || err != nil {
		t.Fatal(action, err)
	}
	if lexists(h.l.pkg()) || !lexists(old) || lexists(filepath.Join(h.root.Dir, linuxOldDir, "2")) || !h.FlutterRuns() {
		t.Error("wrong folders were deleted")
	}
	h.procs = nil
	if action, err := h.Start(""); action != LinuxGo || err != nil || h.FlutterRuns() {
		t.Fatal(action, err)
	}
	checkLinuxRoot(t, h.root, oldLinux)
}

// The updater of 0.61.0 and 0.61.2 leaves this record and becomes the new manager by exec, under its own process number.
func TestLinuxFinishesSwapOf061(t *testing.T) {
	setUp := func(t *testing.T, pid int) *linuxHarness {
		h := newLinuxHarness(t)
		plan := h.plan(t, pid, "")
		units, err := json.Marshal(plan.Units)
		if err != nil {
			t.Fatal(err)
		}
		record := fmt.Sprintf(`{"PID":%d,"Units":%s,"Manifests":[%q,%q]}`, pid, units, plan.Manifests[0], plan.Manifests[1])
		if err := os.WriteFile(filepath.Join(h.l.linuxSwapDir(), linuxSwapRecord), []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
		h.step(t, plan, true, len(plan.Units))
		return h
	}
	t.Run("ready", func(t *testing.T) {
		h := setUp(t, os.Getpid())
		if action, err := h.Start(""); action != LinuxGo || err != nil {
			t.Fatal(action, err)
		}
		checkLinuxRoot(t, h.root, newLinux, linuxSwapDir)
		if err := h.Ready(); err != nil {
			t.Fatal(err)
		}
		checkLinuxRoot(t, h.root, newLinux)
	})
	t.Run("the new manager cannot start", func(t *testing.T) {
		h := setUp(t, os.Getpid())
		if action, err := h.Start(""); action != LinuxGo || err != nil {
			t.Fatal(action, err)
		}
		if again, err := h.Abort(); !again || err != nil {
			t.Fatal(again, err)
		}
		checkLinuxRoot(t, h.root, oldLinux) // the old manager does not know .modavd-old
		if action, err := h.Start(""); action != LinuxGo || err != nil {
			t.Fatal(action, err)
		}
		checkLinuxRoot(t, h.root, oldLinux)
	})
	t.Run("cut off before it was ready", func(t *testing.T) {
		h := setUp(t, 1)
		if action, err := h.Start(""); action != LinuxRestart || err != nil {
			t.Fatal(action, err)
		}
		checkLinuxRoot(t, h.root, oldLinux)
		if action, err := h.Start(""); action != LinuxGo || err != nil {
			t.Fatal(action, err)
		}
		checkLinuxRoot(t, h.root, oldLinux)
	})
	t.Run("nowhere to put the new files", func(t *testing.T) {
		h := setUp(t, 1)
		block := filepath.Join(h.root.Dir, linuxOldDir)
		if err := os.WriteFile(block, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, want := range []LinuxStart{LinuxRestart, LinuxGo, LinuxGo} { // the new manager, then the old one
			if action, err := h.Start(""); action != want || err != nil {
				t.Fatal(action, err)
			}
			checkLinuxRoot(t, h.root, oldLinux, linuxOldDir, linuxSwapDir)
			if f := New(h.root, nil, Options{}).LastManagerFailure(h.Status()); f == nil || !strings.Contains(f.Advice, "磁盘") {
				t.Errorf("last failure %+v", f)
			}
		}
		if err := os.Remove(block); err != nil {
			t.Fatal(err)
		}
		if action, err := h.Start(""); action != LinuxRestart || err != nil {
			t.Fatal(action, err)
		}
		checkLinuxRoot(t, h.root, oldLinux)
	})
}

// The old version is back, but its files cannot be put away: its manager is started all the same.
func TestLinuxUpdateStartsOldManagerWithRecordLeft(t *testing.T) {
	h := newLinuxHarness(t)
	if err := h.prepare(t); err != nil {
		t.Fatal(errs.LogText(err))
	}
	saved := movePath
	defer func() { movePath = saved }()
	var ids []HandoffID
	if err := h.Finish(func() {}, func(id HandoffID) (ManagerProcess, error) {
		if ids = append(ids, id); len(ids) == 1 {
			if !isRealDir(filepath.Join(h.root.Dir, linuxOldDir)) {
				t.Error("ending the swap needs more than a rename")
			}
			movePath = func(from, to string) error {
				if from == h.l.linuxSwapDir() {
					return errors.New("input/output error")
				}
				return saved(from, to)
			}
			return &linuxChild{}, nil
		}
		old := NewLinuxUpdate(h.root, nil)
		old.processes = h.processes
		if action, err := old.Start(id); action != LinuxGo || err != nil { // it must not leave because this process still runs
			t.Errorf("the old manager: %v %v", action, err)
		}
		return &linuxChild{alive: true}, nil
	}); err != nil {
		t.Fatal(errs.LogText(err))
	}
	if len(ids) != 2 {
		t.Fatalf("%d starts", len(ids))
	}
	if f := New(h.root, nil, Options{}).LastManagerFailure(h.Status()); f == nil || f.Code != errs.LaunchFailed {
		t.Errorf("last failure %+v", f)
	}
	checkLinuxRoot(t, h.root, oldLinux, linuxOldDir, linuxSwapDir)
	movePath = saved
	if action, err := h.Start(""); action != LinuxRestart || err != nil {
		t.Fatal(action, err)
	}
	checkLinuxRoot(t, h.root, oldLinux)
}

// The disk fails during the swap and on the way back. All files are back all the same, and that is what the user is told.
func TestLinuxUpdateRestoredOnFailingDisk(t *testing.T) {
	for _, from := range []int{2, 3} { // right after the folder is renamed; once the new version is in place
		t.Run(fmt.Sprint(from), func(t *testing.T) {
			h := newLinuxHarness(t)
			if err := h.prepare(t); err != nil {
				t.Fatal(errs.LogText(err))
			}
			saved := syncFileSystem
			defer func() { syncFileSystem = saved }()
			syncs := 0
			syncFileSystem = func(p string) error {
				if syncs++; syncs >= from {
					return fmt.Errorf("sync %d: input/output error", syncs)
				}
				return saved(p)
			}
			var ids []HandoffID
			if err := h.Finish(func() {}, func(id HandoffID) (ManagerProcess, error) {
				ids = append(ids, id)
				return &linuxChild{alive: true}, nil
			}); err != nil {
				t.Fatal(errs.LogText(err))
			}
			if len(ids) != 1 {
				t.Fatalf("%d starts", len(ids))
			}
			checkLinuxRoot(t, h.root, oldLinux, linuxOldDir, linuxSwapDir)
			result := TakeHandoff(h.root, ids[0], time.Now())
			if result == nil || result.OK || result.Error == nil {
				t.Fatalf("result %+v", result)
			}
			for what, f := range map[string]*HandoffError{"result": result.Error, "last failure": New(h.root, nil, Options{}).LastManagerFailure(h.Status())} {
				if f == nil || !strings.Contains(f.Message, "已恢复原来的版本") || f.Advice != linuxRecordLeft {
					t.Errorf("%s: %+v", what, f)
					continue
				}
				// both failures, and nothing that says the opposite
				if !strings.Contains(f.Output, fmt.Sprintf("sync %d: ", from)) || !strings.Contains(f.Output, fmt.Sprintf("sync %d: ", from+1)) || strings.Contains(f.Output, "没能自动恢复") {
					t.Errorf("%s: output %q", what, f.Output)
				}
			}
			syncFileSystem = saved
			if action, err := h.Start(""); action != LinuxRestart || err != nil {
				t.Fatal(action, err)
			}
			checkLinuxRoot(t, h.root, oldLinux)
		})
	}
}

// A new version with the updater of 0.61.x takes the swap back and goes on as the old manager. That is no success.
func TestLinuxUpdateTakenBackByNewManager(t *testing.T) {
	for _, runs := range []bool{true, false} {
		h := newLinuxHarness(t)
		if err := h.prepare(t); err != nil {
			t.Fatal(errs.LogText(err))
		}
		var ids []HandoffID
		if err := h.Finish(func() {}, func(id HandoffID) (ManagerProcess, error) {
			if ids = append(ids, id); len(ids) == 1 {
				if err := h.l.undoLinuxSwap(); err != nil {
					t.Error(err)
				}
				return &linuxChild{alive: runs}, nil
			}
			return &linuxChild{alive: true}, nil
		}); err != nil {
			t.Fatal(errs.LogText(err))
		}
		if (len(ids) == 1) != runs {
			t.Errorf("runs %v: %d starts", runs, len(ids))
		}
		if res := TakeHandoff(h.root, ids[len(ids)-1], time.Now()); res == nil || res.OK || res.Updated || res.Version != "v0.70.0" {
			t.Errorf("runs %v: result %+v", runs, res)
		}
		if f := New(h.root, nil, Options{}).LastManagerFailure(h.Status()); f == nil {
			t.Errorf("runs %v: the user is not told", runs)
		}
	}
}

// byHand does what linuxByHand says: the root then has exactly the package of v and the user's files.
func (h *linuxHarness) byHand(t *testing.T, advice string, v Version) {
	t.Helper()
	_, list, _ := strings.Cut(advice, "把根目录里的 ")
	list, _, ok := strings.Cut(list, " 移到别处")
	if !ok || !strings.Contains(advice, "sdk、avd 和 mas-avd.json 不要动") {
		t.Fatalf("advice %q", advice)
	}
	away := t.TempDir()
	for i, name := range strings.Split(strings.TrimSuffix(list, "（隐藏文件夹）"), "、") {
		if err := os.Rename(filepath.Join(h.root.Dir, filepath.FromSlash(name)), filepath.Join(away, fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	// it refuses to write over a file
	if _, err := unpackLinuxPackage(t.Context(), bytes.NewReader(linuxArchive(t, v, linuxFixture(v))), h.root.Dir, v); err != nil {
		t.Fatal(errs.LogText(err))
	}
	if action, err := h.Start(""); action != LinuxGo || err != nil {
		t.Fatal(action, err)
	}
	checkLinuxRoot(t, h.root, v)
}

func TestLinuxByHand(t *testing.T) {
	t.Run("an older version first", func(t *testing.T) {
		h := newLinuxHarness(t)
		h.source.releases = []any{linuxReleaseOf(releaseVersion(0, 72, 0), h.source.archive, map[string]any{"body": `<!-- modavd: {"min_updater":"0.71.0"} -->`})}
		st, err := h.Check(t.Context())
		if err != nil || !strings.Contains(st.Advice, "/releases/tag/v0.71.0") {
			t.Fatalf("%+v %v", st, err)
		}
		h.byHand(t, st.Advice, newLinux)
	})
	t.Run("a swap that cannot be undone", func(t *testing.T) {
		h := newLinuxHarness(t)
		h.step(t, h.plan(t, 1, ""), true, 5)
		if err := os.WriteFile(filepath.Join(h.l.linuxSwapDir(), linuxSwapRecord), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := h.Start("")
		if err == nil {
			t.Fatal("undone")
		}
		h.byHand(t, errs.As(err).Advice, newLinux)
	})
	t.Run("changed files", func(t *testing.T) {
		h := newLinuxHarness(t)
		for _, name := range []string{"modavd", "ui/flutter/mine.txt"} {
			if err := os.WriteFile(filepath.Join(h.root.Dir, filepath.FromSlash(name)), []byte("mine"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_, _, err := h.Prepare(t.Context(), h.id, func(Progress) {})
		if e := errs.As(err); err == nil || !strings.Contains(e.Message, "modavd、ui/flutter/mine.txt") {
			t.Fatal(err)
		}
		h.byHand(t, errs.As(err).Advice, newLinux)
	})
}

// A package that was unpacked over an older one leaves files behind. All of them are named at once.
func TestLinuxRefusalNamesEveryFile(t *testing.T) {
	h := newLinuxHarness(t)
	for i := range 12 {
		if err := os.WriteFile(filepath.Join(h.root.Dir, "ui", "flutter", "data", fmt.Sprintf("old%02d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := h.Prepare(t.Context(), h.id, func(Progress) {})
	if e := errs.As(err); e.Code != errs.NotReady || !strings.Contains(e.Message, "data/old00、") || !strings.Contains(e.Message, "data/old09 等 12 个文件") ||
		!strings.Contains(e.Output, "data/old11: ") || strings.Contains(e.Advice, "下载") {
		t.Fatalf("%s", errs.LogText(err))
	}
	for i := range 12 {
		os.Remove(filepath.Join(h.root.Dir, "ui", "flutter", "data", fmt.Sprintf("old%02d", i)))
	}
	for _, name := range []string{"CHANGES.md", "share"} {
		if err := os.WriteFile(filepath.Join(h.root.Dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err = h.Prepare(t.Context(), h.id, func(Progress) {}); err == nil || !strings.Contains(errs.As(err).Message, "CHANGES.md、share") {
		t.Fatalf("%s", errs.LogText(err))
	}
}

// Files that are neither the old nor the new ones are not moved, and both versions stay for the user to repair.
func TestLinuxRecoveryStopsAtForeignFiles(t *testing.T) {
	for what, change := range map[string]func(h *linuxHarness) error{
		"replaced program": func(h *linuxHarness) error {
			p := filepath.Join(h.root.Dir, "modavd")
			return errors.Join(os.Rename(p, p+".mine"), os.WriteFile(p, []byte("mine"), 0o755))
		},
		"record": func(h *linuxHarness) error {
			return os.WriteFile(filepath.Join(h.l.linuxSwapDir(), linuxSwapRecord), []byte("{}"), 0o600)
		},
		"unit not in the manifests": func(h *linuxHarness) error {
			p := filepath.Join(h.l.linuxSwapDir(), linuxSwapRecord)
			raw, err := os.ReadFile(p)
			return errors.Join(err, os.WriteFile(p, bytes.Replace(raw, []byte(`"LICENSE":`), []byte(`"avd":`), 1), 0o600))
		},
		"manifest": func(h *linuxHarness) error { // of the same units, in place: its identity stays
			f, err := os.OpenFile(filepath.Join(h.root.Dir, manifestName), os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				return err
			}
			_, err = f.WriteString("\n")
			return errors.Join(err, f.Close())
		},
	} {
		t.Run(what, func(t *testing.T) {
			h := newLinuxHarness(t)
			plan := h.plan(t, 1, "")
			h.step(t, plan, true, 5)
			if err := change(h); err != nil {
				t.Fatal(err)
			}
			action, err := h.Start("")
			if action != LinuxGo || errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Advice, linuxSwapDir) {
				t.Fatalf("%v %v", action, err)
			}
			if !lexists(h.l.linuxSwapDir()) || !isFile(filepath.Join(h.root.Dir, "avd", "mas_0.avd", "userdata.img")) {
				t.Error("the way back is gone")
			}
		})
	}
}

func TestLinuxPrepareRefusals(t *testing.T) {
	write := func(name, content string) func(*testing.T, *linuxHarness) {
		return func(t *testing.T, h *linuxHarness) {
			p := filepath.Join(h.root.Dir, filepath.FromSlash(name))
			if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(content), 0o755)); err != nil {
				t.Fatal(err)
			}
		}
	}
	remove := func(name string) func(*testing.T, *linuxHarness) {
		return func(t *testing.T, h *linuxHarness) {
			if err := os.Remove(filepath.Join(h.root.Dir, filepath.FromSlash(name))); err != nil {
				t.Fatal(err)
			}
		}
	}
	link := func(name string) func(*testing.T, *linuxHarness) {
		return func(t *testing.T, h *linuxHarness) {
			p := filepath.Join(h.root.Dir, filepath.FromSlash(name))
			if err := os.Rename(p, p+"-real"); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err := os.MkdirAll(p+"-real", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(p+"-real", p); err != nil {
				t.Skip(err)
			}
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *linuxHarness)
		code   string
		say    string
		loads  bool // the archive was downloaded first
	}{
		{"another package than agreed", func(_ *testing.T, h *linuxHarness) { h.id += "x" }, errs.NotReady, "重新检查", false},
		{"no agreement", func(_ *testing.T, h *linuxHarness) { h.id = "" }, errs.NotReady, "重新检查", false},
		{"changed program", write("modavd", "mine"), errs.NotReady, "modavd ", false},
		{"changed library of the same size", write("ui/flutter/lib/libapp.so", "APP 0.70.0"), errs.NotReady, "ui/flutter/lib/libapp.so", false},
		{"file of the user in a package folder", write("ui/flutter/data/notes.txt", "mine"), errs.NotReady, "ui/flutter/data/notes.txt", false},
		{"missing file", remove("ui/fishtank/lib64/libsample.so.1"), errs.NotReady, "libsample.so.1", false},
		{"missing folder", remove("LICENSES/Fishtank-NOTICE.txt"), errs.NotReady, "", false},
		{"linked ui", link("ui"), errs.NotReady, "ui", false},
		{"linked front end", link("ui/flutter"), errs.NotReady, "ui/flutter", false},
		{"linked work folder", func(t *testing.T, h *linuxHarness) { link(updateDirName)(t, h) }, errs.NotReady, updateDirName, false},
		{"name of a new folder taken", write("share/mine.txt", "mine"), errs.NotReady, "share", true},
		{"name of a new file taken", write("CHANGES.md", "mine"), errs.NotReady, "CHANGES.md", true},
		{"unfinished swap", func(t *testing.T, h *linuxHarness) {
			if err := os.Mkdir(h.l.linuxSwapDir(), 0o755); err != nil {
				t.Fatal(err)
			}
		}, errs.Busy, "没有完成", false},
		{"damaged download", func(_ *testing.T, h *linuxHarness) {
			h.source.archive = bytes.Repeat([]byte("x"), len(h.source.archive))
			off := "off"
			_, _ = SaveCredentials(SettingsChange{GitHubMirror: &off})
		}, errs.UpdateRejected, "SHA-256", true},
		{"no space", func(t *testing.T, _ *linuxHarness) {
			saved := diskFree
			diskFree = func(string) (uint64, error) { return linuxSpaceMargin, nil }
			t.Cleanup(func() { diskFree = saved })
		}, errs.PrecheckFailed, "剩余", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newLinuxHarness(t)
			tc.change(t, h)
			before := tree(t, h.root.Dir)
			_, _, err := h.Prepare(t.Context(), h.id, func(Progress) {})
			if errs.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.say) {
				t.Fatalf("%v", errs.LogText(err))
			}
			if got := h.source.asked > 2; got != tc.loads {
				t.Errorf("%d requests", h.source.asked)
			}
			if h.Prepared() || lexists(h.l.pkg()) {
				t.Error("a package was left")
			}
			after := tree(t, h.root.Dir)
			maps.DeleteFunc(after, func(name, _ string) bool { return strings.HasPrefix(name, updateDirName) })
			maps.DeleteFunc(before, func(name, _ string) bool { return strings.HasPrefix(name, updateDirName) })
			sameFiles(t, "root", after, before)
		})
	}
}

// A drive without the exchange, or a folder that cannot be written, is found before anything is downloaded.
func TestLinuxPrepareProbesTheDrive(t *testing.T) {
	h := newLinuxHarness(t)
	saved := exchangePaths
	exchangePaths = func(string, string) error { return errors.New("invalid argument") }
	defer func() { exchangePaths = saved }()
	if _, _, err := h.Prepare(t.Context(), h.id, func(Progress) {}); errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "原子交换") || h.source.asked != 2 {
		t.Fatalf("%v, %d requests", err, h.source.asked)
	}
	if left, _ := filepath.Glob(filepath.Join(h.root.Dir, "*", ".modavd-*")); len(left) != 0 {
		t.Errorf("left over: %q", left)
	}
	checkLinuxRoot(t, h.root, oldLinux)
}

// What was given up can be tried again without another download.
func TestLinuxPrepareAgainKeepsDownload(t *testing.T) {
	h := newLinuxHarness(t)
	_, finish, err := h.Prepare(t.Context(), h.id, func(Progress) {})
	if err != nil {
		t.Fatal(errs.LogText(err))
	}
	finish(false)
	if h.Prepared() || lexists(h.l.pkg()) {
		t.Fatal("given up, but still there")
	}
	h.source.archive = nil // GitHub has nothing any more
	if err := h.prepare(t); err != nil {
		t.Fatal(errs.LogText(err))
	}
}

// What happens between the preparation and the swap is seen again, and the old manager comes back.
func TestLinuxInstallChecksAgain(t *testing.T) {
	for what, change := range map[string]func(h *linuxHarness) error{
		"installed file changed": func(h *linuxHarness) error {
			return os.WriteFile(filepath.Join(h.root.Dir, "modavd"), []byte("mine"), 0o755)
		},
		"new file changed": func(h *linuxHarness) error {
			return os.WriteFile(filepath.Join(h.l.pkg(), "modavd"), []byte("evil"), 0o755)
		},
		"program started": func(h *linuxHarness) error {
			h.procs = []linuxProcess{{pid: 41, exe: filepath.Join(realOrSame(h.root.Dir), "modavd"), args: []string{"modavd", "mcp"}}}
			return nil
		},
		"helper does not end": func(h *linuxHarness) error {
			h.procs = []linuxProcess{{pid: 42, exe: filepath.Join(realOrSame(h.root.Dir), "modavd"), args: []string{"modavd", "__bootwatch"}}}
			return nil
		},
	} {
		t.Run(what, func(t *testing.T) {
			h := newLinuxHarness(t)
			if err := h.prepare(t); err != nil {
				t.Fatal(err)
			}
			if err := change(h); err != nil {
				t.Fatal(err)
			}
			var ids []HandoffID
			if err := h.Finish(func() {}, func(id HandoffID) (ManagerProcess, error) {
				ids = append(ids, id)
				return &linuxChild{alive: true}, nil
			}); err != nil {
				t.Fatal(err)
			}
			if len(ids) != 1 { // the old one, at once: nothing new was tried
				t.Fatalf("%d managers were started", len(ids))
			}
			if res := TakeHandoff(h.root, ids[0], time.Now()); res == nil || res.OK || res.Version != "v0.70.0" {
				t.Errorf("result %+v", res)
			}
			if lexists(h.l.linuxSwapDir()) || lexists(h.l.pkg()) {
				t.Error("something was left")
			}
			if m, err := readLinuxManifest(h.root.Dir); err != nil || m.version != oldLinux {
				t.Errorf("%+v %v", m, err)
			}
		})
	}
}

// Only a FlutterUI that finds this root's manager counts as its window.
func TestLinuxFlutterRuns(t *testing.T) {
	asLinuxPackage(t)
	p := NewLinuxUpdate(&root.Root{Dir: t.TempDir()}, nil)
	other := t.TempDir()
	for _, tc := range []struct {
		exe  string
		args []string
		want bool
	}{
		{"ui/flutter/modavd_fluent", nil, true}, // the arguments cannot be read
		{"ui/flutter/modavd_fluent", []string{"./modavd_fluent"}, true},
		{"ui/flutter/modavd_fluent", []string{"modavd_fluent", "--root", p.root.Dir}, true},
		{"ui/flutter/modavd_fluent", []string{"modavd_fluent", "--root=" + p.root.Dir + "/"}, true},
		{"ui/flutter/modavd_fluent", []string{"modavd_fluent", "--root", other}, false},
		{"ui/flutter/modavd_fluent", []string{"modavd_fluent", "--root=" + other}, false},
		{linuxOldDir + "/17/ui/flutter/modavd_fluent", []string{"modavd_fluent", "--root", p.root.Dir}, true},
		{linuxSwapDir + "/ui/flutter/modavd_fluent", nil, true},
		{"copy/ui/flutter/modavd_fluent", nil, false}, // of a package in a folder of this root
		{"modavd", nil, false},
	} {
		p.processes = func() ([]linuxProcess, error) {
			return []linuxProcess{{pid: 7, exe: filepath.Join(realOrSame(p.root.Dir), filepath.FromSlash(tc.exe)), args: tc.args}}, nil
		}
		if got := p.FlutterRuns(); got != tc.want {
			t.Errorf("%s %q: %v", tc.exe, tc.args, got)
		}
	}
	p.processes = func() ([]linuxProcess, error) { return nil, errors.New("no /proc") }
	if p.FlutterRuns() {
		t.Error("no window can be opened without /proc")
	}
}

func TestLinuxBlockersNameWhatIsInTheWay(t *testing.T) {
	asLinuxPackage(t)
	p := NewLinuxUpdate(&root.Root{Dir: t.TempDir()}, nil)
	at := func(pid uint32, name string, args ...string) linuxProcess {
		return linuxProcess{pid: pid, exe: filepath.Join(realOrSame(p.root.Dir), filepath.FromSlash(name)), args: append([]string{name}, args...)}
	}
	window := func(pid uint32, i string) linuxProcess {
		return at(pid, "ui/fishtank/fishtank", "@mas_"+i, "-fishtank", "20000")
	}
	p.processes = func() ([]linuxProcess, error) {
		return []linuxProcess{
			at(11, "modavd", "--root", p.root.Dir, "mcp"), at(12, "modavd", "start", "3"), at(13, "modavd-gui", "--start", "1"),
			window(14, "3"), window(15, "4"),
			at(uint32(os.Getpid()), "modavd-gui"),                                              // this manager
			at(21, "ui/flutter/modavd_fluent", "--root", p.root.Dir),                           // finds the new manager by itself
			at(22, "modavd", "__logcat", p.root.Dir, "3"), at(23, "modavd-gui", "__bootwatch"), // end with what they serve
			at(24, "sdk/emulator/emulator", "@mas_3"), {pid: 25, exe: filepath.Join(t.TempDir(), "modavd")}, at(26, "tools/modavd"),
		}, nil
	}
	for _, tc := range []struct {
		stopping []int
		want     []string
	}{
		{nil, []string{"modavd mcp（pid 11）", "modavd（pid 12）", "modavd-gui（pid 13）", "Fishtank（pid 14）", "Fishtank（pid 15）"}},
		{[]int{3}, []string{"modavd mcp（pid 11）", "modavd（pid 12）", "modavd-gui（pid 13）", "Fishtank（pid 15）"}}, // 3 closes its window
	} {
		if got, err := p.Blockers(tc.stopping); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("stopping %v: %q %v", tc.stopping, got, err)
		}
	}
	if !p.FlutterRuns() {
		t.Error("FlutterUI not seen")
	}
	p.processes = func() ([]linuxProcess, error) { return nil, errors.New("no /proc") }
	if _, err := p.Blockers(nil); err == nil {
		t.Error("went on without knowing")
	}
}
