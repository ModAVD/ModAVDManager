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
	"      \"dataDiskMode\": \"manual\",\r\n      \"engine\": \"next\"\r\n    }\r\n  }\r\n}"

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

// TestNextCreateRefusals: the image and the memory steps are checked before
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

	t.Run("memory step of the classic engine", func(t *testing.T) {
		r := nextRoot(t)
		o := opt
		o.MemoryMB = 5120
		_, err := Create(r, 3, o)
		if errs.CodeOf(err) != errs.InvalidArgument || !strings.Contains(err.Error(), "3 GB / 4 GB / 6 GB") {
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

// TestNextUpdateKeepsPlainRAMAndRefusesDisk: a next instance's memory update
// writes the plain number the engine reads, and the data disk belongs to the
// engine (no size or mode changes).
func TestNextUpdateKeepsPlainRAMAndRefusesDisk(t *testing.T) {
	r := nextRoot(t)
	if _, err := Create(r, 3, CreateOptions{Engine: engine.Next, MemoryMB: 6144, CPU: 6,
		DataPartitionGB: AutoDataPartitionGB, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	mem := 4096
	if _, err := Update(r, 3, UpdateOptions{MemoryMB: &mem}); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadIni(ConfigPath(r, 3))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Value("hw.ramSize"); got != "4096" {
		t.Errorf("hw.ramSize = %q, want the plain number", got)
	}
	gb := 300
	if _, err := Update(r, 3, UpdateOptions{DataPartitionGB: &gb}); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("data-gb update: %v", err)
	}
	if _, err := Update(r, 3, UpdateOptions{DataDiskAuto: true}); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("data disk auto update: %v", err)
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
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "新引擎第一版不支持复制实例") {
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
