package provision

import (
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func oneBoot(firstBoot bool) []contract.Progress {
	evs := []contract.Progress{{Step: "launch", Done: 50}, {Step: "boot", Done: 150}}
	if !firstBoot {
		evs = append(evs, contract.Progress{Step: "vulkan_fix", Done: 151})
	}
	evs = append(evs, contract.Progress{Step: "boot", Done: 200}, contract.Progress{Step: "boot", Done: 620},
		contract.Progress{Step: "vulkan_fix", Done: 615}, contract.Progress{Step: "tune", Done: 840},
		contract.Progress{Step: "ime", Done: 915})
	if firstBoot {
		evs = append(evs, contract.Progress{Step: "first_boot", Done: 950})
	}
	return append(evs, contract.Progress{Step: "done", Message: "实例 6 已就绪（共 45.7 秒）", Done: contract.ProgressTotal})
}

// runCreateProgress feeds a setup's events into a createProgress with plan and returns what it sent. bridgeRounds
// rounds with a cold boot follow the first boot; check adds the bridge round that only finds it installed.
func runCreateProgress(plan []Stage, bridgeRounds int, check bool, bootLog func() string) []contract.Progress {
	var got []contract.Progress
	p := NewProgress(6, plan, bootLog)
	p.OnEvent(func(e contract.Progress) { got = append(got, e) })
	p.Stage("create", "开始")
	for _, ev := range oneBoot(true) {
		p.Boot(ev)
	}
	for range bridgeRounds {
		p.Boot(contract.Progress{Step: "bridge", Total: contract.ProgressTotal})
		for _, ev := range oneBoot(false) {
			p.Boot(ev)
		}
	}
	if check {
		p.Boot(contract.Progress{Step: "bridge", Total: contract.ProgressTotal})
	}
	p.Stage("create_stop", "关机")
	p.Stage("done", "完成")
	return got
}

// checkBar: Done never goes back, stays below 100 % until the last event, which is done at 100 %; the setup's own
// boots never say ready.
func checkBar(t *testing.T, got []contract.Progress) {
	t.Helper()
	last := -1
	for k, e := range got {
		if e.Done < last || e.Total != contract.ProgressTotal {
			t.Fatalf("event %d went back or has the wrong total: %+v", k, got)
		}
		if k < len(got)-1 && (e.Done >= contract.ProgressTotal-9 || e.Step == "done") {
			t.Fatalf("event %d at %d before the end: %+v", k, e.Done, e)
		}
		if strings.Contains(e.Message, "已就绪") {
			t.Fatalf("event %d says ready while creating: %+v", k, e)
		}
		last = e.Done
	}
	if end := got[len(got)-1]; end.Done != contract.ProgressTotal || end.Step != "done" || end.Percent() != 100 {
		t.Fatalf("end %+v", end)
	}
}

// doneAt is the Done of the first event of step.
func doneAt(t *testing.T, got []contract.Progress, step string) int {
	t.Helper()
	for _, e := range got {
		if e.Step == step {
			return e.Done
		}
	}
	t.Fatalf("no %s in %+v", step, got)
	return 0
}

// TestCreateProgress: the bar counts the steps done, weighted by what they take; the boot wait does not move it by
// the clock.
func TestCreateProgress(t *testing.T) {
	got := runCreateProgress(Plan(StageBoot, true, false, false), 0, false, nil)
	checkBar(t, got)
	// the shares follow the stage weights: the boot is about half of a create without the bridge
	total := StagePrepare + StageBoot + StageTune + StageIme + StageFirstBoot + StageVulkanFix + StageShutdown
	for _, c := range []struct {
		step string
		want float64 // seconds done when it starts
	}{
		{"launch", StagePrepare},
		{"vulkan_fix", StagePrepare + StageBoot},
		{"tune", StagePrepare + StageBoot + StageVulkanFix},
		{"first_boot", StagePrepare + StageBoot + StageVulkanFix + StageTune + StageIme},
		{"create_stop", total - StageShutdown},
	} {
		if d, want := doneAt(t, got, c.step), int(float64(contract.ProgressTotal)*c.want/total); d != want {
			t.Errorf("%s starts at %d, want %d", c.step, d, want)
		}
	}
	// the boot wait events (Start counts them by the clock) leave the bar where the launch put it
	for _, e := range got {
		if e.Step == "boot" && e.Done != doneAt(t, got, "launch") {
			t.Errorf("the clock moved the bar: %+v", e)
		}
	}
	if d := doneAt(t, got, "setup"); d != doneAt(t, got, "create_stop") {
		t.Errorf("the end of the boot (%d) is not where the shutdown starts (%d)", d, doneAt(t, got, "create_stop"))
	}
}

// TestCreateProgressBridge: the bridge rounds of a new instance (two with a cold boot, then the check) are part of
// the bar; an unplanned round leaves it where it is; planned ones that do not happen are passed over.
func TestCreateProgressBridge(t *testing.T) {
	planned := runCreateProgress(Plan(StageBoot, true, true, false), 2, true, nil)
	checkBar(t, planned)
	if d := doneAt(t, planned, "bridge"); d < 250 || d > 450 {
		t.Errorf("the bridge starts at %d", d)
	}
	// each cold boot moves the bar like the first boot
	var cold, rounds []int
	for _, e := range planned[slices.IndexFunc(planned, func(e contract.Progress) bool { return e.Step == "bridge" }):] {
		switch e.Step {
		case "launch", "tune":
			cold = append(cold, e.Done)
		case "bridge":
			rounds = append(rounds, e.Done)
		}
	}
	increasing := len(cold) == 4
	for k := 1; k < len(cold); k++ {
		increasing = increasing && cold[k] > cold[k-1]
	}
	if !increasing {
		t.Errorf("the cold boots of the bridge rounds: %v", cold)
	}
	// the check is a stage of its own, just before the shutdown
	if stop := doneAt(t, planned, "create_stop"); len(rounds) != 3 || rounds[2] >= stop || stop-rounds[2] > 10 {
		t.Errorf("bridge rounds start at %v, the shutdown at %d", rounds, doneAt(t, planned, "create_stop"))
	}
	checkBar(t, runCreateProgress(Plan(StageBoot, true, false, false), 2, false, nil)) // two rounds, none planned
	checkBar(t, runCreateProgress(Plan(StageBoot, true, true, false), 3, true, nil))   // one more than planned
	checkBar(t, runCreateProgress(Plan(StageBoot, true, true, false), 1, true, nil))   // the first remount was done before
	skipped := runCreateProgress(Plan(StageBoot, true, true, false), 0, false, nil)
	checkBar(t, skipped)
	if d := doneAt(t, skipped, "create_stop"); d < 900 {
		t.Errorf("the shutdown after bridge rounds that never came starts at %d", d)
	}
	// a resume of an instance that is initialized plans no first-boot setup
	if plan := Plan(StageBoot, false, false, false); slices.ContainsFunc(plan, func(s Stage) bool { return s.Step == "first_boot" }) {
		t.Errorf("plan %+v", plan)
	}
}

// TestCreateProgressBootLog: within the boot wait the emulator's log moves the bar, milestone by milestone, and
// only there.
func TestCreateProgressBootLog(t *testing.T) {
	log := filepath.Join(t.TempDir(), "mas_6.log")
	write := func(s string) {
		if err := os.WriteFile(log, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("INFO | Android emulator version 37.2.10.0\n")
	var got []contract.Progress
	p := NewProgress(6, Plan(StageBoot, true, false, false), func() string { return log })
	p.OnEvent(func(e contract.Progress) { got = append(got, e) })
	p.Stage("create", "开始")
	p.Boot(contract.Progress{Step: "launch", Done: 50})
	launched := got[len(got)-1].Done
	wait := func() int {
		p.Boot(contract.Progress{Step: "boot", Done: 150})
		return got[len(got)-1].Done
	}
	if d := wait(); d != launched {
		t.Fatalf("no milestone yet, the bar moved to %d", d)
	}
	write("Windows Hypervisor Platform accelerator is operational\nINFO | Advertising in: x\n")
	mid := wait()
	if mid <= launched {
		t.Fatalf("console up: %d", mid)
	}
	write("x is operational\nAdvertising in: x\nqemu-system-x86_64-headless.exe: info: qemu_win32_discard_memory: using DiscardVirtualMemory\n")
	guest := wait()
	if guest <= mid {
		t.Fatalf("guest kernel up: %d (console %d)", guest, mid)
	}
	write("x is operational\nAdvertising in: x\nqemu_win32_discard_memory\n" +
		"INFO | ColorBuffer 4 (1280x720 VK_FORMAT_R8G8B8A8_UNORM): driver prefers a dedicated allocation, using one\n" +
		"INFO | Boot completed in 19637 ms\n")
	late := wait()
	total := StagePrepare + StageBoot + StageTune + StageIme + StageFirstBoot + StageVulkanFix + StageShutdown
	booted := int(float64(contract.ProgressTotal) * (StagePrepare + StageBoot) / total)
	if late <= guest || late >= booted {
		t.Fatalf("boot completed in the log: %d (guest %d, booted %d)", late, guest, booted)
	}
	// a log that cannot be read for a moment takes nothing back
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if d := wait(); d != late {
		t.Fatalf("unreadable log: %d, was %d", d, late)
	}
	write("x is operational\nAdvertising in: x\nINFO | Initialized handle: videmulator20060\nINFO | Boot completed in 19637 ms\n")
	// the log is only read in the boot wait: the guest library fixes start their own stage
	p.Boot(contract.Progress{Step: "vulkan_fix", Done: 615})
	p.Boot(contract.Progress{Step: "boot", Done: 150})
	if d := got[len(got)-1].Done; d != booted {
		t.Fatalf("after the boot: %d, want %d", d, booted)
	}
	if BootLogShare(filepath.Join(t.TempDir(), "missing.log")) != 0 || BootLogShare("") != 0 {
		t.Fatal("a missing log has milestones")
	}
}
