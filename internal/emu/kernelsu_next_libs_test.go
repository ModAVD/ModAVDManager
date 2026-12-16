package emu

import (
	"archive/zip"
	"bytes"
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

func checkNextLibraryArchive(t *testing.T, libs []nextLibrary) {
	t.Helper()
	alias := []byte("alias")
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex(alias)}
	b, err := nextModuleZip(rec, alias, libs)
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
	if !strings.Contains(script, nextCPUInfo+nextBindLibrary) {
		t.Fatal("library setup must follow the existing independent boot steps")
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
	s := nextModuleState{libraries: map[string]string{off[0].Source.Name: off[0].FixSHA256}}
	if !s.hasLibraries(off) || s.hasLibraries(on) {
		t.Fatal("enabling the patch must refresh the module")
	}
	s.libraries[on[1].Source.Name] = on[1].FixSHA256
	if s.hasLibraries(off) || !s.hasLibraries(on) {
		t.Fatal("disabling the patch must remove its bind on the next boot")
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
	checkNextLibraryArchive(t, libs)
	checkNextLibraryArchive(t, libs[:1])
	checkNextLibraryArchive(t, libs[1:])
	libs[0].data[0] ^= 1
	alias := []byte("alias")
	digest := guestpatch.SHA256Hex(alias)
	if _, err := nextModuleZip(linkerAliasRecord{OrigSHA256: digest, FixSHA256: digest}, alias, libs); err == nil {
		t.Fatal("packed a corrupt library")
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
