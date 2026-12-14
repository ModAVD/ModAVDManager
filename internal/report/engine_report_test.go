package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// instanceFixture makes a minimal root with mas_1.ini and mas_1.avd holding files. engineValue is what
// instances.1.engine gets ("" = the key is not written).
func instanceFixture(t *testing.T, engineValue string, files map[string]string) (dir, avdDir string, ini os.FileInfo) {
	t.Helper()
	dir = testutil.TempDir(t)
	avdDir = filepath.Join(dir, root.AvdDir)
	instDir := filepath.Join(avdDir, "mas_1.avd")
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(instDir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	iniPath := filepath.Join(avdDir, "mas_1.ini")
	if err := os.WriteFile(iniPath, []byte("path=mas_1.avd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	meta := `{}`
	if engineValue != "" {
		meta = `{"instances":{"1":{"engine":` + engineValue + `}}}`
	}
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	return dir, avdDir, st
}

// TestInstanceFilesPerEngine: a classic instance keeps its exact file table and no engine line; a next instance
// names its engine, needs only its own files (missing classic runtime files are not "broken") and says which checks
// do not apply.
func TestInstanceFilesPerEngine(t *testing.T) {
	for _, c := range []struct {
		name        string
		engineValue string
		kind        engine.Kind
	}{
		{"classic", "", engine.Classic},
		{"next", `"next"`, engine.Next},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, avdDir, ini := instanceFixture(t, c.engineValue, map[string]string{
				"config.ini": "hw.ramSize=6144\nhw.cpu.ncore=6\nhw.lcd.width=1920\nhw.lcd.height=1080\nhw.lcd.density=280\nimage.sysdir.1=system-images\\x\\\n",
			})
			col := &collector{root: dir, stage: testutil.TempDir(t)}
			if err := col.instanceFilesOf(avdDir, ini, "mas_1", c.kind); err != nil {
				t.Fatal(err)
			}
			got := strings.Join(col.lines, "\n")
			if c.kind == engine.Next {
				if !strings.Contains(got, "mas_1：引擎 新引擎（next）") || !strings.Contains(got, "不适用") {
					t.Errorf("next summary has no engine note:\n%s", got)
				}
			} else {
				if strings.Contains(got, "引擎") || strings.Contains(got, "不适用") {
					t.Errorf("classic summary changed:\n%s", got)
				}
				if _, err := os.Stat(filepath.Join(col.stage, root.AvdDir, "mas_1.avd", "config.ini")); err != nil {
					t.Errorf("classic config.ini not collected: %v", err)
				}
			}
			if strings.Contains(got, "残缺") {
				t.Errorf("missing classic runtime files counted as broken:\n%s", got)
			}
		})
	}
}

// TestInstanceFilesNextBrokenNamesItsOwnFiles: an empty next instance dir is reported against the next engine's
// file table, not the classic one.
func TestInstanceFilesNextBrokenNamesItsOwnFiles(t *testing.T) {
	dir, avdDir, ini := instanceFixture(t, `"next"`, nil)
	col := &collector{root: dir, stage: testutil.TempDir(t)}
	if err := col.instanceFilesOf(avdDir, ini, "mas_1", engine.Next); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(col.lines, "\n")
	if !strings.Contains(got, "config.ini 一个都没有") || strings.Contains(got, "hardware-qemu.ini") {
		t.Errorf("broken next instance:\n%s", got)
	}
}

// TestStaleScreenshotShmSkipsNextEngine: the classic screenshot region check does not run for a next instance.
func TestStaleScreenshotShmSkipsNextEngine(t *testing.T) {
	c := &collector{
		h:         shmHost{shms: map[string][]Process{"SHM_videmulator20000": nil}},
		instances: []string{"mas_0", "mas_1"},
		engines:   map[int]engine.Kind{1: engine.Next},
		plan:      root.PortPlan{Base: 20000},
	}
	c.staleScreenshotShm()
	got := strings.Join(c.lines, "\n")
	if !strings.Contains(got, "mas_0：SHM_videmulator20000") {
		t.Errorf("classic instance not checked:\n%s", got)
	}
	if strings.Contains(got, "mas_1") {
		t.Errorf("next instance checked:\n%s", got)
	}
}

// TestEmulatorProcesses: the running-process section takes both engines' qemu and launcher and the window program,
// and reads the instance and console port from each command line shape.
func TestEmulatorProcesses(t *testing.T) {
	for name, want := range map[string]bool{
		"qemu-system-x86_64.exe":          true,
		"qemu-system-x86_64-headless.exe": true,
		"emulator.exe":                    true,
		"fishtank.exe":                    true,
		"FISHTANK.EXE":                    true,
		"adb.exe":                         false,
		"ModAVD.exe":                      false,
	} {
		if got := emulatorProcessName(name); got != want {
			t.Errorf("emulatorProcessName(%q) = %v, want %v", name, got, want)
		}
	}
	for _, c := range []struct {
		cmd  string
		avd  string
		port int
	}{
		{`C:\x\sdk\emulator\qemu\windows-x86_64\qemu-system-x86_64.exe -avd mas_1 -ports 20010,20011`, "mas_1", 20010},
		{`C:\x\sdk\emulator\emulator.exe -avd mas_2`, "mas_2", 0},
		{`C:\x\sdk\emulator\fishtank.exe @mas_3 -fishtank 20030 -verbose`, "mas_3", 20030},
		{`C:\x\nothing.exe`, "", 0},
	} {
		avd, port := emulatorTarget(c.cmd)
		if avd != c.avd || port != c.port {
			t.Errorf("emulatorTarget(%q) = %q, %d; want %q, %d", c.cmd, avd, port, c.avd, c.port)
		}
	}
}

// TestInstanceKindOf: a missing key is classic; a non-string value is engine.Unknown, never classic (B2); an unknown
// string is kept.
func TestInstanceKindOf(t *testing.T) {
	with := func(v *jsonord.Value) *jsonord.Value {
		o := jsonord.NewObject()
		o.Obj().Set(root.InstanceEngineKey, v)
		return o
	}
	instances := map[string]*jsonord.Value{
		"1": with(jsonord.NewString("next")),
		"2": with(jsonord.NewString("bogus")),
		"3": with(jsonord.NewInt(1)),
		"4": with(jsonord.NewString("classic")),
	}
	for idx, want := range map[string]engine.Kind{"1": engine.Next, "2": "bogus", "3": engine.Unknown, "4": engine.Classic, "9": engine.Classic} {
		if got := instanceKindOf(instances, idx); got != want {
			t.Errorf("instanceKindOf(%q) = %q, want %q", idx, got, want)
		}
	}
	if got := engineNoteOf(engine.Next); got != "（新引擎）" {
		t.Errorf("engineNoteOf(next) = %q", got)
	}
	if got := engineNoteOf(engine.Classic); got != "" {
		t.Errorf("engineNoteOf(classic) = %q", got)
	}
	if got := engineLabel("bogus"); !strings.Contains(got, "未知引擎") {
		t.Errorf("engineLabel(bogus) = %q", got)
	}
}

// TestRunningProcessesPrivacy: another root's or an unrelated emulator's command line may carry proxy credentials,
// so only the process name is written; this root's own command line has its credential values masked.
func TestRunningProcessesPrivacy(t *testing.T) {
	const password = "fake-password-9d3f"
	r := testutil.TempDir(t)
	la := testutil.TempDir(t)
	writeRegistration(t, la, 11, filepath.Join(r, root.AvdDir, "mas_1.avd"), 20010)
	h := portProcessHost{Host: &fakeHost{sc: &scenario{}}, processes: []Process{
		{PID: 10, Name: "emulator.exe", CommandLine: `C:\sdk\emulator\emulator.exe -avd other_avd --password ` + password},
		{PID: 11, Name: "qemu-system-x86_64.exe", Started: pastStart(), ExePath: filepath.Join(r, "emulator", "qemu-system-x86_64.exe"),
			CommandLine: `qemu -avd mas_1 -ports 20010,20011 -http-proxy http://user:` + password + `@127.0.0.1:8080`},
	}}
	c := &collector{root: r, h: h, plan: root.PortPlan{Base: root.DefaultPortBase}, instances: []string{"mas_1"},
		opt: CollectOptions{getenv: func(string) string { return la }}}
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(c.lines, "\n")
	if strings.Contains(out, password) {
		t.Errorf("a credential reached the summary:\n%s", out)
	}
	if !strings.Contains(out, "emulator.exe：不是本目录的实例，跳过") {
		t.Errorf("the other root's process is not named:\n%s", out)
	}
	if len(c.running) != 1 || c.running[0].pid != 11 {
		t.Errorf("running = %+v", c.running)
	}
}

// TestRunningTargetsOnePerInstance: the launcher, qemu and the window program of one instance are one target
// (qemu, with the console port), so the live state and the frame rate counters are taken once.
func TestRunningTargetsOnePerInstance(t *testing.T) {
	r := testutil.TempDir(t)
	la := testutil.TempDir(t)
	exe := func(name string) string { return filepath.Join(r, "emulator", name) }
	writeRegistration(t, la, 3, filepath.Join(r, root.AvdDir, "mas_3.avd"), 20030)
	h := portProcessHost{Host: &fakeHost{sc: &scenario{}}, processes: []Process{
		{PID: 1, Name: "emulator.exe", ExePath: exe("emulator.exe"), CommandLine: `emulator.exe @mas_3`},
		{PID: 2, Name: "fishtank.exe", ExePath: exe("fishtank.exe"), CommandLine: `fishtank.exe @mas_3 -fishtank 20030`},
		{PID: 3, Name: "qemu-system-x86_64.exe", Started: pastStart(), ExePath: exe("qemu-system-x86_64.exe"), CommandLine: `qemu -avd mas_3 -ports 20030,20031`},
	}}
	c := &collector{root: r, h: h, plan: root.PortPlan{Base: root.DefaultPortBase}, instances: []string{"mas_3"},
		opt: CollectOptions{getenv: func(string) string { return la }}}
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	if len(c.running) != 1 || c.running[0].pid != 3 || c.running[0].consolePort != 20030 {
		t.Fatalf("running = %+v", c.running)
	}
}

// TestRunningProcessesOwnership: only a runtime registration naming this root's instance directory (with the
// process's start time before the file) claims a process. A registration naming another root excludes it; the
// shared SDK path, the executable inside this root and a matching console port alone leave it unconfirmed (name
// and PID only, never the command line). One target per instance stays one.
func TestRunningProcessesOwnership(t *testing.T) {
	r, la, other := testutil.TempDir(t), testutil.TempDir(t), testutil.TempDir(t)
	runDir := filepath.Join(la, "Temp", "avd", "running")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ownDir := filepath.Join(r, root.AvdDir, "mas_1.avd")
	for name, text := range map[string]string{
		"pid_100.ini": "[Global]\navd.dir = " + filepath.Join(other, root.AvdDir, "mas_2.avd") + "\nport.serial=20020\n",
		"pid_101.ini": "[Global]\navd.dir = " + ownDir + "\nport.serial=20010\n",
	} {
		if err := os.WriteFile(filepath.Join(runDir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const p100, p102, p103 = "secret-100", "secret-102", "secret-103"
	shared := `C:\shared\sdk\emulator\qemu-system-x86_64.exe`
	h := portProcessHost{Host: &fakeHost{sc: &scenario{}}, processes: []Process{
		{PID: 100, Name: "qemu-system-x86_64.exe", Started: pastStart(), ExePath: shared,
			CommandLine: `qemu -avd mas_2 -ports 20020,20021 --password ` + p100},
		{PID: 101, Name: "qemu-system-x86_64.exe", Started: pastStart(), CommandLine: `qemu -avd mas_1 -ports 20010,20011`},
		{PID: 102, Name: "qemu-system-x86_64.exe", Started: pastStart(), ExePath: filepath.Join(r, "emulator", "qemu-system-x86_64.exe"),
			CommandLine: `qemu -avd mas_1 --password ` + p102},
		{PID: 103, Name: "qemu-system-x86_64.exe", Started: pastStart(), ExePath: shared,
			CommandLine: `qemu -avd mas_1 -ports 20010,20011 --password ` + p103},
	}}
	c := &collector{root: r, h: h, plan: root.PortPlan{Base: root.DefaultPortBase}, instances: []string{"mas_1", "mas_2"},
		opt: CollectOptions{getenv: func(string) string { return la }}}
	if err := c.runningAndAdb(); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(c.lines, "\n")
	for _, secret := range []string{p100, p102, p103} {
		if strings.Contains(out, secret) {
			t.Errorf("%s reached the summary:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "登记指向别的实例目录") {
		t.Errorf("the other root's registration is not excluded:\n%s", out)
	}
	if !strings.Contains(out, "归属没确认") {
		t.Errorf("no unconfirmed process:\n%s", out)
	}
	if len(c.running) != 1 || c.running[0].pid != 101 || c.running[0].consolePort != 20010 {
		t.Fatalf("running = %+v", c.running)
	}
}

// TestMaskCommandLine: credential values are hidden, a boolean -grpc-use-token is not a credential flag, and
// nothing else changes.
func TestMaskCommandLine(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`qemu -avd mas_1 -http-proxy http://user:pass@127.0.0.1:8080`, `qemu -avd mas_1 -http-proxy http://user:***@127.0.0.1:8080`},
		{`qemu -avd mas_1 -grpc-use-token -no-window`, `qemu -avd mas_1 -grpc-use-token -no-window`},
		{`qemu --token=abc --password def`, `qemu --token=*** --password ***`},
		{`qemu -http-proxy user:pass@127.0.0.1:8080`, `qemu -http-proxy user:***@127.0.0.1:8080`},
	} {
		if got := maskCommandLine(c.in); got != c.want {
			t.Errorf("maskCommandLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
