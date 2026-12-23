package ksu

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/guestpatch"
)

func TestNextARTLargeObjectsArchive(t *testing.T) {
	alias := []byte("alias")
	rec := LinkerAliasRecord{
		OrigSHA256: guestpatch.SHA256Hex([]byte("stock")),
		FixSHA256:  guestpatch.SHA256Hex(alias),
	}
	data, err := NextModuleZip(rec, alias, nil, ServicePayload{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	post, err := fs.ReadFile(z, "post-fs-data.sh")
	if err != nil {
		t.Fatal(err)
	}
	props, err := fs.ReadFile(z, "module.prop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(props), "versionCode=12\n") || strings.Count(string(post), NextARTLargeObjects) != 1 {
		t.Fatal("ART policy must be included once in current boot hook")
	}
	// Exercise the real generated archive's boot hook. Isolate all device
	// paths, property reads/writes and uname to ordinary fixtures.
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	script := strings.NewReplacer(
		"/apex/", "./apex/", "/system/", "./system/", "/proc/", "./proc/",
		"/sys/", "./sys/", " > /dev/kmsg", " >> kmsg",
		"rp=/data/adb/ksu/bin/resetprop", "rp=mock_resetprop",
		`[ -x "$rp" ]`, `[ "$TEST_RESET_MISSING" != 1 ]`,
	).Replace(string(post))
	const fake = `
uname() { printf '%s\n' "${TEST_ARCH:-x86_64}"; }
getprop() {
  case "$1" in
    ro.boot.qemu) printf '%s\n' "${TEST_QEMU:-1}";;
    ro.kernel.qemu) echo 0;;
    ro.system.build.id) printf '%s\n' "${TEST_BUILD:-CE2A.260420.051.A2}";;
    ro.build.version.sdk) printf '%s\n' "${TEST_SDK:-37}";;
    ro.berberis.version) echo 16.0.0;;
    ro.dalvik.vm.isa.arm64) printf '%s\n' "${TEST_ISA:-x86_64}";;
    ro.enable.native.bridge.exec) echo 1;;
    ro.dalvik.vm.native.bridge) printf '%s\n' "${TEST_BRIDGE:-libndk_translation.so}";;
    init.svc.zygote) printf '%s\n' "${TEST_ZYGOTE:-stopped}";;
    init.svc.zygote_secondary) printf '%s\n' "${TEST_SECONDARY:-stopped}";;
    sys.boot_completed) printf '%s\n' "${TEST_BOOT:-0}";;
    dalvik.vm.extra-opts)
      [ "$TEST_READ_FAIL" != 1 ] || return 1
      if [ "$TEST_CONCURRENT" = 1 ]; then
        if [ -f read-once ]; then printf "%s" "-Xcheck:jni" > props; else : > read-once; fi
      fi
      cat props;;
    *) return 1;;
  esac
}
mock_resetprop() {
  [ "$#" = 3 ] && [ "$1" = -n ] && [ "$2" = dalvik.vm.extra-opts ] || exit 93
  echo write >> writes
  [ "$TEST_WRITE_FAIL" != 1 ] || return 1
  [ "$TEST_VERIFY_FAIL" != 1 ] || return 0
  printf '%s' "$3" > props
}
`
	const option = "-XX:LargeObjectSpace=map"
	for _, tc := range []struct {
		name, input, want, env string
		writes                 bool
	}{
		{"empty", "", option, "", true},
		{"other flags", "-XX:HeapTargetUtilization=0.5 -Xcheck:jni", "-XX:HeapTargetUtilization=0.5 -Xcheck:jni " + option, "", true},
		{"explicit free list", "-XX:LargeObjectSpace=freelist", "-XX:LargeObjectSpace=freelist", "", false},
		{"explicit unknown", "-XX:LargeObjectSpace=custom", "-XX:LargeObjectSpace=custom", "", false},
		{"already map", option, option, "", false},
		{"91 byte boundary", strings.Repeat("x", 90-len(option)), strings.Repeat("x", 90-len(option)) + " " + option, "", true},
		{"92 byte boundary", strings.Repeat("x", 91-len(option)), strings.Repeat("x", 91-len(option)), "", false},
		{"concurrent policy change", "", "-Xcheck:jni", "TEST_CONCURRENT=1", false},
		{"non matching image", "", "", "TEST_BUILD=unknown", false},
		{"non emulator", "", "", "TEST_QEMU=0", false},
		{"old API", "", "", "TEST_SDK=36", false},
		{"native ARM host", "", "", "TEST_ARCH=aarch64", false},
		{"no translation", "", "", "TEST_ISA=arm64", false},
		{"other bridge", "", "", "TEST_BRIDGE=libother.so", false},
		{"zygote running", "", "", "TEST_ZYGOTE=running", false},
		{"secondary running", "", "", "TEST_SECONDARY=running", false},
		{"already booted", "", "", "TEST_BOOT=1", false},
		{"read failure", "", "", "TEST_READ_FAIL=1", false},
		{"missing resetprop", "", "", "TEST_RESET_MISSING=1", false},
		{"write failure", "-Xcheck:jni", "-Xcheck:jni", "TEST_WRITE_FAIL=1", true},
		{"readback mismatch", "-Xcheck:jni", "-Xcheck:jni", "TEST_VERIFY_FAIL=1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "props"), []byte(tc.input), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, "proc"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "proc", "cmdline"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			run := func() {
				if err := os.WriteFile(filepath.Join(dir, "post-fs-data.sh"), []byte(fake+script), 0600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(sh, "./post-fs-data.sh")
				cmd.Dir = dir
				cmd.Env = os.Environ()
				if tc.env != "" {
					cmd.Env = append(cmd.Env, tc.env)
				}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("boot hook: %v: %s", err, out)
				}
			}
			run()
			got, err := os.ReadFile(filepath.Join(dir, "props"))
			if err != nil || string(got) != tc.want {
				t.Fatalf("property got %q, want %q: %v", got, tc.want, err)
			}
			writes, _ := os.ReadFile(filepath.Join(dir, "writes"))
			if (len(writes) != 0) != tc.writes {
				t.Fatalf("unexpected writes %q", writes)
			}
			if tc.writes && tc.env == "" {
				run()
				second, _ := os.ReadFile(filepath.Join(dir, "writes"))
				if !bytes.Equal(second, writes) {
					t.Fatalf("second hook execution wrote again: %q", second)
				}
			}
		})
	}
}
