package guesttune

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
)

func TestSyncRefresh(t *testing.T) {
	const getBackup = "settings --user 0 get secure modavd_refresh_rate_backup"
	const deleteBackup = "settings --user 0 delete secure modavd_refresh_rate_backup"
	const store = "settings --user 0 put secure modavd_refresh_rate_backup 90.0:null && " + getBackup
	const raise = "settings --user 0 put system peak_refresh_rate 144.0 && settings --user 0 put system min_refresh_rate 144.0"
	const restore = "settings --user 0 put system peak_refresh_rate 90.0 && settings --user 0 delete system min_refresh_rate"
	type step struct{ command, result string }
	for _, tc := range []struct {
		name  string
		hz    int
		want  bool
		steps []step
	}{
		{"normal boot leaves settings alone", 60, true, []step{{getBackup, "null"}}},
		{"first high target", 144, true, []step{
			{getBackup, "null"}, {readRefresh, "90.0\r\nnull\r\n"}, {store, "90.0:null"},
			{raise, ""}, {readRefresh, "144.0\n144.0"},
		}},
		{"changing target preserves backup", 144, true, []step{
			{getBackup, "90.0:null"}, {readRefresh, "120.0\n120.0"}, {raise, ""}, {readRefresh, "144.0\n144.0"},
		}},
		{"repeat boot", 144, true, []step{{getBackup, "90.0:null"}, {readRefresh, "144.0\n144.0"}}},
		{"restore custom and unset", 30, true, []step{
			{getBackup, "90.0:null"}, {readRefresh, "144.0\n144.0"}, {restore, ""}, {readRefresh, "90.0\nnull"}, {deleteBackup, ""},
		}},
		{"failed backup leaves settings alone", 144, false, []step{
			{getBackup, "null"}, {readRefresh, "90.0\nnull"}, {store, "null"},
		}},
		{"failed restore retains backup", 60, false, []step{
			{getBackup, "90.0:null"}, {readRefresh, "144.0\n144.0"}, {restore, ""}, {readRefresh, "90.0\n144.0"},
		}},
		{"invalid backup", 60, false, []step{{getBackup, "invalid:null"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := tc.steps
			service := Service{Shell: func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result {
				if i != 3 || len(steps) == 0 || steps[0].command != cmd {
					t.Fatalf("unexpected command on instance %d: %s", i, cmd)
				}
				result := steps[0].result
				steps = steps[1:]
				return adb.Result{Out: result}
			}}
			if ok := service.syncRefresh(t.Context(), 3, tc.hz, false); ok != tc.want || len(steps) != 0 {
				t.Errorf("SyncRefresh = %v, want %v; %d missing steps", ok, tc.want, len(steps))
			}
		})
	}
}

func TestResumeRefreshUsesRunningMode(t *testing.T) {
	in := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
	in.Config.Set("hw.lcd.vsync", "60")
	var calls int
	svc := Service{Shell: func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result {
		calls++
		switch cmd {
		case "settings --user 0 get " + refreshBackup:
			if in.Engine.Runtime().Process == engine.LinuxNextProcess {
				return adb.Result{Out: "null:null,144.0:144.0"}
			}
			return adb.Result{Out: "null:null"}
		case readRefresh:
			return adb.Result{Out: "144.0\n144.0"}
		default:
			t.Fatalf("applied a pending target: %s", cmd)
			return adb.Result{}
		}
	}}
	if svc.SyncRefresh(t.Context(), in, false) || calls != 0 {
		t.Fatal("adopted unknown display mode")
	}
	if err := os.WriteFile(filepath.Join(in.Dir, "hardware-qemu.ini"), []byte("hw.lcd.vsync = 144\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !svc.SyncRefresh(t.Context(), in, false) || calls != 2 {
		t.Fatalf("first setup ignored the running mode, calls=%d", calls)
	}
}

// After a guest-only reboot only the runtime policy is lost: the settings are
// not touched, and the running mode decides, not the next boot's.
func TestRestoreRenderMode(t *testing.T) {
	for _, tc := range []struct {
		name, running string
		want          bool
		commands      []string
	}{
		{"high refresh", "144", true, []string{getMatchContentRate, disableMatchContentRate, getMatchContentRate}},
		{"normal refresh", "60", true, nil},
		{"unknown running mode", "", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &avd.Instance{Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
			in.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64")
			in.Config.Set("hw.lcd.vsync", "60")
			if tc.running != "" {
				if err := os.WriteFile(filepath.Join(in.Dir, "hardware-qemu.ini"), []byte("hw.lcd.vsync = "+tc.running+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if in.Engine.Runtime().Process == engine.LinuxNextProcess && tc.running == "144" {
				tc.commands = append([]string{readRefreshBackup, readRefresh}, tc.commands...)
			}
			var got []string
			svc := Service{Shell: func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result {
				got = append(got, cmd)
				switch cmd {
				case readRefreshBackup:
					return adb.Result{Out: "null:null,144.0:144.0"}
				case readRefresh:
					return adb.Result{Out: "144.0\n144.0"}
				}
				if cmd == getMatchContentRate && !slices.Contains(got, disableMatchContentRate) {
					return adb.Result{Out: "Match content frame rate type: 1"}
				}
				return adb.Result{Out: matchContentRateNever}
			}}
			if ok := svc.RestoreRenderMode(t.Context(), in); ok != tc.want || !slices.Equal(got, tc.commands) {
				t.Fatalf("RestoreRenderMode = %v, commands %q; want %v, %q", ok, got, tc.want, tc.commands)
			}
		})
	}
}
