// SPDX-License-Identifier: AGPL-3.0-or-later
package guesthome

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestFirstBootFlushScope(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteLauncherFixture(t, r.Dir, []byte("apk"))
	for _, tc := range []struct {
		kind          engine.Kind
		rooted, flush bool
	}{
		{engine.Next, true, true},
		{engine.Next, false, false},
		{engine.Classic, true, false},
	} {
		var script string
		m := Service{Root: r, Log: logx.Nop(), GuestAt: func(context.Context, int) IO {
			return IO{
				ADB: func(time.Duration, ...string) adb.Result { return adb.Result{Out: "Success"} },
				Shell: func(cmd string, _ time.Duration) adb.Result {
					if cmd == ResolveHomeCommand {
						return adb.Result{Out: HomeComponent}
					}
					return adb.Result{}
				},
			}
		}, Su: func(_ context.Context, _ int, s string, _ time.Duration) adb.Result {
			script = s
			return adb.Result{Out: "Success\nSAVED"}
		}}
		if got := m.Install(t.Context(), 1, tc.kind, tc.rooted); got != Package {
			t.Fatalf("launcher = %q", got)
		}
		if (script != "") != tc.rooted || strings.Contains(script, "app_process") != tc.flush || strings.Contains(script, "'") {
			t.Fatalf("wrong removal script for %v, rooted=%v", tc.kind, tc.rooted)
		}
	}
}

// Exercise the actual shell control flow without a device or a real sleep.
// A successful binder call by itself is not evidence that the file changed.
func TestLauncherWriteConfirmation(t *testing.T) {
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires sh")
	}
	const fake = `
pm() { [ "$mode" != uninstallFailed ]; }
mktemp() { mkdir helper && echo helper; }
base64() { cat; }
timeout() {
    test "$*" = "-k 1 3 app_process / org.modavd.home.FlushRestrictions" || return 1
    test -s "$CLASSPATH" || return 1
    echo called > called
    [ "$mode" != unsupported ]
}
stat() {
    if [ -z "$n" ]; then
        [ "$mode" != missingBaseline ] && echo before
    elif [ "$mode" = unreadable ]; then
        return 1
    elif [ "$mode" = unchanged ] || { [ "$mode" = unsupported ] && [ "$n" -lt 40 ]; }; then
        echo before
    else
        echo after
    fi
}
sleep() { echo "$1" >> sleeps; }
unset n
`
	for _, tc := range []struct {
		mode, want string
		waits      int
	}{
		{"immediate", "SAVED", 0},
		{"unsupported", "SAVED", 40},
		{"unchanged", "UNSAVED", 40},
		{"unreadable", "UNSAVED", 40},
		{"missingBaseline", "UNSAVED", 40},
		{"uninstallFailed", "", 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			script := pixelLauncherRemoveScriptFor(ClassicStockPackage, true)
			dir := t.TempDir()
			cmd := exec.Command(sh, "-c", fake+"mode="+tc.mode+"\n"+script)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if (err != nil) != (tc.want == "") || strings.TrimSpace(string(out)) != tc.want {
				t.Fatalf("got %q, %v, want %q", out, err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, "called")); (err == nil) != (tc.want != "") {
				t.Fatalf("unexpected helper invocation, stat: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "helper")); !os.IsNotExist(err) {
				t.Fatal("helper directory left behind")
			}
			waits, _ := os.ReadFile(filepath.Join(dir, "sleeps"))
			if got := len(strings.Fields(string(waits))); got != tc.waits {
				t.Fatalf("got %d waits, want %d", got, tc.waits)
			}
		})
	}
}
