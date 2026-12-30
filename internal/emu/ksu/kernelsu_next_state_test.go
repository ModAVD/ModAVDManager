package ksu

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stateGuest runs the guest script in a scratch tree with stand-ins for the
// Android commands. system_server number n reads the permission state, and
// either stays up or logs the failure and is started again as n+1.
type stateGuest struct {
	t    *testing.T
	sh   string
	dir  string
	path string
}

const (
	stateAccess = "/data/misc_de/0/apexdata/com.android.permission/access.abx"
	stateOps    = "/data/system/appops_accesses.xml"
	stateDir    = "/data/adb/modavd-state"
)

func newStateGuest(t *testing.T) *stateGuest {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	g := &stateGuest{t: t, sh: sh, dir: filepath.ToSlash(t.TempDir())}
	g.write("/dev/kmsg", "")
	g.write("/count", "1")
	g.write("/log", "")
	if err := os.MkdirAll(g.dir+"/data/system/dropbox", 0o755); err != nil {
		t.Fatal(err)
	}
	g.write("/bin/getprop", "#!/bin/sh\ncat '"+g.dir+"/count'\n")
	g.write("/bin/logcat", "#!/bin/sh\ncat '"+g.dir+"/log'\n")
	g.write("/bin/chown", "#!/bin/sh\n")
	g.write("/bin/log", "#!/bin/sh\necho \"$*\" >> '"+g.dir+"/notes'\n")
	g.write("/bin/restorecon", "#!/bin/sh\n")
	// READ decides whether the running system_server had already read the
	// files (early) or reads them after the script has gone back to sleep.
	g.write("/data/adb/ksu/bin/resetprop", `#!/bin/sh
R='`+g.dir+`' A='`+g.dir+stateAccess+`'
read_state() {
  for f in "$A" "$A.reservecopy"; do
    [ -f "$f" ] || continue
    grep -q bad "$f" || { echo up > "$R/outcome"; return; }
  done
  if [ ! -f "$A" ] && [ ! -f "$A.reservecopy" ]; then
    echo default > "$A"; echo default > "$A.reservecopy"; echo up > "$R/outcome"; return
  fi
  echo died > "$R/outcome"
}
n=$3
[ "$READ" = early ] && [ "$n" -gt 1 ] || read_state
if [ "$(cat "$R/outcome")" = up ]; then
  # AGAIN: a crash of another kind much later, then a second bad write.
  [ -n "$AGAIN" ] && [ ! -f "$R/again" ] || exit 1
  : > "$R/again"; echo bad > "$A"; echo bad > "$A.reservecopy"
  echo $((n + 1)) > "$R/count"; exit 0
fi
[ "$n" -lt 9 ] || exit 1
echo "t$n $n E AccessPersistence: Failed to read $A.reservecopy" >> "$R/log"
echo $((n + 1)) > "$R/count"
[ "$READ" != early ] || read_state
`)
	return g
}

func (g *stateGuest) write(name, s string) {
	g.t.Helper()
	p := g.dir + name
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		g.t.Fatal(err)
	}
}

func (g *stateGuest) read(name string) string {
	b, err := os.ReadFile(g.dir + name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (g *stateGuest) run(script string, env ...string) {
	g.t.Helper()
	const background = `watch_state < /dev/null > /dev/null 2>&1 &`
	script = strings.NewReplacer(background, "watch_state || true", "/data/", g.dir+"/data/", "/dev/kmsg", g.dir+"/kmsg",
		"/proc/sys/kernel/printk", g.dir+"/printk").Replace(script)
	cmd := exec.Command(g.sh, "-c", `PATH="$(cd '`+g.dir+`/bin' && pwd):$PATH"`+"\n"+script)
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		g.t.Fatalf("%v\n%s", err, out)
	}
}

func (g *stateGuest) access(main, reserve string) {
	g.write(stateAccess, main)
	g.write(stateAccess+".reservecopy", reserve)
}

func TestNextGuestStateKeepsTheCopyAndroidStartedWith(t *testing.T) {
	if !strings.Contains(NextGuestState, `watch_state < /dev/null > /dev/null 2>&1 &`) {
		t.Fatal("post-fs-data must not wait for the watcher")
	}
	g := newStateGuest(t)
	g.access("one", "one")
	g.run(NextGuestState)
	if g.read(stateDir+"/access.good") != "" || g.read(stateDir+"/access.next") != "one" {
		t.Fatal("a copy counts only once Android is up")
	}
	g.run(NextBootCompleted)
	if g.read(stateDir+"/access.good") != "one" || g.read(stateDir+"/access.next") != "" {
		t.Fatal("boot-completed did not confirm the copy")
	}
	// Android falls back to the reserve copy by itself; do not guess which is good.
	g.access("bad", "two")
	g.run(NextGuestState)
	g.run(NextBootCompleted)
	if g.read(stateDir+"/access.good") != "one" || g.read(stateAccess) != "bad" || g.read("/kmsg") != "" {
		t.Fatal("acted although Android could start")
	}
}

func TestNextGuestStateRepairsUnreadablePermissions(t *testing.T) {
	for _, c := range []struct{ name, good, read, want, log string }{
		{"last good copy", "good", "", "good", "restored the last good copy"},
		{"start under way during the repair", "good", "early", "good", "restored the last good copy"},
		{"no copy yet", "", "", "default", "default permissions"},
		{"copy is damaged too", "bad old", "", "default", "default permissions"},
		{"damaged again later", "good", "", "good", "restored the last good copy"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := newStateGuest(t)
			g.access("bad", "bad")
			if c.good != "" {
				g.write(stateDir+"/access.good", c.good)
			}
			again := ""
			if c.name == "damaged again later" {
				again = "1"
			}
			g.run(NextGuestState, "READ="+c.read, "AGAIN="+again)
			if g.read(stateAccess) != c.want || g.read(stateAccess+".reservecopy") != c.want {
				t.Fatalf("state %q / %q, want %q\n%s", g.read(stateAccess), g.read(stateAccess+".reservecopy"), c.want, g.read("/kmsg"))
			}
			if again != "" && strings.Count(g.read("/notes"), c.log) != 2 {
				t.Fatalf("want two repairs: %s", g.read("/notes"))
			}
			if c.good == "good" && strings.Contains(g.read("/notes"), "default permissions") {
				t.Fatal("threw the good copy away")
			}
			if !strings.Contains(g.read("/kmsg"), c.log) {
				t.Fatalf("log: %s", g.read("/kmsg"))
			}
			g.run(NextBootCompleted)
			if g.read(stateDir+"/access.good") == "bad" {
				t.Fatal("the damaged state was kept as the good copy")
			}
		})
	}
}

func TestNextGuestStateDropsAppOpsThatCannotBeSaved(t *testing.T) {
	const crash = "java.lang.ArrayIndexOutOfBoundsException: length=179; index=39474\n" +
		"\tat com.android.server.appop.AppOpsService.writeRecentAccesses(AppOpsService.java:5672)\n"
	for _, c := range []struct {
		name, crash string
		age         time.Duration
		dropped     bool
	}{
		{"cannot be saved", crash, time.Minute, true},
		{"saved again since", crash, -time.Minute, false},
		{"other crash", "java.lang.IllegalStateException: Lost network stack\n", time.Minute, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := newStateGuest(t)
			g.access("one", "one")
			g.write(stateOps, "ops")
			g.write("/data/system/dropbox/system_server_crash@1.txt", c.crash)
			at := time.Now().Add(c.age)
			if err := os.Chtimes(g.dir+"/data/system/dropbox/system_server_crash@1.txt", at, at); err != nil {
				t.Fatal(err)
			}
			g.run(NextGuestState)
			if dropped := g.read(stateOps) == ""; dropped != c.dropped {
				t.Fatalf("dropped = %v\n%s", dropped, g.read("/kmsg"))
			}
		})
	}
}
