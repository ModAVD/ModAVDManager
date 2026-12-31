package ksu

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

const playTestBoot = "0a1b2c3d-0000-4000-8000-000000000001"

func playTestComponent(t *testing.T) (*root.Root, string, *PlayDigitalis) {
	t.Helper()
	r := &root.Root{Dir: t.TempDir()}
	dir := PlayDigitalisDir(r.EngineEmulatorDir())
	write := func(name, value string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := ""
	for _, name := range []string{digitalisLibrary, digitalisRunner, "system/lib64/arm64/libc.so",
		"system/bin/arm64/linker64", "system/etc/ld.config.arm64.txt"} {
		write(name, "new "+name)
		manifest += fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte("new "+name)), name)
	}
	write("SHA256SUMS", manifest)
	d, err := LoadPlayDigitalis(r)
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "custom" || d.Digest != guestpatch.SHA256Hex([]byte(manifest)) {
		t.Fatal(d.Version, d.Digest)
	}
	return r, dir, d
}

func TestLoadPlayDigitalis(t *testing.T) {
	empty := &root.Root{Dir: t.TempDir()}
	if _, err := LoadPlayDigitalis(empty); !errors.Is(err, ErrNoDigitalis) {
		t.Fatal("a package without the component must be told apart from a broken one:", err)
	}
	if err := os.MkdirAll(empty.EngineEmulatorDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PlayDigitalisDir(empty.EngineEmulatorDir()), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlayDigitalis(empty); err == nil || errors.Is(err, ErrNoDigitalis) {
		t.Fatal(err)
	}
	r, dir, _ := playTestComponent(t)
	path := filepath.Join(dir, digitalisRunner)
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlayDigitalis(r); err == nil || errors.Is(err, ErrNoDigitalis) {
		t.Fatal("accepted a changed file:", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlayDigitalis(r); err == nil || errors.Is(err, ErrNoDigitalis) {
		t.Fatal("a missing file is a broken component:", err)
	}
}

func TestPlayDigitalisPackageVersion(t *testing.T) {
	r, dir, original := playTestComponent(t)
	const metadata = `{"components":{"digitalis":{"version":"2.3.4","files":{"sdk/emulator/engine-next/digitalis/SHA256SUMS":{"size":1,"sha256":"%s"}}}}}`
	for _, tc := range []struct{ name, data, want string }{
		{"missing", "", "custom"},
		{"invalid", "{", "custom"},
		{"absent", `{"components":{}}`, "custom"},
		{"different", fmt.Sprintf(metadata, strings.Repeat("0", 64)), "custom"},
		{"matching", fmt.Sprintf(metadata, original.Digest), "2.3.4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.data != "" {
				if err := os.WriteFile(r.ManifestPath(), []byte(tc.data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			d, err := LoadPlayDigitalis(r)
			if err != nil {
				t.Fatal(err)
			}
			if d.Version != tc.want || d.Digest != original.Digest {
				t.Fatalf("version %q digest %s", d.Version, d.Digest)
			}
		})
	}
	// Replace just the component, leaving the package manifest unchanged.
	var sums string
	for _, name := range []string{digitalisLibrary, digitalisRunner} {
		data := []byte("replacement " + name)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		sums += guestpatch.SHA256Hex(data) + "  " + name + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := LoadPlayDigitalis(r)
	if err != nil {
		t.Fatal(err)
	}
	if d.Digest == original.Digest || d.Digest != guestpatch.SHA256Hex([]byte(sums)) || d.Version != "custom" {
		t.Fatal(d.Digest, d.Version)
	}
}

func TestPlayDigitalisModule(t *testing.T) {
	_, _, d := playTestComponent(t)
	data, err := d.archive()
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	sums := map[string]string{}
	var post string
	for _, f := range z.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(in)
		in.Close()
		if err != nil {
			t.Fatal(err)
		}
		sums[f.Name] = guestpatch.SHA256Hex(b)
		if f.Name == "post-fs-data.sh" {
			post = string(b)
		}
	}
	for name, sum := range d.sums() {
		if sums[name] != sum {
			t.Errorf("%s: the probe expects other bytes than the module has", name)
		}
	}
	if len(z.File) != 9 || sums["payload/"+digitalisLibrary] != d.library {
		t.Fatal("unexpected module contents:", sums)
	}
	if strings.Contains(strings.NewReplacer(`"$@"`, "", "[!A-Za-z0-9_@.+/-]", "").Replace(post), "@") {
		t.Fatal("unreplaced placeholder")
	}
	if strings.Contains(post, "\r") || !strings.Contains(post, contract.NextDigitalisBootArg+"$digest") || !strings.Contains(post, "digest="+d.Digest) {
		t.Fatal("wrong boot selection")
	}
	// A view over the whole directory once took netd down with it.
	for _, bad := range []string{"overlay /system/bin ", "overlay /system/bin\n", "/system/bin:"} {
		if strings.Contains(post, bad) {
			t.Fatalf("mounts over all of /system/bin: %q", bad)
		}
	}
	if strings.Count(d.probe(), "'") != 2 {
		t.Fatal("broken probe quoting")
	}
}

func playTestProbe(d *PlayDigitalis, edit func(string) string) string {
	var b strings.Builder
	b.WriteString("installed\ndir=" + playDigitalisLive + "\n")
	for name, sum := range d.sums() {
		b.WriteString(sum + "  " + name + "\n")
	}
	b.WriteString("zygote\nrequested\nboot=" + playTestBoot + "\nentry=" + playDigitalisEntry + "\nresult=" + playTestBoot + " selected\n")
	b.WriteString("mapped=digitalis\n" + d.library + "  " + digitalisLibrary + "\n" + d.runner + "  ." + stockRunner + "\nend\n")
	return edit(b.String())
}

func TestPlayDigitalisProbe(t *testing.T) {
	_, _, d := playTestComponent(t)
	swap := func(old, new string) func(string) string {
		return func(s string) string {
			if !strings.Contains(s, old) {
				t.Fatalf("fixture lacks %q", old)
			}
			return strings.Replace(s, old, new, 1)
		}
	}
	same := func(s string) string { return s }
	for _, tc := range []struct {
		name string
		edit func(string) string
		code int
		ok   bool
		want PlayDigitalisState
	}{
		{"active", same, 0, true, PlayDigitalisState{Root: true, Current: true, Requested: true, Entry: playDigitalisEntry, Result: "selected", Active: true}},
		{"no root yet", same, 127, true, PlayDigitalisState{}},
		{"no ksud", func(string) string { return "missing\n" }, 0, true, PlayDigitalisState{}},
		{"adb failed", same, 1, false, PlayDigitalisState{}},
		{"cut short", swap("end\n", ""), 0, false, PlayDigitalisState{}},
		{"wrong library", swap(d.library+"  "+digitalisLibrary, "00  "+digitalisLibrary), 0, true,
			PlayDigitalisState{Root: true, Current: true, Requested: true, Entry: playDigitalisEntry, Result: "selected"}},
		{"both mapped", swap("mapped=digitalis\n", "mapped=digitalis\nmapped=google\n"), 0, true,
			PlayDigitalisState{Root: true, Current: true, Requested: true, Entry: playDigitalisEntry, Result: "selected"}},
		{"result of an earlier boot", swap("result="+playTestBoot, "result=other"), 0, true,
			PlayDigitalisState{Root: true, Current: true, Requested: true, Entry: playDigitalisEntry, Active: true}},
		{"other component", swap(d.Digest+"  payload/SHA256SUMS", "00  payload/SHA256SUMS"), 0, true,
			PlayDigitalisState{Root: true, Requested: true, Entry: playDigitalisEntry, Result: "selected", Active: true}},
		{"disabled, unfinished", func(s string) string {
			s = swap("dir="+playDigitalisLive+"\n", "dir="+playDigitalisLive+"\ndisabled\n")(s)
			return swap("result=", "starting\nresult=")(s)
		}, 0, true, PlayDigitalisState{Root: true, Disabled: true, Current: true, Requested: true, Starting: true,
			Entry: playDigitalisEntry, Result: "selected", Active: true}},
		{"queued", swap("dir="+playDigitalisLive, "dir="+playDigitalisPending), 0, true,
			PlayDigitalisState{Root: true, Staged: true, Requested: true, Entry: playDigitalisEntry, Result: "selected", Active: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := GuestIO{Shell: func(cmd string, _ time.Duration) adb.Result {
				if cmd != d.probe() {
					t.Fatal("unexpected command:", cmd)
				}
				return adb.Result{Code: tc.code, Out: playTestProbe(d, tc.edit)}
			}}
			if tc.want.Root {
				tc.want.Boot = playTestBoot
			}
			got, err := d.Probe(g, nil)
			if (err == nil) != tc.ok || tc.ok && got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// The real hook with every Android path moved into a temporary directory and
// mount, property and label tools replaced: which boots mount, in what order,
// and that a failure at each step puts Google back.
func TestPlayDigitalisHook(t *testing.T) {
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("no sha256sum")
	}
	_, _, d := playTestComponent(t)
	var post string
	for _, f := range d.moduleFiles() {
		if f.Name == "post-fs-data.sh" {
			post = string(f.Data)
		}
	}
	sum := func(s string) string { return guestpatch.SHA256Hex([]byte(s)) }
	exe := "enabled\ninterpreter ./" + strings.TrimPrefix(stockRunner, "/") + "\nflags: P\noffset 0\nmagic 7f454c460201010000000000000000000200b7\n"
	dyn := strings.Replace(exe, "0200b7", "0300b7", 1)
	const mock = `
MODDIR=mod
fixture_prop() {
  case "$1" in
    ro.boot.modavd.bridge.games) [ "$scenario" != bridge ] || echo a.b ;;
    ro.build.version.sdk) [ "$scenario" != image ] && echo 37 || echo 38 ;;
    ro.system.build.id) echo CE2A.260420.051.A2 ;;
    ro.dalvik.vm.isa.arm64) echo x86_64 ;;
    ro.enable.native.bridge.exec) echo 1 ;;
    ro.dalvik.vm.native.bridge) cat entry ;;
  esac
}
getprop() { fixture_prop "$@"; }
fixture_reset() {
  [ "$1" = -n ] && [ "$2" = ro.dalvik.vm.native.bridge ] || return 1
  echo "entry $3" >> events
  echo "$3" > entry
  [ "$scenario" != entry ] || [ "$3" != libberberis_arm64.so ]
}
fixture_label() {
  shift
  for l; do
    case "$scenario $l" in
      "otherlabel "*/arm64/libc.so) echo "u:object_r:vendor_file:s0 $l" ;;
      "nolabel "*/arm64/libc.so) ;;
      *) echo "u:object_r:system_lib_file:s0 $l" ;;
    esac
  done
}
chcon() { [ "$scenario" != label ]; }
chown() { :; }
fsync() { echo "sync $(ls -A mod | grep -c starting)" >> events; }
mktemp() { mkdir ./stage && echo ./stage; }
mount() {
  for last; do :; done
  echo "mount $last" >> events
  case "$*" in
    *overlay*) case "$scenario $last" in "lib64 ./system/lib64"|"arm64 ./system/bin/arm64") return 1 ;; esac
      src=$(echo "$*" | sed "s/.*lowerdir=\([^:]*\):.*/\1/")
      cp -r "$last" "saved.$(basename "$last")"; cp -r "$src"/. "$last"
      echo "1 1 0:1 / $last ro,nosuid - overlay overlay ro,lowerdir=$src:$last" >> mounts ;;
    *remount,bind*) ;;
    *bind*) [ "$scenario" != runner ] || return 1
      cp "$last" saved.runner; cat ./stage/runner > "$last"
      echo "1 1 0:1 /runner $last ro,nosuid - tmpfs modavd-digitalis ro" >> mounts ;;
  esac
}
umount() {
  echo "umount $1" >> events
  grep -v " $1 " mounts > left; cat left > mounts
  case "$1" in
    ./stage) rm -rf ./stage/* ;;
    */lib64|*/arm64) rm -rf "$1"; mv "saved.$(basename "$1")" "$1" ;;
    *) cat saved.runner > "$1" ;;
  esac
}
`
	for _, tc := range []struct {
		scenario, result string
		events           []string // in this order
		selected, marker bool
	}{
		{"off", "", nil, false, false},
		{"ok", "selected", []string{"sync 1", "mount ./system/lib64", "mount ./system/bin/arm64", "mount ." + stockRunner, "entry libberberis_arm64.so"}, true, true},
		{"unfinished", "interrupted", nil, false, true},
		{"bridge", "conflict execution-bridge", nil, false, false},
		{"upgrade", "selected", []string{"mount ./system/lib64", "entry libberberis_arm64.so"}, true, true},
		{"foreign", "conflict mount ./system/lib64", nil, false, false},
		{"image", "unsupported image", nil, false, false},
		{"stock", "unsupported stock-files", nil, false, false},
		{"label", "failed label", []string{"umount ./stage"}, false, false},
		{"otherlabel", "failed label", []string{"umount ./stage"}, false, false},
		{"nolabel", "failed label", []string{"umount ./stage"}, false, false},
		{"name", "failed payload", []string{"umount ./stage"}, false, false},
		{"payload", "failed payload", []string{"umount ./stage"}, false, false},
		{"lib64", "failed mount-lib64", []string{"umount ./stage"}, false, false},
		{"arm64", "failed mount-arm64", []string{"umount ./system/lib64", "umount ./stage"}, false, false},
		{"runner", "failed mount-runner", []string{"umount ./system/bin/arm64", "umount ./system/lib64", "umount ./stage"}, false, false},
		{"entry", "failed entry", []string{"entry libberberis_arm64.so", "entry libndk_translation.so", "umount ." + stockRunner, "umount ./stage"}, false, false},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, value string, mode os.FileMode) {
				t.Helper()
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(value), mode); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range d.files {
				write("mod/"+f.Name, string(f.Data), 0o644)
			}
			write("system/lib64/libndk_translation.so", "stock lib", 0o644)
			write("system/lib64/arm64/libc.so", "stock libc", 0o644)
			write("system/bin/arm64/linker64", "stock linker", 0o755)
			write(stockRunner, "stock runner", 0o755)
			write("rules/arm64_exe", exe, 0o644)
			write("rules/arm64_dyn", dyn, 0o644)
			write("fmt/status", "enabled\n", 0o644)
			write("fmt/register", "", 0o644)
			write("fmt/arm64_exe", exe, 0o644)
			write("fmt/arm64_dyn", dyn, 0o644)
			write("resetprop", "#!/bin/sh\nexit 90\n", 0o755)
			write("entry", "libndk_translation.so\n", 0o644)
			write("boot", playTestBoot+"\n", 0o644)
			write("events", "", 0o644)
			write("mounts", "1 1 0:1 / / ro - ext4 root ro\n", 0o644)
			cmdline, digest := "quiet "+contract.NextDigitalisBootArg+d.Digest+" x=y\n", d.Digest
			switch tc.scenario {
			case "off":
				cmdline = "quiet " + contract.NextDigitalisBootArg + strings.Repeat("0", 64) + "\n"
			case "unfinished":
				write("mod/"+playDigitalisStarting+"/x", "", 0o644)
			case "upgrade":
				cmdline = contract.NextDigitalisBootArg + strings.Repeat("0", 64) + " " + cmdline
			case "foreign":
				write("mounts", "1 1 0:1 / ./system/lib64/other.so ro - ext4 root ro\n", 0o644)
			case "stock":
				write(stockRunner, "another runner", 0o755)
			case "payload":
				write("mod/payload/"+digitalisLibrary, "damaged", 0o644)
			case "name":
				for _, f := range d.files {
					if f.Name == "payload/SHA256SUMS" {
						sums := string(f.Data) + strings.Repeat("0", 64) + "  system/lib64/two words.so\n"
						write("mod/"+f.Name, sums, 0o644)
						digest = sum(sums)
					}
				}
			}
			write("cmdline", strings.ReplaceAll(cmdline, d.Digest, digest), 0o644)
			script := strings.NewReplacer(
				"MODDIR=${0%/*}", "", "/proc/cmdline", "cmdline", "/proc/sys/kernel/random/boot_id", "boot", "/dev/kmsg", "messages",
				NextModuleDir+"/", "modavd/", "/data/adb/ksu/bin/resetprop", "./resetprop", `"$rp" -n`, "fixture_reset -n",
				"/system/bin/ls -Zd", "fixture_label -Zd", "/system/etc/binfmt_misc", "./rules", "/proc/sys/fs/binfmt_misc", "./fmt",
				"/proc/self/mountinfo", "mounts", "/proc/1/mountinfo", "mounts", "/proc/1/root", "./",
				`"/$name"`, `"./$name"`, "ref=/$name", "ref=./$name", `"/system/${pair`, `"./system/${pair`,
				"/system/lib64", "./system/lib64", "/system/bin", "./system/bin", "/dev/.modavd", "./.modavd",
				"addd8524d98d8d2c8844a7881b05033616f3e03098bb9eb9c9c62a699e6ddd0e", sum("stock lib"),
				"f545b08f7d7ce29597f602c427dccc006a5a86e703aa8a24188253189a6f3568", sum("stock runner"),
				"8b200e96e4f2fbf8f081ce363864f8eb8f882517b206c9e33bb6803c5fb69a4a", sum(exe),
				"7279f4427ca4626f6fd6a8535827d94868b2882ec9963078e1b1a7a8eb20f0ca", sum(dyn),
			).Replace(strings.ReplaceAll(post, d.Digest, digest))
			for _, guest := range []string{"\"/system", " /system", "/data/", "/proc/"} {
				if strings.Contains(strings.ReplaceAll(script, "/dev/null", ""), guest) {
					t.Fatalf("unmapped guest path %q", guest)
				}
			}
			cmd := exec.Command(sh, "-s")
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader("scenario=" + tc.scenario + "\n" + mock + script)
			out, _ := cmd.CombinedOutput()
			read := func(name string) string {
				b, _ := os.ReadFile(filepath.Join(dir, name))
				return strings.TrimSpace(string(b))
			}
			want := ""
			if tc.result != "" {
				want = playTestBoot + " " + tc.result
			}
			if got := read("mod/" + playDigitalisResult); got != want {
				t.Fatalf("result %q, want %q\n%s\n%s", got, want, read("events"), out)
			}
			events := strings.Split(read("events"), "\n")
			at := -1
			for _, e := range tc.events {
				k := slices.Index(events[at+1:], e)
				if k < 0 {
					t.Fatalf("missing or misplaced %q in %q\n%s", e, events, out)
				}
				at += k + 1
			}
			if tc.events == nil && read("events") != "" {
				t.Fatalf("touched the guest: %q", events)
			}
			entry, lib, runner := "libndk_translation.so", "stock libc", "stock runner"
			if tc.selected {
				entry, lib, runner = playDigitalisEntry, "new system/lib64/arm64/libc.so", "new "+digitalisRunner
			}
			if tc.scenario == "stock" {
				runner = "another runner"
			}
			if read("entry") != entry || read("system/lib64/arm64/libc.so") != lib || read(stockRunner) != runner {
				t.Fatalf("left in the wrong state: %s\n%s", read("entry"), out)
			}
			_, err := os.Stat(filepath.Join(dir, "mod", playDigitalisStarting))
			if (err == nil) != tc.marker {
				t.Fatalf("unfinished-boot marker: %v\n%s", err, out)
			}
		})
	}
}
