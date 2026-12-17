//go:build windows

package emu

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
)

// A stalled pm must see the step's deadline, including on the last list read.
// The boot context must still work when the step returns.
func TestAfterBootNextDebloatTimeout(t *testing.T) {
	const (
		list     = "pm list packages --user 0"
		disabled = "pm list packages -d --user 0"
		youtube  = "com.google.android.youtube"
		gmail    = "com.google.android.gm"
		already  = "com.google.android.apps.bard"
		budget   = 250 * time.Millisecond
	)
	for _, tc := range []struct {
		name        string
		block       string
		blockAt     int
		catchUp     bool
		wantDisable int
		wantChecks  int
	}{
		{"second list read", list, 2, false, 0, 0},
		{"first disable", "pm disable-user --user 0 " + youtube, 1, false, 1, 1},
		{"verification", disabled, 2, false, 2, 2},
		{"catch-up", "pm disable-user --user 0 " + youtube, 1, true, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var warnings logx.Collector
			var deadline, afterDebloat time.Time
			m := New(r, logx.New(warnings.Sink(), func(_ logx.Level, msg string) {
				if tc.catchUp && strings.Contains(msg, "补做没做完") {
					afterDebloat = time.Now()
				}
			}))
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			if tc.catchUp {
				if err := m.Root.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
					t.Fatal(err)
				}
			}
			fakeNextQemu(t)
			fastDebloatWait(t)
			saved := nextDebloatTimeout
			t.Cleanup(func() { nextDebloatTimeout = saved })
			nextDebloatTimeout, nextDebloatListTimeout = budget, 2*time.Second
			if tc.block == list {
				nextDebloatTimeout, nextDebloatListTimeout = 2*time.Second, budget
			}
			f := &nextBootFake{packages: []string{youtube, gmail, already}, disabled: []string{already}}
			blocked := false
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				cmd := args[len(args)-1]
				if cmd == list && f.listCalls == 0 {
					deadline, _ = ctx.Deadline()
				}
				if cmd == tc.block && f.countExact(cmd)+1 == tc.blockAt {
					blocked = true
					f.cmds = append(f.cmds, cmd)
					if d, ok := ctx.Deadline(); !ok || !d.Equal(deadline) || time.Until(d) > budget {
						t.Fatalf("deadline for %q = %v, want the first list read's deadline %v within %v", cmd, d, deadline, budget)
					}
					<-ctx.Done()
					return 1
				}
				// For initial setup the orientation command follows the
				// debloat step. Catch-up reports its own warning above.
				// Do not charge later boot work, such as E12's /data probe,
				// to the debloat deadline.
				if !tc.catchUp && blocked && strings.Contains(cmd, "wm user-rotation lock") && afterDebloat.IsZero() {
					afterDebloat = time.Now()
				}
				return f.exec(ctx, args, out, stderr)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape,
				time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if !blocked || ctx.Err() != nil || afterDebloat.IsZero() || afterDebloat.Sub(deadline) > time.Second {
				t.Fatalf("blocked=%v, boot error=%v, next boot step at %v (debloat deadline %v)", blocked, ctx.Err(), afterDebloat, deadline)
			}
			if f.countExact(list) != 2 || f.count("pm disable-user") != tc.wantDisable || f.countExact(disabled) != tc.wantChecks {
				t.Fatalf("unexpected commands around the timeout: %q", f.cmds)
			}
			meta := m.Root.InstanceMeta(inst.Index)
			if meta.Has(nextDebloatVersionKey) || jsonTruthy(meta.Get("initialized")) != tc.catchUp {
				t.Fatalf("unexpected record after timeout: %v", meta)
			}
			items := meta.Get("initErrors").Items()
			var msg string
			if tc.catchUp {
				msg = strings.Join(warnings.Messages(), "\n")
				if len(items) != 0 || !strings.Contains(msg, "补做没做完") {
					t.Fatalf("catch-up: initErrors=%v, warnings=%q", items, msg)
				}
			} else {
				if len(items) != 1 || f.index("wm user-rotation lock") <= f.index(tc.block) {
					t.Fatalf("initErrors=%v, commands=%q", items, f.cmds)
				}
				msg, _ = items[0].Str()
			}
			if !strings.Contains(msg, "超时") {
				t.Errorf("missing timeout in %q", msg)
			}
			if tc.block != list && (!strings.Contains(msg, youtube) || !strings.Contains(msg, gmail) || strings.Contains(msg, already)) {
				t.Errorf("wrong unverified packages in %q", msg)
			}
		})
	}
}

// A marker left by an interrupted start is not evidence of a guest reboot.
// Only the changed boot ID on the same QEMU allows the catch-up on adoption.
func TestStartNextDebloatAfterGuestReboot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	i := inst.Index
	if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	fastDebloatWait(t)
	const gmail = "com.google.android.gm"
	f := &nextBootFake{packages: []string{gmail}}
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		if cmd := args[len(args)-1]; strings.HasPrefix(cmd, "pm list packages") || strings.HasPrefix(cmd, "pm disable-user") {
			return f.exec(ctx, args, out, stderr)
		}
		return fakeAdbInProcess(ctx, args, out, stderr)
	}
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")
	savedFind, savedWait, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWait, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = startFindQemu
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	s := &startRun{t: t, m: m, i: i, q: q}
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA, NextRootOff: true})
	start := func(id string) {
		t.Helper()
		s.guestBoot(id)
		res, err := s.start(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.Launched || res.FirstBoot {
			t.Fatalf("expected adoption of an initialized instance: %+v", res)
		}
	}
	for _, owed := range []bool{false, true} {
		if owed {
			s.owedMarker()
		}
		start(testBootA)
		if f.listCalls != 0 || f.count("pm disable-user") != 0 || r.InstanceMeta(i).Has(nextDebloatVersionKey) {
			t.Fatalf("same boot (marker=%v) ran catch-up: %q", owed, f.cmds)
		}
	}
	start(testBootB)
	v, ok := r.InstanceMeta(i).Get(nextDebloatVersionKey).Int()
	if !ok || v != nextDebloatVersion || f.countExact("pm disable-user --user 0 "+gmail) != 1 {
		t.Fatalf("reboot: version=%d (%v), commands=%q", v, ok, f.cmds)
	}
}
