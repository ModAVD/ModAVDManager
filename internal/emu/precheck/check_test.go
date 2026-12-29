//go:build windows

package precheck

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestLaunchGraphics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, finished := false, false
		wait, stop := launchGraphics(t.Context(), engine.Next, nil, func(ctx context.Context, useCache bool) CheckItem {
			started = useCache
			<-ctx.Done()
			finished = true
			return CheckItem{ID: "vulkan"}
		})
		synctest.Wait()
		if !started {
			t.Fatal("probe did not start independently with caching enabled")
		}
		stop()
		if !finished || wait().ID != "vulkan" {
			t.Fatal("early return did not cancel and join the probe")
		}
	})
	for _, tc := range []struct {
		engine engine.Kind
		items  []CheckItem
	}{
		{engine.Classic, nil},
		{engine.Next, []CheckItem{{ID: "path", Blocking: true, OK: checkOK(false)}}},
	} {
		called := make(chan struct{}, 1)
		_, stop := launchGraphics(t.Context(), tc.engine, tc.items, func(context.Context, bool) CheckItem {
			called <- struct{}{}
			return CheckItem{}
		})
		stop()
		if len(called) != 0 {
			t.Fatal("unexpected early graphics probe")
		}
	}
}

// TestPortsItem: no item for a root on the default plan; a plan of its own shows its range; what CheckPorts refuses
// blocks, with its message and advice.
func TestPortsItem(t *testing.T) {
	if _, ok := portsItem(root.PortPlan{Base: root.DefaultPortBase}, nil); ok {
		t.Error("an item for the default plan")
	}
	it, ok := portsItem(root.PortPlan{Base: 21000}, nil)
	if !ok || it.ID != "ports" || it.OK == nil || !*it.OK || !it.Blocking || it.Reason != "21000–21092（mas-avd.json 的 portBase）" {
		t.Errorf("plan 21000: %+v", it)
	}
	bad := errs.New(errs.InvalidArgument, "mas-avd.json 的 portBase 不合规").WithAdvice("改成 21000")
	it, ok = portsItem(root.PortPlan{Base: root.DefaultPortBase}, bad)
	if !ok || it.OK == nil || *it.OK || !it.Blocking || it.Reason != bad.Message || it.Advice != bad.Advice {
		t.Errorf("refused: %+v", it)
	}
}

func TestAccelSummaryAndOKText(t *testing.T) {
	// What emulator.exe -accel-check prints on a WHPX host (frame lines around the explanation).
	out := "accel:\r\n0\r\nWHPX(10.0.26200) is installed and usable.\r\naccel\r\n"
	sum := accelSummary(out)
	if sum != "WHPX(10.0.26200) is installed and usable." {
		t.Fatalf("summary = %q", sum)
	}
	if got := accelOKText(sum); got != "可用（WHPX 10.0.26200）" {
		t.Fatalf("ok text = %q", got)
	}
	if got := accelOKText("something usable"); got != "可用" {
		t.Fatalf("ok text without version = %q", got)
	}
	// A failure: negative return code line dropped, two explanation lines joined.
	fail := "accel:\n-8\nWHPX is not installed\nPlease enable it\naccel\n"
	if got := accelSummary(fail); got != "WHPX is not installed Please enable it" {
		t.Fatalf("failure summary = %q", got)
	}
	// Only frame lines: fall back to the whole text.
	if got := accelSummary(" accel:\n0\n"); got != "accel:\n0" {
		t.Fatalf("frame-only summary = %q", got)
	}
	if got := accelSummary("-\n"); got != "-" {
		t.Fatalf(`"-" is not a number: %q`, got)
	}
}

func TestParseAccelCheck(t *testing.T) {
	cases := []struct {
		code int
		out  string
		ok   bool
	}{
		{0, "WHPX(10.0.26200) is installed and usable.", true},
		{0, "WHPX is installed and USABLE", true},
		{1, "WHPX(10.0.26200) is installed and usable.", false},
		{0, "WHPX is not installed", false},
	}
	for _, c := range cases {
		if got := ParseAccelCheck(c.code, c.out); got.OK != c.ok {
			t.Errorf("ParseAccelCheck(%d, %q).OK = %v, want %v", c.code, c.out, got.OK, c.ok)
		}
	}
	if got := ParseAccelCheck(0, "  x \n"); got.Detail != "x" {
		t.Errorf("detail not trimmed: %q", got.Detail)
	}
}

func TestAccelItem(t *testing.T) {
	it := accelItem(AccelResult{OK: true, Detail: "WHPX(10.0.26200) is installed and usable."}, "WHPX(10.0.26200) is installed and usable.")
	if it.ID != "acceleration" || it.OK == nil || !*it.OK || !it.Blocking || it.Reason != "可用（WHPX 10.0.26200）" {
		t.Fatalf("ok item = %+v", it)
	}
	it = accelItem(AccelResult{OK: false}, "")
	if it.OK == nil || *it.OK || !strings.Contains(it.Reason, "不可用") || it.Advice != accelAdvice {
		t.Fatalf("failed item = %+v", it)
	}
}

func TestPathItem(t *testing.T) {
	if it := pathItem(`D:\Mod AVD`); it.OK == nil || !*it.OK || it.Reason != `D:\Mod AVD` {
		t.Fatalf("ascii path with a space must pass: %+v", it)
	}
	it := pathItem(`D:\模拟器`)
	if it.OK == nil || *it.OK || !it.Blocking || !strings.Contains(it.Reason, `D:\模拟器`) || it.Advice == "" {
		t.Fatalf("non-ascii path must fail: %+v", it)
	}
}

func opsTestComponents(adb, emulator, image bool) []root.ComponentStatus {
	return []root.ComponentStatus{
		{ID: "platform-tools", Name: "平台工具（adb）", Installed: adb},
		{ID: "emulator", Name: "Android 模拟器", Installed: emulator},
		{ID: "system-image", Name: "系统镜像 Android 14 Google APIs x86_64", Installed: image},
		{ID: "launcher", Name: "应用列表桌面", Optional: true},
		{ID: "ime", Name: "宿主输入法", Optional: true},
	}
}

func TestComponentsItem(t *testing.T) {
	advice := func(missing []string) string { return "补:" + strings.Join(missing, ",") }
	// The emulator is judged by its own item, optional ones not at all.
	it := ComponentsItem(opsTestComponents(true, false, true), advice)
	if it.OK == nil || !*it.OK || it.Reason != "平台工具（adb）、系统镜像 Android 14 Google APIs x86_64" {
		t.Fatalf("complete = %+v", it)
	}
	it = ComponentsItem(opsTestComponents(false, true, false), advice)
	if it.OK == nil || *it.OK || !it.Blocking {
		t.Fatalf("missing must fail: %+v", it)
	}
	if it.Reason != "这个目录里缺少：平台工具（adb）、系统镜像 Android 14 Google APIs x86_64" {
		t.Fatalf("reason = %q", it.Reason)
	}
	if it.Advice != "补:平台工具（adb）,系统镜像 Android 14 Google APIs x86_64" {
		t.Fatalf("advice = %q", it.Advice)
	}
	if got := requiredMissing(opsTestComponents(true, false, false)); len(got) != 1 || got[0] != "系统镜像 Android 14 Google APIs x86_64" {
		t.Fatalf("requiredMissing = %v", got)
	}
}

func TestEngineCheck(t *testing.T) {
	advice := func(missing []string) string { return "补:" + strings.Join(missing, ",") }
	commonOK := []CheckItem{{ID: "path", OK: checkOK(true), Blocking: true}}
	commonBad := []CheckItem{{ID: "disk", OK: checkOK(false), Blocking: true, Reason: "盘满了"}}
	emuOK := CheckItem{ID: "emulator", OK: checkOK(true), Blocking: true}
	emuBad := CheckItem{ID: "emulator", OK: checkOK(false), Blocking: true, Reason: "版本过旧"}

	e := engineCheck(engine.Classic, opsTestComponents(true, true, true), emuOK, commonOK, advice)
	if !e.Ready || e.Kind != "classic" || len(e.Missing) != 0 {
		t.Fatalf("complete = %+v", e)
	}
	e = engineCheck(engine.Next, opsTestComponents(true, true, false), emuOK, commonOK, advice)
	if e.Ready || !reflect.DeepEqual(e.Missing, []string{"system-image"}) {
		t.Fatalf("no image = %+v", e)
	}
	e = engineCheck(engine.Next, opsTestComponents(true, false, true), emuBad, commonOK, advice)
	if e.Ready || !reflect.DeepEqual(e.Missing, []string{"emulator"}) {
		t.Fatalf("no engine = %+v", e)
	}
	e = engineCheck(engine.Next, opsTestComponents(false, true, true), emuOK, commonOK, advice)
	if e.Ready || !reflect.DeepEqual(e.Missing, []string{"platform-tools"}) {
		t.Fatalf("no adb = %+v", e)
	}
	e = engineCheck(engine.Next, opsTestComponents(true, true, true), emuOK, commonBad, advice)
	if e.Ready || len(e.Missing) != 0 {
		t.Fatalf("common failure = %+v", e)
	}
}

func TestEmulatorItem(t *testing.T) {
	it := emulatorItem(EmulatorFacts{})
	if it.OK == nil || *it.OK || it.Reason != "这个目录里没有安卓 14 实例要用的经典引擎" || it.Advice != classicPackageAdvice {
		t.Fatalf("absent = %+v", it)
	}
	it = emulatorItem(EmulatorFacts{Present: true, Version: "37.1.11"})
	if it.OK == nil || *it.OK || it.Reason != "这里的模拟器（37.1.11）不是 ModAVD 整包里的版本，只支持整包自带的模拟器" {
		t.Fatalf("google build = %+v", it)
	}
	it = emulatorItem(EmulatorFacts{Present: true})
	if !strings.Contains(it.Reason, "（版本未知）") {
		t.Fatalf("unknown version = %+v", it)
	}
	it = emulatorItem(EmulatorFacts{Present: true, SelfBuilt: true, Version: "37.2.10", Shown: "0.35.0", Build: root.LegacyEmuBuild(35)})
	if it.OK == nil || !*it.OK || it.Reason != "经典引擎 0.35.0（37.2.10）" {
		t.Fatalf("ok = %+v", it)
	}
	it = emulatorItem(EmulatorFacts{Present: true, SelfBuilt: true, Version: "37.2.10", Shown: "0.24.0", Build: root.LegacyEmuBuild(24)})
	if it.OK == nil || *it.OK || it.Reason != "经典引擎版本过旧（0.24.0）" || !strings.Contains(it.Advice, "0.25.0") {
		t.Fatalf("too old = %+v", it)
	}
	// The version form (from 0.42 on) is judged by the same minimum, 0.25.0.
	for id, ok := range map[string]bool{"0.42.0": true, "0.25.0": true, "1.0.0": true, "0.24.9": false, "0.9.0": false} {
		b, parsed := root.ParseEmuBuild(id)
		if !parsed {
			t.Fatalf("parse %s", id)
		}
		it = emulatorItem(EmulatorFacts{Present: true, SelfBuilt: true, Version: "37.2.10", Shown: id, Build: b})
		if it.OK == nil || *it.OK != ok {
			t.Fatalf("build %s = %+v", id, it)
		}
		if !ok && (it.Advice != "请把 ModAVD 更新到 0.25.0 或更新的版本，实例和游戏数据不受影响" || strings.Contains(it.Advice, "mas")) {
			t.Fatalf("build %s advice = %q", id, it.Advice)
		}
	}
	if strings.Contains(it.Advice, "「") {
		t.Fatalf("advice must not point at AUTO-MAS buttons: %q", it.Advice)
	}
	it = emulatorItem(EmulatorFacts{Present: true, SelfBuilt: true, Version: "37.2.10"})
	if it.OK == nil || *it.OK || it.Reason != "经典引擎版本过旧（未标版本号）" {
		t.Fatalf("no build id = %+v", it)
	}
}

func TestDiskItem(t *testing.T) {
	it := DiskItem(`E:\`, 8<<30, nil)
	if it.OK == nil || !*it.OK || it.Reason != `实例所在盘 E:\ 剩余 8.0 GB` {
		t.Fatalf("enough = %+v", it)
	}
	it = DiskItem(`E:\`, 8<<30-1, nil)
	if it.OK == nil || *it.OK || !strings.Contains(it.Reason, "低于开机所需的 8 GB") || !strings.Contains(it.Advice, `E:\`) {
		t.Fatalf("short = %+v", it)
	}
	if it := DiskItem(`E:\`, 0, errors.New("denied")); it.OK != nil || it.Reason != `无法读取 E:\ 的可用磁盘空间` {
		t.Fatalf("unreadable = %+v", it)
	}
	if got := DiskDrive(`D:\r\avd`); got != `D:\` {
		t.Fatalf("DiskDrive = %q", got)
	}
	if got := DiskDrive(`\\srv\share\avd`); got != `\\srv\share\` {
		t.Fatalf("DiskDrive UNC = %q", got)
	}
	if got := DiskExistingAncestor(`C:\Windows\no-such-dir-modavd\a\b`); !strings.EqualFold(got, `C:\Windows`) {
		t.Fatalf("DiskExistingAncestor = %q", got)
	}
}

func TestDiskItemNowWithExternalStorage(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	c := Checker{Root: r, DiskFree: func(string) (uint64, error) { return 1, nil }}
	if err := os.MkdirAll(r.AvdHome(), 0700); err != nil {
		t.Fatal(err)
	}
	if it := c.DiskItemNow(); !strings.Contains(it.Advice, "放到空间更大的盘") {
		t.Fatal(it)
	}
	// Only the local registration is needed. Do not access the external drive.
	if err := os.WriteFile(r.StorageRecord(root.MaxIndex), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if it := c.DiskItemNow(); it.Advice != "请清理 "+DiskDrive(r.AvdHome())+" 的空间后重试" {
		t.Fatal(it)
	}
}

func TestExternalDiskItemAdvice(t *testing.T) {
	const dir = `E:\Instances`
	free := uint64(8<<30 - 1)
	var readErr error
	c := Checker{DiskFree: func(path string) (uint64, error) {
		if path != dir {
			t.Fatalf("checked %q instead of %q", path, dir)
		}
		return free, readErr
	}}
	if it := c.ExternalDiskItem(dir); it.OK == nil || *it.OK || it.Advice != `请清理 E:\ 的空间后重试` {
		t.Fatalf("short: %+v", it)
	}
	free++
	if it := c.ExternalDiskItem(dir); it.OK == nil || !*it.OK || it.Advice != "" {
		t.Fatalf("enough: %+v", it)
	}
	readErr = errors.New("denied")
	if it := c.ExternalDiskItem(dir); it.OK == nil || *it.OK || it.Advice != "" {
		t.Fatalf("unreadable: %+v", it)
	}
}

func TestFirstBlockingFailureAndPrecheckError(t *testing.T) {
	items := []CheckItem{
		{ID: "path", OK: checkOK(true), Blocking: true},
		{ID: "acceleration", OK: nil, Blocking: true},       // not checkable: does not stop the boot
		{ID: "vulkan", OK: checkOK(false), Blocking: false}, // only a warning
		{ID: "disk", OK: checkOK(false), Blocking: true, Reason: "r", Advice: "a"},
		{ID: "ports", OK: checkOK(false), Blocking: true},
	}
	bad, failed := FirstBlockingFailure(items)
	if !failed || bad.ID != "disk" {
		t.Fatalf("first failure = %+v %v", bad, failed)
	}
	if _, failed := FirstBlockingFailure(items[:3]); failed {
		t.Fatal("ok=nil and non-blocking items must not fail")
	}

	err := precheckError(bad, func() error { return nil })
	if errs.CodeOf(err) != errs.PrecheckFailed || err.Error() != "r。a" ||
		errs.BootResultOf(err) != errs.BootResultPrecheckDisk || errs.DetailsOf(err) != nil {
		t.Fatalf("disk -> %v (%s, sub=%q, details=%v)", err, errs.CodeOf(err), errs.BootResultOf(err), errs.DetailsOf(err))
	}
	for id, wantSub := range map[string]string{
		"path":               errs.BootResultPrecheckPath,
		"acceleration":       errs.BootResultPrecheckAcceleration,
		"disk":               errs.BootResultPrecheckDisk,
		"guest-architecture": "",
	} {
		pe := precheckError(CheckItem{ID: id, Reason: "bad"}, func() error { return nil })
		if errs.CodeOf(pe) != errs.PrecheckFailed || errs.BootResultOf(pe) != wantSub || errs.DetailsOf(pe) != nil {
			t.Fatalf("%s -> code=%q sub=%q details=%v", id, errs.CodeOf(pe), errs.BootResultOf(pe), errs.DetailsOf(pe))
		}
	}
	err = precheckError(CheckItem{ID: "emulator", Reason: "old"}, func() error { return nil })
	if errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("emulator -> %s", errs.CodeOf(err))
	}
	missing := errs.New(errs.NotReady, "这个目录里缺少：x")
	err = precheckError(CheckItem{ID: "components"}, func() error { return missing })
	if !errors.Is(err, missing) {
		t.Fatalf("components must use the root's error, got %v", err)
	}
	err = precheckError(CheckItem{ID: "components", Reason: "缺"}, func() error { return nil })
	if errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("components fallback -> %s", errs.CodeOf(err))
	}
}

func TestPrecheckSummary(t *testing.T) {
	got := precheckSummary([]CheckItem{
		{Title: "目录路径", OK: checkOK(true), Reason: `D:\r`},
		{Title: "硬件虚拟化", OK: nil, Reason: "没装"},
		{Title: "显卡 Vulkan", OK: checkOK(false), Reason: "没有"},
	})
	want := `ModAVD 开机前检查：目录路径通过（D:\r）；硬件虚拟化未查（没装）；显卡 Vulkan未通过（没有）`
	if got != want {
		t.Fatalf("summary\n got %s\nwant %s", got, want)
	}
	if itemMessage(CheckItem{Reason: "r"}) != "r" || itemMessage(CheckItem{Reason: "r", Advice: "a"}) != "r。a" {
		t.Fatal("itemMessage")
	}
}

// TestEmulatorItemMissingNextFiles: an installed new engine that lost files names them and points at the update; one
// that was never installed keeps the package advice.
func TestEmulatorItemMissingNextFiles(t *testing.T) {
	it := emulatorItem(EmulatorFacts{Next: true, Missing: []string{"emulator.exe"}})
	if it.OK == nil || *it.OK || !it.Blocking || !strings.Contains(it.Reason, "emulator.exe") || it.Advice != root.NextRepairAdvice {
		t.Errorf("damaged engine: %+v", it)
	}
	if it = emulatorItem(EmulatorFacts{Next: true}); it.Advice != root.NextPackageAdvice {
		t.Errorf("engine never installed: %+v", it)
	}
}
