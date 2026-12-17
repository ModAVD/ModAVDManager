package emu

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/guestpatch"
)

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
	p := nextBridgeProfile()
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
	p := nextBridgeProfile()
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
		for _, name := range strings.Fields("linker64.alias vulkan.ranchu.so libndk_translation.so " + nextServiceFiles) {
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
		if err != nil || s.nextBootMatches(r, libs, nextBridgeTestPayload(t, want), want, func() bool { return true }) != ok {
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
	oldV9 := strings.Replace(on, "version=10\nversionCode=10", "version=9\nversionCode=9", 1)
	check(oldV9, "", pair, false)
	for _, name := range []string{"module.prop", "post-fs-data.sh", "boot-completed.sh", nextShimPath, nextGatePath, "vulkan.ranchu.so", "libndk_translation.so"} {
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
		!s.nextBootMatches(r, nil, nextBridgeTestPayload(t, pair), pair, func() bool { return true }) {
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
				files["self.mounts"] = append(mounts, []byte("2 1 0:3 / ./lib/libndk_translation.so ro\n")...)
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
