//go:build windows

package emu

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// adbLogCommands is the fake adb log as one string per command (its args joined).
func adbLogCommands(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(os.Getenv(fakeAdbLogEnv))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if json.Unmarshal([]byte(line), &args) == nil {
			out = append(out, strings.Join(args, " "))
		}
	}
	return out
}

// adbPortArg is the private adb server port of a command (another root, another port).
var adbPortArg = regexp.MustCompile(`-P [0-9]+ `)

// firstIndex is the index of the first command containing sub, -1 when none.
func firstIndex(cmds []string, sub string) int {
	return slices.IndexFunc(cmds, func(c string) bool { return strings.Contains(c, sub) })
}

// The tuning of an initialized instance runs in lanes: the merged guest shells are sent, the clock source is still
// read after every other step, /sdcard is waited for alongside (and not once more after the setup), and the result is
// the serial one's.
func TestStartLanesKeepOrderAndWaitSDCardAlongside(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	res, err := s.start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cmds := adbLogCommands(t)
	clock := firstIndex(cmds, "current_clocksource")
	if clock < 0 {
		t.Fatalf("clock source never read: %q", cmds)
	}
	for _, sub := range []string{"svc wifi enable", "hide_error_dialogs", "REQUEST_INSTALL_PACKAGES", "SurfaceFlinger 1004",
		"dirty_expire_centisecs", "page_reporting_order"} {
		if k := firstIndex(cmds, sub); k < 0 || k > clock {
			t.Errorf("%q at %d, clock source at %d", sub, k, clock)
		}
	}
	// merged shells
	net := firstIndex(cmds, "svc wifi enable")
	if net < 0 || !strings.Contains(cmds[net], " daemon") || !strings.Contains(cmds[net], statusMarker) {
		t.Errorf("network shell: %q", cmds[max(net, 0)])
	}
	if k := firstIndex(cmds, "hide_error_dialogs"); k < 0 || !strings.Contains(cmds[k], "network_watchlist_enabled 0") {
		t.Errorf("settings shell not merged: %q", cmds)
	}
	// /sdcard: probed before the clock source, never after it
	probes := 0
	for k, c := range cmds {
		if strings.Contains(c, sdcardProbeMarker) {
			probes++
			if k > clock {
				t.Errorf("/sdcard probed after the setup (%d > %d)", k, clock)
			}
		}
	}
	if probes == 0 {
		t.Error("/sdcard never probed")
	}
	if res.FirstBoot {
		t.Errorf("result: %+v", res)
	}
}

// The serial order (a new instance, or afterBootParallel off) sends the same guest commands as the lanes, /sdcard
// after the setup.
func TestStartSerialSendsTheSameCommands(t *testing.T) {
	run := func(parallel bool) (kept []string, res *StartResult) {
		// a subtest each: the fake qemu of one run is gone before the other (it would count against the host's spare)
		t.Run(fmt.Sprintf("parallel=%t", parallel), func(t *testing.T) { kept, res = startCommands(t, parallel) })
		return kept, res
	}
	serial, rs := run(false)
	lanes, rl := run(true)
	if rs == nil || rl == nil {
		t.FailNow()
	}
	if !slices.Equal(serial, lanes) {
		t.Errorf("serial and lanes differ:\nonly serial %q\nonly lanes  %q", minusAll(serial, lanes), minusAll(lanes, serial))
	}
	if rs.HostIME != rl.HostIME || rs.FirstBoot != rl.FirstBoot || (rs.LogcatFile == "") != (rl.LogcatFile == "") {
		t.Errorf("results differ: %+v / %+v", rs, rl)
	}
}

// startCommands runs a start with the lanes on or off and returns the guest commands it sent, sorted, without the
// /sdcard probes.
func startCommands(t *testing.T, parallel bool) ([]string, *StartResult) {
	withVar(t, &afterBootParallel, parallel)
	s := newStartRun(t)
	setCap(t, time.Hour)
	res, err := s.start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cmds := adbLogCommands(t)
	if !parallel {
		clock := firstIndex(cmds, "current_clocksource")
		if probe := firstIndex(cmds, sdcardProbeMarker); probe < clock {
			t.Errorf("serial: /sdcard probed at %d, before the setup ended (%d)", probe, clock)
		}
	}
	var kept []string
	for _, c := range cmds {
		if !strings.Contains(c, sdcardProbeMarker) {
			kept = append(kept, adbPortArg.ReplaceAllString(c, "-P N "))
		}
	}
	slices.Sort(kept)
	return kept, res
}

// A stop seen by one lane ends the others at their next step, and the /sdcard wait with them.
func TestWaitSDCardUntilHalts(t *testing.T) {
	s := newStartRun(t)
	t.Setenv(fakeAdbSdcardFailEnv, "1")
	t0 := time.Now()
	calls := 0
	ok := s.m.waitSDCardUntil(context.Background(), s.i, func() bool { calls++; return calls > 2 })
	if ok || time.Since(t0) > 10*time.Second {
		t.Errorf("ok %t after %v", ok, time.Since(t0))
	}
	t.Setenv(fakeAdbSdcardFailEnv, "")
	if !s.m.waitSDCardUntil(context.Background(), s.i, func() bool { return false }) {
		t.Error("a writable /sdcard not seen")
	}
}

func TestCutStatus(t *testing.T) {
	before, status := cutStatus("started 12\n" + statusMarker + "\nwatchers: 34\n")
	if before != "started 12\n" || status != "watchers: 34\n" {
		t.Errorf("%q / %q", before, status)
	}
	if before, status := cutStatus("adb: device offline"); before != "adb: device offline" || status != "" {
		t.Errorf("no marker: %q / %q", before, status)
	}
	if got := withStatus("su 0 sh /x daemon 4", "/x"); got != "su 0 sh /x daemon 4; echo "+statusMarker+"; su 0 sh /x status" {
		t.Errorf("withStatus %q", got)
	}
}

func TestSleepUntilReported(t *testing.T) {
	withVar(t, &bootReportPoll, 10*time.Millisecond)
	t0 := time.Now()
	n := 0
	if !sleepUntilReported(context.Background(), 5*time.Second, func() bool { n++; return n >= 3 }) {
		t.Fatal("false")
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("not cut short: %v", d)
	}
	t0 = time.Now()
	if !sleepUntilReported(context.Background(), 200*time.Millisecond, func() bool { return false }) {
		t.Fatal("false")
	}
	if d := time.Since(t0); d < 180*time.Millisecond {
		t.Errorf("woke early: %v", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepUntilReported(ctx, time.Second, func() bool { return false }) {
		t.Error("true after cancel")
	}
}

// minusAll is a with one occurrence of each item of b taken away.
func minusAll(a, b []string) []string {
	left := slices.Clone(a)
	for _, s := range b {
		if k := slices.Index(left, s); k >= 0 {
			left = slices.Delete(left, k, k+1)
		}
	}
	return left
}
