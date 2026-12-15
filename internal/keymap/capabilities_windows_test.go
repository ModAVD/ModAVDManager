package keymap

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
)

func TestKeymapProcessOwnership(t *testing.T) {
	p := func(pid uint32, name string) host.Process {
		return host.Process{PID: pid, Name: name, Created: uint64(pid)}
	}
	const qemu = "qemu-system-x86_64.exe"
	const avd = "mas_1"
	current := p(10, qemu)
	other := p(20, qemu)
	transient := p(30, "emulator.exe")
	unknown := p(40, qemu)
	cmd := func(p host.Process) ([]string, error) {
		switch p.PID {
		case 20:
			return []string{p.Name, "-avd", "mas_2"}, nil
		case 40:
			return nil, errors.New("unavailable")
		}
		return []string{p.Name, "-avd", avd}, nil
	}
	owns := func(p host.Process) (bool, bool) { return p.PID == 10, p.PID == 70 }
	for _, tt := range []struct {
		name      string
		processes []host.Process
		source    string
		pid       uint32
	}{
		{"stopped", nil, "offline", 0},
		{"another instance", []host.Process{other}, "offline", 0},
		{"starting", []host.Process{other, transient}, "unknown", 0},
		{"inaccessible", []host.Process{other, unknown}, "unknown", 0},
		{"mixed", []host.Process{other, current, transient}, "live", 10},
		{"same name, confirmed foreign root and its launcher", []host.Process{transient, {PID: 70, PPID: 30, Created: 70, Name: qemu}}, "offline", 0},
		{"launcher PID reused", []host.Process{{PID: 30, Created: 80, Name: "emulator.exe"}, {PID: 70, PPID: 30, Created: 70, Name: qemu}}, "unknown", 0},
		{"no creation time", []host.Process{{PID: 70, Name: qemu}}, "unknown", 0},
		{"no ownership evidence", []host.Process{p(50, qemu)}, "unknown", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			process, source := findKeymapProcess(tt.processes, avd, cmd, owns)
			if process.PID != tt.pid || source != tt.source {
				t.Fatalf("got pid %d %q", process.PID, source)
			}
		})
	}
}

func TestCapabilitySourceAfterSDKChange(t *testing.T) {
	r := keymapRoot(t)
	setSDK := func(name string) {
		t.Helper()
		if err := os.WriteFile(r.MetadataPath(), []byte(`{"sdkRoot":"`+name+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	install := func(path string, image []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, image, 0600); err != nil {
			t.Fatal(err)
		}
	}
	runtimeExe := func() string {
		return filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64", "qemu-system-x86_64.exe")
	}
	setSDK("old-sdk")
	install(runtimeExe(), capabilityImage(t, ".rdata", manifestV1+"\x00"))
	assert := func(source string, process host.Process, want bool) {
		t.Helper()
		c := capabilitiesForProcess(r, 1, engine.Classic, process, source)
		if c.Source != source || c.CanExecuteGuestKey(guestKeyEscape) != want {
			t.Fatalf("got %+v for %s, want execute %v", c, source, want)
		}
	}
	assert("offline", host.Process{}, false)
	newImage := capabilityImage(t, ".mdkey", manifestV1+"\x00")
	setSDK("new-sdk")
	install(filepath.Join(r.RuntimeSDK(), "emulator", "emulator.exe"), newImage)
	assert("offline", host.Process{}, false)
	install(runtimeExe(), newImage)
	assert("offline", host.Process{}, true)
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"sdkRoot":"new-sdk","adbServerPort":"oops"}`), 0600); err != nil {
		t.Fatal(err)
	}
	assert("offline", host.Process{}, true)
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"sdkRoot":`), 0600); err != nil {
		t.Fatal(err)
	}
	if c := capabilitiesForProcess(r, 1, engine.Classic, host.Process{}, "offline"); c.Source != "unknown" || len(c.GuestKeys) > 0 {
		t.Fatalf("guessed capabilities from unreadable metadata: %+v", c)
	}
	setSDK("new-sdk")
	assert("unknown", host.Process{}, false)
	assert("live", host.Process{PID: 345, Created: 123}, false)
	setSDK("old-sdk")
	assert("offline", host.Process{}, false)
}

func TestWindowLaunchGateAfterSDKChange(t *testing.T) {
	r := keymapRoot(t)
	path := Path(r, 1)
	if err := os.WriteFile(path, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); err != nil || !attach {
		t.Fatalf("malformed legacy keymap blocked boot: %v", err)
	}
	_, ex := fixture(t)
	profile := ex.Profiles[0]
	legacy := profile
	legacy.ID = "legacy"
	legacy.Name = "Legacy"
	profile.Bindings = []Binding{{ID: "guest", Trigger: Trigger{Type: "button", Device: "keyboard", Code: "KeyR"}, Action: Action{Type: "guestKey", Key: "ESCAPE", Mode: "hold"}}}
	doc := emptyDocument()
	doc.Enabled = true
	doc.Profiles = []Profile{profile, legacy}
	save := func(active string) []byte {
		t.Helper()
		doc.ActiveProfileID = active
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return b
	}
	save(legacy.ID)
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); err != nil || !attach {
		t.Fatalf("legacy profile in a mixed document: %v", err)
	}
	original := save(profile.ID)
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); errs.CodeOf(err) != errs.Unsupported || attach {
		t.Fatalf("selected extension on unmarked SDK: %v", err)
	}
	if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("precheck modified document: %v", err)
	}
	doc.Enabled = false
	original = save(profile.ID)
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); err != nil || attach {
		t.Fatalf("disabled selection must not reach the older Qt parser: attach=%t err=%v", attach, err)
	}
	if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, original) {
		t.Fatalf("precheck modified disabled document: %v", err)
	}
	qemu := filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64", "qemu-system-x86_64.exe")
	if err := os.MkdirAll(filepath.Dir(qemu), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qemu, capabilityImage(t, ".mdkey", `{"protocol":1,"execute":["guestKey.v1"],"edit":["guestKey.v1"],"guestKeys":[]}`+"\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	doc.Enabled = true
	save(profile.ID)
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); errs.CodeOf(err) != errs.Unsupported || attach {
		t.Fatalf("unlisted guest key: attach=%t err=%v", attach, err)
	}
	if err := os.WriteFile(qemu, capabilityImage(t, ".mdkey", manifestV1+"\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); err != nil || !attach {
		t.Fatalf("capable runtime: %v", err)
	}
	doc.Enabled = false
	save(profile.ID)
	if attach, err := CheckLaunch(r, 1, r.EmulatorExe()); err != nil || !attach {
		t.Fatalf("disabled but compatible: attach=%t err=%v", attach, err)
	}
}

func TestCapabilityReportThroughInstanceJunction(t *testing.T) {
	realDir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "mas_1.avd")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", alias, realDir).CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
	t.Cleanup(func() { os.Remove(alias) })
	realDoc := filepath.Join(realDir, FileName)
	aliasDoc := filepath.Join(alias, FileName)
	process := host.Process{PID: 42, Created: 134000000000000001}
	report := map[string]any{"protocol": 1, "pid": 42, "creationTime": "134000000000000001", "instance": 1, "execute": []string{guestKeyV1}, "edit": []string{guestKeyV1}, "guestKeys": []string{guestKeyEscape}}
	for _, tt := range []struct {
		requested, reported string
		want                bool
	}{
		{aliasDoc, realDoc, true}, {realDoc, aliasDoc, true}, {aliasDoc, filepath.Join(t.TempDir(), FileName), false},
		{realDoc, filepath.Join(alias, "renamed.json"), false},
	} {
		report["document"] = tt.reported
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(realDoc+".capabilities.json", data, 0600); err != nil {
			t.Fatal(err)
		}
		if got := liveCapabilities(tt.requested, 1, process).CanEditGuestKey(guestKeyEscape); got != tt.want {
			t.Errorf("report %q for %q: %v", tt.reported, tt.requested, got)
		}
	}
	if _, err := os.Stat(realDoc); !os.IsNotExist(err) {
		t.Fatalf("test requires a missing document, got %v", err)
	}
}

func TestNextKeymapProcess(t *testing.T) {
	p := func(pid uint32, name string) host.Process {
		return host.Process{PID: pid, Name: name, Created: uint64(pid)}
	}
	const avd = "mas_1"
	thisDir, otherDir := t.TempDir(), t.TempDir()
	windowExe := filepath.Join(thisDir, nextWindowProgram)
	otherExe := filepath.Join(otherDir, nextWindowProgram)
	for _, path := range []string{windowExe, otherExe} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	window := p(10, nextWindowProgram)
	otherWindow := p(11, nextWindowProgram)
	foreignInstallWindow := p(12, nextWindowProgram)
	secondWindow := p(13, nextWindowProgram)
	caseWindow := p(14, nextWindowProgram)
	unidentifiableWindow := p(15, nextWindowProgram)
	qemu := p(20, "qemu-system-x86_64.exe")
	otherQemu := p(21, "qemu-system-x86_64.exe")
	unconfirmedQemu := p(22, "qemu-system-x86_64.exe")
	namedOtherQemu := p(23, "qemu-system-x86_64.exe")
	launcher := p(30, "emulator.exe")
	noCreation := host.Process{PID: 40, Name: nextWindowProgram}
	imageUnreadable := p(41, nextWindowProgram)
	commandUnreadable := p(42, nextWindowProgram)
	command := func(p host.Process) ([]string, error) {
		switch p.PID {
		case 11:
			return []string{p.Name, "@mas_2", "-fishtank", "5556"}, nil
		case 21, 22:
			return nil, errors.New("unavailable")
		case 23:
			return []string{p.Name, "-avd", "mas_2"}, nil
		case 42:
			return nil, errors.New("unavailable")
		}
		if p.Name == nextWindowProgram {
			return []string{p.Name, "@" + avd, "-fishtank", "5554"}, nil
		}
		return []string{p.Name, "-avd", avd}, nil
	}
	image := func(p host.Process) (string, error) {
		switch p.PID {
		case 12:
			return otherExe, nil
		case 14:
			return strings.ToUpper(windowExe), nil
		case 15:
			return filepath.Join(otherDir, "missing", nextWindowProgram), nil
		case 41:
			return "", errors.New("unavailable")
		}
		return windowExe, nil
	}
	ownership := func(p host.Process) (bool, bool) {
		switch p.PID {
		case qemu.PID:
			return true, false
		case otherQemu.PID:
			return false, true
		}
		return false, false
	}
	for _, tt := range []struct {
		name      string
		processes []host.Process
		source    string
		pid       uint32
	}{
		{"nothing running", nil, "offline", 0},
		{"headless qemu only", []host.Process{qemu}, "unknown", 0},
		{"own window", []host.Process{qemu, window}, "unknown", window.PID},
		{"other instance's window", []host.Process{otherWindow}, "offline", 0},
		{"other instance's qemu despite unreadable command line", []host.Process{otherQemu}, "offline", 0},
		{"qemu named by command line", []host.Process{namedOtherQemu}, "offline", 0},
		{"qemu whose owner is unknown", []host.Process{unconfirmedQemu}, "unknown", 0},
		{"window of another installation", []host.Process{foreignInstallWindow}, "offline", 0},
		{"launcher only", []host.Process{launcher}, "unknown", 0},
		{"no creation time", []host.Process{noCreation}, "unknown", 0},
		{"unreadable window image path", []host.Process{imageUnreadable}, "unknown", 0},
		{"unreadable window command line", []host.Process{commandUnreadable}, "unknown", 0},
		{"window path in another case", []host.Process{caseWindow}, "unknown", caseWindow.PID},
		{"window path that cannot be identified", []host.Process{unidentifiableWindow}, "unknown", 0},
		{"two windows of one instance", []host.Process{window, secondWindow}, "unknown", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			process, source := findNextKeymapProcess(tt.processes, avd, command, image, windowExe, ownership)
			if process.PID != tt.pid || source != tt.source {
				t.Fatalf("got pid %d %q, want pid %d %q", process.PID, source, tt.pid, tt.source)
			}
		})
	}
}

// TestKeymapCapabilitiesThroughEngine runs the production entry path with a
// fixed process table: the instance's engine is read from its metadata, it
// selects the finder, and the finder's process becomes the final capabilities.
// Deleting either engine branch makes the next or classic case fail.
func TestKeymapCapabilitiesThroughEngine(t *testing.T) {
	r := keymapRoot(t)
	windowExe := filepath.Join(r.RuntimeSDK(), "emulator", nextWindowProgram)
	if err := os.MkdirAll(filepath.Dir(windowExe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(windowExe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	qemu := host.Process{PID: 20, Name: "qemu-system-x86_64.exe", Created: 20}
	launcher := host.Process{PID: 30, Name: "emulator.exe", Created: 30}
	window := host.Process{PID: 10, Name: nextWindowProgram, Created: 10}
	snapshot := keymapSnapshot{
		processes: []host.Process{qemu, launcher, window},
		command: func(p host.Process) ([]string, error) {
			if p.PID == window.PID {
				return []string{p.Name, "@mas_1", "-fishtank", "5554"}, nil
			}
			return []string{p.Name, "-avd", "mas_1"}, nil
		},
		image:       func(host.Process) (string, error) { return windowExe, nil },
		nextQemu:    func(p host.Process) (bool, bool) { return p.PID == qemu.PID, false },
		classicQemu: func(p host.Process) (bool, bool) { return p.PID == qemu.PID, false },
	}
	setEngine := func(kind string) {
		t.Helper()
		if err := os.WriteFile(r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"`+kind+`"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}

	setEngine("next")
	process, c := capabilitiesForSnapshot(r, 1, snapshot)
	if process.PID != window.PID || c.Source != "unknown" || c.Reason != nextWindowKeymapUnsupported ||
		len(c.Execute) != 0 || len(c.Edit) != 0 || len(c.GuestKeys) != 0 {
		t.Fatalf("next: process %d, capabilities %+v", process.PID, c)
	}

	setEngine("classic")
	process, c = capabilitiesForSnapshot(r, 1, snapshot)
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	const classicJSON = `{"source":"live","protocol":1,"execute":[],"edit":[],"guestKeys":[]}`
	if process.PID != qemu.PID || c.Reason != "" || string(data) != classicJSON {
		t.Fatalf("classic: process %d, json %s; want pid %d, %s", process.PID, data, qemu.PID, classicJSON)
	}

	// An unknown engine must not fall back to the classic qemu report. Install
	// one that would offer a capability if it were read.
	qemuExe := filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64", "qemu-system-x86_64.exe")
	if err := os.MkdirAll(filepath.Dir(qemuExe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qemuExe, capabilityImage(t, ".mdkey", manifestV1+"\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	setEngine("mystery")
	process, c = capabilitiesForSnapshot(r, 1, keymapSnapshot{})
	if process.PID != 0 || c.Source != "unknown" || c.Reason != "" || len(c.Execute) != 0 {
		t.Fatalf("unknown engine: process %d, capabilities %+v", process.PID, c)
	}
}
