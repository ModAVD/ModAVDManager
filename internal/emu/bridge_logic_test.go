// 合并自：bridge_backing_test.go、bridge_guest_test.go、bridge_next_lists_test.go、bridge_sh_test.go、kernelsu_next_bridge_test.go、bridge_manifest_test.go

package emu

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"modavd/internal/adb"
	"modavd/internal/avd"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/nextbridge"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ==================== bridge_guest_test.go ====================
// TestBridgeGuestSupported: the bridge is for x86_64 guests only. The decision is a function of config.ini's values as
// avd parsed them; without either key (or without a readable config) it is the x86_64 behaviour of before.
func TestBridgeGuestSupported(t *testing.T) {
	ini := func(kv ...string) *avd.Ini {
		c := avd.NewIni()
		for k := 0; k+1 < len(kv); k += 2 {
			c.Set(kv[k], kv[k+1])
		}
		return c
	}
	cases := []struct {
		name string
		cfg  *avd.Ini
		want bool
	}{
		{"x86_64 (what create writes)", ini("abi.type", "x86_64", "hw.cpu.arch", "x86_64"), true},
		{"abi.type arm64", ini("abi.type", "arm64"), false},
		{"abi.type arm64-v8a", ini("abi.type", "arm64-v8a"), false},
		{"abi.type aarch64", ini("abi.type", "aarch64"), false},
		{"hw.cpu.arch arm64", ini("hw.cpu.arch", "arm64"), false},
		{"hw.cpu.arch arm64-v8a", ini("hw.cpu.arch", "arm64-v8a"), false},
		{"hw.cpu.arch aarch64", ini("hw.cpu.arch", "aarch64"), false},
		{"upper case", ini("abi.type", "ARM64-V8A"), false},
		{"x86_64 abi, arm64 cpu", ini("abi.type", "x86_64", "hw.cpu.arch", "arm64"), false},
		{"arm64 abi, x86_64 cpu", ini("abi.type", "arm64-v8a", "hw.cpu.arch", "x86_64"), false},
		{"32-bit arm is not arm64", ini("abi.type", "armeabi-v7a", "hw.cpu.arch", "arm"), true},
		{"x86", ini("abi.type", "x86", "hw.cpu.arch", "x86"), true},
		{"arch keys missing", ini("hw.cpu.ncore", "4"), true},
		{"arch keys empty", ini("abi.type", "", "hw.cpu.arch", ""), true},
		{"other keys say arm64", ini("image.sysdir.1", "arm64-v8a", "tag.id", "arm64"), true},
		{"empty config (unreadable)", avd.NewIni(), true},
		{"no config", nil, true},
	}
	for _, c := range cases {
		if got := bridgeGuestSupported(c.cfg); got != c.want {
			t.Errorf("%s: bridgeGuestSupported = %v, want %v", c.name, got, c.want)
		}
	}
}

// ==================== bridge_next_lists_test.go ====================
func nextBridgeTestSettings(t *testing.T, guest string, env map[string]string) *instsettings.Settings {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(instsettings.Path(dir), []byte("[guest]\n"+guest), 0600); err != nil {
		t.Fatal(err)
	}
	settings, warnings := instsettings.Load(dir, func(key string) string { return env[key] })
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	return &settings
}

func TestStartBridgeUsesInstanceSnapshot(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(avd.Dir(r, 3), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(avd.IniPath(r, 3), "avd.ini.encoding=UTF-8\n")
	write(avd.ConfigPath(r, 3), "image.sysdir.1=system-images/android-37.0/google_apis_playstore/x86_64/\n")
	const next = `{"instances":{"3":{"engine":"next","bridge":true}}}`
	const classicOff = `{"instances":{"3":{"bridge":false}}}`
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"Next then unreadable", next, "{", false},
		{"Next then classic", next, "{}", false},
		{"unknown engine", `{"instances":{"3":{"engine":"future"}}}`, "{}", false},
		{"unreadable at discovery", "{", "{}", false},
		{"classic opt-out", classicOff, "{}", false},
		{"classic default", "{}", classicOff, root.CurrentPlatform().SDKEngine() == root.ClassicEngineName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(r.MetadataPath(), tc.before)
			inst, err := avd.Get(r, 3)
			if err != nil {
				t.Fatal(err)
			}
			write(r.MetadataPath(), tc.after)
			wanted := startBridgeWanted(inst, StartOptions{})
			if wanted != tc.want {
				t.Fatalf("bridge for %q = %v, want %v", inst.Engine, wanted, tc.want)
			}
			if startBridgeWanted(inst, StartOptions{NoBridge: true}) || startBridgeWanted(inst, StartOptions{watchQemu: &host.Process{}}) {
				t.Fatal("NoBridge or boot watch requested the bridge")
			}
			if tc.before != next {
				return
			}
			if !inst.NextPlay() {
				t.Fatal("expected a Next Play instance")
			}
			// A list that exceeds the boot budget must not reject an ordinary Next start.
			var names []string
			for i := 0; i < 10; i++ {
				names = append(names, fmt.Sprintf("org.p%d", i)+strings.Repeat("x", 100))
			}
			s := nextBridgeTestSettings(t, "", map[string]string{instsettings.NDKDirectChainEnv: strings.Join(names, ",")})
			s.NextKernelSU = "on"
			if _, err := nextBridgeBootArgs(s); errs.CodeOf(err) != errs.InvalidArgument {
				t.Fatalf("expected an over-budget list, got %v", err)
			}
			base := []string{"-ramdisk", "rd.img"}
			p := launchPlan{engine: inst.Engine, args: slices.Clone(base)}
			if err := p.addNextBridgeBootArgs(inst, wanted, s); err != nil || !slices.Equal(p.args, base) {
				t.Fatalf("disabled bridge changed launch: %q, %v", p.args, err)
			}
		})
	}
}

func TestNextBridgeLaunchArgs(t *testing.T) {
	longName := "org." + strings.Repeat("x", 100)
	s := nextBridgeTestSettings(t, "bridge_games = [\"com.first\", \"com.first\", \"com.second\"]\n"+
		"ndk_fast_sigsegv = [\"com.ignored\"]\nndk_direct_chain = [\"org.chain\"]\n",
		map[string]string{instsettings.NDKFastSigsegvEnv: longName})
	play := &avd.Instance{Engine: engine.Next, Name: "mas_3", Config: avd.NewIni()}
	play.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	base, err := hostlaunch.NextArgs(play.Name, 20030, 6144, hostlaunch.ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: "rd.img"})
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		if errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("unexpected Mac ramdisk result: %v, %v", base, err)
		}
		// Continue exercising insertion with a module-capable launcher fixture.
		base, err = []string{"-avd", play.Name, "-ramdisk", "rd.img"}, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"-append-userspace-opt", "androidboot.modavd.bridge.games=com.first,com.second",
		"-append-userspace-opt", "androidboot.modavd.bridge.nosigsegv=" + longName,
		"-append-userspace-opt", "androidboot.modavd.bridge.chain=org.chain",
	}
	for _, tail := range [][]string{nil, {"-qemu", "-device", "balloon"}} {
		p := launchPlan{engine: engine.Next, args: append(slices.Clone(base), tail...)}
		err := p.addNextBridgeBootArgs(play, true, s)
		expected := append(append(slices.Clone(base), want...), tail...)
		if err != nil || !slices.Equal(p.args, expected) {
			t.Fatalf("args = %q, want %q, %v", p.args, expected, err)
		}
	}
}

func TestNextBridgeSkipped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   engine.Kind
		tag    string
		wanted bool
		ksu    string
		args   []string
	}{
		{"disabled", engine.Next, "google_apis_playstore", false, "on", []string{"-ramdisk", "rd.img"}},
		{"stock", engine.Next, "google_apis_playstore", true, "off", []string{"-ramdisk", "rd.img"}},
		{"no ramdisk", engine.Next, "google_apis_playstore", true, "on", []string{"-no-window"}},
		{"QEMU-only ramdisk", engine.Next, "google_apis_playstore", true, "on", []string{"-qemu", "-ramdisk", "rd.img"}},
		{"legacy", engine.Next, "google_apis", true, "on", []string{"-ramdisk", "rd.img"}},
		{"classic", engine.Classic, "google_apis_playstore", true, "on", []string{"-ramdisk", "rd.img"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := &avd.Instance{Engine: tc.kind, Config: avd.NewIni()}
			inst.Config.Set("image.sysdir.1", "system-images/android-37.0/"+tc.tag+"/x86_64/")
			s := instsettings.Defaults()
			s.NextKernelSU = tc.ksu
			p := launchPlan{engine: tc.kind, args: slices.Clone(tc.args)}
			if err := p.addNextBridgeBootArgs(inst, tc.wanted, &s); err != nil || !slices.Equal(p.args, tc.args) {
				t.Fatalf("args = %q, want unchanged %q, %v", p.args, tc.args, err)
			}
		})
	}
}

const b5ID = "01234567-89ab-cdef-0123-456789abcdef"

func b5FullList() string {
	var names []string
	for c := 'A'; c <= 'G'; c++ {
		names = append(names, "p"+string(c)+"."+strings.Repeat("x", 124))
	}
	return strings.Join(append(names, "o."+strings.Repeat("z", 122), "x.y"), ",")
}

func TestB5DisabledAutoDoesNotSend(t *testing.T) {
	// Even a stale caller's marker must not allow a request without opt-in;
	// an explicit override must also block one with a previously opted-in caller.
	if engineCaps(engine.Next).Bridge {
		t.Fatal("Next bridge must remain opt-in work in progress")
	}
	inst := &avd.Instance{Engine: engine.Next, Config: avd.NewIni()}
	inst.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	s := nextBridgeTestSettings(t, "", nil)
	s.NextKernelSU = "on"
	for _, tc := range []struct {
		name string
		opt  StartOptions
	}{
		{"not opted in", StartOptions{bridgeMarker: true}},
		{"explicitly disabled", StartOptions{bridgeMarker: true, nextBridgeWanted: true, NoBridge: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// There is no ADB client: attempting even a probe fails the test.
			(&Manager{}).setupNextBridgeLists(context.Background(), inst, s, setupAdopted, tc.opt, b5ID)
		})
	}
}

// All external guest tools are shell functions. No SDK, device, Android
// property area or real /proc entry is touched, including on Linux.
const b5FakeShell = `
cat() { [ "$1" = /proc/sys/kernel/random/boot_id ] || exit 2; echo "$BOOT"; }
getenforce() { echo "$MODE"; }
sha256sum() {
  case "$1" in
    /system/lib64/libmodavd_bridge.so) echo "$SHIM  $1";;
    /system/lib64/libmodavd_gate_next.so) echo "$GATE  $1";;
    *) return 2;;
  esac
}
getprop() {
  case "$1" in
    -Z) [ "$2" = debug.modavd.bridge.current ] || return 2; echo "$LABEL";;
    sys.boot_completed) echo 1;;
    ro.dalvik.vm.native.bridge) echo "$ENTRY";;
    ro.boot.modavd.bridge.games) echo "$GAMES";;
    ro.boot.modavd.bridge.nosigsegv|ro.boot.modavd.bridge.chain) echo 0;;
    debug.modavd.bridge.*)
      if [ "$1" = "$BAD_READ" ]; then echo wrong; return; fi
      x=
      if [ -f "$1" ]; then IFS= read -r x < "$1"; fi
      echo "$x";;
    *) return 2;;
  esac
}
setprop() {
  case "$1" in
    debug.modavd.bridge.[ab].*|debug.modavd.bridge.current) ;;
    *) return 2;;
  esac
  [ "$1" != "$DENY" ] && [ "${#2}" -le 90 ] || return 1
  printf '%s\n' "$1" >> writes
  printf '%s\n' "$2" > "$1"
  if [ "$1" = "$RACE" ]; then BOOT=changed; fi
}
`

type b5Fixture struct {
	t                                                  *testing.T
	sh, dir, mode, label, entry, shim, deny, bad, race string
}

func newB5Fixture(t *testing.T) *b5Fixture {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	return &b5Fixture{t: t, sh: sh, dir: t.TempDir(), mode: "Enforcing", label: "u:object_r:debug_prop:s0", entry: nextShimName, shim: fixtureNextBridgeProfile().Files[0].SHA256}
}

func (f *b5Fixture) run(script string) adb.Result {
	f.t.Helper()
	cmd := exec.Command(f.sh, "-s")
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), "BOOT="+b5ID, "MODE="+f.mode, "LABEL="+f.label, "ENTRY="+f.entry, "GAMES=0", "SHIM="+f.shim, "GATE="+fixtureNextBridgeProfile().Files[1].SHA256, "DENY="+f.deny, "BAD_READ="+f.bad, "RACE="+f.race)
	cmd.Stdin = strings.NewReader(b5FakeShell + script + "\n")
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		code = 1
	}
	return adb.Result{Code: code, Out: strings.TrimSpace(string(out))}
}

func (f *b5Fixture) read(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func TestB5Publish(t *testing.T) {
	f := newB5Fixture(t)
	const current = nextLivePrefix + ".current"
	const first = "1a00b014009a78c147d280a3026"
	s := nextBridgeTestSettings(t, "bridge_games = [\"org.example\"]\nndk_fast_sigsegv = [\"org.fast\", \"org.example\"]\nndk_direct_chain = [\"org.chain\"]\n", nil)
	if !nextbridge.SyncLists(s, b5ID, f.run, pinnedNextBridgeFiles(fixtureNextBridgeProfile())) || f.read(current) != first {
		t.Fatal("did not publish first bank")
	}
	writes := f.read("writes")
	if !strings.HasSuffix(writes, "\n"+current) || strings.Count(writes, "\n") != 3 {
		t.Fatal("marker not last", writes)
	}
	if !nextbridge.SyncLists(s, b5ID, f.run, pinnedNextBridgeFiles(fixtureNextBridgeProfile())) || f.read("writes") != writes {
		t.Fatal("repeated edit rewrote properties")
	}
	f.bad = nextLivePrefix + ".a.games.0"
	if nextbridge.SyncLists(s, b5ID, f.run, pinnedNextBridgeFiles(fixtureNextBridgeProfile())) || f.read("writes") != writes {
		t.Fatal("corrupt read confirmed")
	}
	f.bad = ""
	full := b5FullList()
	s = nextBridgeTestSettings(t, "", map[string]string{instsettings.BridgeGamesEnv: full, instsettings.NDKFastSigsegvEnv: full, instsettings.NDKDirectChainEnv: full})
	if !nextbridge.SyncLists(s, b5ID, f.run, pinnedNextBridgeFiles(fixtureNextBridgeProfile())) || f.read(current) != "1b400400400fd554501484ae265" {
		t.Fatal("full second bank")
	}
	for _, key := range nextListNames {
		if got := f.read(nextLivePrefix + ".b." + key + ".11"); got != full[990:] {
			t.Fatal("last chunk", got)
		}
	}
	s = nextBridgeTestSettings(t, "", nil)
	// The bridge-enabled adoption publishes only official Arknights.
	if !nextbridge.SyncLists(s, b5ID, f.run, pinnedNextBridgeFiles(fixtureNextBridgeProfile())) || f.read(current) != "1a018001001a059dde987547291" {
		t.Fatal("auto did not publish the official Arknights bank")
	}
	want := [3]string{"com.hypergryph.arknights", "0", "0"}
	for i, key := range nextListNames {
		if got := f.read(nextLivePrefix + ".a." + key + ".0"); got != want[i] {
			t.Errorf("auto %s = %q, want %q", key, got, want[i])
		}
	}
}

func TestB5FailureBeforeCommit(t *testing.T) {
	f := newB5Fixture(t)
	const current = nextLivePrefix + ".current"
	const old = "1a0010010010d865a50ad523f0d"
	if err := os.WriteFile(filepath.Join(f.dir, current), []byte(old+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := nextBridgeTestSettings(t, "bridge_games = [\"org.example\"]\n", nil)
	fail := func() {
		t.Helper()
		if nextbridge.SyncLists(s, b5ID, f.run, pinnedNextBridgeFiles(fixtureNextBridgeProfile())) || f.read(current) != old {
			t.Fatal("unexpected success or earlier bank lost")
		}
	}
	f.mode = "Permissive"
	fail()
	f.mode = "Enforcing"
	f.label = "u:object_r:default_prop:s0"
	fail()
	f.label = "u:object_r:debug_prop:s0"
	f.entry = "libndk_translation.so"
	fail()
	f.entry = nextShimName
	f.shim = "stale"
	fail()
	f.shim = fixtureNextBridgeProfile().Files[0].SHA256
	if _, err := os.Stat(filepath.Join(f.dir, "writes")); !os.IsNotExist(err) {
		t.Fatal("probe failure wrote a property")
	}
	f.deny = nextLivePrefix + ".b.nosigsegv.0"
	fail()
	f.deny = current
	fail()
	f.deny = ""
	f.bad = nextLivePrefix + ".b.games.0"
	fail()
	f.bad = ""
	f.race = nextLivePrefix + ".b.chain.0"
	fail()
	f.race = ""
	if !nextbridge.SyncLists(s, b5ID, f.run, pinnedNextBridgeFiles(fixtureNextBridgeProfile())) {
		t.Fatal("retry after interrupted stage")
	}
}

// The fake shell only reads fixture properties, identity, and hashes; rmdir
// operates on an empty real directory under t.TempDir, never on a guest.
func TestB6InterruptedStartGuard(t *testing.T) {
	f := newB5Fixture(t)
	for _, tc := range []struct {
		name, entry, owner, badPath, want                   string
		clear, badHash, wrongBoot, nonempty, missing, early bool
	}{
		{name: "report fallback without clearing", want: nextBridgeTrialMarked},
		{name: "report unmarked fallback without clearing", missing: true, want: nextBridgeTrialUnmarked},
		{name: "no marker does not establish a fallback before boot completed", missing: true, early: true},
		{name: "no marker does not excuse a mismatched pair", missing: true, badHash: true},
		{name: "no marker does not allow clearing", missing: true, clear: true},
		{name: "explicit install of pinned stock fallback", clear: true, want: nextBridgeTrialCleared},
		{name: "wrong marker owner is not an absent marker", owner: "2000:2000"},
		{name: "bridge active", entry: nextShimName, clear: true},
		{name: "foreign translation entry", entry: "libforeign.so", clear: true},
		{name: "unknown entry", entry: "unknown", clear: true},
		{name: "wrong trial owner", owner: "2000:2000", clear: true},
		{name: "non-canonical module path", badPath: "mod", clear: true},
		{name: "non-canonical trial path", badPath: "mod/.bridge-starting", clear: true},
		{name: "bad module hash", badHash: true, clear: true},
		{name: "stale boot identity", wrongBoot: true, clear: true},
		{name: "nonempty trial", nonempty: true, clear: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			trial := filepath.Join(dir, "mod", ".bridge-starting")
			bridge := filepath.Join(dir, "mod", "bridge")
			if err := os.MkdirAll(bridge, 0700); err != nil {
				t.Fatal(err)
			}
			if !tc.missing {
				if err := os.MkdirAll(trial, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{nextShimName, nextGateName} {
				if err := os.WriteFile(filepath.Join(bridge, name), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.nonempty {
				if err := os.WriteFile(filepath.Join(trial, "unexpected"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			entry, boot, owner := tc.entry, b5ID, tc.owner
			if entry == "" {
				entry = "libndk_translation.so"
			}
			if entry == "unknown" {
				entry = ""
			}
			if owner == "" {
				owner = "0:0"
			}
			if tc.wrongBoot {
				boot = "11111111-1111-1111-1111-111111111111"
			}
			pair := fixtureNextBridgeProfile().Files
			shim := pair[0].SHA256
			if tc.badHash {
				shim = "wrong"
			}
			cmd := exec.Command(f.sh, "-s")
			cmd.Dir = dir
			booted := "1"
			if tc.early {
				booted = "0"
			}
			cmd.Env = append(os.Environ(), "BOOT="+boot, "ENTRY="+entry, "OWNER="+owner,
				"BOOTED="+booted, "BADPATH="+tc.badPath, "SHIM="+shim, "GATE="+pair[1].SHA256)
			const shimShell = `
getprop() {
  case "$1" in
    sys.boot_completed) echo "$BOOTED";;
    ro.boot.modavd.bridge.games) echo 0;;
    ro.dalvik.vm.native.bridge) echo "$ENTRY";;
    *) return 2;;
  esac
}
cat() { [ "$1" = /proc/sys/kernel/random/boot_id ] && echo "$BOOT"; }
getenforce() { echo Enforcing; }
realpath() { if [ "$1" = "$BADPATH" ]; then echo unexpected; else echo "$1"; fi; }
stat() { if [ "$3" = mod/.bridge-starting ]; then echo "$OWNER"; else echo 0:0; fi; }
sha256sum() {
  case "$1" in
    mod/bridge/libmodavd_bridge.so) echo "$SHIM  $1";;
    mod/bridge/libmodavd_gate_next.so) echo "$GATE  $1";;
    *) return 2;;
  esac
}
su() { [ "$1:$2:$3" = 0:sh:-c ] && eval "$4"; }
`
			script, _ := nextbridge.FallbackScript(pinnedNextBridgeFiles(fixtureNextBridgeProfile()), nextModuleDir, nextBridgeDirCheck, b5ID, tc.clear)
			cmd.Stdin = strings.NewReader(shimShell + strings.ReplaceAll(script, nextModuleDir, "mod") + "\n")
			out, runErr := cmd.Output()
			if got := strings.TrimSpace(string(out)); got != tc.want || (runErr == nil) != (tc.want != "") {
				t.Fatalf("receipt = %q, want %q; err %v", got, tc.want, runErr)
			}
			_, err := os.Stat(trial)
			if tc.missing || tc.clear && tc.want != "" {
				if !os.IsNotExist(err) {
					t.Fatalf("unexpected trial after explicit cleanup or absence: %v", err)
				}
			} else if err != nil {
				t.Fatalf("trial was not preserved: %v", err)
			}
		})
	}
}

// ==================== bridge_sh_test.go ====================
// TestBridgeGuestHashScriptSh runs the guest script in a POSIX sh with sha256sum (the macOS / Linux CI, macOS through
// a shasum wrapper when it has no sha256sum; on Windows only when Git's sh and sha256sum are on PATH) on temporary
// files: one current, one different, one missing and, where permissions can deny reading (not as root, not on
// Windows), one unreadable. Its output goes through guestHashes.
func TestBridgeGuestHashScriptSh(t *testing.T) {
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	var env []string
	if _, err := exec.LookPath("sha256sum"); err != nil {
		shasum, err := exec.LookPath("shasum")
		if err != nil || runtime.GOOS == "windows" {
			t.Skip("no sha256sum")
		}
		bin := testutil.TempDir(t)
		wrapper := "#!/bin/sh\nexec '" + shasum + "' -a 256 \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "sha256sum"), []byte(wrapper), 0o755); err != nil {
			t.Fatal(err)
		}
		env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	dir := testutil.TempDir(t)
	if strings.ContainsAny(dir, " \t") {
		t.Skip("the temporary directory has a space in its path (the guest's never do)")
	}
	path := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
	sumOf := func(data string) string {
		s := sha256.Sum256([]byte(data))
		return hex.EncodeToString(s[:])
	}
	if err := os.WriteFile(filepath.Join(dir, "current"), []byte("new payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old"), []byte("old payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(want map[string]string) (bool, bool, string) {
		t.Helper()
		targets := make([]string, 0, len(want))
		for target := range want {
			targets = append(targets, target)
		}
		cmd := exec.Command(sh, "-c", bridgeGuestHashScript(targets))
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sh: %v\n%s", err, out)
		}
		got := emubridge.ParseHashes(targets, string(out))
		return got != nil && !maps.Equal(want, got), got != nil, string(out)
	}

	if stale, known, out := run(map[string]string{path("current"): sumOf("new payload")}); stale || !known {
		t.Errorf("current: stale=%v known=%v\n%s", stale, known, out)
	}
	if stale, known, out := run(map[string]string{path("current"): sumOf("new payload"),
		path("old"): sumOf("new payload")}); !stale || !known {
		t.Errorf("one different: stale=%v known=%v\n%s", stale, known, out)
	}
	if stale, known, out := run(map[string]string{path("current"): sumOf("new payload"),
		path("missing"): sumOf("new payload")}); !stale || !known {
		t.Errorf("one missing: stale=%v known=%v\n%s", stale, known, out)
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "unreadable"), []byte("new payload"), 0o000); err != nil {
		t.Fatal(err)
	}
	if stale, known, out := run(map[string]string{path("old"): sumOf("new payload"),
		path("unreadable"): sumOf("new payload")}); known {
		t.Errorf("one unreadable: stale=%v known=%v, want unknown\n%s", stale, known, out)
	}
}

// ==================== kernelsu_next_bridge_test.go ====================
func putNextBridgeFixture(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0700); err != nil {
		t.Fatal(err)
	}
}

func syntheticNextBridge(t *testing.T) *nextBridgePair {
	t.Helper()
	dir := t.TempDir()
	p := fixtureNextBridgeProfile()
	for i, f := range p.Files {
		data := []byte("fixture " + f.Name)
		putNextBridgeFixture(t, dir, f.Name, data)
		p.Files[i].SHA256, p.Files[i].Size = guestpatch.SHA256Hex(data), int64(len(data))
	}
	pair, err := readNextBridge(dir, p)
	if err != nil || pair == nil || !pair.valid() {
		t.Fatal("fixture:", err)
	}
	return pair
}

func TestNextBridgeBundle(t *testing.T) {
	if engineCaps(engine.Next).Bridge {
		t.Fatal("staging a pair is not a capability change")
	}
	p := fixtureNextBridgeProfile()
	dir := filepath.Join(t.TempDir(), "bridge-next")
	if pair, err := readNextBridge(dir, p); err != nil || pair != nil {
		t.Fatal("a missing optional directory is normal")
	}
	checkBad := func() {
		t.Helper()
		if pair, err := readNextBridge(dir, p); err == nil || pair != nil {
			t.Fatal("accepted an incomplete or unverified bundle")
		}
	}
	putNextBridgeFixture(t, dir, nextShimName, make([]byte, p.Files[0].Size))
	checkBad()
	putNextBridgeFixture(t, dir, "libmodavd_gate.so", make([]byte, p.Files[1].Size))
	checkBad()
	putNextBridgeFixture(t, dir, nextGateName, make([]byte, p.Files[1].Size))
	checkBad()
	pair := syntheticNextBridge(t)
	alias := []byte("alias")
	rec := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("stock")), FixSHA256: guestpatch.SHA256Hex(alias)}
	for _, file := range [][]byte{pair.shim, pair.gate} {
		file[0] ^= 1
		if _, err := nextModuleZip(rec, alias, nil, nextBridgeTestPayload(t, pair), pair); err == nil {
			t.Fatal("packed bytes changed since verification")
		}
		file[0] ^= 1
	}
}

func nextBridgeTestPayload(t *testing.T, pair *nextBridgePair) nextServicePayload {
	t.Helper()
	p, err := (nextServices{clean: true}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pair != nil {
		p, err = p.withBridge()
		if err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func nextBridgeArchive(t *testing.T, r linkerAliasRecord, alias []byte, libs []nextLibrary, pair *nextBridgePair) map[string][]byte {
	t.Helper()
	b, err := nextModuleZip(r, alias, libs, nextBridgeTestPayload(t, pair), pair)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte)
	for _, f := range z.File {
		if files[f.Name] != nil || !filepath.IsLocal(f.Name) {
			t.Fatal("duplicate or nonlocal ZIP entry:", f.Name)
		}
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], err = io.ReadAll(in)
		in.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestNextBridgeModule(t *testing.T) {
	pair := syntheticNextBridge(t)
	alias := []byte("alias")
	r := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("stock")), FixSHA256: guestpatch.SHA256Hex(alias)}
	libs := nextLibraryPlan(guestpatch.Options{NDKTable: true})
	for i := range libs {
		lib := &libs[i]
		lib.data = []byte("fixture " + lib.Source.Name)
		lib.Source.Size, lib.FixSHA256 = int64(len(lib.data)), guestpatch.SHA256Hex(lib.data)
	}
	plain := nextBridgeArchive(t, r, alias, libs, nil)
	full := nextBridgeArchive(t, r, alias, libs, pair)
	if len(full) != len(plain)+2 ||
		!bytes.Equal(full[nextShimPath], pair.shim) || !bytes.Equal(full[nextGatePath], pair.gate) ||
		!bytes.Equal(plain["module.prop"], full["module.prop"]) ||
		!strings.Contains(string(plain["module.prop"]), "versionCode="+strconv.Itoa(nextModuleVersion)+"\n") {
		t.Fatal("unexpected placement, version or contents")
	}
	for name, data := range plain {
		switch name {
		case "module.prop":
		case "post-fs-data.sh":
			if !bytes.HasPrefix(full[name], data) || !bytes.Contains(data, []byte("load_balloon")) {
				t.Fatalf("changed non-bridge behavior: %s", name)
			}
		case "boot-completed.sh":
			boot := string(full[name])
			prefix := nextBootCompleted + nextBridgeBootCompleted
			if !strings.HasPrefix(boot, prefix) || nextBootCompleted+boot[len(prefix):] != string(data) ||
				!strings.Contains(string(data[len(nextBootCompleted):]), "exit 0") {
				t.Fatal("bridge guard must be before the service tail and leave the tail unchanged")
			}
		default:
			if !bytes.Equal(full[name], data) {
				t.Fatal("changed independent module payload:", name)
			}
		}
	}
	post := string(full["post-fs-data.sh"])
	if !strings.HasSuffix(post, pair.postFS()) || !strings.Contains(post, pair.shimSHA) || !strings.Contains(post, pair.gateSHA) ||
		strings.Contains(post, "@SHIM_SHA@") || strings.Contains(post, "@GATE_SHA@") || strings.Contains(nextModuleProbe, "'") {
		t.Fatal("incomplete script or broken probe quoting")
	}

	// Model ksud copying the new module.prop to live before the real
	// replacement. Only the matching set of pending bytes is authoritative.
	probe := func(files map[string][]byte) string {
		var out strings.Builder
		out.Write(files["module.prop"])
		for _, name := range strings.Fields("linker64.alias vulkan.ranchu.so libndk_translation.so " + nextSEPolicyFile + " " + nextServiceFiles) {
			if data, ok := files[name]; ok {
				out.WriteString(guestpatch.SHA256Hex(data) + "  " + name + "\n")
			}
		}
		if files[nextShimPath] != nil {
			out.WriteString(nextBridgeMarker + "\n")
			for _, name := range []string{"module.prop", "post-fs-data.sh", "boot-completed.sh", nextShimPath, nextGatePath} {
				if data, ok := files[name]; ok {
					out.WriteString(guestpatch.SHA256Hex(data) + "  " + name + "\n")
				}
			}
		}
		return out.String()
	}
	check := func(live, pending string, want *nextBridgePair, ok bool) {
		t.Helper()
		out := "installed\n" + live
		if pending != "" {
			out += nextPendingMarker + "\n" + pending
		}
		s, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result { return adb.Result{Out: out} }})
		if err != nil || s.nextBootMatches(r, libs, nextBridgeTestPayload(t, want), want, func() bool { return true }, true) != ok {
			t.Fatalf("unexpected match for bridge=%t, want=%t: %v", want != nil, ok, err)
		}
	}
	off, on := probe(plain), probe(full)
	check(off, "", nil, true)
	check(off, "", pair, false)
	check(on, "", pair, true)
	check(on, "", nil, false)
	check(off, on, pair, true)
	check(off, on, nil, false)
	check(on, off, nil, true)
	check(on, off, pair, false)
	check(off, off+nextBridgeMarker+"\n", nil, false)
	// A previous v8 script with the same library pair still needs refresh.
	previous := strings.Replace(on, guestpatch.SHA256Hex([]byte(post)), guestpatch.SHA256Hex([]byte("previous hook")), 1)
	check(previous, "", pair, false)
	check(previous, on, pair, true)
	oldV9 := strings.Replace(on, fmt.Sprintf("version=%d\nversionCode=%d", nextModuleVersion, nextModuleVersion), "version=9\nversionCode=9", 1)
	check(oldV9, "", pair, false)
	for _, name := range []string{"module.prop", "post-fs-data.sh", "boot-completed.sh", nextSEPolicyFile, nextShimPath, nextGatePath, "vulkan.ranchu.so", "libndk_translation.so"} {
		broken := strings.Replace(on, guestpatch.SHA256Hex(full[name])+"  "+name, "stale  "+name, 1)
		check(broken, "", pair, false)
		check(on, broken, pair, false)
	}
}

// Only ordinary shell utilities and relative temporary files. Android,
// mount, label, ownership and property operations are fixtures, not commands.
func runNextBridgeSH(t *testing.T, dir, script string) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		if _, err := exec.LookPath("shasum"); err != nil {
			t.Skip("no SHA-256 tool")
		}
		script = "sha256sum() { shasum -a 256 \"$@\"; }\n" + script
	}
	mapped := strings.ReplaceAll(script, "/dev/null", "")
	for _, s := range []string{"/system/", "/proc/", "/data/", "/dev/", "/sys/"} {
		if strings.Contains(mapped, s) {
			t.Fatalf("unmapped guest path: %s", s)
		}
	}
	cmd := exec.Command(sh, "-s")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture shell: %v: %s", err, out)
	}
	return string(out)
}

func TestNextBridgeProbe(t *testing.T) {
	dir := t.TempDir()
	pair := syntheticNextBridge(t)
	alias := []byte("alias")
	r := linkerAliasRecord{OrigSHA256: guestpatch.SHA256Hex([]byte("original")), FixSHA256: guestpatch.SHA256Hex(alias)}
	for _, d := range []string{"live", "pending"} {
		for name, data := range nextBridgeArchive(t, r, alias, nil, pair) {
			putNextBridgeFixture(t, filepath.Join(dir, d), name, data)
		}
	}
	putNextBridgeFixture(t, dir, "live/bridge/.extra", []byte("unexpected"))
	probe := strings.NewReplacer(nextModuleDir, "live", nextUpdateDir, "pending").Replace(nextModuleProbe)
	out := "installed\n" + runNextBridgeSH(t, dir, probe)
	s, err := readNextModule(guestIO{shell: func(string, time.Duration) adb.Result { return adb.Result{Out: out} }})
	if err != nil || s.pending == nil || s.bridgeFiles == nil || len(s.bridgeFiles) != 0 ||
		!s.nextBootMatches(r, nil, nextBridgeTestPayload(t, pair), pair, func() bool { return true }, true) {
		t.Fatalf("mixed pending/active bytes: %v: %s", err, out)
	}
}

func TestNextBridgeBootList(t *testing.T) {
	dir := t.TempDir()
	pkg := "a." + strings.Repeat("b", 125)
	maxCSV := strings.Repeat(pkg+",", 7) + strings.Repeat("c", 62) + ".d," + strings.Repeat("f", 61) + ".g"
	if len(maxCSV) != 1024 {
		t.Fatal("bad boundary fixture")
	}
	valid := []string{"0", "org.sample,com.Example_2", pkg, maxCSV}
	invalid := []string{"", "00", "0,app.id", "bad", ".a", "a.1b", "a..b", "a.b,", "a.b,,c.d", "a.b;false", "a.b c.d", pkg + "x", maxCSV + "x"}
	putNextBridgeFixture(t, dir, "lists", []byte(strings.Join(append(valid, invalid...), "\n")+"\n"))
	list, _, ok := strings.Cut(nextBridgePostFS, "bridge_factory_entry()")
	if !ok {
		t.Fatal("missing validator")
	}
	out := runNextBridgeSH(t, dir, list+`
getprop() { printf '%s\n' "$value"; }
while IFS= read -r value; do
  if bridge_list games; then printf y; else printf n; fi
done < lists
`)
	if out != strings.Repeat("y", len(valid))+strings.Repeat("n", len(invalid)) {
		t.Fatal("list boundary mismatch:", out)
	}
}

func TestNextBridgeHook(t *testing.T) {
	pair := syntheticNextBridge(t)
	stock := []byte("original translator")
	runner := []byte("#!/bin/sh\nexit 90\n")
	mounts := []byte("3 1 0:2 / ./fmt rw - binfmt_misc binfmt_misc rw\n")
	script := strings.NewReplacer(
		"/data/adb/modules/modavd", "mod",
		"/data/adb/ksu/bin/resetprop", "./runner",
		`"$rp" -n`, "fixture_prop -n",
		"/system/bin/ndk_translation_program_runner_binfmt_misc_arm64", "./runner",
		"/system/bin/ndk_translation_program_runner_binfmt_misc", "./unsupported-runner",
		"/system/etc/binfmt_misc", "./rules",
		"/system/etc/init/berberis_arm_or_arm64.rc", "./stock.rc",
		`cat "$rules/$f" > "$fmt/register"`, `fixture_register "$rules/$f" > "$fmt/register"`,
		"/system/bin/ls", "fixture_label",
		"/system/lib64", "./lib",
		"/proc/1/root", "./init/",
		"/proc/1/mountinfo", "init.mounts",
		"/proc/self/mountinfo", "self.mounts",
		"/proc/sys/fs/binfmt_misc", "./fmt",
		"/dev/kmsg", "messages",
		"/dev/.modavd-bridge.", "./stage.",
		"addd8524d98d8d2c8844a7881b05033616f3e03098bb9eb9c9c62a699e6ddd0e", guestpatch.SHA256Hex(stock),
		"e0940fb0c3bb1c51eb805c29d98855dfe7bbef465adaa642957060c4b11cd1a6", guestpatch.SHA256Hex([]byte("stock rc")),
		"f545b08f7d7ce29597f602c427dccc006a5a86e703aa8a24188253189a6f3568", guestpatch.SHA256Hex(runner),
		"8b200e96e4f2fbf8f081ce363864f8eb8f882517b206c9e33bb6803c5fb69a4a", guestpatch.SHA256Hex([]byte("exe")),
		"7279f4427ca4626f6fd6a8535827d94868b2882ec9963078e1b1a7a8eb20f0ca", guestpatch.SHA256Hex([]byte("dyn")),
	).Replace(pair.postFS())
	const mock = `
MODDIR=mod
getprop() {
  case "$1" in
    ro.boot.modavd.bridge.games) [ "$scenario" = absent ] || echo 0 ;;
    ro.boot.modavd.bridge.nosigsegv) [ "$scenario" = partial ] || echo 0 ;;
    ro.boot.modavd.bridge.chain) echo 0 ;;
    ro.boot.qemu|ro.enable.native.bridge.exec) echo 1 ;;
    ro.system.build.id) echo CE2A.260420.051.A2 ;;
    ro.system.product.cpu.abilist) echo x86_64,arm64-v8a ;;
    ro.berberis.is_2nd_native_bridge) [ "$scenario" != second ] || echo true ;;
    ro.build.version.sdk) echo 37 ;;
    ro.berberis.version) echo 16.0.0 ;;
    ro.berberis.flags) echo accurate-sigsegv ;;
    ro.dalvik.vm.isa.arm64) echo x86_64 ;;
    ro.dalvik.vm.native.bridge) cat entry ;;
    init.svc.zygote) [ "$scenario" != late ] || echo running ;;
    sys.boot_completed) echo "$completed" ;;
  esac
}
uname() { echo x86_64; }
getenforce() { echo Enforcing; }
stat() {
  case "$2" in
    %h) if [ "$scenario" = source_link ]; then echo 2; else echo 1; fi ;;
    %u:%g:%a) if [ "$scenario" = open_stage ]; then echo 0:0:777; else echo 0:0:700; fi ;;
    %u:%g:%a:%h) if [ "$scenario" = stage_link ]; then echo 0:0:644:2; else echo 0:0:644:1; fi ;;
  esac
}
fixture_label() { [ "$scenario" = bad_label ] || echo u:object_r:system_lib_file:s0; }
chown() { [ "$*" = "0:0 ./stage.test/$shim ./stage.test/$gate" ]; }
chmod() { [ "$*" = "0644 ./stage.test/$shim ./stage.test/$gate" ]; }
chcon() { [ "$*" = "u:object_r:system_lib_file:s0 ./stage.test/$shim ./stage.test/$gate" ] && [ "$scenario" != denied ]; }
mktemp() {
  [ "$*" = "-d ./stage.XXXXXX" ] && [ "$scenario" != no_dir ] && mkdir ./stage.test && echo ./stage.test
}
fixture_stage() {
  echo "3 1 0:2 / ./fmt rw - binfmt_misc binfmt_misc rw" > self.mounts
  echo "$1 1 0:4 / ./stage.test $2 shared:4 - tmpfs modavd-bridge $3,seclabel,size=1024k,mode=700" >> self.mounts
}
mount() {
  case "$*" in
    "-t tmpfs -o nodev,nosuid,mode=0700,size=1m modavd-bridge ./stage.test")
      echo stage >> events
      [ "$scenario" != no_tmpfs ] || return 1
      fixture_stage 4 rw,nosuid,nodev rw
      case "$scenario" in
        nested_stage) echo "5 4 0:9 / ./stage.test/foreign rw - tmpfs other rw" >> self.mounts ;;
        preexisting) echo other > "./stage.test/$gate" ;;
      esac
      ;;
    "-t tmpfs -o remount,ro,nodev,nosuid modavd-bridge ./stage.test")
      echo seal >> events
      fixture_stage 4 ro,nosuid,nodev ro
      case "$scenario" in
        seal_failure) return 1 ;;
        writable) fixture_stage 4 rw,nosuid,nodev rw ;;
        writable_sb) fixture_stage 4 ro,nosuid,nodev rw ;;
        unsafe_flags) fixture_stage 4 ro,nosuid ro ;;
        noexec) fixture_stage 4 ro,nosuid,nodev,noexec ro ;;
        swapped) fixture_stage 5 ro,nosuid,nodev ro ;;
        extra_stage) echo extra > ./stage.test/.unknown ;;
        corrupt_copy) echo changed > "./stage.test/$gate" ;;
      esac
      ;;
    "-t overlay -o ro,nodev,nosuid,lowerdir=./lib:./stage.test overlay ./lib")
      echo mount >> events
      [ "$scenario" != unsupported ] || return 1
      case "$scenario" in
        late_swap) fixture_stage 5 ro,nosuid,nodev ro ;;
        late_write) fixture_stage 4 rw,nosuid,nodev rw ;;
      esac
      lower=./stage.test
      [ "$scenario" != foreign_view ] || lower=mod/bridge
      echo "2 1 0:3 / ./lib ro,nosuid,nodev - overlay overlay ro,lowerdir=./lib:$lower" >> self.mounts
      cp ./stage.test/* ./lib/
      [ "$scenario" != invisible ] && [ "$scenario" != busy ] || return 0
      cp self.mounts init.mounts
      cp ./stage.test/* ./init/lib/
      ;;
    *) echo unexpected-mount >> events; return 1 ;;
  esac
}
umount() {
  case "$*" in
    ./lib) echo rollback >> events; [ "$scenario" != busy ] ;;
    ./stage.test) echo unstage >> events; mv ./stage.test ./retired && mkdir ./stage.test ;;
    *) echo unexpected-unmount >> events; return 1 ;;
  esac
}
fixture_register() {
  [ "$1" = "./rules/$f" ] || exit 82
  echo "$f" >> events
  [ "$scenario" != refused ] || return 1
  printf 'enabled\ninterpreter ./runner\nflags: P\n' > "./fmt/$f"
}
fixture_prop() {
  [ "$1" = -n ] && [ "$2" = ro.dalvik.vm.native.bridge ] || exit 79
  echo "$3" >> events
  if [ "$scenario" = restore_error ] && [ "$3" = libndk_translation.so ]; then return 1; fi
  echo "$3" > entry
  [ "$scenario" != restore_error ] && { [ "$scenario" != write_error ] || [ "$3" != libmodavd_bridge.so ]; }
}
`
	const (
		staged   = "stage\n"
		sealed   = staged + "seal\n"
		mounted  = sealed + "mount\n"
		selected = mounted + "arm64_exe\narm64_dyn\nlibmodavd_bridge.so\n"
		dropped  = "unstage\n"
		rollback = "rollback\n" + dropped
	)
	// Every scenario has a private directory and shell. Bound the number of
	// simultaneous shell process trees even on high-core development machines.
	slots := make(chan struct{}, 4)
	for _, tc := range []struct{ name, events string }{
		{"forward", selected}, {"absent", ""}, {"partial", ""}, {"late", ""}, {"other_entry", ""},
		{"failed_boot", ""}, {"bad_runner", ""}, {"changed_image", ""}, {"wrong_gate", ""}, {"extra", ""},
		{"second", ""}, {"existing", ""}, {"bad_rule", ""}, {"nested", ""}, {"source_link", ""}, {"no_dir", ""},
		{"no_tmpfs", staged}, {"nested_stage", staged}, {"open_stage", staged + dropped}, {"denied", staged + dropped},
		{"preexisting", staged + dropped},
		{"seal_failure", sealed + dropped}, {"writable", sealed + dropped}, {"writable_sb", sealed + dropped},
		{"unsafe_flags", sealed + dropped}, {"noexec", sealed + dropped}, {"swapped", sealed},
		{"extra_stage", sealed + dropped}, {"corrupt_copy", sealed + dropped}, {"stage_link", sealed + dropped},
		{"bad_label", sealed + dropped}, {"unsupported", mounted + dropped}, {"invisible", mounted + rollback},
		{"late_swap", mounted + "rollback\n"}, {"late_write", mounted + rollback},
		{"busy", mounted + "rollback\n"}, {"foreign_view", mounted}, {"refused", mounted + "arm64_exe\n" + rollback},
		{"write_error", selected + "libndk_translation.so\n" + rollback}, {"restore_error", selected + "libndk_translation.so\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()

			dir := t.TempDir()
			entry := "libndk_translation.so"
			files := map[string][]byte{
				"mod/" + nextShimPath: pair.shim, "mod/" + nextGatePath: pair.gate,
				"lib/libndk_translation.so": stock, "init/lib/libndk_translation.so": stock,
				"self.mounts": mounts, "init.mounts": mounts,
				"runner": runner, "fmt/status": []byte("enabled\n"), "fmt/register": nil,
				"rules/arm64_exe": []byte("exe"), "rules/arm64_dyn": []byte("dyn"),
				"stock.rc": []byte("stock rc"), "events": nil,
			}
			switch tc.name {
			case "other_entry":
				entry = "other.so"
			case "failed_boot":
				files["mod/.bridge-starting/marker"] = nil
			case "bad_runner":
				files["runner"] = []byte("#!/bin/sh\nexit 89\n")
			case "bad_rule":
				files["rules/arm64_exe"] = []byte("foreign")
			case "existing":
				files["fmt/arm64_dyn"] = []byte("enabled\ninterpreter other\n")
			case "changed_image":
				files["lib/libndk_translation.so"] = []byte("unknown")
			case "wrong_gate":
				files["mod/"+nextGatePath] = []byte("Classic")
			case "extra":
				files["mod/bridge/.unexpected"] = nil
			case "nested":
				files["self.mounts"] = slices.Concat(mounts, []byte("2 1 0:3 / ./lib/libndk_translation.so ro\n"))
			}
			files["entry"] = []byte(entry + "\n")
			for name, data := range files {
				putNextBridgeFixture(t, dir, name, data)
			}
			check := "\ncat events\ncat entry\n"
			if strings.HasSuffix(tc.events, dropped) || tc.name == "no_tmpfs" {
				check += "[ ! -e ./stage.test ] || exit 83\n"
			}
			if tc.name == "restore_error" || tc.name == "forward" {
				entry = nextShimName
				check += "[ -d ./stage.test ] && [ -d mod/.bridge-starting ] || exit 80\n"
			}
			if tc.name == "forward" {
				check += "completed=1\n" +
					strings.NewReplacer(`MODDIR=${0%/*}`, "MODDIR=mod", "/dev/kmsg", "messages").Replace(nextBridgeBootCompleted) +
					"\n[ ! -d mod/.bridge-starting ] || exit 81\n"
			}
			got := runNextBridgeSH(t, dir, "scenario="+tc.name+"\n"+mock+script+check)
			if want := tc.events + entry + "\n"; got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
			for _, name := range []string{"mod/" + nextShimPath, "mod/" + nextGatePath} {
				if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(data, files[name]) {
					t.Fatalf("changed module input %s: %v", name, err)
				}
			}
		})
	}
}

func TestNextBridgeServicePlanFailsClosed(t *testing.T) {
	profile := nextServices{clean: true, proxy: []byte(`{"server":"http://127.0.0.1:8899","apps":["org.example.fixture"]}`)}
	plain, err := profile.payload("x86_64", func(string) ([]byte, error) { return []byte("offline inert fixture"), nil })
	if err != nil {
		t.Fatal(err)
	}
	with, err := plain.withBridge()
	if err != nil || with.sums["boot-completed.sh"] == plain.sums["boot-completed.sh"] ||
		with.id != plain.id || with.expect != plain.expect {
		t.Fatal("bridge changed the service identity or did not hash its own hook", err)
	}
	for _, f := range plain.files {
		if f.name == "boot-completed.sh" && (strings.Contains(string(f.data), nextBridgeBootCompleted) ||
			plain.sums[f.name] != guestpatch.SHA256Hex(f.data)) {
			t.Fatal("bridge plan mutated plain hook")
		}
	}
	plain.sums["boot-completed.sh"] = "stale"
	if _, err := plain.withBridge(); err == nil {
		t.Fatal("accepted a service hook with a stale hash")
	}
}

// ==================== bridge_manifest_test.go ====================
func nextBridgeFixtureBytes(name string) []byte { return []byte("fixture " + name) }

func fixtureNextBridgeProfile() kernelsu.Profile {
	var p kernelsu.Profile
	for _, name := range []string{nextShimName, nextGateName} {
		data := nextBridgeFixtureBytes(name)
		p.Files = append(p.Files, kernelsu.File{Name: name, Size: int64(len(data)), SHA256: guestpatch.SHA256Hex(data)})
	}
	return p
}

func writeBridgeComponentFixture(t *testing.T, r *root.Root, install bool) {
	t.Helper()
	p := fixtureNextBridgeProfile()
	dir := filepath.Join("sdk", "emulator", root.NextEngineDir, "bridge-next")
	files := map[string]root.ComponentManifestFile{}
	// A similarly named classic shim is intentionally present under a different package path.
	files["sdk/emulator/resources/modavd/"+nextShimName] = root.ComponentManifestFile{
		Size: 1, SHA256: guestpatch.SHA256Hex([]byte("C")),
	}
	for _, f := range p.Files {
		files[filepath.ToSlash(filepath.Join(dir, f.Name))] = root.ComponentManifestFile{Size: f.Size, SHA256: f.SHA256}
		if install {
			putNextBridgeFixture(t, r.EngineEmulatorDir(), filepath.Join("bridge-next", f.Name), nextBridgeFixtureBytes(f.Name))
		}
	}
	// Lower-case keys are the on-disk contract, not Go field names.
	metadata := make(map[string]any)
	for name, f := range files {
		metadata[name] = map[string]any{"size": f.Size, "sha256": f.SHA256}
	}
	raw, err := json.Marshal(map[string]any{"components": map[string]any{"bridge": map[string]any{"version": "1.0.0", "files": metadata}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.ManifestPath(), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNextBridgeProfileFromManifest(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	if _, err := ksu.NextBridgeProfile(r); err == nil {
		t.Fatal("missing component manifest accepted")
	}
	writeBridgeComponentFixture(t, r, true)
	m := &Manager{Root: r}
	if b, err := m.nextBridgePair(); err != nil || b == nil || !b.valid() {
		t.Fatalf("valid package was refused: %v", err)
	}
	dir := filepath.Join(r.EngineEmulatorDir(), "bridge-next")
	data := nextBridgeFixtureBytes(nextGateName)
	data[0] ^= 1
	putNextBridgeFixture(t, dir, nextGateName, data)
	if b, err := m.nextBridgePair(); b != nil || err == nil {
		t.Fatal("same-size altered library was accepted")
	}
	putNextBridgeFixture(t, dir, nextGateName, nextBridgeFixtureBytes(nextGateName))
	if err := os.WriteFile(r.ManifestPath(), []byte(`{"components":{"bridge":{"version":"1.0.0","files":{"sdk/emulator/resources/modavd/libmodavd_bridge.so":{"size":1,"sha256":"`+
		guestpatch.SHA256Hex([]byte("C"))+`"}}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := m.nextBridgePair(); b != nil || err == nil || m.nextBridgeID() != "" || m.nextListsProbe() != "" {
		t.Fatal("Classic declaration admitted a Next pair or generated a probe")
	}
}
