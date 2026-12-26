//go:build windows

package emu

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

// The second, unrooted boot can settle a revocation without touching guest
// grants again. The actual afterBoot entry and status projection must agree.
func TestAppRootClearedOnUnrootedBoot(t *testing.T) {
	old := host.Process{PID: 4242, Created: 1234}
	later := host.Process{PID: 4242, Created: 1235}
	const cleared = appRootCleared + "4242:1234"
	for _, tc := range []struct {
		name, state, choice       string
		process                   host.Process
		running, generate, settle bool
	}{
		{"off after revocation", cleared, "false", later, true, true, true},
		{"on after revocation", cleared, "true", later, true, false, true},
		{"same process", cleared, "false", old, true, false, false},
		{"partial process", cleared, "false", host.Process{PID: 4242}, true, false, false},
		{"missing process", cleared, "false", host.Process{}, false, false, false},
		{"partial record", appRootCleared + "4242:0", "false", later, true, false, false},
		{"pending", appRootPending, "false", later, true, false, false},
		{"active", appRootActive, "false", later, true, false, false},
		{"invalid choice", cleared, "'broken'", later, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var logs logx.Collector
			m := New(r, logx.New(logs.Sink()))
			noQemuProcesses(t)
			recordNextTune(t)
			fastDebloatWait(t)
			in := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			i := in.Index
			if err := writeInitMetaFixture(m.Root, i, true, "pixel", "", false, "host", nil); err != nil {
				t.Fatal(err)
			}
			m.guestTune().RecordPreinstalledVersion(i)
			withVar(t, &afterBootFindQemu, func(*Manager, int) (host.Process, bool, error) {
				return tc.process, tc.running, nil
			})
			f := &nextBootFake{}
			revoked, rootless := 0, false
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				switch cmd := args[len(args)-1]; cmd {
				case managerList:
					if rootless {
						t.Fatalf("unrooted boot queried root manager: %q", cmd)
					}
					return 0
				case managerUninstall, clearAppGrants:
					if rootless {
						t.Fatalf("unrooted boot changed grants: %q", cmd)
					}
					revoked++
					return 0
				}
				return f.exec(ctx, args, out, stderr)
			}
			ctx := t.Context()
			if tc.generate {
				if err := markAppRoot(in, appRootPending); err != nil {
					t.Fatal(err)
				}
				if restart, err := m.syncAppRoot(ctx, in, old, false, true); err != nil || !restart || revoked != 1 {
					t.Fatalf("simulated rooted revocation did not complete: %t, %v, calls=%d", restart, err, revoked)
				}
			} else if err := markAppRoot(in, tc.state); err != nil {
				t.Fatal(err)
			}
			if state, err := readAppRoot(in); err != nil || state != tc.state {
				t.Fatalf("precondition: state=%q, err=%v", state, err)
			}
			rootless = true
			writeTestFile(t, instsettings.Path(in.Dir), fmt.Sprintf("[guest]\nnext_kernelsu = 'off'\nnext_app_root = %s\n", tc.choice))
			settings := m.bootSettings(in)
			if settings.NextKernelSU != "off" {
				t.Fatal("not the unrooted path")
			}
			result, err := m.afterBoot(ctx, in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
			if err != nil || result.nextRestart {
				t.Fatalf("unrooted boot: %+v, %v", result, err)
			}
			want := tc.state
			if tc.settle {
				want = ""
			}
			state, err := readAppRoot(in)
			if err != nil || state != want {
				t.Errorf("state = %q, want %q; err = %v", state, want, err)
			}
			if a := m.appRootStatus(ctx, in, &tc.process, false); a.CleanupPending == tc.settle {
				t.Errorf("cleanup_pending = %t, want %t", a.CleanupPending, !tc.settle)
			}
			if tc.settle && strings.Contains(strings.Join(logs.Messages(), "\n"), "待清除授权并重启") {
				t.Error("confirmed revocation was still logged as pending")
			}
		})
	}
}
