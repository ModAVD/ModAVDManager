// 合并自：bootprogress_test.go、engine_test.go、installerx_helpers_test.go、instsettings_test.go、kernelsu_next_cpuinfo_test.go、kernelsu_next_libs_test.go、kernelsu_next_printk_test.go、qemu_errors_test.go、stop_policy_test.go、stop_trace_test.go、testvar_test.go、boot_count_test.go

package emu

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/bootcount"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/diag"
	"modavd/internal/emu/guesttune"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/emu/shutdown"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/hostdns"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// ==================== bootprogress_test.go ====================
// bootTestManager is a manager on a temporary root (nothing of it is ever started).
func bootTestManager(t *testing.T) *Manager {
	t.Helper()
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Manager{Root: r, Log: logx.Nop(), ADB: adb.New(r, logx.Nop())}
}

func TestRemoveLockFilesClearsBootHistory(t *testing.T) {
	m := bootTestManager(t)
	store := m.bootProgressStore()
	if err := store.RecordSeconds(3, 20); err != nil {
		t.Fatal(err)
	}
	m.removeLockFiles(3)
	if _, err := os.Stat(store.HistoryPath(3)); !os.IsNotExist(err) {
		t.Errorf("history left after delete: %v", err)
	}
}

// TestProgressorPublishes: what a start sends is what it publishes for the boot screen and status, the same values in
// the same order, also with no caller listening; the published bar only grows and is below the total until done.
func TestProgressorPublishes(t *testing.T) {
	type ev struct {
		step string
		done int
	}
	var sent, pub []ev
	p := &progressor{fn: func(pr Progress) { sent = append(sent, ev{pr.Step, pr.Done}) },
		pub: func(step string, done int) { pub = append(pub, ev{step, done}) }}
	p.emit("launch", "a", progressLaunch)
	p.emit("boot", "b", emuboot.WaitDone(5*time.Second, 20*time.Second))
	p.emit("boot", "c", 10) // lower than before
	p.emit("boot", "d", progressBooted)
	p.emit("tune", "e", progressTotal+3)
	p.emit("done", "f", progressTotal)
	if len(pub) != len(sent) || len(pub) != 6 {
		t.Fatalf("published %v, sent %v", pub, sent)
	}
	for k := range pub {
		if pub[k] != sent[k] {
			t.Errorf("#%d published %v, sent %v", k, pub[k], sent[k])
		}
		if k > 0 && pub[k].done <= pub[k-1].done {
			t.Errorf("#%d went back: %v", k, pub)
		}
		if k < len(pub)-1 && pub[k].done >= progressTotal {
			t.Errorf("#%d at the total before done: %v", k, pub)
		}
	}

	// no caller (the CLI's start): published all the same
	pub = nil
	q := &progressor{pub: func(step string, done int) { pub = append(pub, ev{step, done}) }}
	q.emit("launch", "a", progressLaunch)
	q.emit("boot", "b", progressLaunch)
	if len(pub) != 2 || pub[0].done != progressLaunch || pub[1].done != progressLaunch+1 {
		t.Errorf("published without a caller: %v", pub)
	}
}

// TestBootProgressFile: the bar a start published is read back with its round; status believes it only while a start
// holds the instance, and the execution bridge's task speaks for it while it runs.
func TestBootProgressFile(t *testing.T) {
	m := bootTestManager(t)
	if _, ok := m.bootProgressStore().Read(2); ok {
		t.Fatal("a missing bar was read")
	}
	if got := m.startBar(2, true); got != 0 {
		t.Fatalf("no bar: %d", got)
	}
	m.publishBootProgress(2, "r1", "boot", 345)
	got, ok := m.bootProgressStore().Read(2)
	if !ok || got != (contract.BootProgressSnapshot{Round: "r1", Step: "boot", Done: 345}) {
		t.Fatalf("read %+v %v", got, ok)
	}
	if bar := m.startBar(2, true); bar != 345 {
		t.Errorf("held: %d, want 345", bar)
	}
	if bar := m.startBar(2, false); bar != 0 {
		t.Errorf("no start holds it (a killed start left it): %d, want 0", bar)
	}
	m.clearBootProgress(2)
	if _, ok := m.bootProgressStore().Read(2); ok {
		t.Error("cleared bar still read")
	}
	m.clearBootProgress(2) // nothing to clear: no error
}

func TestProgressorBootCompletionIsNotProgressPercent(t *testing.T) {
	var got []Progress
	p := &progressor{fn: func(event Progress) { got = append(got, event) }}
	for range 3 {
		p.emit("boot", "waiting", progressBooted-1)
	}
	p.emitBootComplete("booted")
	if len(got) != 4 {
		t.Fatalf("got %d progress events, want 4", len(got))
	}
	for i, event := range got {
		if event.Done != progressBooted-1+i || event.BootComplete != (i == 3) {
			t.Errorf("event %d: %+v", i, event)
		}
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if _, present := fields["BootComplete"]; present || bytes.Contains(data, []byte("boot_complete")) {
			t.Errorf("internal marker leaked into wire format: %s", data)
		}
	}
}

// ==================== engine_test.go ====================
// TestStrictEngine: the one engine check of the entry points refuses anything
// this version does not know - an unknown value and a key that was there but
// not a string (Unknown) alike - while no key stays classic.
func TestStrictEngine(t *testing.T) {
	for _, c := range []struct {
		name string
		kind engine.Kind
		want string
	}{
		{"absent", "", ""},
		{"classic", engine.Classic, ""},
		{"unclear", engine.Unknown, "引擎不明"},
		{"unknown", engine.Kind("bogus"), `未知引擎 "bogus"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec, err := strictEngine(&avd.Instance{Index: 3, Engine: c.kind})
			if root.CurrentPlatform().SDKEngine() == root.NextEngineName && c.want == "" {
				c.want = avd.NextOnlyAdvice()
			}
			if c.want == "" {
				if err != nil || spec.Kind != engine.Classic {
					t.Fatalf("strictEngine(%q) = %+v, %v", c.kind, spec, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("strictEngine(%q) error = %v, want %q", c.kind, err, c.want)
			}
		})
	}
}

func TestSDKOps(t *testing.T) {
	k := engine.Classic
	if root.CurrentPlatform().SDKEngine() == root.NextEngineName {
		if opsFor(k) != nil || opsFor("") != nil {
			t.Fatal("unexpected default launcher")
		}
		return
	}
	ops := opsFor(k)
	if _, ok := ops.(sdkOps); !ok || ops.Spec().Kind != k {
		t.Fatalf("SDK ops for %s: %T", k, ops)
	}
	o := hostlaunch.ArgsOptions{Headless: true, GPUMode: "host"}
	got, err := ops.LaunchArgs("mas_3", 20030, 4096, o)
	if err != nil {
		t.Fatal(err)
	}
	if want := hostlaunch.SDKArgs("mas_3", 20030, 4096, o); !reflect.DeepEqual(got, want) {
		t.Errorf("LaunchArgs = %q, want hostlaunch.SDKArgs %q", got, want)
	}
}

// TestOpsForNext: the new engine has its own ops; its launch list is built in
// launch_next.go (its own golden test).
func TestOpsForNext(t *testing.T) {
	ops := opsFor(engine.Next)
	if ops == nil {
		t.Fatal("opsFor(Next) = nil")
	}
	if _, ok := ops.(nextOps); !ok {
		t.Errorf("opsFor(Next) = %T, want nextOps", ops)
	}
	if s := ops.Spec(); s.Kind != engine.Next {
		t.Errorf("Spec().Kind = %q, want %q", s.Kind, engine.Next)
	}
}

func TestOpsForUnknown(t *testing.T) {
	for _, k := range []engine.Kind{"bogus", "classic "} {
		if ops := opsFor(k); ops != nil {
			t.Errorf("opsFor(%q) = %T, want nil: unknown engines are refused before a launch", k, ops)
		}
	}
}

// TestLauncherExe: the start target of an engine; classic is exactly
// Root.EmulatorExe, the new engine runs from its own directory.
func TestLauncherExe(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if root.CurrentPlatform().SDKEngine() == root.NextEngineName {
		if got := launcherExe(r, engine.Next); got != filepath.Join(r.EngineEmulatorDir(), "emulator") {
			t.Fatal(got)
		}
		return
	}
	if got, want := launcherExe(r, engine.Classic), r.EmulatorExe(); got != want {
		t.Errorf("classic launcher = %q, want %q", got, want)
	}
	next := launcherExe(r, engine.Next)
	if !strings.Contains(next, "engine-next") || !strings.HasSuffix(next, "emulator.exe") {
		t.Errorf("next launcher = %q", next)
	}
}

func TestSpecDataDisk(t *testing.T) {
	k := engine.Classic
	want := []string{userdataBacking, userdataOverlay}
	if root.CurrentPlatform().SDKEngine() == root.NextEngineName {
		k = engine.Next
		want = []string{"userdata.img", "userdata.img.qcow2"}
	}
	s, ok := engine.For(k)
	if !ok {
		t.Fatal(k)
	}
	if !reflect.DeepEqual(s.DataDisk, want) {
		t.Errorf("DataDisk = %v, want %v", s.DataDisk, want)
	}
}

// A synthetic private layer and an empty, indexed object. Use real headers
// and metadata so both disk reporting and move tests exercise Current.
func writeSharedNextDisk(t *testing.T, dir string, spec engine.Spec) string {
	t.Helper()
	const size = 64 << 30
	id := strings.Repeat("3", 64)
	name := sharedisk.Backing(id)
	base := filepath.Join(dir, filepath.FromSlash(name))
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := make([]byte, 1<<16)
	copy(b, "QFI\xfb")
	be := binary.BigEndian
	be.PutUint32(b[4:], 3)
	be.PutUint32(b[20:], 16)
	be.PutUint64(b[24:], size)
	be.PutUint32(b[100:], 104)
	write(base, b)
	if err := os.Chmod(base, 0400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(base, 0600) })
	st, err := os.Stat(base)
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(filepath.Dir(base), "object.json"), []byte(fmt.Sprintf(
		`{"id":%q,"virtual_bytes":%d,"image_length":%d,"image_modified_ns":%d}`, id, size, st.Size(), st.ModTime().UnixNano())))
	write(filepath.Join(filepath.Dir(base), "blocks.idx"), be.AppendUint64([]byte("MAVDIDX1"), size))
	be.PutUint64(b[8:], 128)
	be.PutUint32(b[16:], uint32(len(name)))
	copy(b[128:], name)
	write(filepath.Join(dir, spec.DataDiskOverlay()), b)
	write(filepath.Join(dir, sharedisk.Marker), []byte(id))
	return name
}

func TestSharedDiskOperationErrors(t *testing.T) {
	if err := requireLifecycle(); err != nil {
		t.Skip(err)
	}
	m := bootTestManager(t)
	const i = 0
	// Register a stopped Next instance without requiring a local SDK or the
	// host's regional settings. Every operation must stop before image I/O.
	if err := os.Mkdir(m.Root.DefaultInstanceDir(i), 0700); err != nil {
		t.Fatal(err)
	}
	spec, _ := engine.For(engine.Next)
	cfg := avd.NewIni()
	cfg.Set("target", spec.TargetAPI)
	cfg.Set("image.sysdir.1", spec.ImageSysdir)
	meta := jsonord.NewObject().Obj()
	meta.Set(root.InstanceEngineKey, jsonord.NewString(string(engine.Next)))
	if _, err := avd.RegisterCopy(m.Root, i, cfg, "", meta); err != nil {
		t.Fatal(err)
	}
	setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return nil })
	for _, tc := range []struct{ action, want string }{
		{"share", "无法合并数据盘"},
		{"shared", "无法查看共享数据盘占用"},
		{"verify-shared", "无法校验共享数据盘"},
		{"detach", "无法解除数据盘共享"},
		{"clone", "无法复制"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			run := func() error {
				if tc.action == "clone" {
					_, err := m.Clone(t.Context(), i, CloneRequest{})
					return err
				}
				_, err := m.SharedDisk(t.Context(), i, tc.action, nil)
				return err
			}
			for _, kind := range []string{"disk", "start", "stop", "bridge", "create"} {
				lock, ok, err := host.TryLock(m.lockPath(i, kind))
				if err != nil || !ok {
					t.Fatalf("lock %s: %v, %v", kind, ok, err)
				}
				err = run()
				lock.Unlock()
				d := errs.DetailsOf(err)
				if errs.CodeOf(err) != errs.Busy || d[errs.Reason] != "locked" || d[errs.Lock] != kind ||
					!strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "整理磁盘") {
					t.Fatalf("%s lock: %v, %v", kind, err, d)
				}
			}
			setTestVar(t, &qemuScan, func([]int) map[int]host.Process { return map[int]host.Process{i: {PID: 4242}} })
			err := run()
			if errs.CodeOf(err) != errs.Busy || errs.DetailsOf(err)[errs.Reason] != "running" ||
				!strings.Contains(err.Error(), tc.want) || !strings.Contains(errs.As(err).Advice, "正常关闭") ||
				strings.Contains(errs.As(err).Advice, "复制") != (tc.action == "clone") {
				t.Fatalf("running: %+v", errs.As(err))
			}
		})
	}
	if err := m.creationAttempt().Set(i, creationFailed, "interrupted", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SharedDisk(t.Context(), i, "verify-shared", nil); errs.CodeOf(err) != errs.NotReady ||
		!strings.Contains(err.Error(), "无法校验共享数据盘") {
		t.Fatalf("incomplete instance: %v", err)
	}
}

func TestSharedNextDiskReports(t *testing.T) {
	m := bootTestManager(t)
	spec, _ := engine.For(engine.Next)
	in := &avd.Instance{Index: 1, Engine: engine.Next, Dir: m.Root.DefaultInstanceDir(1)}
	name := writeSharedNextDisk(t, in.Dir, spec)
	local := filepath.Join(in.Dir, spec.DataDiskBacking())
	if err := os.WriteFile(local, []byte("local seed"), 0600); err != nil {
		t.Fatal(err)
	}
	s := m.diskService()
	s.RequireLifecycle = func() error { return nil }
	s.Instance = func(int) (*avd.Instance, error) { return in, nil }
	s.RequireDiskInfoEngine = func(*avd.Instance) (engine.Spec, error) { return spec, nil }
	s.QemuRunning = func(int) (bool, error) { return true, nil }
	for _, damaged := range []bool{false, true} {
		if damaged {
			if err := os.WriteFile(filepath.Join(in.Dir, sharedisk.Marker), []byte(strings.Repeat("4", 64)), 0600); err != nil {
				t.Fatal(err)
			}
		}
		details, err := s.Details(t.Context(), in.Index)
		if err != nil {
			t.Fatal(err)
		}
		info, err := s.Info(t.Context(), in.Index)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range []*DiskFileInfo{info.Backing, details.Backing} {
			if damaged {
				if b != nil || len(details.Warnings) == 0 || len(info.Warnings) == 0 {
					t.Fatalf("damaged reference reported as a valid backing: %+v / %+v", info, details)
				}
			} else if b == nil || b.Path != filepath.Join(in.Dir, filepath.FromSlash(name)) || b.LogicalBytes != 1<<16 {
				t.Fatalf("expected the shared object, got %+v", b)
			}
		}
	}
}

// TestEngineCapsOfEveryHost: what is declared for each platform row, on any computer. A capability that no row
// declares, or that is missing from a row by mistake, shows as a difference.
func TestEngineCapsOfEveryHost(t *testing.T) {
	linuxNext := []string{"known", "clone", "boot", "resume", "force_stop", "window_fps", "device_profile", "disk.info"}
	windowsNext := []string{"known", "clone", "boot", "resume", "play_store", "app_proxy", "proxy_next_boot", "app_keepalive", "diagnostics",
		"keymap_manage", "storage_dir", "force_stop", "window_show", "window_hide", "window_detach", "window_fps", "app_root", "device_profile", "smart_memory_optimization",
		"disk.info", "disk.compact", "disk.trim", "disk.download_disk", "disk.grow"}
	named := map[string]bool{}
	for _, tc := range []struct {
		name     string
		platform root.Platform
		display  string
		native   bool // a macOS build with cgo, whatever this computer is
		kind     engine.Kind
		want     []string
	}{
		{"windows next", root.WindowsPlatform(), "", false, engine.Next, windowsNext},
		{"windows classic", root.WindowsPlatform(), "", false, engine.Classic, []string{"known", "clone", "boot", "resume", "bridge", "play_store", "kernelsu",
			"guest_lib_patches", "app_proxy", "app_keepalive", "diagnostics", "gles32", "keymap", "keymap_manage", "force_stop", "window_show", "window_hide",
			"disk.info", "disk.compact", "disk.trim", "disk.download_disk", "disk.grow"}},
		{"linux next", root.LinuxPlatform(), ":1", false, engine.Next, append([]string{"window_show", "window_detach"}, linuxNext...)},
		{"linux next without display", root.LinuxPlatform(), "", true, engine.Next, linuxNext},
		{"linux classic", root.LinuxPlatform(), ":1", false, engine.Classic, nil},
		{"macos next", root.DarwinPlatform(), "", true, engine.Next, []string{"known", "clone", "boot", "resume", "window_show", "window_hide", "window_detach", "disk.info"}},
		{"macos next without cgo", root.DarwinPlatform(), "", false, engine.Next, []string{"known", "clone", "boot", "resume", "disk.info"}},
		{"macos classic", root.DarwinPlatform(), "", true, engine.Classic, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DISPLAY", tc.display)
			got := trueFields(reflect.ValueOf(engineCapsOn(tc.platform, tc.kind, tc.native)), "")
			want := slices.Sorted(slices.Values(tc.want))
			if !slices.Equal(got, want) {
				t.Fatalf("got  %q\nwant %q", got, want)
			}
			caps := EngineCapsOn(tc.platform, tc.kind)
			spec, ok := engine.ForPlatform(tc.platform, tc.kind)
			var cpu engine.CPURange
			if ok && tc.kind == engine.Next {
				cpu = engine.NextCPURange(spec.Process)
			}
			if caps.MinCPU != cpu.Min || caps.MaxCPU != cpu.Max || !slices.Equal(caps.CPUChoices, cpu.Choices) ||
				!slices.Equal(caps.RenderModes, engine.RenderModes(spec.Process)) || !slices.Equal(caps.GraphicsBackends, engine.GraphicsBackends(spec.Process)) {
				t.Errorf("limits %+v do not match the ones that are checked", caps)
			}
			for _, name := range got {
				named[name] = true
			}
		})
	}
	every := EngineCaps{}
	setBools(reflect.ValueOf(&every).Elem())
	for _, name := range trueFields(reflect.ValueOf(every), "") {
		if !named[name] {
			t.Errorf("no platform row declares %s: fill it in EngineCapsOn and name it here", name)
		}
	}
	b, err := json.Marshal(EngineCaps{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"force_stop", "window_show", "window_hide", "window_detach", "window_fps", "app_root", "device_profile"} {
		if !strings.Contains(string(b), `"`+name+`":false`) {
			t.Errorf("%s is left out when false, which reads as an older manager: %s", name, b)
		}
	}
}

// TestLiveLogcatSupported: Windows collects logcat into files, and macOS has not been tried.
func TestLiveLogcatSupported(t *testing.T) {
	for p, want := range map[root.Platform]bool{root.LinuxPlatform(): true, root.WindowsPlatform(): false, root.DarwinPlatform(): false} {
		b, err := json.Marshal(PlatformInfo(p))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(b), `"live_logcat_supported":true`); got != want {
			t.Errorf("%+v: got %v", p, got)
		}
	}
}

// TestWindowStartReady: whether a start can open a window depends on the display and the window program of this
// computer, not only on the platform.
func TestWindowStartReady(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	p := root.CurrentPlatform()
	t.Setenv("DISPLAY", ":1")
	if got := WindowStartReady(r, false); got != p.Windows() {
		t.Errorf("without a window program: %v", got)
	}
	if got := WindowStartReady(r, true); got != (p.Windows() || p.AppleSilicon()) {
		t.Errorf("with a verified display session: %v", got)
	}
	if !p.Linux() {
		return
	}
	layout := r.WindowProgramLayout()
	for _, file := range layout.RequiredFiles() {
		path := filepath.Join(layout.Dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if !WindowStartReady(r, false) {
		t.Error("an installed window program on a desktop cannot open a window")
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if WindowStartReady(r, false) {
		t.Error("the window program cannot run without X11 or XWayland")
	}
}

// trueFields are the JSON names of v's fields that are true, sorted.
func trueFields(v reflect.Value, prefix string) (names []string) {
	for i := range v.NumField() {
		name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		switch f := v.Field(i); f.Kind() {
		case reflect.Bool:
			if f.Bool() {
				names = append(names, prefix+name)
			}
		case reflect.Struct:
			names = append(names, trueFields(f, prefix+name+".")...)
		}
	}
	slices.Sort(names)
	return names
}

func setBools(v reflect.Value) {
	for i := range v.NumField() {
		switch f := v.Field(i); f.Kind() {
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Struct:
			setBools(f)
		}
	}
}

// TestEngineCaps: the page's capabilities are engine.Spec's, for every kind:
// unknown engines have none. Next supports cloning, Play Store, disk info,
// offline compaction, trim, the download disk and growth.
func TestEngineCaps(t *testing.T) {
	classic := engineCaps(engine.Classic)
	next := engineCaps(engine.Next)
	for _, kind := range []engine.Kind{engine.Classic, engine.Next, engine.Unknown, "bogus"} {
		want := root.CurrentPlatform().Windows() && (kind == engine.Classic || kind == engine.Next)
		if got := engineCaps(kind).KeymapManage; got != want {
			t.Errorf("engineCaps(%q).KeymapManage = %v, want %v", kind, got, want)
		}
		spec, ok := engine.For(kind)
		if got := engineCaps(kind).StorageDir; got != (ok && spec.Features.StorageDir) {
			t.Errorf("engineCaps(%q).StorageDir = %v, inconsistent with engine support", kind, got)
		}
	}
	if root.CurrentPlatform().SDKEngine() == root.NextEngineName {
		if classic.Known || classic.Boot || classic.Resume {
			t.Fatalf("unexpected classic capabilities: %+v", classic)
		}
		if !next.Known || !next.Boot || !next.Resume || !next.Clone || next.Bridge || next.PlayStore ||
			next.KernelSU || next.GuestLibPatches || next.AppProxy || next.AppKeepalive ||
			next.Diagnostics || next.GLES32 || next.Keymap || next.Disk != (EngineDiskCaps{Info: true}) {
			t.Errorf("stock Next capabilities = %+v", next)
		}
	} else {
		if !classic.Known || !classic.Clone || !classic.Boot || !classic.Resume || !classic.Bridge || !classic.PlayStore ||
			!classic.KernelSU || !classic.GuestLibPatches || !classic.AppProxy || !classic.AppKeepalive || !classic.Diagnostics ||
			!classic.GLES32 || !classic.Keymap {
			t.Errorf("classic caps = %+v, want every feature", classic)
		}
		if !classic.Disk.Info || !classic.Disk.Compact || !classic.Disk.Trim || !classic.Disk.DownloadDisk || !classic.Disk.Grow {
			t.Errorf("classic disk caps = %+v, want every tool", classic.Disk)
		}
		if !slices.Contains(classic.MemoryChoices, 8192) || classic.DefaultMemoryMB != 6144 {
			t.Errorf("classic memory = %v, default %d", classic.MemoryChoices, classic.DefaultMemoryMB)
		}

		if !next.Known {
			t.Fatal("next caps are not known")
		}
		if !next.Clone {
			t.Errorf("next caps = %+v, want clone (the key disk keeps its backing)", next)
		}
		if next.Bridge || !next.PlayStore || next.KernelSU || next.GuestLibPatches || !next.AppProxy || !next.ProxyNextBoot ||
			!next.AppKeepalive || !next.Diagnostics || next.GLES32 || next.Keymap ||
			!next.Disk.Info || !next.Disk.Compact || !next.Disk.Trim || !next.Disk.DownloadDisk || !next.Disk.Grow {
			t.Errorf("next caps = %+v, want clone, Play Store, next services and disk info, compact, trim, download and growth", next)
		}
	}
	if classic.MinCPU != 0 || classic.MinMemoryMB != 0 || classic.MinFPS != 0 || classic.CPUChoices != nil || classic.FPSChoices != nil {
		t.Errorf("Classic must not advertise custom resource ranges: %+v", classic)
	}
	if next.MinCPU != 1 || next.MaxCPU != 6 || next.DefaultCPU != 6 || !slices.Equal(next.CPUChoices, []int{1, 2, 4, 6}) ||
		next.MinMemoryMB != 1024 || next.MaxMemoryMB != 8192 || next.MinFPS != 15 || next.MaxFPS != 500 || !slices.Equal(next.FPSChoices, engine.NextFPSChoices) || next.DefaultFPS != 60 {
		t.Errorf("Next resource capabilities: %+v", next)
	}
	if want := []int{1024, 1536, 2048, 3072, 4096, 6144, 8192}; !slices.Equal(next.MemoryChoices, want) || next.DefaultMemoryMB != 6144 {
		t.Errorf("next memory = %v, default %d, want %v / 6144", next.MemoryChoices, next.DefaultMemoryMB, want)
	}

	for _, k := range []engine.Kind{engine.Unknown, "bogus"} {
		c := engineCaps(k)
		if c.Known || c.Clone || c.Boot || c.Resume || c.Bridge || c.PlayStore || c.KernelSU || c.GuestLibPatches ||
			c.AppProxy || c.AppKeepalive || c.Diagnostics || c.GLES32 || c.Keymap ||
			c.Disk.Info || c.Disk.Compact || c.Disk.Trim || c.Disk.DownloadDisk || c.Disk.Grow || c.MemoryChoices != nil {
			t.Errorf("engineCaps(%q) = %+v, want nothing", k, c)
		}
	}

	// Boot is the back end's own judgment: exactly when the boot entry point
	// accepts the instance does the page offer 开机 (never by engine name).
	for _, k := range []engine.Kind{engine.Classic, engine.Next, engine.Unknown, "bogus"} {
		cfg := avd.NewIni()
		cfg.Set("target", "android-37.0")
		spec, _ := engine.For(engine.Next)
		cfg.Set("image.sysdir.1", spec.ImageSysdir)
		bootable := requireBootableEngine(&avd.Instance{Index: 3, Engine: k, Config: cfg}) == nil
		if got := engineCaps(k).Boot; got != bootable {
			t.Errorf("engineCaps(%q).Boot = %v, but requireBootableEngine accepts = %v", k, got, bootable)
		}
	}

	// The JSON contract: a classic instance has neither field; a non-classic one
	// has both.
	b, err := json.Marshal(InstanceInfo{Index: 3})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "engine") {
		t.Errorf("classic InstanceInfo JSON has an engine field: %s", b)
	}
	b, err = json.Marshal(InstanceInfo{Index: 3, Engine: "next", EngineCaps: &next})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"engine":"next"`, `"engine_caps":{`, `"known":true`, `"clone":`, `"boot":`, `"resume":`, `"app_proxy":`, `"app_keepalive":`, `"diagnostics":`, `"gles32":`, `"memory_choices":[1024,1536,2048,3072,4096,6144,8192]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("next InstanceInfo JSON %s lacks %s", b, want)
		}
	}
}

func TestInstallNewAPKGuardsPackageAndNeverReplaces(t *testing.T) {
	m := bootTestManager(t)
	const pkg = "com.example.game"
	path := filepath.Join(t.TempDir(), "a game.apk")
	writeMinimalAPK(t, path, pkg, 3)
	service := m.apkInstallService()
	service.CheckInstance = func(int) error { return nil }
	service.QemuRunning = func(int) (bool, error) { return true, nil }
	service.BootCompleted = func(context.Context, int, time.Duration, bool) bool { return true }
	var calls [][]string
	reply := adb.Result{Out: "Performing Streamed Install\nSuccess\n"}
	service.RunADB = func(_ context.Context, opt adb.RunOptions, args ...string) adb.Result {
		if !m.lockHeld(2, "guest") || opt.Serial != m.Root.Ports().Serial(2) {
			t.Fatal("install without the correct lock or serial")
		}
		calls = append(calls, args)
		return reply
	}
	for _, bad := range []string{"", pkg + "/.Main", "--help", pkg + ";", pkg + ".bili", "com.example.Game"} {
		_, err := service.InstallNew(t.Context(), 2, path, bad)
		if errs.CodeOf(err) != errs.InvalidArgument || len(calls) != 0 {
			t.Fatalf("package %q: %v, %v", bad, err, calls)
		}
		if bad == pkg+".bili" && errs.DetailsOf(err)[errs.Reason] != "package_mismatch" {
			t.Fatal(errs.DetailsOf(err))
		}
	}
	want := []string{"install", "--no-incremental", "-R", "--pkg", pkg, path}
	r, err := service.InstallNew(t.Context(), 2, path, pkg)
	if err != nil || r.Index != 2 || r.Package != pkg || len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("new: %+v, %v, %v", r, err, calls)
	}
	var warnings, diagnostics bytes.Buffer
	service.Log = logx.New(func(level logx.Level, message string) {
		switch level {
		case logx.Warn:
			warnings.WriteString(message)
		case logx.Info:
			diagnostics.WriteString(message)
		}
	})
	checkDiagnostics := func(err error) {
		t.Helper()
		raw := fmt.Sprintf("exit %d: %s", reply.Code, reply.Out)
		if err == nil || errs.OutputOf(err) != raw || warnings.String() != err.Error() ||
			strings.Contains(warnings.String(), reply.Out) || !strings.Contains(diagnostics.String(), raw) {
			t.Fatalf("missing or misrouted diagnostics: %v, %q, %q", err, warnings.String(), diagnostics.String())
		}
		warnings.Reset()
		diagnostics.Reset()
	}
	reply = adb.Result{Code: 1, Out: "Failure [INSTALL_FAILED_ALREADY_EXISTS]"}
	_, err = service.InstallNew(t.Context(), 2, path, pkg)
	checkDiagnostics(err)
	if errs.DetailsOf(err)[errs.Reason] != "package_already_installed" || len(calls) != 2 || !slices.Equal(calls[1], want) {
		t.Fatalf("conflict: %v, %v", err, calls)
	}
	// Simulate a valid manifest read followed by Android rejecting the file
	// actually streamed. There must be no fallback to a replacement install.
	reply = adb.Result{Code: 1, Out: "adb: failed to install game.apk: Failure [INSTALL_FAILED_INVALID_APK: /data/app/vmdl42.tmp/base.apk specified package com.example.game inconsistent with com.example.other]\r\n"}
	_, err = service.InstallNew(t.Context(), 2, path, pkg)
	checkDiagnostics(err)
	if errs.CodeOf(err) != errs.InvalidArgument || errs.DetailsOf(err)[errs.Reason] != "package_mismatch" ||
		len(calls) != 3 || !slices.Equal(calls[2], want) {
		t.Fatalf("device package mismatch: %v, %v", err, calls)
	}
	reply = adb.Result{Out: "Success"}
	r, err = service.Install(t.Context(), 2, path)
	if err != nil || r.Package != pkg || len(calls) != 4 || !slices.Equal(calls[3], []string{"install", "-r", path}) {
		t.Fatalf("legacy: %+v, %v, %v", r, err, calls)
	}
}

// ==================== installerx_helpers_test.go ====================
// writeMinimalAPK writes a valid APK ZIP containing a minimal binary AndroidManifest.xml with the given package name
// and versionCode (sufficient for internal/apk.ReadManifest).
func writeMinimalAPK(t *testing.T, path, pkg string, versionCode uint32) []byte {
	t.Helper()
	le16 := func(b []byte, v int) []byte { return binary.LittleEndian.AppendUint16(b, uint16(v)) }
	le32 := func(b []byte, v uint32) []byte { return binary.LittleEndian.AppendUint32(b, v) }
	chunk := func(typ, hdrSize int, hdr, body []byte) []byte {
		c := le16(nil, typ)
		c = le16(c, hdrSize)
		c = le32(c, uint32(8+len(hdr)+len(body)))
		return append(append(c, hdr...), body...)
	}
	strs := []string{"versionCode", "package", "manifest", pkg}
	var sdata, offsets []byte
	for _, s := range strs {
		offsets = le32(offsets, uint32(len(sdata)))
		n16 := len(utf16.Encode([]rune(s)))
		sdata = append(sdata, byte(n16), byte(len(s)))
		sdata = append(append(sdata, s...), 0)
	}
	for len(sdata)%4 != 0 {
		sdata = append(sdata, 0)
	}
	spHdr := le32(nil, uint32(len(strs)))
	spHdr = le32(spHdr, 0)
	spHdr = le32(spHdr, 0x100) // utf8Flag
	spHdr = le32(spHdr, uint32(28+len(offsets)))
	spHdr = le32(spHdr, 0)
	sp := chunk(0x0001, 28, spHdr, append(offsets, sdata...))

	resMap := chunk(0x0180, 8, nil, le32(nil, 0x0101021B))

	const noIdx = 0xFFFFFFFF
	attrEntry := func(name, raw uint32, typ byte, val uint32) []byte {
		a := le32(nil, noIdx) // namespace
		a = le32(a, name)
		a = le32(a, raw)
		a = le16(a, 8) // value size
		a = append(a, 0, typ)
		a = le32(a, val)
		return a
	}
	var ext []byte
	ext = le32(ext, noIdx) // namespace
	ext = le32(ext, 2)     // "manifest"
	ext = le16(ext, 20)    // attributeStart
	ext = le16(ext, 20)    // attributeSize
	ext = le16(ext, 2)     // attributeCount
	ext = le16(ext, 0)     // idIndex
	ext = le16(ext, 0)     // classIndex
	ext = le16(ext, 0)     // styleIndex
	ext = append(ext, attrEntry(1, 3, 0x03, 3)...)
	ext = append(ext, attrEntry(0, noIdx, 0x10, versionCode)...)
	startHdr := le32(le32(nil, 1), noIdx)
	start := chunk(0x0102, 16, startHdr, ext)

	manifest := chunk(0x0003, 8, nil, append(append(sp, resMap...), start...))

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(manifest); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ==================== instsettings_test.go ====================

func TestCreateWarmPrefetch(t *testing.T) {
	restart := StartOptions{creating: true, nextRestarted: true}
	for _, tc := range []struct {
		name, file, env string
		opt             StartOptions
		skip, enabled   bool
	}{
		{"ordinary", "", "", StartOptions{}, false, true},
		{"ordinary restart", "", "", StartOptions{nextRestarted: true}, false, true},
		{"first create or resume boot", "", "", StartOptions{creating: true}, false, true},
		{"create restart", "", "", restart, true, true},
		{"file on", "true", "", restart, false, true},
		{"file off", "false", "", restart, false, false},
		{"env on", "false", "1", restart, false, true},
		{"env off", "true", "0", restart, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(dir, instsettings.FileName), []byte("[host]\ndata_prefetch = "+tc.file+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			settings, warnings := instsettings.Load(dir, func(k string) string {
				if k == "MODAVD_DATA_PREFETCH" {
					return tc.env
				}
				return ""
			})
			if len(warnings) != 0 || settings.DataPrefetch != tc.enabled || tc.opt.skipWarmPrefetch(settings) != tc.skip {
				t.Fatalf("enabled=%v skip=%v warnings=%v", settings.DataPrefetch, tc.opt.skipWarmPrefetch(settings), warnings)
			}
		})
	}
}

// allLines keeps every log line, info included.
type allLines struct{ lines []string }

func (a *allLines) sink(_ logx.Level, msg string) { a.lines = append(a.lines, msg) }

func writeSettingsFile(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(instsettings.Path(dir), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ==================== kernelsu_next_cpuinfo_test.go ====================
// Run just the module's CPU section against a synthetic pair of records.
// No system paths, device or real mount; sha256sum stands in for the pinned image.
func TestNextCPUInfoScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	records := func(n int) string {
		var parts []string
		for i := 0; i < n; i++ {
			parts = append(parts, fmt.Sprintf("processor\t: %d\nFeatures\t: fp asimd\nCPU architecture: 8\n", i))
		}
		return strings.Join(parts, "\n")
	}
	script := strings.NewReplacer(
		"/system/etc/berberis/cpuinfo.arm64.txt", "template",
		"/proc/cpuinfo", "cpus",
		"/proc/self/mountinfo", "mountinfo",
		"/dev/kmsg", "kmsg",
	).Replace(nextCPUInfo)
	for _, tc := range []struct {
		name     string
		cpus     int
		wantBind bool
	}{
		{"single", 1, true}, {"stock", 2, false}, {"default", 6, true},
		{"empty", 0, false}, {"missing", 6, false}, {"different", 6, false},
		{"mounted", 6, false}, {"no-mountinfo", 6, false}, {"label", 6, false}, {"mount", 6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testutil.TempDir(t)
			write := func(name, contents string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name != "missing" {
				write("template", records(2))
			}
			write("cpus", strings.Repeat("processor\t: 0\n", tc.cpus))
			if tc.name != "no-mountinfo" {
				write("mountinfo", "")
			}
			if tc.name == "mounted" {
				write("mountinfo", "1 2 3:4 / template ro - ext4 /dev/test ro\n")
			}
			const fake = `MODDIR=.
sha256sum() {
  [ "$1" = template ] || return 1
  if [ "$case_name" = different ]; then echo stale; else echo "$pin"; fi
}
chcon() { [ "$case_name" != label ] && [ "$1" = u:object_r:system_file:s0 ]; }
mount() {
  [ "$case_name" != mount ] && [ "$1 $2" = "-o bind" ] && [ "$4" = template ] && cat "$3" > bound
}
`
			cmd := exec.Command(sh, "-c", fake+script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "case_name="+tc.name, "pin="+nextCPUInfoSHA)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("boot script failed: %v: %s", err, out)
			}
			got, err := os.ReadFile(filepath.Join(dir, "bound"))
			if tc.wantBind {
				if err != nil || string(got) != records(tc.cpus) {
					t.Fatalf("bound records: %q, err=%v", got, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("unexpected bind: %q, err=%v", got, err)
			}
			if paths, err := filepath.Glob(filepath.Join(dir, ".cpuinfo.*")); err != nil || len(paths) != 0 {
				t.Fatalf("left temporary files: %v, %v", paths, err)
			}
		})
	}
}

// ==================== kernelsu_next_libs_test.go ====================
func checkNextLibraryArchive(t *testing.T, libs []nextLibrary) string {
	t.Helper()
	alias := []byte("alias")
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex(alias)}
	b, err := nextModuleZip(rec, alias, libs, noServices(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) != 5+len(libs) {
		t.Fatalf("unexpected archive: %v", err)
	}
	read := func(name string) []byte {
		t.Helper()
		f, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	script := string(read("post-fs-data.sh"))
	// The generated module is shared: bind the alias, CPU template and
	// each selected library independently, then try balloon reporting.
	_, afterLinker, ok := strings.Cut(script, "\nbind_linker\n")
	want := nextCPUInfo + nextBindLibrary
	for _, lib := range libs {
		want += lib.bindCommand()
	}
	want += strings.ReplaceAll(nextBalloon, "@ORDER@", fmt.Sprint(guesttune.BalloonReportingOrder))
	want += ksu.NextGuestState
	profileHook, hadOldPrefix := strings.CutPrefix(afterLinker, want)
	if !ok || !hadOldPrefix || !strings.Contains(profileHook, "case \" $(cat /proc/cmdline) \" in") ||
		!strings.HasSuffix(profileHook, "\nesac\n"+ksu.NextWiFi) || !strings.Contains(profileHook, "modavd.model=pixel-11-pro") ||
		!strings.Contains(profileHook, "label_primary_touch") ||
		!strings.Contains(afterLinker, "\nload_balloon\n") ||
		strings.Contains(script, "@ORDER@") || strings.Contains(script, nextPrintkWrite) ||
		string(read(nextSEPolicyFile)) != nextSEPolicyRule ||
		string(read("boot-completed.sh")) != nextBootCompleted || !strings.Contains(string(read("module.prop")), fmt.Sprintf("versionCode=%d\n", nextModuleVersion)) {
		t.Fatal("incomplete or reordered module, or printk mixed into post-fs-data")
	}
	state := "installed\n" + string(read("module.prop")) + rec.FixSHA256 + "  linker64.alias\n" + nextSEPolicySHA256 + "  " + nextSEPolicyFile + "\n"
	for _, lib := range libs {
		if !bytes.Equal(read(lib.Source.Name), lib.data) || strings.Count(script, lib.bindCommand()) != 1 ||
			!strings.Contains(nextProbe, lib.Source.Name) || strings.Contains(string(read("boot-completed.sh")), lib.Source.Name) {
			t.Fatalf("bad library setup for %s", lib.Source.Name)
		}
		state += lib.FixSHA256 + "  " + lib.Source.Name + "\n"
	}
	s, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result { return adb.Result{Out: state} }})
	if err != nil || !s.matches(rec) || !s.hasLibraries(libs) || s.hasLibraries(nil) {
		t.Fatal("installed module not recognized", s, err)
	}
	s.libraries[libs[0].Source.Name] = "stale"
	if s.hasLibraries(libs) {
		t.Fatal("bad copy accepted")
	}
	delete(s.libraries, libs[0].Source.Name)
	if s.hasLibraries(libs) {
		t.Fatal("missing copy accepted")
	}
	return script
}

func TestNextLibraryRetiresGooglePatch(t *testing.T) {
	libs := nextLibraryPlan()
	if len(libs) != 1 || libs[0].GuestPath != "/vendor/lib64/hw/vulkan.ranchu.so" {
		t.Fatalf("unexpected Play libraries: %v", libs)
	}
	rec := linkerAliasRecord{OrigSHA256: "original", FixSHA256: "alias"}
	files := nextModuleFiles{version: "15", original: "original", alias: "alias", actual: "alias", sepolicy: nextSEPolicySHA256,
		libraries: map[string]string{libs[0].Source.Name: libs[0].FixSHA256, "libndk_translation.so": oldGoogleTableSHA}}
	s := nextModuleState{installed: true, nextModuleFiles: files}
	if !s.canDeferUpgrade(rec, libs) || s.hasLibraries(libs) {
		t.Fatal("staging may wait, but the old copy still needs removing")
	}
	s.pending = &files
	if s.canDeferUpgrade(rec, libs) {
		t.Fatal("deferred a stale pending update")
	}
	s.pending = nil
	for name, hash := range files.libraries {
		files.libraries[name] = "corrupt"
		if s.canDeferUpgrade(rec, libs) {
			t.Fatalf("accepted corrupt %s", name)
		}
		files.libraries[name] = hash
	}
}

const oldGoogleTableSHA = "fb465e611d17b41f4335a51a1f624a77b9eba10f1f3da4f4c26447e24504cb35"

// ksud may have already changed the live module.prop when the live files
// still reflect the last boot. A second adoption must consider the update
// directory, not just the active files or the version.
func TestNextLibraryPendingSwitch(t *testing.T) {
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex([]byte("alias"))}
	libs := nextLibraryPlan()
	files := func() string {
		var b strings.Builder
		fmt.Fprintf(&b, "versionCode=%d\noriginal=%s\nalias=%s\n%s  linker64.alias\n%s  %s\n", nextModuleVersion, rec.OrigSHA256, rec.FixSHA256, rec.FixSHA256, nextSEPolicySHA256, nextSEPolicyFile)
		fmt.Fprintln(&b, guestpatch.SHA256Hex([]byte(nextBootCompleted))+"  boot-completed.sh")
		for _, lib := range libs {
			fmt.Fprintf(&b, "%s  %s\n", lib.FixSHA256, lib.Source.Name)
		}
		return b.String()
	}
	live, pending := files()+oldGoogleTableSHA+"  libndk_translation.so\n", ""
	check := func(step string, wantWrite bool) {
		t.Helper()
		probe := "installed\nprintk=3\n" + live
		if pending != "" {
			probe += nextPendingMarker + "\nprintk=7\n" + strings.ReplaceAll(pending, "  ", " *")
		}
		state, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result { return adb.Result{Out: probe} }})
		if err != nil || !state.consoleQuiet || state.hasLibraries(libs) == strings.Contains(live, "libndk_translation.so") {
			t.Fatalf("%s: lost live module state: %+v, %v", step, state, err)
		}
		if write := !state.nextBootMatches(rec, libs, noServices(t), nil, func() bool { return true }, true); write != wantWrite {
			t.Fatalf("%s: got write=%t, want %t", step, write, wantWrite)
		}
		if wantWrite {
			pending = files()
		}
	}
	check("retire old copy", true)
	check("adopt with replacement pending", false)
	live, pending = pending, ""
	check("cold boot", false)
	pending = files() + oldGoogleTableSHA + "  libndk_translation.so\n"
	check("repair stale pending update", true)
	pending = strings.Replace(files(), rec.FixSHA256+"  linker64.alias", "stale  linker64.alias", 1)
	check("repair corrupt pending alias", true)
	pending = "versionCode=1\n"
	check("repair incomplete pending update", true)
	live = strings.Replace(live, rec.FixSHA256+"  linker64.alias", "stale  linker64.alias", 1)
	check("repair corrupt live alias even with matching update", true)
}

// Check the real probe against separate synthetic directories, without
// running the daemon, touching the SDK or executing any module script.
func TestNextLibraryPendingProbe(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := testutil.TempDir(t)
	probe := strings.NewReplacer(nextModuleDir, "live", nextUpdateDir, "pending").Replace(nextModuleProbe)
	mk := func(name, alias, lib string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		for file, data := range map[string]string{"module.prop": "versionCode=6", "linker64.alias": alias, lib: name} {
			if err := os.WriteFile(filepath.Join(path, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func() nextModuleState {
		t.Helper()
		cmd := exec.Command(sh, "-c", probe)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("probe: %v: %s", err, out)
		}
		state, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result {
			return adb.Result{Out: "installed\n" + string(out)}
		}})
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	mk("live", "old", "vulkan.ranchu.so")
	if read().pending != nil {
		t.Fatal("reported a spurious update")
	}
	mk("pending", "new", "libndk_translation.so")
	s := read()
	if s.pending == nil || s.actual != guestpatch.SHA256Hex([]byte("old")) || s.pending.actual != guestpatch.SHA256Hex([]byte("new")) ||
		len(s.libraries) != 1 || len(s.pending.libraries) != 1 || s.libraries["vulkan.ranchu.so"] != guestpatch.SHA256Hex([]byte("live")) ||
		s.pending.libraries["libndk_translation.so"] != guestpatch.SHA256Hex([]byte("pending")) {
		t.Fatalf("mixed files: active=%+v, pending=%+v", s.nextModuleFiles, s.pending)
	}
}

func TestNextLibraryArchive(t *testing.T) {
	libs := nextLibraryPlan()
	for i := range libs {
		lib := &libs[i]
		lib.data = []byte("synthetic " + lib.Source.Name)
		lib.Source.Size = int64(len(lib.data))
		lib.FixSHA256 = guestpatch.SHA256Hex(lib.data)
	}
	script := checkNextLibraryArchive(t, libs)
	t.Run("independent sections", func(t *testing.T) { checkNextBootFailures(t, script) })
	if strings.Contains(script, "libndk_translation.so") || strings.Contains(script, contract.NextDigitalisBootArg) {
		t.Fatal("Play module still contains the Google patch")
	}
	libs[0].data[0] ^= 1
	alias := []byte("alias")
	digest := guestpatch.SHA256Hex(alias)
	if _, err := nextModuleZip(linkerAliasRecord{OrigSHA256: digest, FixSHA256: digest}, alias, libs, noServices(t), nil); err == nil {
		t.Fatal("packed a corrupt library")
	}
}

// Drive the packaged hook through failures, with only relative fixture
// paths and a fake driver loader. No mount or device access is needed.
func checkNextBootFailures(t *testing.T, script string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := testutil.TempDir(t)
	for path, body := range map[string]string{
		"system/etc/berberis/cpuinfo.arm64.txt": "unknown template\n",
		"proc/cpuinfo":                          "processor : 0\n",
		"proc/cmdline":                          contract.NextMinitouchBootArg + "\n",
		"proc/self/mountinfo":                   "unused\n",
		"sys/bus/virtio/devices/virtio0/device": "0x0005\n",
		"dev/input/.keep":                       "",
	} {
		dst := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	script = strings.NewReplacer(
		"/apex/", "./apex/", "/system/", "./system/", "/proc/", "./proc/",
		"/vendor/", "./vendor/", "/sys/", "./sys/", "/dev/input", "./dev/input", " > /dev/kmsg", " >> kmsg",
	).Replace(script)
	const fake = `insmod() { return 1; }
sha256sum() { echo unknown; }
mount() { exit 88; }
chown() { exit 89; }
`
	runScript := filepath.Join(dir, "post-fs-data.sh")
	if err := os.WriteFile(runScript, []byte(fake+script), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sh, "./post-fs-data.sh")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("post-fs-data: %v: %s", err, out)
	}
	log, err := os.ReadFile(filepath.Join(dir, "kmsg"))
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range []string{"linker64 alias missing", "cpuinfo image changed",
		"vulkan.ranchu.so skipped", "virtio_balloon insmod failed",
		"primary touch device not found"} {
		if !bytes.Contains(log, []byte(message)) {
			t.Fatalf("missing %q: %s", message, log)
		}
	}
}

// Optional local verification of the full extraction, edit and packaging
// path. No network, ADB, image modification or SDK contents in the tree.
func TestNextLibraryPlayImage(t *testing.T) {
	img := os.Getenv("MODAVD_TEST_PLAY37_IMAGE")
	if img == "" {
		t.Skip("set MODAVD_TEST_PLAY37_IMAGE to the local Play r08 system.img")
	}
	libs := nextLibraryPlan()
	for i := range libs {
		lib := &libs[i]
		data, err := buildNextLibrary(img, lib.PlayLibrary)
		if err != nil {
			t.Fatal(err)
		}
		lib.data = data
		t.Logf("%s: %d bytes, %s", lib.Source.Name, len(data), guestpatch.SHA256Hex(data))
	}
	checkNextLibraryArchive(t, libs)
}

func TestNextLibraryScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	const fake = `MODDIR=.
label=u:object_r:same_process_hal_file:s0
sha256sum() {
  case "$1" in
    target) if [ -f bound ]; then
              [ "$scenario" = badview ] && echo wrong || echo fixed
            else
              [ "$scenario" = changed ] && echo wrong || echo orig
            fi ;;
    ./copy.so) [ "$scenario" = corrupt ] && echo wrong || echo fixed ;;
    *) return 1 ;;
  esac
}
labelof() {
  [ "$1" = -Zd ] || return 1
  [ "$scenario" != nolabel ] || return 1
  if [ "$scenario" = stale ] && [ "$2" = ./copy.so ]; then echo stale; else echo "$label $2"; fi
}
chcon() { [ "$scenario" != label ] && [ "$1" = "$label" ] && [ "$2" = ./copy.so ]; }
chown() { [ "$1 $2" = "0:0 ./copy.so" ]; }
chmod() { [ "$1 $2" = "0644 ./copy.so" ]; }
mount() {
  [ "$scenario" != mount ] && [ "$*" = "-o bind ./copy.so target" ] && echo bind > bound
}
umount() { [ "$1" = target ] && echo rollback > bound; }
`
	script := strings.NewReplacer("/system/bin/ls", "labelof", "/proc/self/mountinfo", "mountinfo", "/dev/kmsg", "kmsg").Replace(nextBindLibrary)
	script += "bind_library copy.so target orig fixed || echo skipped > kmsg\n"
	for _, name := range []string{"ok", "missing", "no-original", "changed", "corrupt", "mounted", "unreadable", "empty", "nolabel", "label", "stale", "mount", "badview"} {
		t.Run(name, func(t *testing.T) {
			dir := testutil.TempDir(t)
			write := func(f, contents string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, f), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if name != "missing" {
				write("copy.so", "copy")
			}
			if name != "no-original" {
				write("target", "original")
			}
			switch name {
			case "unreadable":
			case "mounted":
				write("mountinfo", "1 2 3:4 / target ro - ext4 /dev/test ro\n")
			case "empty":
				write("mountinfo", "")
			default:
				write("mountinfo", "1 2 3:4 / target.other ro - ext4 /dev/test ro\n")
			}
			cmd := exec.Command(sh, "-c", fake+script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "scenario="+name)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("script failed: %v: %s", err, out)
			}
			got, err := os.ReadFile(filepath.Join(dir, "bound"))
			want := map[string]string{"ok": "bind", "badview": "rollback"}[name]
			if strings.TrimSpace(string(got)) != want || (want == "" && !os.IsNotExist(err)) {
				t.Fatalf("mount result: %q, err=%v, want %q", got, err, want)
			}
			kmsg, _ := os.ReadFile(filepath.Join(dir, "kmsg"))
			if (name == "ok") != strings.Contains(string(kmsg), "bind ok") {
				t.Fatalf("unexpected result: %q", kmsg)
			}
		})
	}
}

// ==================== kernelsu_next_printk_test.go ====================
func TestNextConsoleScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := testutil.TempDir(t)
	run := func(script string) string {
		t.Helper()
		script = strings.NewReplacer("/proc/sys/kernel/printk", "level", "/dev/kmsg", "kmsg").Replace(script)
		cmd := exec.Command(sh, "-c", script)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sh: %v: %s", err, out)
		}
		return string(out)
	}
	if !strings.Contains(nextProbe, nextConsoleProbe) {
		t.Fatal("console level must be read with the existing module probe")
	}
	if out := run(nextConsoleProbe); out != "" {
		t.Fatalf("missing file: %q", out)
	}
	if err := os.WriteFile(filepath.Join(dir, "level"), []byte("7\t4\t1\t7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := run(nextConsoleProbe); out != "printk=7\n" {
		t.Fatalf("original kernel level: %q", out)
	}
	run(nextBootCompleted)
	if out := run(nextConsoleProbe); out != "printk=3\n" {
		t.Fatalf("kernel level after boot: %q", out)
	}
}

// ==================== qemu_errors_test.go ====================
func injectQemuSnapshotError(t *testing.T, err error) *int {
	t.Helper()
	snapshot, scan := listQemuProcesses, qemuScan
	t.Cleanup(func() { listQemuProcesses, qemuScan = snapshot, scan })
	qemuScan = nil
	calls := 0
	listQemuProcesses = func() ([]host.Process, error) { calls++; return nil, err }
	return &calls
}

func TestQemuScanErrors(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, nil)
	queries := map[string]func() error{
		"scanQemuOf": func() error { _, err := scanQemuOf([]*root.Root{r}, []int{1}); return err },
		"scanQemu":   func() error { _, err := m.scanQemu([]int{1}); return err },
		"qemus":      func() error { _, err := m.qemus([]int{1}); return err },
		"qemuOf":     func() error { _, _, err := m.qemuOf(1); return err },
		"findQemu":   func() error { _, _, err := m.findQemu(1); return err },
	}
	for _, failure := range []struct {
		name string
		err  error
		want bool
	}{
		{"unsupported", fmt.Errorf("snapshot: %w", errs.New(errs.Unsupported, "test host API unsupported")), true},
		{"ordinary failure", errors.New("test snapshot failed"), false},
	} {
		for name, query := range queries {
			t.Run(failure.name+"/"+name, func(t *testing.T) {
				calls := injectQemuSnapshotError(t, failure.err)
				err := query()
				if *calls != 1 {
					t.Fatalf("snapshot calls=%d, want 1", *calls)
				}
				if failure.want {
					if !errors.Is(err, failure.err) || errs.CodeOf(err) != errs.Unsupported {
						t.Fatalf("lost snapshot unsupported: %v", err)
					}
				} else if err != nil {
					t.Fatalf("ordinary snapshot failure changed behavior: %v", err)
				}
			})
		}
	}
}

func TestQemuWaitsPropagateUnsupported(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	m := New(r, nil)
	failure := errs.New(errs.Unsupported, "test snapshot unsupported")
	injectQemuSnapshotError(t, failure)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"waitQemuGone": func() error { return m.waitQemuGone(ctx, 1) },
		"stopAndWait":  func() error { return m.stopAndWait(ctx, 1) },
		"waitBoot": func() error {
			_, err := m.waitBoot(ctx, 1, 0, nil, nil, "", nil, nil, nil, nil, nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, failure) {
				t.Fatalf("lost snapshot unsupported: %v", err)
			}
		})
	}
}

// ==================== stop_policy_test.go ====================
type stopOps = shutdown.Ops
type gracefulSteps = shutdown.Guest

func runStop(ctx context.Context, log *logx.Logger, i int, f bool, start time.Time, o stopOps) (string, bool, error) {
	return shutdownPolicy().Run(ctx, log, i, f, start, o)
}
func runLaunchingStop(ctx context.Context, log *logx.Logger, i int, w time.Duration, o stopOps) (string, bool, error) {
	return shutdown.RunLaunching(ctx, log, i, w, o)
}
func gracefulShutdown(log *logx.Logger, i int, w time.Duration, g gracefulSteps) string {
	return shutdownPolicy().Graceful(log, i, w, g)
}
func launchingKillTimeout(d time.Duration) time.Duration { return shutdown.LaunchingKillTimeout(d) }
func gracefulWindow(d time.Duration) time.Duration       { return shutdown.GracefulWindow(d) }
func fallbackKillTimeout(d time.Duration) time.Duration  { return shutdown.FallbackKillTimeout(d) }
func shutdownSign(r adb.Result) string                   { return shutdown.ShutdownSign(r) }

// ==================== stop_trace_test.go ====================
func TestShutdownTimingPhasesAndPrivacy(t *testing.T) {
	started := time.Now()
	trace := newShutdownTrace(started, "create-final")
	calls := 0
	ops := stopOps{
		Trace:   trace,
		Prepare: func() (string, string) { return "", "" },
		Home:    func(time.Duration) (bool, string) { return false, "" },
		Sync: func(time.Duration) (bool, string) {
			r := trace.RunSync(func() adb.Result {
				calls++
				if calls == 1 {
					return adb.Result{Code: 17, Out: "private sync"}
				}
				return adb.Result{}
			})
			return r.Code == 0, r.Out
		},
		Graceful: func(d time.Duration) string {
			return gracefulShutdown(logx.Nop(), 3, d, gracefulSteps{
				Trace:    trace,
				Shutdown: func(time.Duration) adb.Result { return adb.Result{Code: 255, Out: "private svc"} },
				Probe: func(time.Duration) adb.Result {
					return adb.Result{Out: "req=\nctl=private property\n" + shutdownProbeEnd + "\n"}
				},
				Alive:    func() bool { return true },
				WaitExit: func(time.Duration) {},
			})
		},
		ConsoleKill: func(time.Duration) error { trace.ObserveExit(); return nil },
		Alive:       func() bool { return false },
	}
	method, ok, err := runStop(t.Context(), logx.Nop(), 3, false, started, ops)
	if err != nil || !ok || method != "sync_kill" || calls != 2 {
		t.Fatalf("unexpected stop %q %v %v %d", method, ok, err, calls)
	}
	trace.Finish(method, err)
	dir := t.TempDir()
	trace.Save(dir, 3)
	data, err := os.ReadFile(filepath.Join(dir, "mas_3-shutdown-timing.log"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, token := range []string{"phase=private-adb start", "phase=private-adb return state=ready", "phase=sync send attempt=1", "phase=sync return attempt=1 rc=17", "phase=svc send attempt=1", "phase=svc return attempt=1 rc=255", "phase=shutdown-property observed name=sys.powerctl", "phase=fallback start path=graceful-failed", "phase=sync send attempt=2", "phase=sync return attempt=2 rc=0", "phase=qemu-exit observed", "phase=stop return method=sync_kill ok=true"} {
		idx := strings.Index(s, token)
		if idx < 0 {
			t.Fatalf("missing or out of order %s", token)
		}
		s = s[idx+len(token):]
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		head := strings.Fields(line)
		if _, err := time.Parse(time.RFC3339Nano, head[0]); err != nil || !strings.Contains(line, "stop=create-final") {
			t.Fatalf("bad event %q", line)
		}
	}
	for _, secret := range []string{"private sync", "private svc", "private property"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("leaked %q", secret)
		}
	}
}

func TestShutdownTimingOriginsAndUnknown(t *testing.T) {
	cases := []struct {
		opt         StopOptions
		interrupted bool
		want        string
	}{
		{StopOptions{}, false, "ordinary"},
		{StopOptions{}, true, "cancel-create"},
		{StopOptions{creating: true}, false, "create-other"},
		{StopOptions{creating: true, traceOrigin: "create-kernelsu-restart"}, false, "create-kernelsu-restart"},
		{StopOptions{creating: true, traceOrigin: "create-final"}, false, "create-final"},
	}
	for _, c := range cases {
		if got := shutdownOrigin(c.opt, c.interrupted); got != c.want {
			t.Fatalf("got %q want %q", got, c.want)
		}
	}
}

// ==================== testvar_test.go ====================
// setTestVar sets *v for the test and restores it after (withVar lives in a Windows-only test file).
func setTestVar[T any](t *testing.T, v *T, val T) {
	t.Helper()
	old := *v
	*v = val
	t.Cleanup(func() { *v = old })
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func rootManager(t *testing.T) *Manager {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Manager{Root: r, Log: logx.Nop()}
}

func importQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

// No test creates ModAVD in the real Pictures folder: boots in tests have none, unless a test gives one.
func init() {
	picturesDir = func() (string, string) { return "", "tests have no Pictures folder" }
	// nor asks this computer's DNS servers
	chooseDNS = func(context.Context) (hostdns.Plan, error) { return hostdns.Plan{}, nil }
}

// usePictures points picturesDir at dir for the test.
func usePictures(t *testing.T, dir string) {
	t.Helper()
	old := picturesDir
	picturesDir = func() (string, string) { return dir, "" }
	t.Cleanup(func() { picturesDir = old })
}

// writeInitMetaFixture seeds the ordinary first-boot record for integration tests.
func writeInitMetaFixture(r *root.Root, i int, ok bool, launcher, renderer string, software bool, gpuMode string, failures []string) error {
	return emuboot.RecordInitialization(r, i, ok, launcher, renderer, software, gpuMode, "", failures)
}

func jsonTruthy(v *jsonord.Value) bool { return contract.JSONTruthy(v) }

// ==================== boot_count_test.go ====================
func TestStartCountsBootsOnly(t *testing.T) {
	oldBoot, oldCount := startBootedStep, startCountBoot
	t.Cleanup(func() { startBootedStep, startCountBoot = oldBoot, oldCount })
	for name, c := range map[string]struct {
		res  *StartResult
		err  error
		want int
	}{
		"booted":          {&StartResult{Launched: true}, nil, 1},
		"already running": {&StartResult{}, nil, 0},
		"canceled wait":   {nil, context.Canceled, 0},
		"attach failed":   {nil, gameWindowError(), 0},
		"launcher failed": {nil, errs.New(errs.LaunchFailed, "x"), 1},
		"boot failed":     {nil, errs.New(errs.Timeout, "x"), 1},
		"refused":         {nil, errs.New(errs.Busy, "x"), 0},
		"canceled":        {&StartResult{Launched: true}, errs.New(errs.Canceled, "x"), 0},
	} {
		counted := 0
		startCountBoot = func(func() (bootcount.Boot, bool)) { counted++ }
		startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) { return c.res, c.err }
		res, err := (&Manager{Log: logx.Nop()}).Start(t.Context(), 1, StartOptions{})
		if res != c.res || err != c.err {
			t.Errorf("%s: the start's own result changed: %v %v", name, res, err)
		}
		if counted != c.want {
			t.Errorf("%s: counted %d times, want %d", name, counted, c.want)
		}
	}
}

func TestStartReportsRefinedFailureAndKeepsPublicCode(t *testing.T) {
	oldBoot, oldCount := startBootedStep, startCountBoot
	t.Cleanup(func() { startBootedStep, startCountBoot = oldBoot, oldCount })

	dir := t.TempDir()
	whpxLog := filepath.Join(dir, "whpx.log")
	if err := os.WriteFile(whpxLog, []byte("WHPX: Failed to setup partition, hr=80070005\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	otherLog := filepath.Join(dir, "other.log")
	if err := os.WriteFile(otherLog, []byte("ERROR | crash\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := &Manager{Root: &root.Root{Dir: dir}, Log: logx.Nop()}
	spec, ok := engine.For(engine.DefaultForHost())
	if !ok {
		t.Fatal("missing default engine spec for host")
	}
	if err := os.MkdirAll(avd.Dir(m.Root, 1), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.IniPath(m.Root, 1), []byte("path="+avd.Dir(m.Root, 1)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgText := "target=" + spec.TargetAPI + "\nimage.sysdir.1=" + spec.ImageSysdir + "\n"
	if err := os.WriteFile(filepath.Join(avd.Dir(m.Root, 1), "config.ini"), []byte(cfgText), 0o644); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"instances":{"1":{"engine":"` + string(spec.Kind) + `"}}}` + "\n"
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	driverLog := filepath.Join(dir, "driver.log")
	if err := os.WriteFile(driverLog, []byte("FATAL   | GPU driver is not supported to run avd: `mas_1`. Your `NVIDIA GeForce GTX 750 Ti` GPU has Vulkan API "+
		"version `1.3.224`, driver version `526.47.0` and is not supported for Vulkan.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify real wrapping through startFailure, emuboot.WithAdvice and emubridge.RecoveryError preserves sub-codes.
	beforeBootWrapped := m.startFailure(t.Context(), 1, emuboot.WithAdvice(diag.EmulatorExitedError(1, "1", otherLog), "advice"), string(StatusStarting))
	crashWrapped := m.startFailure(t.Context(), 1, emuboot.WithAdvice(diag.EmulatorExitedError(1, "3221225477", otherLog), "advice"), string(StatusStarting))
	driverWrapped := m.startFailure(t.Context(), 1, emuboot.WithAdvice(diag.EmulatorExitedError(1, "1", driverLog), "advice"), string(StatusStarting))
	whpxWrapped := emubridge.RecoveryError(1, diag.EmulatorExitedError(1, "1", whpxLog), "")
	ksuWrapped := m.startFailure(t.Context(), 1, errs.WithBootResult(errs.Wrap(errs.LaunchFailed, errs.New(errs.Internal, "ksud"), "新引擎 KernelSU 初始化失败"), errs.BootResultKernelSUSetupFailed), unknownState)
	setupExitWrapped := errs.WithBootResult(errs.New(errs.LaunchFailed, "开机后设置期间退出"), errs.BootResultEmulatorExitedDuringSetup)
	encWrapped := errs.WithBootResult(errs.New(errs.PrecheckFailed, "system.img 哈希不匹配"), errs.BootResultPrecheckDataEncryption)

	for _, c := range []struct {
		name       string
		err        error
		wantCode   string
		wantResult string
	}{
		{"whpx denied", whpxWrapped, errs.LaunchFailed, errs.HypervisorAccessDenied},
		{"exited before boot", beforeBootWrapped, errs.LaunchFailed, errs.BootResultEmulatorExitedBeforeBoot},
		{"crashed before boot", crashWrapped, errs.LaunchFailed, errs.BootResultEmulatorCrashedBeforeBoot},
		{"graphics driver too old", driverWrapped, errs.LaunchFailed, errs.GraphicsDriverTooOld},
		{"exited during setup", setupExitWrapped, errs.LaunchFailed, errs.BootResultEmulatorExitedDuringSetup},
		{"kernelsu setup", ksuWrapped, errs.LaunchFailed, errs.BootResultKernelSUSetupFailed},
		{"data encryption precheck", encWrapped, errs.PrecheckFailed, errs.BootResultPrecheckDataEncryption},
	} {
		t.Run(c.name, func(t *testing.T) {
			var reported bootcount.Boot
			var ok bool
			startCountBoot = func(collect func() (bootcount.Boot, bool)) {
				reported, ok = collect()
			}
			startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
				return nil, c.err
			}
			_, err := m.Start(t.Context(), 1, StartOptions{})
			if errs.CodeOf(err) != c.wantCode {
				t.Fatalf("public error.code = %q, want %q", errs.CodeOf(err), c.wantCode)
			}
			if !ok || reported.Result != c.wantResult {
				t.Fatalf("reported = (%+v, %v), want result %q", reported, ok, c.wantResult)
			}
		})
	}
}

func TestCloneMetaKeepsDataEncryption(t *testing.T) {
	for _, key := range cloneMetaDrop {
		if key == avd.DataEncryptionKey {
			t.Fatalf("clone metadata drops %s", avd.DataEncryptionKey)
		}
	}
}

func TestDataEncryptionAndKeyBackingPrecheckBootResult(t *testing.T) {
	// Unsupported dataEncryption metadata value returns PrecheckFailed with precheck_data_encryption sub-code.
	r := &root.Root{Dir: t.TempDir()}
	m := New(r, logx.Nop())
	metaJSON := `{"instances":{"1":{"engine":"next","` + avd.DataEncryptionKey + `":"invalid-mode"}}}` + "\n"
	if err := os.WriteFile(r.MetadataPath(), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	images := hostlaunch.SystemImages{Root: m.Root, Log: m.Log}
	_, err := images.ApplyDataEncryptionSystemImage(t.Context(), &avd.Instance{Index: 1, Engine: engine.Next, Dir: avd.Dir(r, 1)}, nil)
	if errs.CodeOf(err) != errs.PrecheckFailed || errs.BootResultOf(err) != errs.BootResultPrecheckDataEncryption || errs.DetailsOf(err) != nil {
		t.Fatalf("dataEncryptionSystemImage: code=%q sub=%q details=%v err=%v", errs.CodeOf(err), errs.BootResultOf(err), errs.DetailsOf(err), err)
	}

	// Missing Next key overlay on an initialized instance returns PrecheckFailed with precheck_disk_backing sub-code
	// on hosts that define the Next engine spec (Windows and Linux).
	if spec, ok := engine.For(engine.Next); ok {
		instDir := avd.Dir(r, 1)
		if err := os.MkdirAll(instDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(avd.IniPath(r, 1), []byte("path="+instDir+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfgText := "target=" + spec.TargetAPI + "\nimage.sysdir.1=" + spec.ImageSysdir + "\n"
		if err := os.WriteFile(filepath.Join(instDir, "config.ini"), []byte(cfgText), 0o644); err != nil {
			t.Fatal(err)
		}
		in, err := avd.Get(r, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(instDir, spec.DataDiskOverlay()), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		err = m.prepareNextKeyDisk(t.Context(), in, spec, false)
		if errs.CodeOf(err) != errs.PrecheckFailed || errs.BootResultOf(err) != errs.BootResultPrecheckDiskBacking || errs.DetailsOf(err) != nil {
			t.Fatalf("prepareNextKeyDisk: code=%q sub=%q details=%v err=%v", errs.CodeOf(err), errs.BootResultOf(err), errs.DetailsOf(err), err)
		}
	}
}

func TestStartBootedSecondRestartBootResult(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	m := New(r, logx.Nop())
	spec, ok := engine.For(engine.DefaultForHost())
	if !ok {
		t.Fatal("missing default engine spec for host")
	}
	instDir := avd.Dir(r, 1)
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.IniPath(r, 1), []byte("path="+instDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgText := "target=" + spec.TargetAPI + "\nimage.sysdir.1=" + spec.ImageSysdir + "\n"
	// The fixture must pass host profile validation before the stubbed restart.
	cfgText += "abi.type=" + spec.GuestABI + "\nhw.cpu.arch=" + spec.GuestArch + "\n"
	if tag := spec.ConfigKeys["tag.id"]; tag != "" {
		cfgText += "tag.id=" + tag + "\n"
	}
	if err := os.WriteFile(filepath.Join(instDir, "config.ini"), []byte(cfgText), 0o644); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"instances":{"1":{"engine":"` + string(spec.Kind) + `"}}}` + "\n"
	if err := os.WriteFile(r.MetadataPath(), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	oldStep := startInstanceStep
	t.Cleanup(func() { startInstanceStep = oldStep })
	startInstanceStep = func(*Manager, context.Context, *avd.Instance, StartOptions, time.Time) (*StartResult, error) {
		return &StartResult{Launched: true, nextRestart: true}, nil
	}
	_, err := m.startBooted(t.Context(), 1, StartOptions{nextRestarted: true})
	if errs.CodeOf(err) != errs.LaunchFailed || errs.BootResultOf(err) != errs.BootResultKernelSUSetupFailed || errs.DetailsOf(err) != nil {
		t.Fatalf("startBooted second restart: code=%q sub=%q details=%v err=%v", errs.CodeOf(err), errs.BootResultOf(err), errs.DetailsOf(err), err)
	}
}

// TestNextCPULimitsAreTheOnesChecked: the numbers of cores that are declared are accepted, the ones beside them are not.
func TestNextCPULimitsAreTheOnesChecked(t *testing.T) {
	caps := engineCaps(engine.Next)
	for n, want := range map[int]bool{caps.MinCPU - 1: false, caps.MinCPU: true, caps.MaxCPU: true, caps.MaxCPU + 1: false} {
		if _, _, _, err := avd.ValidateOptionsFor(engine.Next, nil, &n, nil); (err == nil) != want {
			t.Errorf("%d cores: %v", n, err)
		}
	}
}
