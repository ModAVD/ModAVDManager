package keymap

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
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
		c := capabilitiesForProcess(r, 1, engine.Classic, process, source, keymapSnapshot{})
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
	if c := capabilitiesForProcess(r, 1, engine.Classic, host.Process{}, "offline", keymapSnapshot{}); c.Source != "unknown" || len(c.GuestKeys) > 0 {
		t.Fatalf("guessed capabilities from unreadable metadata: %+v", c)
	}
	setSDK("new-sdk")
	assert("unknown", host.Process{}, false)
	assert("live", host.Process{PID: 345, Created: 123}, false)
	setSDK("old-sdk")
	assert("offline", host.Process{}, false)
}

func TestDraftRechecksSourceAndWindow(t *testing.T) {
	r := keymapRoot(t)
	// Exercise the offline SDK in this fixture even when a live emulator
	// outside it makes process ownership ambiguous.
	previous := snapshotForKeymap
	t.Cleanup(func() { snapshotForKeymap = previous })
	snapshotForKeymap = func(*root.Root, int) keymapSnapshot { return keymapSnapshot{} }
	qemu := filepath.Join(r.RuntimeSDK(), "emulator", "qemu", "windows-x86_64", "qemu-system-x86_64.exe")
	if err := os.MkdirAll(filepath.Dir(qemu), 0700); err != nil {
		t.Fatal(err)
	}
	image := capabilityImage(t, ".mdkey", `{"protocol":1,"execute":["keymap.v1"],"edit":["keymap.v1"]}`+"\x00")
	if err := os.WriteFile(qemu, image, 0600); err != nil {
		t.Fatal(err)
	}
	preview := func(data []byte) VendorPreview {
		t.Helper()
		p, err := (VendorSelection{}).PreviewForInstance(bytes.NewReader(data), draftOptions(), r, 1, false, "")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	src := readVendorTestFixture(t, "ldplayer-point-and-macros.kmp")
	p := preview(src)
	if _, err := preview(src).DraftExchange(p.DraftHash, []int{4}, true); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{bytes.Replace(src, []byte("300 140"), []byte("301 141"), 1), append(bytes.Clone(src), '\n')} {
		changed := preview(data)
		if changed.CandidateHash != p.CandidateHash {
			t.Fatal("an omitted row changed the compatible candidate")
		}
		if _, err := changed.DraftExchange(p.DraftHash, []int{4}, true); errs.CodeOf(err) != errs.Busy {
			t.Fatalf("accepted stale input: %v", err)
		}
	}
	if err := os.Remove(qemu); err != nil {
		t.Fatal(err)
	}
	if _, err := preview(src).DraftExchange(p.DraftHash, []int{4}, true); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("accepted stale capabilities: %v", err)
	}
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
	if err := os.WriteFile(qemu, capabilityImage(t, ".mdkey", extendedManifestV1+"\x00"), 0600); err != nil {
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

// writeWindowRecord writes instance i's window record of root r, as the
// manager writes it when it starts the window program.
func writeWindowRecord(t *testing.T, r *root.Root, i int, rec windowrec.Record) {
	t.Helper()
	if err := os.MkdirAll(r.AvdHome(), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(windowrec.Path(r, i), b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNextKeymapProcess(t *testing.T) {
	r := keymapRoot(t)
	p := func(pid uint32, name string) host.Process {
		return host.Process{PID: pid, Name: name, Created: uint64(pid)}
	}
	const avd = "mas_1"
	windowExe := windowrec.Exe(r)
	otherDir := t.TempDir()
	otherExe := filepath.Join(otherDir, nextWindowProgram)
	for _, path := range []string{windowExe, otherExe, nextLauncherExe(r), r.EmulatorExe()} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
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
	classicLauncher := p(31, "emulator.exe")
	noCreation := host.Process{PID: 40, Name: nextWindowProgram}
	imageUnreadable := p(41, nextWindowProgram)
	commandUnreadable := p(42, nextWindowProgram)
	record := func(p host.Process) *windowrec.Record {
		return &windowrec.Record{PID: p.PID, Created: p.Created, Engine: string(engine.Next)}
	}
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
		case launcher.PID:
			return nextLauncherExe(r), nil
		case classicLauncher.PID:
			return r.EmulatorExe(), nil
		}
		return windowExe, nil
	}
	ownership := func(p host.Process) (bool, bool) {
		switch p.PID {
		case qemu.PID:
			return true, false
		case otherQemu.PID, 70:
			return false, true
		}
		return false, false
	}
	for _, tt := range []struct {
		name      string
		processes []host.Process
		record    *windowrec.Record
		source    string
		pid       uint32
	}{
		{"nothing running", nil, nil, "offline", 0},
		{"headless qemu only", []host.Process{qemu}, nil, "unknown", 0},
		{"own window", []host.Process{qemu, window}, record(window), "live", window.PID},
		{"other instance's window", []host.Process{otherWindow}, nil, "offline", 0},
		{"other instance's qemu despite unreadable command line", []host.Process{otherQemu}, nil, "offline", 0},
		{"qemu named by command line", []host.Process{namedOtherQemu}, nil, "offline", 0},
		{"qemu whose owner is unknown", []host.Process{unconfirmedQemu}, nil, "unknown", 0},
		{"window of another installation", []host.Process{foreignInstallWindow}, nil, "offline", 0},
		{"launcher only", []host.Process{launcher}, nil, "unknown", 0},
		{"another root's classic launcher", []host.Process{classicLauncher}, nil, "offline", 0},
		{"launcher of a confirmed foreign qemu", []host.Process{{PID: 30, PPID: 1, Name: "emulator.exe", Created: 10}, {PID: 70, PPID: 30, Name: "qemu-system-x86_64.exe", Created: 20}}, nil, "offline", 0},
		{"launcher PID reused after a foreign qemu", []host.Process{{PID: 30, PPID: 1, Name: "emulator.exe", Created: 80}, {PID: 70, PPID: 30, Name: "qemu-system-x86_64.exe", Created: 20}}, nil, "unknown", 0},
		{"window record names another process", []host.Process{window}, record(secondWindow), "offline", 0},
		{"no creation time", []host.Process{noCreation}, record(noCreation), "unknown", 0},
		{"no creation time in the record", []host.Process{window}, &windowrec.Record{PID: window.PID, Engine: string(engine.Next)}, "unknown", 0},
		{"unreadable window image path", []host.Process{imageUnreadable}, record(imageUnreadable), "unknown", 0},
		{"unreadable window command line", []host.Process{commandUnreadable}, record(commandUnreadable), "unknown", 0},
		{"window path in another case", []host.Process{caseWindow}, record(caseWindow), "live", caseWindow.PID},
		{"window path that cannot be identified", []host.Process{unidentifiableWindow}, record(unidentifiableWindow), "unknown", 0},
		{"two windows of one instance", []host.Process{window, secondWindow}, record(window), "live", window.PID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			os.Remove(windowrec.Path(r, 1))
			if tt.record != nil {
				writeWindowRecord(t, r, 1, *tt.record)
			}
			process, source := findNextKeymapProcess(r, 1, tt.processes, command, image, ownership)
			if process.PID != tt.pid || source != tt.source {
				t.Fatalf("got pid %d %q, want pid %d %q", process.PID, source, tt.pid, tt.source)
			}
		})
	}
}

// TestNextKeymapProcessAnotherRoot: root A is stopped while root B runs its
// same-numbered instance (launcher, qemu and window program). With one SDK
// shared by both roots the window's path and @mas_<i> are the same for A and B;
// A's own window record is what keeps B's processes from being taken for A's.
func TestNextKeymapProcessAnotherRoot(t *testing.T) {
	for _, tt := range []struct {
		name   string
		shared bool
	}{
		{"one SDK for both roots", true},
		{"one SDK per root", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, b := keymapRoot(t), keymapRoot(t)
			if tt.shared {
				meta, err := json.Marshal(map[string]string{"sdkRoot": a.SDK()})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(b.MetadataPath(), meta, 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, r := range []*root.Root{a, b} {
				for _, path := range []string{windowrec.Exe(r), nextLauncherExe(r), r.EmulatorExe()} {
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			launcher := host.Process{PID: 30, Name: "emulator.exe", Created: 100}
			qemu := host.Process{PID: 20, Name: "qemu-system-x86_64.exe", Created: 200, PPID: launcher.PID}
			window := host.Process{PID: 10, Name: nextWindowProgram, Created: 300, PPID: launcher.PID}
			// B's own record: A must not read it.
			writeWindowRecord(t, b, 1, windowrec.Record{PID: window.PID, Created: window.Created,
				Engine: string(engine.Next), QemuPID: qemu.PID, QemuCreated: qemu.Created})
			command := func(p host.Process) ([]string, error) {
				if p.Name == nextWindowProgram {
					return []string{p.Name, "@mas_1", "-fishtank", "5554"}, nil
				}
				return []string{p.Name, "-avd", "mas_1"}, nil
			}
			image := func(p host.Process) (string, error) {
				if p.Name == nextWindowProgram {
					return windowrec.Exe(b), nil
				}
				return nextLauncherExe(b), nil
			}
			// B's qemu is confirmed by its runtime file to be another instance's.
			ownership := func(p host.Process) (bool, bool) { return false, p.PID == qemu.PID }
			process, source := findNextKeymapProcess(a, 1, []host.Process{launcher, qemu, window}, command, image, ownership)
			if process.PID != 0 || source != "offline" {
				t.Fatalf("got pid %d %q, want pid 0 offline", process.PID, source)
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

	writeWindowRecord(t, r, 1, windowrec.Record{PID: window.PID, Created: window.Created, Engine: string(engine.Next)})
	setEngine("next")
	process, c := capabilitiesForSnapshot(r, 1, snapshot)
	if process.PID != window.PID || c.Source != "unknown" || c.Reason != nextWindowKeymapUnverified ||
		len(c.Execute) != 0 || len(c.Edit) != 0 || len(c.GuestKeys) != 0 {
		t.Fatalf("next: process %d, capabilities %+v", process.PID, c)
	}

	doc := Path(r, 1)
	publish := func(t *testing.T, mutate func(map[string]any)) {
		t.Helper()
		report := map[string]any{
			"protocol": 1, "pid": window.PID, "creationTime": "10", "instance": 1,
			"document": doc, "execute": []string{"keymap.v1", guestKeyV1},
			"edit": []string{"keymap.v1", guestKeyV1}, "guestKeys": []string{guestKeyEscape},
		}
		mutate(report)
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(doc+".capabilities.json", data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot.windowProtocol = func(pid, epoch uint32) bool { return pid == window.PID && epoch == 0 }
	snapshot.findProcess = func(pid uint32) (host.Process, bool) { return window, pid == window.PID }
	for _, tc := range []struct {
		name, field             string
		value                   any
		property, known, escape bool
	}{
		{"verified live receipt", "", nil, true, true, true},
		{"basic actions, no keyboard", "guestKeys", []string{}, true, true, false},
		{"wrong PID", "pid", qemu.PID, true, false, false},
		{"different creation time", "creationTime", "9", true, false, false},
		{"wrong instance", "instance", 2, true, false, false},
		{"wrong document", "document", Path(r, 2), true, false, false},
		{"no protocol on own HWND", "", nil, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			publish(t, func(blob map[string]any) {
				if tc.field != "" {
					blob[tc.field] = tc.value
				}
			})
			s := snapshot
			if !tc.property {
				s.windowProtocol = func(uint32, uint32) bool { return false }
			}
			p, caps := capabilitiesForSnapshot(r, 1, s)
			wantSource := "unknown"
			if tc.known {
				wantSource = "live"
			}
			if p.PID != window.PID || caps.Source != wantSource ||
				caps.CanExecuteGuestKey(guestKeyEscape) != tc.escape ||
				caps.CanEditGuestKey(guestKeyEscape) != tc.escape ||
				(tc.known && (caps.Reason != "" || !slices.Contains(caps.Execute, "keymap.v1"))) ||
				(!tc.known && (caps.Reason != nextWindowKeymapUnverified || len(caps.Execute) != 0 || len(caps.Edit) != 0)) {
				t.Fatalf("target=%d capabilities=%+v", p.PID, caps)
			}
			draft := escapeDocument()
			if err := caps.checkGuestKeyWrite(emptyDocument(), &draft, engine.Next); (err == nil) != tc.escape {
				t.Fatalf("save Escape after verification: %v", err)
			}
		})
	}
	publish(t, func(map[string]any) {})
	headless := snapshot
	headless.processes = []host.Process{qemu, launcher}
	if p, caps := capabilitiesForSnapshot(r, 1, headless); p.PID != 0 || caps.Source != "unknown" || len(caps.Execute) != 0 {
		t.Fatalf("headless with leftover receipt: target=%d capabilities=%+v", p.PID, caps)
	}
	otherImage := snapshot
	otherExe := filepath.Join(t.TempDir(), nextWindowProgram)
	if err := os.WriteFile(otherExe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	otherImage.image = func(host.Process) (string, error) { return otherExe, nil }
	if p, caps := capabilitiesForSnapshot(r, 1, otherImage); p.PID != 0 || caps.Source != "unknown" || len(caps.Execute) != 0 {
		t.Fatalf("wrong image with matching receipt: target=%d capabilities=%+v", p.PID, caps)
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

func TestNextVendorPreviewKeepsEscapeOutOfDirectImport(t *testing.T) {
	r := keymapRoot(t)
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"next"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	previous := snapshotForKeymap
	t.Cleanup(func() { snapshotForKeymap = previous })
	input := escapeFixture(t, escapeCurve, escapeMacro)
	preview := func(data []byte, reviewed string) (VendorPreview, error) {
		return (VendorSelection{}).PreviewForInstance(bytes.NewReader(data), draftOptions(), r, 1, reviewed != "", reviewed)
	}
	openKeymapWindow(t, r, 10, false)
	unverified, err := preview(input, "")
	if err != nil || len(unverified.Rows) != 11 || unverified.Rows[10].Reason != VendorRuntimeCapabilityRequired ||
		unverified.Rows[10].Rewrite != nil || unverified.DraftHash != "" {
		t.Fatalf("unverified target: %+v, %v", unverified, err)
	}
	openKeymapWindow(t, r, 11, true)
	p, err := preview(input, "")
	if err != nil || len(p.Rows) != 11 || p.Candidate == nil || p.CandidateHash == "" {
		t.Fatalf("targeted preview: %+v, %v", p, err)
	}
	pulse := p.Rows[10]
	if pulse.Supported || pulse.Reason != "incompatible_key_output" || pulse.Rewrite == nil ||
		pulse.Rewrite.Mode != "pulse" || p.Rows[9].Rewrite == nil || p.Rows[9].Rewrite.Mode != "hold" {
		t.Fatalf("Next translates Esc to Back: raw=%+v, pulse=%+v", p.Rows[9], pulse)
	}
	if _, err := p.DraftExchange(p.DraftHash, []int{11}, false); err == nil {
		t.Fatal("omitted rows accepted without confirmation")
	}
	modified, err := p.DraftExchange(p.DraftHash, []int{11}, true)
	if err != nil || len(modified.Profiles[0].Bindings) != 4 || modified.Profiles[0].Bindings[3].Action.Mode != "pulse" {
		t.Fatalf("explicit rewrite: %+v, %v", modified, err)
	}
	for _, stale := range []struct {
		source []byte
		hash   string
	}{
		{input, unverified.CandidateHash},
		{bytes.Replace(input, []byte("300 140"), []byte("301 140"), 1), p.CandidateHash},
	} {
		if _, err := preview(stale.source, stale.hash); errs.CodeOf(err) != errs.Busy {
			t.Fatalf("stale review accepted: %v", err)
		}
	}
	final, err := preview(input, p.CandidateHash)
	if err != nil || final.Rows[10].Supported || final.Rows[10].Rewrite != nil {
		t.Fatalf("recheck: %+v, %v", final, err)
	}
	direct, err := final.Importable(true)
	if err != nil || len(direct.Profiles[0].Bindings) != 3 || requiresGuestKey(direct.Profiles[0]) {
		t.Fatalf("direct import: %+v, %v", direct, err)
	}
	if _, err := Import(t.Context(), r, 1, 0, direct); err != nil {
		t.Fatal(err)
	}
	openKeymapWindow(t, r, 12, true)
	if _, err := preview(input, p.CandidateHash); errs.CodeOf(err) != errs.Busy {
		t.Fatalf("new window accepted stale preview: %v", err)
	}
	reopened, err := preview(input, "")
	if err != nil || reopened.DraftHash == "" || reopened.DraftHash == p.DraftHash {
		t.Fatalf("new window did not invalidate draft: %v", err)
	}
}

func TestNextEscapeLaunchRequiresNextEvidence(t *testing.T) {
	r := keymapRoot(t)
	const index = 1
	// Classic QEMU and an older Fishtank share a .mdkey. Neither proves
	// a fresh Fishtank will really enable the mapping in its gRPC UI.
	for _, path := range []string{
		windowrec.Exe(r),
		filepath.Join(r.RuntimeSDK(), "emulator", "qemu", root.CurrentPlatform().QemuDir, root.CurrentPlatform().QEMU),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, capabilityImage(t, ".mdkey", manifestV1+"\x00"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"instances":{"1":{"engine":"next"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, offline := capabilitiesForSnapshot(r, index, keymapSnapshot{})
	if offline.Source != "offline" || offline.Reason != nextWindowKeymapUnverified || len(offline.Execute) != 0 || len(offline.Edit) != 0 {
		t.Fatalf("legacy manifest became a capability: %+v", offline)
	}
	for _, tc := range []struct {
		name   string
		doc    Document
		attach bool
	}{
		{"empty scheme allows handshake", emptyDocument(), true},
		{"ordinary tap allows handshake", func() Document {
			d := escapeDocument()
			d.Profiles[0].Bindings[0].Action = Action{Type: "tap", Point: []float64{0.25, 0.75}, DurationMS: 60}
			return d
		}(), true},
		{"disabled Esc selection omitted", func() Document { d := escapeDocument(); d.Enabled = false; return d }(), false},
		{"enabled Esc requires pairing", escapeDocument(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := Path(r, index)
			if err := write(t.Context(), path, tc.doc); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			attach, err := CheckNextLaunch(r, index)
			if attach != tc.attach || err != nil {
				t.Fatalf("Next attach=%t err=%v, want legacy attach=%t", attach, err, tc.attach)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("preflight modified the profile: %v", err)
			}
		})
	}
	if attach, err := CheckLaunch(r, index, r.EmulatorExe()); err != nil || !attach {
		t.Fatalf("classic gate no longer recognizes classic .mdkey: attach=%t err=%v", attach, err)
	}
	path := Path(r, index)
	if err := os.WriteFile(path, []byte(`{"enabled":true`), 0600); err != nil {
		t.Fatal(err)
	}
	if attach, err := CheckNextLaunch(r, index); err == nil || attach {
		t.Fatalf("unchecked keymap attached to Next: attach=%t err=%v", attach, err)
	}
}
