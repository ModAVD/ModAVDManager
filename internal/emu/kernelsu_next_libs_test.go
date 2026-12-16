package emu

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/testutil"
)

func checkNextLibraryArchive(t *testing.T, libs []nextLibrary) string {
	t.Helper()
	alias := []byte("alias")
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex(alias)}
	b, err := nextModuleZip(rec, alias, libs, nil)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) != 4+len(libs) {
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
	want += strings.ReplaceAll(nextBalloon, "@ORDER@", fmt.Sprint(balloonReportingOrder))
	if !ok || afterLinker != want || !strings.Contains(afterLinker, "\nload_balloon\n") ||
		strings.Contains(script, "@ORDER@") || strings.Contains(script, nextPrintkWrite) ||
		string(read("boot-completed.sh")) != nextBootCompleted || !strings.Contains(string(read("module.prop")), "versionCode=7\n") {
		t.Fatal("incomplete or reordered module, or printk mixed into post-fs-data")
	}
	state := "installed\n" + string(read("module.prop")) + rec.FixSHA256 + "  linker64.alias\n"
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

func TestNextLibrarySwitch(t *testing.T) {
	settings := instsettings.Defaults()
	on := nextLibraryPlan(guestPatchOptions(settings))
	settings.NDKTablePatch = false
	off := nextLibraryPlan(guestPatchOptions(settings))
	if len(on) != 2 || len(off) != 1 || off[0].GuestPath != "/vendor/lib64/hw/vulkan.ranchu.so" ||
		on[1].GuestPath != "/system/lib64/libndk_translation.so" {
		t.Fatal("the switch must only affect the translator")
	}
	s := nextModuleFiles{libraries: map[string]string{off[0].Source.Name: off[0].FixSHA256}}
	if !s.hasLibraries(off) || s.hasLibraries(on) {
		t.Fatal("enabling the patch must refresh the module")
	}
	s.libraries[on[1].Source.Name] = on[1].FixSHA256
	if s.hasLibraries(off) || !s.hasLibraries(on) {
		t.Fatal("disabling the patch must remove its bind on the next boot")
	}
}

// ksud may have already changed the live module.prop when the live files
// still reflect the last boot. A second adoption must consider the update
// directory, not just the active files or the version.
func TestNextLibraryPendingSwitch(t *testing.T) {
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex([]byte("alias"))}
	off := nextLibraryPlan(guestpatch.Options{})
	on := nextLibraryPlan(guestpatch.Options{NDKTable: true})
	files := func(libs []nextLibrary) string {
		var b strings.Builder
		fmt.Fprintf(&b, "versionCode=%d\noriginal=%s\nalias=%s\n%s  linker64.alias\n", nextModuleVersion, rec.OrigSHA256, rec.FixSHA256, rec.FixSHA256)
		for _, lib := range libs {
			fmt.Fprintf(&b, "%s  %s\n", lib.FixSHA256, lib.Source.Name)
		}
		return b.String()
	}
	live, pending := files(off), ""
	check := func(step string, desired []nextLibrary, wantWrite bool) {
		t.Helper()
		probe := "installed\nprintk=3\n" + live
		if pending != "" {
			probe += nextPendingMarker + "\nprintk=7\n" + strings.ReplaceAll(pending, "  ", " *")
		}
		state, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result { return adb.Result{Out: probe} }})
		if err != nil || !state.consoleQuiet || !state.hasLibraries(off) {
			t.Fatalf("%s: lost live module state: %+v, %v", step, state, err)
		}
		if write := !state.nextBootMatches(rec, desired, nil, func() bool { return true }); write != wantWrite {
			t.Fatalf("%s: got write=%t, want %t", step, write, wantWrite)
		}
		if wantWrite {
			pending = files(desired)
		}
	}
	check("initial", off, false)
	check("enable", on, true)
	check("adopt with same setting", on, false)
	check("disable before reboot", off, true)
	check("adopt after withdrawing update", off, false)
	live, pending = pending, ""
	check("cold boot", off, false)
	pending = strings.Replace(files(off), rec.FixSHA256+"  linker64.alias", "stale  linker64.alias", 1)
	check("repair corrupt pending alias", off, true)
	pending = "versionCode=1\n"
	check("repair incomplete pending update", off, true)
	live = strings.Replace(live, rec.FixSHA256+"  linker64.alias", "stale  linker64.alias", 1)
	check("repair corrupt live alias even with matching update", off, true)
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
	// macOS has shasum even when GNU coreutils is not on PATH.
	if _, err := exec.LookPath("sha256sum"); err != nil {
		if _, err := exec.LookPath("shasum"); err != nil {
			t.Skip("no SHA-256 tool")
		}
		probe = "sha256sum() { shasum -a 256 \"$@\"; }\n" + probe
	}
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
	libs := nextLibraryPlan(guestpatch.Options{NDKTable: true})
	if nextModuleVersion < 6 || len(libs) != 2 {
		t.Fatal("module must upgrade")
	}
	for i := range libs {
		lib := &libs[i]
		lib.data = []byte("synthetic " + lib.Source.Name)
		lib.Source.Size = int64(len(lib.data))
		lib.FixSHA256 = guestpatch.SHA256Hex(lib.data)
	}
	script := checkNextLibraryArchive(t, libs)
	t.Run("independent sections", func(t *testing.T) { checkNextBootFailures(t, script) })
	checkNextLibraryArchive(t, libs[:1])
	checkNextLibraryArchive(t, libs[1:])
	libs[0].data[0] ^= 1
	alias := []byte("alias")
	digest := guestpatch.SHA256Hex(alias)
	if _, err := nextModuleZip(linkerAliasRecord{OrigSHA256: digest, FixSHA256: digest}, alias, libs, nil); err == nil {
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
		"proc/self/mountinfo":                   "unused\n",
		"sys/bus/virtio/devices/virtio0/device": "0x0005\n",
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
		"/vendor/", "./vendor/", "/sys/", "./sys/", " > /dev/kmsg", " >> kmsg",
	).Replace(script)
	const fake = `insmod() { return 1; }
sha256sum() { echo unknown; }
mount() { exit 88; }
chown() { exit 89; }
`
	cmd := exec.Command(sh, "-c", fake+script, "./post-fs-data.sh")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("post-fs-data: %v: %s", err, out)
	}
	log, err := os.ReadFile(filepath.Join(dir, "kmsg"))
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range []string{"linker64 alias missing", "cpuinfo image changed",
		"vulkan.ranchu.so skipped", "libndk_translation.so skipped", "virtio_balloon insmod failed"} {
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
	libs := nextLibraryPlan(guestpatch.Options{NDKTable: true})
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
