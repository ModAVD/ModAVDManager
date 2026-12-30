package installerx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/ksu"
	"modavd/internal/testutil"
)

const hookBoot = "0a1b2c3d-0000-4000-8000-000000000001"

// hookGuest runs the module's real scripts with every Android path moved into a temporary directory and the mount,
// property and label tools replaced.
type hookGuest struct {
	t       *testing.T
	sh, dir string
	module  *NextModule
	scripts map[string]string
}

func newHookGuest(t *testing.T) *hookGuest {
	t.Helper()
	missing := func(reason string) {
		t.Helper()
		if os.Getenv("MODAVD_REQUIRE_INSTALLERX_SH") == "1" {
			t.Fatalf("InstallerX shell test prerequisites: %s", reason)
		}
		t.Skip(reason)
	}
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		missing("no sh")
	}
	for _, tool := range []string{"sha256sum", "awk", "cut"} {
		if _, err := exec.LookPath(tool); err != nil {
			missing("no " + tool)
		}
	}
	m, err := newNextFake(t).svc.NextModule()
	if err != nil {
		t.Fatal(err)
	}
	g := &hookGuest{t: t, sh: sh, dir: testutil.TempDir(t), module: m, scripts: map[string]string{}}
	for _, f := range m.files {
		if strings.HasSuffix(f.Name, ".sh") {
			g.scripts[f.Name] = string(f.Data)
			continue
		}
		g.write("mod/"+f.Name, string(f.Data))
	}
	g.write("system/priv-app/GooglePackageInstaller/GooglePackageInstaller.apk", "stock")
	g.write("system/priv-app/Shell/Shell.apk", "shell")
	g.write("system/etc/permissions/platform.xml", "platform")
	g.write("boot", hookBoot+"\n")
	g.write("cmdline", "quiet "+contract.NextInstallerBootArg+m.ID+" x=y\n")
	g.write("mounts", "1 1 0:1 / / ro - ext4 root ro\n")
	g.write("events", "")
	g.write("starts", "1\n")
	return g
}

func (g *hookGuest) write(name, value string) {
	g.t.Helper()
	p := filepath.Join(g.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(value), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *hookGuest) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(g.dir, name))
	return strings.TrimSpace(string(b))
}

func (g *hookGuest) has(name string) bool {
	_, err := os.Lstat(filepath.Join(g.dir, name))
	return err == nil
}

// The mocks keep what a mount hides in saved.<name>, and an overlay is a merged copy that knows whiteouts. They share
// their variables with the script.
const hookMock = `
MODDIR=mod
getprop() {
  case "$1" in
    ro.build.version.sdk) [ "$scenario" != image ] && echo 37 || echo 38 ;;
    ro.system.build.id) echo CE2A.260420.051.A2 ;;
    sys.boot_completed) cat completed 2>/dev/null ;;
    sys.system_server.start_count) cat starts ;;
  esac
}
chcon() { [ "$scenario" != label ]; }
chown() { :; }
fsync() { echo "sync $(ls -A mod | grep -c starting)" >> events; }
logcat() { cat log 2>/dev/null; }
setprop() { echo "setprop $*" >> events; }
mktemp() { mkdir ./stage && echo ./stage; }
mknod() { [ "$scenario" != whiteout ] && : > "$1.whiteout"; }
sleep() { echo tick >> ticks; [ ! -e hang ] || return 0; [ "$(wc -l < ticks)" -lt 5 ] || echo 1 > completed; }
mount() {
  for last; do :; done
  echo "mount $last" >> events
  case "$*" in
    *lowerdir*)
      case "$scenario $last" in "perms ./system/etc/permissions"|"apps ./system/priv-app") return 1 ;; esac
      src=$(echo "$*" | sed "s/.*lowerdir=\([^:]*\):.*/\1/")
      cp -r "$last" "saved.$(basename "$last")"
      for f in "$src"/*; do
        case "$f" in
          *.whiteout) f=$(basename "$f" .whiteout); rm -rf "$last/$f" ;;
          *) cp -r "$f" "$last/" ;;
        esac
      done
      [ "$scenario" != both ] || cp -r saved.priv-app/GooglePackageInstaller "$last/" 2>/dev/null
      echo "1 1 0:1 / $last ro,nosuid - overlay overlay ro,lowerdir=$src:$last" >> mounts ;;
  esac
}
umount() {
  for last; do :; done
  echo "umount $last" >> events
  case "$scenario $*" in "busy ./system/priv-app") return 1 ;; esac
  grep -v " $last " mounts > left; cat left > mounts
  case "$last" in
    ./stage) rm -rf ./stage/* ;;
    *) rm -rf "$last"; mv "saved.$(basename "$last")" "$last" ;;
  esac
}
`

func (g *hookGuest) run(scenario, name, before string) string {
	g.t.Helper()
	script := strings.NewReplacer(
		"MODDIR=${0%/*}", "", "/proc/cmdline", "cmdline", "/proc/sys/kernel/random/boot_id", "boot", "/dev/kmsg", "messages",
		"/proc/self/mountinfo", "mounts", "/proc/1/mountinfo", "mounts", "/proc/1/root", "./", `"$view$`, `"./$`,
		"/system/", "./system/", "/data/adb/", "./data/adb/", "/dev/.modavd", "./.modavd", "< /dev/null > /dev/null 2>&1 &", "",
	).Replace(g.scripts[name])
	for _, guest := range []string{"\"/system", " /system", "=/system", "=/data", "\"/data", "/proc/"} {
		if strings.Contains(strings.ReplaceAll(script, "/dev/null", ""), guest) {
			g.t.Fatalf("unmapped guest path %q", guest)
		}
	}
	ctx, cancel := context.WithTimeout(g.t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.sh, "-s")
	cmd.Dir = g.dir
	cmd.Stdin = strings.NewReader("scenario='" + scenario + "'\n" + hookMock + before + "\n" + script)
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func TestNextHook(t *testing.T) {
	const apps, perms = "mount ./system/priv-app", "mount ./system/etc/permissions"
	for _, tc := range []struct {
		scenario, result string
		events           []string // in this order; nil: the guest is not touched
		selected         bool
		marker           string // what is in the marker's folder; "-": there is none
	}{
		{"off", "", nil, false, "-"},
		{"ok", "selected", []string{"sync 1", perms, apps}, true, ""},
		{"update", "selected", []string{perms, apps}, true, ""},
		{"image", "unsupported image", []string{"sync 1"}, false, "-"},
		{"moved", "unsupported stock-files", []string{"sync 1"}, false, "-"},
		{"taken", "unsupported stock-files", []string{"sync 1"}, false, "-"},
		{"foreign", "conflict mount ./system/priv-app", []string{"sync 1"}, false, "-"},
		{"closed early", "selected", []string{"sync 1", perms, apps}, true, "again"},
		{"closed twice", "selected", []string{"sync 1", perms, apps}, true, "again/again"},
		{"closed three times", "unfinished", nil, false, "again/again"},
		{"crashed", "interrupted", nil, false, "failed"},
		{"whiteout", "failed payload", []string{"umount ./stage"}, false, "-"},
		{"label", "failed label", []string{"umount ./stage"}, false, "-"},
		{"damaged", "failed payload", []string{"umount ./stage"}, false, "-"},
		{"list", "failed payload", []string{"umount ./stage"}, false, "-"},
		{"perms", "failed mount-permissions", []string{perms, "umount ./stage"}, false, "-"},
		{"apps", "failed mount-apps", []string{perms, apps, "umount ./system/etc/permissions", "umount ./stage"}, false, "-"},
		{"both", "failed mount-check", []string{perms, apps, "umount ./system/priv-app", "umount ./system/etc/permissions", "umount ./stage"}, false, "-"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			g := newHookGuest(t)
			g.write("completed", "1\n") // the watch ends at once
			switch tc.scenario {
			case "off":
				g.write("cmdline", "quiet "+contract.NextInstallerBootArg+strings.Repeat("0", 64)+"\n")
			case "update":
				g.write("cmdline", contract.NextInstallerBootArg+strings.Repeat("0", 64)+" "+contract.NextInstallerBootArg+g.module.ID+"\n")
			case "moved":
				if err := os.RemoveAll(filepath.Join(g.dir, "system/priv-app/GooglePackageInstaller")); err != nil {
					t.Fatal(err)
				}
			case "taken":
				g.write("system/etc/permissions/"+nextXML, "another module's")
			case "foreign":
				g.write("mounts", "1 1 0:1 / ./system/priv-app/Other ro - ext4 root ro\n")
			case "closed early":
				if err := os.Mkdir(filepath.Join(g.dir, "mod", nextStarting), 0o755); err != nil {
					t.Fatal(err)
				}
			case "closed twice", "closed three times":
				depth := map[string]string{"closed twice": "/again", "closed three times": "/again/again"}[tc.scenario]
				if err := os.MkdirAll(filepath.Join(g.dir, "mod", nextStarting+depth), 0o755); err != nil {
					t.Fatal(err)
				}
			case "crashed":
				g.write("mod/"+nextStarting+"/failed", "")
			case "damaged":
				g.write("mod/"+nextAPK, "damaged")
			case "list":
				g.write("mod/"+nextXML, "damaged")
			}
			stock := !g.has("system/priv-app/GooglePackageInstaller")
			out := g.run(tc.scenario, "post-fs-data.sh", "")
			want := ""
			if tc.result != "" {
				want = hookBoot + " " + tc.result
			}
			if got := g.read("mod/" + nextResult); got != want {
				t.Fatalf("result %q, want %q\n%s\n%s", got, want, g.read("events"), out)
			}
			events := strings.Split(g.read("events"), "\n")
			at := -1
			for _, e := range tc.events {
				k := slices.Index(events[at+1:], e)
				if k < 0 {
					t.Fatalf("missing or misplaced %q in %q\n%s", e, events, out)
				}
				at += k + 1
			}
			if tc.events == nil && g.read("events") != "" {
				t.Fatalf("touched the guest: %q", events)
			}
			// never both installers, never none
			hasStock, hasX := g.has("system/priv-app/GooglePackageInstaller"), g.has("system/priv-app/InstallerXRevived/"+nextAPK)
			if hasX != tc.selected || hasStock == (tc.selected || stock) || !g.has("system/priv-app/Shell/Shell.apk") {
				t.Fatalf("stock %t, InstallerX %t\n%s", hasStock, hasX, out)
			}
			if tc.selected && g.read("system/etc/permissions/"+nextXML) != strings.TrimSpace(PermissionsXML) {
				t.Fatal("the allowlist is not there")
			}
			marker := "-"
			if g.has("mod/" + nextStarting) {
				marker = ""
				for _, name := range []string{"again", "again/again", "failed"} {
					if g.has("mod/" + nextStarting + "/" + name) {
						marker = name
					}
				}
			}
			if marker != tc.marker {
				t.Fatalf("marker %q, want %q\n%s", marker, tc.marker, out)
			}
		})
	}
}

// The watch behind the hook: a crash loop gives the stock installer back during the same boot, a boot that hangs is
// remembered, and one that completes leaves no trace.
func TestNextHookWatch(t *testing.T) {
	for _, tc := range []struct {
		name, starts, before string
		hang                 bool
		result               string
		failed, stock        bool
	}{
		{name: "completes", starts: "1", result: "selected"},
		{name: "one crash", starts: "2", result: "selected"},
		{name: "crash loop", starts: "3", result: "failed crash-loop", failed: true, stock: true},
		{name: "crash loop, busy", starts: "3", before: "scenario=busy", result: "failed crash-loop", failed: true, stock: true},
		{name: "hangs", starts: "1", hang: true, result: "selected", failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newHookGuest(t)
			g.write("starts", tc.starts+"\n")
			if tc.hang {
				g.write("hang", "")
			}
			out := g.run("ok", "post-fs-data.sh", tc.before)
			if got := g.read("mod/" + nextResult); got != hookBoot+" "+tc.result {
				t.Fatalf("result %q\n%s", got, out)
			}
			if g.has("mod/"+nextStarting+"/failed") != tc.failed || g.has("system/priv-app/GooglePackageInstaller") != tc.stock ||
				g.has("system/priv-app/InstallerXRevived") == tc.stock {
				t.Fatalf("%s\n%s", g.read("events"), out)
			}
			// the start under way may have read the folder with InstallerX in it
			_, after, gone := strings.Cut(g.read("events"), "umount ./system/priv-app\n")
			if gone != tc.stock || strings.Contains(after, "setprop ctl.restart zygote") != tc.stock {
				t.Fatalf("no fresh start of Android after the switch: %q", g.read("events"))
			}
		})
	}
}

// Both modules' real scripts on one boot with a permission state Android cannot read. Its repair takes several starts of
// system_server (ModAVD/ModAVD#990), and InstallerX has nothing to do with them.
func TestNextHookWithPermissionRepair(t *testing.T) {
	const access = "data/misc_de/0/apexdata/com.android.permission/access.abx"
	// One system_server per second of the installer's watch. It dies when it read a bad state (with dies, every time), and
	// the state module answers before the next one does; with early that one has read the files already.
	const android = `
state() { grep -q bad ` + access + ` 2>/dev/null && echo died || echo up; }
settled() { # the state module is done with this start, or has left
  k=0
  until [ -e state_done ] || [ "$(cat waiting 2>/dev/null)" = "$(cat starts)" ]; do
    k=$((k + 1)); [ "$k" -lt 500 ] || { echo stuck >> events; return; }
    command sleep 0.02
  done
}
sleep() {
  settled
  [ -n "$early" ] && [ -e read ] || state > read
  if [ "$(cat read)" = up ] && [ -z "$dies" ]; then echo 1 > completed; return; fi
  [ "$(cat read)" = up ] || echo "t$(cat starts) E AccessPersistence: Failed to read ./` + access + `.reservecopy" >> log
  rm -f read
  [ -z "$early" ] || state > read
  echo $(($(cat starts) + 1)) > next; mv next starts
}
`
	const stateMock = `
getprop() { cat starts; }
logcat() { cat log; }
log() { :; }
chown() { :; }
restorecon() { :; }
resetprop_w() { echo "$1" > waiting; while [ "$(cat starts)" = "$1" ]; do [ ! -e over ] || return 1; command sleep 0.02; done; }
`
	for _, tc := range []struct {
		name, good, early, dies string
		starts, result          string
	}{
		{name: "repaired at once", good: "good", starts: "2", result: "selected"},
		{name: "the next start had read it", good: "good", early: "1", starts: "3", result: "selected"},
		{name: "the copy is bad too", good: "bad copy", starts: "4", result: "selected"},
		{name: "both", good: "bad copy", early: "1", starts: "5", result: "selected"},
		{name: "and InstallerX crashes", good: "good", dies: "1", result: "failed crash-loop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newHookGuest(t)
			g.write(access, "bad")
			g.write(access+".reservecopy", "bad")
			g.write("data/adb/modavd-state/access.good", tc.good)
			g.write("log", "")
			if err := os.MkdirAll(filepath.Join(g.dir, "data/system/dropbox"), 0o755); err != nil {
				t.Fatal(err)
			}
			const background = "watch_state < /dev/null > /dev/null 2>&1 &"
			if !strings.Contains(ksu.NextGuestState, background) {
				t.Fatal("the state module's watch has changed")
			}
			state := strings.NewReplacer(background, "watch_state", "/data/adb/ksu/bin/resetprop -w sys.system_server.start_count", "resetprop_w",
				"/data/", "./data/", "/dev/kmsg", "messages").Replace(ksu.NextGuestState)
			// Own the watcher separately so the hook can exit without leaving a writer
			// in the guest directory. The umount mock uses "left" for its mount list.
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			watcher := exec.CommandContext(ctx, g.sh, "-c", stateMock+state+"\necho > state_done")
			watcher.Dir = g.dir
			var trace strings.Builder
			watcher.Stdout, watcher.Stderr = &trace, &trace
			if err := watcher.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if watcher.ProcessState == nil {
					_ = watcher.Wait()
				}
			})
			out := g.run("ok", "post-fs-data.sh", "early="+tc.early+" dies="+tc.dies+"\n"+android)
			g.write("over", "")
			if err := watcher.Wait(); err != nil || !g.has("state_done") {
				t.Fatalf("state watcher did not finish: %v\n%s", err, trace.String())
			}
			if got := g.read("mod/" + nextResult); got != hookBoot+" "+tc.result || strings.Contains(g.read("events"), "stuck") {
				t.Fatalf("result %q after %s starts\n%s\n%s\n%s", got, g.read("starts"), g.read("events"), out, trace.String())
			}
			if tc.dies != "" {
				return
			}
			if g.read("starts") != tc.starts || g.has("mod/"+nextStarting+"/failed") || !g.has("system/priv-app/InstallerXRevived") {
				t.Fatalf("%s starts\n%s\n%s", g.read("starts"), g.read("events"), g.read("log"))
			}
		})
	}
}

func TestNextCompletedHook(t *testing.T) {
	const mock = `
pm() { echo "pm $*" >> events; }
dumpsys() { echo "    firstInstallTime=$(cat since)"; }
cmd() { echo "cmd $1 $2" >> events; [ "$2" != lookup ] || echo com.rosan.installer.x.revived; }
`
	run := func(g *hookGuest) string {
		g.write("events", "")
		if out := g.run("ok", "boot-completed.sh", mock); strings.Contains(out, "not found") {
			t.Fatal(out)
		}
		return g.read("events")
	}
	g := newHookGuest(t)
	g.write("completed", "1\n")
	g.write("since", "monday\n")
	starting := filepath.Join(g.dir, "mod", nextStarting)
	mark := func() {
		if err := os.MkdirAll(filepath.Join(starting, "again"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mark()
	if ev := run(g); strings.Contains(ev, "cmd") || g.has("mod/"+nextStarting) {
		t.Fatal("without InstallerX the count of boots cut short is over, and nothing else is to do:", ev)
	}
	mark()
	g.write("system/priv-app/InstallerXRevived/"+nextAPK, "x")
	if ev := run(g); !strings.Contains(ev, "cmd overlay fabricate") || !strings.Contains(ev, "pm grant "+Package) || g.has("mod/"+nextStarting) {
		t.Fatal(ev)
	}
	mark()
	if ev := run(g); strings.Contains(ev, "pm grant") || !strings.Contains(ev, "cmd overlay enable") {
		t.Fatal("the notification choice is the user's after the first time:", ev)
	}
	mark()
	g.write("since", "tuesday\n") // Android set the app up again
	if ev := run(g); !strings.Contains(ev, "pm grant") {
		t.Fatal(ev)
	}
	// a slow computer: the watch gave the boot up, and it came through after all
	g.write("mod/"+nextStarting+"/failed", "")
	if run(g); g.has("mod/" + nextStarting) {
		t.Fatal("a boot that finished late counts as failed")
	}
	// the watch took InstallerX away
	if err := os.RemoveAll(filepath.Join(g.dir, "system/priv-app/InstallerXRevived")); err != nil {
		t.Fatal(err)
	}
	g.write("mod/"+nextStarting+"/failed", "")
	if ev := run(g); ev != "" || !g.has("mod/"+nextStarting+"/failed") {
		t.Fatal("a failed boot is not a finished one:", ev)
	}
}
