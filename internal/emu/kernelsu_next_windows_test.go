package emu

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/kernelsu"
	"modavd/internal/lnkfix"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestNextModuleArchiveAndVersion(t *testing.T) {
	data := []byte("alias")
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex(data)}
	b, err := nextModuleZip(rec, data, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) != 4 {
		t.Fatal("unexpected zip", err)
	}
	read := func(name string) string {
		f, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read("linker64.alias") != "alias" {
		t.Fatal("bad copy")
	}
	script := read("post-fs-data.sh")
	_, afterLinker, found := strings.Cut(script, "\nbind_linker\n")
	if nextModuleVersion < 3 || !found || !strings.Contains(afterLinker, nextCPUInfo) ||
		!strings.Contains(script, "/system/etc/berberis/cpuinfo.arm64.txt") || !strings.Contains(script, nextCPUInfoSHA) {
		t.Fatal("missing pre-zygote ARM64 cpuinfo setup after the linker bind")
	}
	for _, s := range []string{rec.OrigSHA256, rec.FixSHA256, "/dev/kmsg", "system_linker_exec", "mount -o bind", "sha256sum", "[ ! -f"} {
		if !strings.Contains(script, s) {
			t.Fatal(s)
		}
	}
	if nextModuleVersion < 4 || read("boot-completed.sh") != nextBootCompleted ||
		!strings.Contains(nextBootCompleted, "echo 3 > /proc/sys/kernel/printk") ||
		strings.Contains(script, "/proc/sys/kernel/printk") || strings.Contains(script, "boot_completed") {
		t.Fatal("lower printk on boot completion, never before zygote")
	}
	for _, s := range []string{
		"\nbind_linker\n", "\nload_balloon\n", `[ "$id" = "0x0005" ] || continue`,
		"[ ! -d /sys/module/virtio_balloon ]", "insmod /system/lib/modules/virtio_balloon.ko",
		"/sys/bus/virtio/drivers/virtio_balloon/", "?????1*)", "/sys/module/page_reporting/parameters/page_reporting_order",
		fmt.Sprintf(`echo %d > "$order"`, balloonReportingOrder),
	} {
		if !strings.Contains(script, s) {
			t.Fatalf("boot script missing %q", s)
		}
	}
	if !strings.HasPrefix(afterLinker, nextCPUInfo+strings.ReplaceAll(nextBalloon, "@ORDER@", fmt.Sprint(balloonReportingOrder))) ||
		strings.Contains(script, "@ORDER@") || strings.Index(script, "0x0005") > strings.Index(script, "insmod ") {
		t.Fatal("unexpanded order or unconditional module load")
	}
	prop := read("module.prop")
	if nextModuleVersion != 7 || !strings.Contains(prop, fmt.Sprintf("versionCode=%d\n", nextModuleVersion)) {
		t.Fatal("old installations would miss the module update")
	}
	state, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result {
		return adb.Result{Out: "installed\n" + prop + rec.FixSHA256 + "  linker64.alias"}
	}})
	if err != nil || !state.matches(rec) {
		t.Fatal(state, err)
	}
	for _, field := range []*string{&state.version, &state.original, &state.alias, &state.actual} {
		old := *field
		*field = "stale"
		if state.matches(rec) {
			t.Fatal("no reinstall")
		}
		*field = old
	}
	if _, err = nextModuleZip(rec, []byte("bad"), nil, nil); err == nil {
		t.Fatal("corrupt module accepted")
	}
}

func TestNextBootstrapSteps(t *testing.T) {
	for _, fail := range []string{"", "mkdir", "ksud", "zip", "install", "missing success", "upgrade"} {
		t.Run(fail, func(t *testing.T) {
			var calls []string
			result := func(step string) adb.Result {
				calls = append(calls, step)
				if fail == step {
					return adb.Result{Code: 1}
				}
				return adb.Result{}
			}
			daemon := "ksud"
			if fail == "upgrade" {
				daemon = ""
			}
			g := guestIO{shell: func(cmd string, _ time.Duration) adb.Result {
				if strings.HasPrefix(cmd, "mkdir ") {
					return result("mkdir")
				}
				if strings.HasPrefix(cmd, "rm -rf ") {
					return result("cleanup")
				}
				if daemon != "" {
					if !strings.Contains(cmd, " | /data/local/tmp/") || !strings.HasSuffix(cmd, "/ksud debug su") || strings.Contains(cmd, "su 0") || strings.Index(cmd, "ksud.new install") < 0 || strings.Index(cmd, "ksud.new install") > strings.Index(cmd, "ksud module install") {
						t.Fatal(cmd)
					}
				} else if !strings.HasPrefix(cmd, "su 0 sh -c '") || strings.Contains(cmd, "debug su") {
					t.Fatal(cmd)
				}
				r := result("install")
				if fail != "missing success" {
					r.Out = "MODAVD_MODULE_INSTALLED"
				}
				return r
			}, adb: func(_ time.Duration, args ...string) adb.Result {
				if args[0] != "push" {
					t.Fatal(args)
				}
				if strings.HasSuffix(args[2], "/ksud") {
					return result("ksud")
				}
				if b, err := os.ReadFile(args[1]); err != nil || string(b) != "module" {
					t.Fatal(args, err)
				}
				return result("zip")
			}}
			started, err := installNextModule(g, []byte(daemon), []byte("module"))
			if started != slices.Contains(calls, "install") {
				t.Fatal("wrong install boundary", started, calls)
			}
			want := []string{"mkdir", "ksud", "zip", "install", "cleanup"}
			switch fail {
			case "mkdir":
				want = want[:1]
			case "ksud":
				want = []string{"mkdir", "ksud", "cleanup"}
			case "zip":
				want = []string{"mkdir", "ksud", "zip", "cleanup"}
			case "upgrade":
				want = []string{"mkdir", "zip", "install", "cleanup"}
			}
			if (err == nil) != (fail == "" || fail == "upgrade") || !slices.Equal(calls, want) {
				t.Fatal(calls, err)
			}
		})
	}
	if _, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result { return adb.Result{Code: 1, Out: "device offline"} }}); err == nil {
		t.Fatal("adb failure treated as missing")
	}
}

func TestNextPlayBootAndAlias(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 0x500)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x100)
	copy(header[0x300:], "6.12.81-android16-6-test")
	writeTestFile(t, filepath.Join(r.RuntimeSDK(), root.NextSystemImageTarget(), "kernel-ranchu"), string(header))
	original := kernelsu.WindowsX64API37Profile.Files
	t.Cleanup(func() { kernelsu.WindowsX64API37Profile.Files = original })
	files := slices.Clone(original)
	for j := range files {
		files[j].SHA256 = guestpatch.SHA256Hex([]byte("fake"))
		files[j].Size = 4
	}
	kernelsu.WindowsX64API37Profile.Files = files
	_, dir, err := m.nextKernelSU()
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(r.RuntimeSDK(), "emulator", root.NextEngineDir, "kernelsu", "3.3.2", "android16-6.12") {
		t.Fatal(dir)
	}
	for _, file := range files {
		writeTestFile(t, filepath.Join(m.kernelSUDir(), "next", "3.3.2", "android16-6.12", file.Name), "fake")
	}
	if r.NextKernelSUStatus().Installed {
		t.Fatal("accepted the old bundle directory")
	}
	for _, file := range files {
		writeTestFile(t, filepath.Join(dir, file.Name), "fake")
	}
	if !r.NextKernelSUStatus().Installed {
		t.Fatal("bundled KernelSU missing")
	}
	writeTestFile(t, filepath.Join(dir, "ksud"), "oops")
	if r.NextKernelSUStatus().Installed {
		t.Fatal("same-size corruption accepted")
	}
	writeTestFile(t, filepath.Join(dir, "ksud"), "fake")
	orig := buildLinkerELF(t, api37Names...).data
	alias, _, err := lnkfix.Patch(orig)
	if err != nil {
		t.Fatal(err)
	}
	fix := guestpatch.SHA256Hex(alias)
	f := linkerBootFake{orig: orig, fix: fix}
	version := ""
	mounted := false
	shellMounted := false
	installs := 0
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			if version == "" {
				return 127
			}
			fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=%s\n%s  linker64.alias", guestpatch.SHA256Hex(orig), fix, version, fix)
		case strings.Contains(cmd, "MODAVD_MODULE_INSTALLED"):
			installs++
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		case strings.Contains(cmd, "sha256sum /proc/$1/root"):
			if mounted {
				fmt.Fprintln(out, fix)
			} else {
				fmt.Fprintln(out, guestpatch.SHA256Hex(orig))
			}
		case shellMounted && strings.HasSuffix(cmd, linkerStateScript):
			fmt.Fprintln(out, "orig="+fix)
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	run := func(restart bool, count int) {
		t.Helper()
		got, err := m.ensureNextKernelSU(t.Context(), in, setupLaunched, &progressor{}, guestPatchOptions(instsettings.Defaults()))
		if err != nil || got.restart != restart || installs != count {
			t.Fatal(got, err, installs, f.cmds)
		}
	}
	fakeNextQemu(t)
	var steps []string
	prog := &progressor{fn: func(ev Progress) { steps = append(steps, ev.Step) }}
	ab, err := m.afterBoot(t.Context(), in, instsettings.Defaults(), setupLaunched, "", time.Time{}, "", "", prog)
	if err != nil || !ab.nextRestart || m.initialized(i) || installs != 1 || !slices.Equal(steps, []string{"ksu-install"}) || f.count("svc bluetooth disable") != 0 {
		t.Fatal(ab, err, steps, f.cmds)
	}
	if f.count(nextDiscardProbe) != 0 || f.count("sm idle-maint run") != 0 {
		t.Fatalf("trim attempted before KernelSU restart: %q", f.cmds)
	}
	version = fmt.Sprint(nextModuleVersion)
	mounted = true
	shellMounted = true
	run(false, 1)
	if m.EnsureLinkerAlias(t.Context(), in) != linkerAliasMounted || f.count("nsenter") != 0 {
		t.Fatal(f.cmds)
	}
	version = "old"
	mounted = false
	run(false, 2)
	if m.EnsureLinkerAlias(t.Context(), in) != linkerAliasMounted || f.count(" mount -o bind ") != 1 {
		t.Fatal(f.cmds)
	}
	// A new system image changes the original even though the old module
	// is still installed. Its script skips the bind, exposing the new ELF.
	shellMounted = false
	version = fmt.Sprint(nextModuleVersion)
	f.orig = buildLinkerELF(t, append(slices.Clone(api37Names), "another_symbol")...).data
	run(false, 3)
	rec, ok := readLinkerAliasRecord(filepath.Join(in.Dir, linkerAliasRecordName))
	if !ok || rec.OrigSHA256 != guestpatch.SHA256Hex(f.orig) || rec.FixSHA256 == fix {
		t.Fatal(rec)
	}
}

// This fake SDK has no eligible libraries. The live module already
// matches that fallback, but a pending translator must still be removed.
func TestNextLibraryPendingAdopt(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	f := &nextBootFake{}
	installs := 0
	oldLive, pendingNDK := true, true
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			orig, fix := guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData))
			if oldLive {
				fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=1\n%s  linker64.alias\n", orig, fix, fix)
			} else {
				fakeModuleProbe(out, orig, fix)
			}
			fmt.Fprintln(out, nextPendingMarker)
			fmt.Fprintf(out, "original=%s\nalias=%s\nversionCode=%d\n%s  linker64.alias\n", orig, fix, nextModuleVersion, fix)
			if pendingNDK {
				fmt.Fprintln(out, guestpatch.SHA256Hex([]byte("old"))+"  libndk_translation.so")
			}
		case strings.Contains(cmd, "ksud module install"):
			installs++
			pendingNDK = false
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	adopt := func() (nextModuleBoot, error) {
		return m.ensureNextKernelSU(t.Context(), in, setupAdopted, &progressor{}, guestpatch.Options{NDKTable: false})
	}
	// Even a healthy old module cannot stand in for a pending change
	// that would contradict the setting on the next boot.
	f.fail = []string{"/modavd.zip"}
	if _, err := adopt(); err == nil || f.count("/modavd.zip") != 1 || installs != 0 {
		t.Fatalf("ignored stale pending selection: %v, %v", err, f.cmds)
	}
	f.fail = nil
	oldLive = false
	for range 2 {
		got, err := adopt()
		if err != nil || got.restart || installs != 1 {
			t.Fatalf("adopt: %+v, %v, installs=%d", got, err, installs)
		}
	}
}

func markNextBalloonSupported(t *testing.T, m *Manager) {
	t.Helper()
	dir := m.Root.EngineEmulatorDir()
	marker, status := root.ReadEngineMarker(dir)
	if status != root.EngineMarkerOK {
		t.Fatal(status)
	}
	const qemu = "MZ modavd:win32-balloon-report-v1"
	writeTestFile(t, filepath.Join(dir, root.NextEngineQemuRel), qemu)
	marker.SHA256[root.NextEngineQemuRel] = guestpatch.SHA256Hex([]byte(qemu))
	data, err := json.Marshal(marker)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, root.EngineMarkerFile), string(data))
	if !m.Root.NextBalloonSupported() {
		t.Fatal("balloon fixture not recognized")
	}
}

// The same instance may switch engine packages. Check the binary, not a
// version threshold, and keep alias repair independent of balloon support.
func TestNextModuleBalloonUpgrade(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	in := nextBootInstance(t, m, CreateRequest{})
	if m.Root.NextBalloonSupported() {
		t.Fatal("expected an old engine")
	}
	f := &nextBootFake{}
	orig, fix := guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData))
	version, actual := "1", fix
	installs := 0
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			fmt.Fprintf(out, "installed\noriginal=%s\nalias=%s\nversionCode=%s\n%s  linker64.alias\n", orig, fix, version, actual)
		case strings.Contains(cmd, "ksud module install"):
			installs++
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	check := func(v, digest string, want int) {
		t.Helper()
		version, actual = v, digest
		got, err := m.ensureNextKernelSU(t.Context(), in, setupLaunched, &progressor{}, guestpatch.Options{})
		if err != nil || got.restart || installs != want || f.count("/modavd.zip") != want {
			t.Fatalf("v%s: %+v, %v, installs=%d, %v", v, got, err, installs, f.cmds)
		}
	}
	check("1", fix, 0)
	check("6", fix, 0)
	check("1", orig, 1)
	markNextBalloonSupported(t, m)
	check("1", fix, 2)
	check("6", fix, 3)
	check("7", fix, 3)
}

func TestNextPlayOff(t *testing.T) {
	fakeNextQemu(t)
	r, _ := portPlanRoot(t)
	var skips int
	m := New(r, logx.New(func(_ logx.Level, msg string) {
		if strings.Contains(msg, "没带 root 底座") {
			skips++
		}
	}))
	fastDebloatWait(t)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	f := nextBootFake{}
	m.ADB.Exec = f.exec
	writeNextLauncherAPK(t, m)
	writeRegionalReceipts(t, m, i)
	s := instsettings.Defaults()
	s.NextKernelSU = "off"
	for j := 0; j < 2; j++ {
		got, err := m.afterBoot(t.Context(), in, s, setupLaunched, "", time.Time{}, "", "", &progressor{})
		if err != nil || got.nextRestart || got.FirstBoot != (j == 0) {
			t.Fatal(got, err, f.cmds)
		}
	}
	if skips != 2 || f.count("su 0") != 0 || f.count("ksud") != 0 || f.count("svc bluetooth disable") != 1 {
		t.Fatal(skips, f.cmds)
	}
}

func TestNextLegacyRefusesStart(t *testing.T) {
	m, _ := opsTestManager(t)
	i := legacyNextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{`system-images\android-37.0\google_apis\x86_64\`, "system-images/android-37.0/google_apis/x86_64/", "C:/sdk/system-images/Android-37.0/Google_APIs/x86_64"} {
		in.Config.Set("image.sysdir.1", dir)
		if !in.LegacyNext() || in.NextPlay() || errs.CodeOf(requireBootableEngine(in)) != errs.Unsupported {
			t.Fatal(dir)
		}
	}
	in.Engine = engine.Classic
	in.Config.Set("image.sysdir.1", avd.SystemImageSysdir)
	if in.LegacyNext() || in.NextPlay() || requireBootableEngine(in) != nil {
		t.Fatal("classic affected")
	}
	in.Engine = engine.Next
	if in.LegacyNext() {
		t.Fatal("wrong API")
	}
	m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int { t.Fatal("adb reached"); return 1 }
	_, err = m.Start(t.Context(), i, StartOptions{})
	if errs.CodeOf(err) != errs.Unsupported || !strings.Contains(err.Error(), "0.51") || !strings.Contains(errs.As(err).Advice, "614") {
		t.Fatal(err)
	}
	if _, err = m.Delete(t.Context(), i); err != nil {
		t.Fatal(err)
	}
}

func TestNextMissingBundle(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 0x500)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x100)
	copy(header[0x300:], "6.12.81-android16-6-test")
	dir := filepath.Join(m.Root.RuntimeSDK(), root.NextSystemImageTarget())
	writeTestFile(t, filepath.Join(dir, "kernel-ranchu"), string(header))
	writeTestFile(t, filepath.Join(dir, "ramdisk.img"), "fake")
	for _, bad := range []bool{false, true} {
		if bad {
			writeTestFile(t, filepath.Join(kernelsu.WindowsX64API37Profile.NextDir(m.Root.EngineEmulatorDir()), "ksuinit"), "bad")
		}
		_, err := m.launchPlanFor(t.Context(), in, instsettings.Defaults(), 6144, false)
		if errs.CodeOf(err) != errs.NotReady || !strings.Contains(errs.As(err).Advice, `sdk\emulator\engine-next\kernelsu`) || strings.Contains(errs.As(err).Advice, "fetch") {
			t.Fatal(err)
		}
	}
}
