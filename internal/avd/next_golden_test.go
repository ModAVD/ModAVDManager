//go:build windows

package avd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// The new engine's bytes for a default create (1080p, 6144 MB, 6 cores,
// fixed 256 GB data disk), recorded at the commit this test was added:
// CRLF, no BOM. They pin the per-engine template (ENGINE-DESIGN §2.1): the
// classic template plus the next instance's own keys, hw.ramSize as a plain
// number, the API 37 image and trampoline.force_version.
var nextConfigGolden = strings.Join([]string{
	"PlayStore.enabled=yes", "abi.type=x86_64", "avd.ini.encoding=UTF-8", "disk.cachePartition=yes",
	"disk.cachePartition.size=66MB", "fastboot.forceColdBoot=yes", "fastboot.forceFastBoot=no",
	"hw.accelerometer=yes", "hw.arc=false", "hw.audioInput=no", "hw.audioOutput=no", "hw.battery=yes",
	"hw.camera.back=none", "hw.camera.front=none", "hw.cpu.arch=x86_64", "hw.dPad=no", "hw.gps=no",
	"hw.gpu.enabled=yes", "hw.gpu.mode=host", "hw.gsmModem=yes", "hw.gyroscope=yes",
	"hw.initialOrientation=landscape", "hw.keyboard=yes", "hw.keyboard.lid=yes", "hw.lcd.depth=32",
	"hw.lcd.vsync=60", "hw.mainKeys=yes", "hw.sdCard=no", "hw.sensors.orientation=yes",
	"hw.sensors.proximity=no", "hw.trackBall=no", "hw.useext4=yes", "showDeviceFrame=no",
	"tag.display=Google Play", "tag.id=google_apis_playstore", "target=android-37.0", "vm.heapSize=192",
	"hw.gltransport=asg", "trampoline.force_version=10",
	"avd.id=mas_3", "avd.name=mas_3", "avd.ini.displayname=mas_3", "disk.dataPartition.size=256G",
	"hw.cpu.ncore=6", "hw.ramSize=6144", "hw.lcd.width=1920", "hw.lcd.height=1080", "hw.lcd.density=280",
	`image.sysdir.1=system-images\android-37.0\google_apis_playstore\x86_64\`, "",
}, "\r\n")

// nextIniGolden is avd\mas_3.ini; %s is the instance directory.
const nextIniGolden = "avd.ini.encoding=UTF-8\r\npath=%s\r\npath.rel=avd\\mas_3.avd\r\ntarget=android-37.0\r\n"

// nextMetaGolden is mas-avd.json after that create: the classic key order plus
// the engine key last. The data disk is fixed (manual): the new engine has no
// automatic growth. createdAt comes from the replaced nowISO.
const nextMetaGolden = "{\r\n  \"instances\": {\r\n    \"3\": {\r\n      \"memoryMb\": 6144,\r\n" +
	"      \"initialized\": false,\r\n      \"createdAt\": \"2026-01-02T03:04:05\",\r\n" +
	"      \"dataDiskMode\": \"auto\",\r\n      \"sound\": \"window\",\r\n      \"engine\": \"next\"\r\n    }\r\n  }\r\n}"

// nextRoot is a temporary root with the API 37 image and the new engine in
// place and no preview variable set; nothing boots.
func nextRoot(t *testing.T) *root.Root {
	t.Helper()
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(engine.PreviewEnv, "")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, r, spec)
	return r
}

// writeNextEngine lays out the new engine as the real package has it (launcher
// at the top, qemu under bin\) with a matching marker, so create sees a
// self-built engine.
func writeNextEngine(t *testing.T, r *root.Root, spec engine.Spec) {
	t.Helper()
	dir := r.EngineEmulatorDir()
	qemuRel := filepath.ToSlash(filepath.Join(spec.QemuDir, spec.Qemu))
	layout := testutil.WriteNextEngine(t, dir, spec.Launcher, qemuRel)
	marker, err := json.Marshal(root.EngineMarker{Version: "0.50.1", BaseCommit: "0123456789abcdef",
		SHA256: map[string]string{spec.Launcher: layout.LauncherHash, qemuRel: layout.QemuHash}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, root.EngineMarkerFile), marker)
}

// TestNextCreateGolden: a create of the new engine writes exactly these bytes
// (config.ini, mas_<i>.ini, mas-avd.json).
func TestNextCreateGolden(t *testing.T) {
	r := nextRoot(t)
	old := nowISO
	nowISO = func() string { return "2026-01-02T03:04:05" }
	t.Cleanup(func() { nowISO = old })
	in, err := Create(r, 3, CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: 60})
	if err != nil {
		t.Fatal(err)
	}
	if in.Engine != engine.Next {
		t.Errorf("returned engine = %q", in.Engine)
	}
	for _, c := range []struct {
		name string
		path string
		want string
	}{
		{"config.ini", ConfigPath(r, 3), nextConfigGolden},
		{"mas_3.ini", IniPath(r, 3), fmt.Sprintf(nextIniGolden, Dir(r, 3))},
		{"mas-avd.json", r.MetadataPath(), nextMetaGolden},
	} {
		got, err := os.ReadFile(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s changed:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestNextMemoryMetadata(t *testing.T) {
	meta := jsonord.NewObject().Obj()
	meta.Set(root.InstanceEngineKey, jsonord.NewString("next"))
	if mb := MemoryForMeta(meta); mb != 6144 {
		t.Fatalf("missing memory: %d", mb)
	}
	for _, tc := range []struct {
		value *jsonord.Value
		want  int
	}{
		{jsonord.NewInt(1537), 1537}, {jsonord.NewInt(512), 512},
		{jsonord.NewString("1537"), 0}, {jsonord.NewFloat(1537.5), 0},
	} {
		meta.Set("memoryMb", tc.value)
		if mb := MemoryForMeta(meta); mb != tc.want {
			t.Fatalf("memory: got %d, want %d", mb, tc.want)
		}
	}
}

func TestNextCreateAtMemoryLimit(t *testing.T) {
	r := nextRoot(t)
	in, err := Create(r, 3, CreateOptions{Engine: engine.Next, MemoryMB: 8192, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: DefaultFPS})
	if err != nil {
		t.Fatal(err)
	}
	if got := in.Config.Value("hw.ramSize"); got != "8192" {
		t.Errorf("hw.ramSize = %q, want the plain upper-bound value", got)
	}
	if got := MemoryFor(r, 3); got != 8192 {
		t.Errorf("metadata memory = %d, want 8192", got)
	}
}

func TestNextResourceLimits(t *testing.T) {
	for _, mb := range []int{1024, 1025, 2941, 5120, 6144, 8192} {
		for _, cpu := range []int{1, 3, 5, 6} {
			got, cores, _, err := ValidateOptionsFor(engine.Next, &mb, &cpu, nil)
			if err != nil || got != mb || cores != cpu {
				t.Fatalf("%d MB/%d cores: %d/%d %v", mb, cpu, got, cores, err)
			}
		}
	}
	for _, tc := range []struct{ mb, cpu int }{{512, 1}, {1023, 1}, {8193, 1}, {1024, 0}, {1024, 7}} {
		if _, _, _, err := ValidateOptionsFor(engine.Next, &tc.mb, &tc.cpu, nil); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	for _, fps := range []int{15, 30, 60, 75, 90, 100, 120, 144, 165, 180, 200, 240, 280, 300, 360, 480, 500} {
		got, adjusted, err := ValidateFPSFor(engine.Next, &fps)
		if err != nil || adjusted || got != fps {
			t.Fatalf("Next %d: %d/%t/%v", fps, got, adjusted, err)
		}
	}
	for _, fps := range []int{-1, 0, 1, 14, 36, 61, 173, 499, 501, 1000, 1001} {
		if _, _, err := ValidateFPSFor(engine.Next, &fps); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("Next %d: %v", fps, err)
		}
	}
	in := &Instance{Engine: engine.Next, Config: NewIni()}
	for _, tc := range []struct {
		cpu, fps string
		mb       int
		ok       bool
	}{
		{"", "", 6144, true}, {"", "", 8192, true}, {"", "", 8193, false}, {"1", "0", 1024, true}, {"3", "200", 1973, true},
		{"7", "60", 4096, false}, {"0.6", "60", 4096, false},
		{"3", "1001", 4096, true}, {"3", "-1", 4096, true}, {"3", "60", 512, false},
	} {
		in.Config.Set("hw.cpu.ncore", tc.cpu)
		in.Config.Set("hw.lcd.vsync", tc.fps)
		if err := in.CheckNextResources(tc.mb); (err == nil) != tc.ok {
			t.Fatalf("boot %+v: %v", tc, err)
		}
	}
}

func TestNextSavedFPSRepair(t *testing.T) {
	r := nextRoot(t)
	in, err := Create(r, 3, CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: DefaultFPS})
	if err != nil {
		t.Fatal(err)
	}

	const key = "hw.lcd.vsync"
	for _, tt := range []struct {
		raw     string
		want    int
		invalid bool
	}{
		{"", DefaultFPS, false}, {"0", DefaultFPS, false}, {"00", DefaultFPS, false},
		{"1", 1, false}, {"173", 173, false}, {"1000", 1000, false},
		{"-1", DefaultFPS, true}, {"1001", DefaultFPS, true},
		{"unknown", DefaultFPS, true}, {"1_00", DefaultFPS, true},
		{"99999999999999999999999", DefaultFPS, true},
	} {
		in.Config.Set(key, tt.raw)
		if got, invalid := in.FPSSetting(); got != tt.want || invalid != tt.invalid {
			t.Fatalf("saved %q: got %d/%t, want %d/%t", tt.raw, got, invalid, tt.want, tt.invalid)
		}
		if err := in.CheckNextResources(6144); err != nil || in.FPS() != tt.want {
			t.Fatalf("saved %q launch: err %v, fps %d, want %d", tt.raw, err, in.FPS(), tt.want)
		}
	}
	empty := &Instance{Engine: engine.Next, Config: NewIni()}
	if fps, invalid := empty.FPSSetting(); fps != DefaultFPS || invalid {
		t.Fatalf("missing saved value: %d/%t", fps, invalid)
	}

	// This is the same settings edit as the drawer: submit 60 even though the
	// status already displayed 60. Confirm that the bad bytes are replaced.
	in.Config.Set(key, "-1")
	writeFile(t, ConfigPath(r, 3), in.Config.Encode())
	repairedFPS := DefaultFPS
	if _, err := Update(r, 3, UpdateOptions{FPS: &repairedFPS}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Get(r, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Config.Value(key); got != "60" {
		t.Fatalf("persisted rate = %q, want 60", got)
	}
	if fps, invalid := reloaded.FPSSetting(); fps != DefaultFPS || invalid {
		t.Fatalf("saved repair readback: %d/%t", fps, invalid)
	}
	if err := reloaded.CheckNextResources(6144); err != nil {
		t.Fatalf("saved repair blocks launch validation: %v", err)
	}
	// An unrelated settings change must not migrate a historical 173 Hz target.
	in.Config.Set(key, "173")
	writeFile(t, ConfigPath(r, 3), in.Config.Encode())
	cpu := 3
	if _, err := Update(r, 3, UpdateOptions{CPU: &cpu}); err != nil {
		t.Fatal(err)
	}
	old, err := Get(r, 3)
	if err != nil {
		t.Fatal(err)
	}
	if old.Config.Value(key) != "173" || old.CheckNextResources(6144) != nil {
		t.Fatal("legacy refresh rate lost on update/boot")
	}
	offMenu := 173
	if _, err := Update(r, 3, UpdateOptions{FPS: &offMenu}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("new off-menu target: %v", err)
	}
	in.Engine = engine.Classic
	in.Config.Set(key, "173")
	if fps, invalid := in.FPSSetting(); fps != 60 || invalid {
		t.Fatalf("classic should retain snapping: %d/%t", fps, invalid)
	}
}

// TestNextRootDefaultsToClassic: the new engine being available changes no
// default: a create without an engine is the classic one, with no engine key.
func TestNextRootDefaultsToClassic(t *testing.T) {
	r := nextRoot(t)
	in, err := Create(r, 4, CreateOptions{MemoryMB: DefaultMemoryMB, CPU: DefaultCPU,
		DataPartitionGB: AutoDataPartitionGB, FPS: DefaultFPS})
	if err != nil {
		t.Fatal(err)
	}
	if in.Engine != engine.Classic {
		t.Errorf("default engine = %q, want classic", in.Engine)
	}
	if v := r.InstanceMeta(4).Get(root.InstanceEngineKey); v != nil {
		t.Errorf("a classic create wrote the engine key: %v", v)
	}
}

// TestNextCreateRefusals: the image and the memory range are checked before
// anything is written; the preview variable no longer gates the new engine.
func TestNextCreateRefusals(t *testing.T) {
	opt := CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6, DataPartitionGB: AutoDataPartitionGB, FPS: 60}

	t.Run("preview switch does not gate it", func(t *testing.T) {
		r := nextRoot(t)
		t.Setenv(engine.PreviewEnv, "0")
		if _, err := Create(r, 3, opt); err != nil {
			t.Fatalf("preview off: %v", err)
		}
	})

	t.Run("image missing", func(t *testing.T) {
		r := nextRoot(t)
		spec, _ := engine.For(engine.Next)
		if err := os.RemoveAll(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)); err != nil {
			t.Fatal(err)
		}
		_, err := Create(r, 3, opt)
		if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "系统镜像") ||
			!strings.Contains(errs.As(err).Advice, "components fetch --engine next") {
			t.Fatalf("err = %v", err)
		}
		assertNoInstance(t, r, 3)
	})

	t.Run("engine missing", func(t *testing.T) {
		r := nextRoot(t)
		if err := os.RemoveAll(r.EngineEmulatorDir()); err != nil {
			t.Fatal(err)
		}
		_, err := Create(r, 3, opt)
		if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), root.EmulatorName) ||
			!strings.Contains(errs.As(err).Advice, "发布包") || strings.Contains(errs.As(err).Advice, "components fetch") {
			t.Fatalf("err = %v", err)
		}
		assertNoInstance(t, r, 3)
	})

	t.Run("above the Next memory range", func(t *testing.T) {
		r := nextRoot(t)
		o := opt
		o.MemoryMB = 8193
		_, err := Create(r, 3, o)
		if errs.CodeOf(err) != errs.InvalidArgument || !strings.Contains(err.Error(), "1024–8192 MB") {
			t.Fatalf("err = %v", err)
		}
		assertNoInstance(t, r, 3)
	})

	t.Run("unknown engine", func(t *testing.T) {
		r := nextRoot(t)
		o := opt
		o.Engine = "bogus"
		if _, err := Create(r, 3, o); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("err = %v", err)
		}
	})
}

func assertNoInstance(t *testing.T, r *root.Root, i int) {
	t.Helper()
	if pathExists(IniPath(r, i)) || pathExists(Dir(r, i)) || r.HasInstanceMeta(i) {
		t.Fatalf("instance %d was left behind", i)
	}
}

// The memory format is unchanged. Switching back to auto never shrinks the disk.
func TestNextUpdateKeepsPlainRAMAndLargerDisk(t *testing.T) {
	r := nextRoot(t)
	if _, err := Create(r, 3, CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	mem := 8192
	if _, err := Update(r, 3, UpdateOptions{MemoryMB: &mem}); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadIni(ConfigPath(r, 3))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Value("hw.ramSize"); got != "8192" {
		t.Errorf("hw.ramSize = %q, want the plain number", got)
	}
	gb := 300
	if _, err := Update(r, 3, UpdateOptions{DataPartitionGB: &gb}); err != nil {
		t.Errorf("data-gb update: %v", err)
	}
	if got, err := Update(r, 3, UpdateOptions{DataDiskAuto: true}); err != nil || got["data_partition_gb"] != gb || !DataDiskAutoMeta(r.InstanceMeta(3)) {
		t.Errorf("data disk auto update: %v, %v", got, err)
	}
}

// TestRegisterCopySameEngineOnly: a copy keeps its engine, a metadata engine
// that does not match the copied config is refused (ENGINE-DESIGN §7.13), and
// an engine that cannot copy is refused at registration even though the entry
// would have let it through.
func TestRegisterCopySameEngineOnly(t *testing.T) {
	r := nextRoot(t)
	if _, err := Create(r, 3, CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	src, err := ReadIni(ConfigPath(r, 3))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(Dir(r, 4), 0o755); err != nil {
		t.Fatal(err)
	}
	meta := jsonord.NewObject().Obj()
	meta.Set(root.InstanceEngineKey, jsonord.NewString("classic"))
	_, err = RegisterCopy(r, 4, src, "", meta)
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "同类型") {
		t.Fatalf("err = %v", err)
	}

	meta.Set(root.InstanceEngineKey, jsonord.NewString("next"))
	// Registration checks the capability itself: an engine that cannot copy is
	// not registered even when the entry would have let it through.
	saved := registerCopySpec
	t.Cleanup(func() { registerCopySpec = saved })
	registerCopySpec = func(k engine.Kind) (engine.Spec, error) {
		spec, err := EngineSpec(k)
		spec.Features.Clone = false
		return spec, err
	}
	_, err = RegisterCopy(r, 4, src, "", meta)
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "新引擎目前不支持复制实例") {
		t.Fatalf("incapable engine copy: %v", err)
	}
	if pathExists(IniPath(r, 4)) || r.HasInstanceMeta(4) {
		t.Fatal("a refused copy was registered")
	}
	registerCopySpec = saved
	if _, err := RegisterCopy(r, 4, src, "", meta); err != nil {
		t.Fatalf("same engine copy: %v", err)
	}
	if in, err := Get(r, 4); err != nil || in.Engine != engine.Next {
		t.Fatalf("registered copy: %+v %v", in, err)
	}
}

// TestApplyNextFPS: the boot writes 60 for a saved rate FPSSetting calls invalid and leaves every other value alone.
func TestApplyNextFPS(t *testing.T) {
	r := nextRoot(t)
	if _, err := Create(r, 3, CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: DefaultFPS}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		raw, want string
		wrote     bool
	}{
		{"1001", "60", true}, {"-1", "60", true}, {"bad", "60", true},
		{"173", "173", false}, {"0", "0", false}, {"1000", "1000", false}, {"30", "30", false},
	} {
		in, err := Get(r, 3)
		if err != nil {
			t.Fatal(err)
		}
		in.Config.Set("hw.lcd.vsync", tt.raw)
		writeFile(t, ConfigPath(r, 3), in.Config.Encode())
		from, wrote, err := ApplyNextFPS(r, 3)
		if err != nil || wrote != tt.wrote || from != tt.raw {
			t.Fatalf("%q: from %q wrote %t err %v", tt.raw, from, wrote, err)
		}
		after, err := Get(r, 3)
		if err != nil {
			t.Fatal(err)
		}
		if got := after.Config.Value("hw.lcd.vsync"); got != tt.want {
			t.Fatalf("%q: config.ini has %q, want %q", tt.raw, got, tt.want)
		}
	}
}
