package provision

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"

	"modavd/internal/emu/contract"
)

// Stage is one stretch of the setup: from the Progress step that starts it to the one that starts the next.
type Stage struct {
	Step    string
	Seconds float64 // the seconds it usually takes; used for both the bar and ETA
}

// What the stages of the setup usually take, in seconds. Measured on real creates (11-02: two with --no-bridge;
// 11-03: one with --no-bridge, one with the bridge): the first boot of a new instance 25–45 s, a cold boot 16–18 s,
// the tuning 1–2 s, the host IME and the steps after it 2–3 s, the first-boot setup 3 s, the guest Vulkan fix 13–14 s
// (most of it waiting for the framework after the zygote restart), the shutdown 5–8 s. The bridge on a new instance
// takes two rounds with a cold boot each, then a check: the first remount turns verity off (27 s with its
// shutdown), the install (12 s with its shutdown), the check that finds it installed (1 s, no boot). Since 11-15 a cold
// boot mounts the guest library fixes during the boot (earlyGuestFixes, the boot itself still 17 s): only the check
// after it is left (StageFixCheck); the first boot of a new instance mounts them right after the boot as before.
const (
	StagePrepare     = 2.0  // the checks before the launch (and starting the private adb server)
	StageBoot        = 35.0 // from the launch until Android has booted, the first boot of a new instance
	StageColdBoot    = 17.0 // the same for a later boot (a bridge round's, a resume's)
	StageTune        = 1.5
	StageIme         = 2.5
	StageFirstBoot   = 3.0
	StageVulkanFix   = 13.5
	StageFixCheck    = 0.5  // the guest library fixes after a cold boot: found mounted already
	StageRemount     = 27.0 // the bridge's first round: the first remount and the shutdown
	StageBridge      = 12.0 // its second: the install and the shutdown
	StageBridgeCheck = 1.0  // its last: the check that finds it installed
	StageShutdown    = 6.0
)

// Plan is the stages of a setup: one boot (boot is its wait; with the first-boot setup unless the instance is
// initialized), the bridge rounds of a new instance when the bridge is installed, the shutdown. An instance whose
// first remount is done (a resume) needs one round fewer: the shutdown passes over the rest.
func Plan(boot float64, firstBoot, bridge, linux bool) []Stage {
	// afterBoot on stock Linux only runs firstBoot and orientation. Orientation
	// has no separate event and is timed with the preceding stage.
	if linux {
		plan := []Stage{{"create", StagePrepare}, {"launch", boot}}
		if firstBoot {
			plan = append(plan, Stage{"first_boot", StageFirstBoot})
		}
		return append(plan, Stage{"create_stop", StageShutdown})
	}
	plan := append([]Stage{{"create", StagePrepare}}, bootStages(boot, firstBoot)...)
	if bridge {
		plan = append(plan, bridgeRound(StageRemount)...)
		plan = append(plan, bridgeRound(StageBridge)...)
		plan = append(plan, Stage{"bridge", StageBridgeCheck})
	}
	return append(plan, Stage{"create_stop", StageShutdown})
}

// bootStages are the stages of one boot of the setup, by the steps Start reports; boot is the wait for Android. The
// guest library fixes come first after the boot (afterBoot); a boot with the first-boot setup is the only one that
// mounts them there, the others did during the boot.
func bootStages(boot float64, firstBoot bool) []Stage {
	fix := StageFixCheck
	if firstBoot {
		fix = StageVulkanFix
	}
	s := []Stage{{"launch", boot}, {"vulkan_fix", fix}, {"tune", StageTune}, {"ime", StageIme}}
	if firstBoot {
		s = append(s, Stage{"first_boot", StageFirstBoot})
	}
	return s
}

// bridgeRound is a round of the bridge install that changes the guest: the script (and the shutdown), then a cold
// boot.
func bridgeRound(script float64) []Stage {
	return append([]Stage{{"bridge", script}}, bootStages(StageColdBoot, false)...)
}

// bootMilestones are lines the emulator writes to its log while Android boots, in that order, with the share of the
// boot wait that has passed when each appears. Measured 11-03 on the first boot of a new instance and two cold boots:
// 0.24 / 0.11 / 0.12 for the first two, 0.43 / 0.54 / 0.56, 0.65 / 0.58 / 0.61. The emulator's "Initialized handle"
// only comes after Android has booted.
var bootMilestones = []struct {
	text  string
	share float64
}{
	{" is operational", 0.1},                       // the accelerator (WHPX ...): qemu's machine is up
	{"Advertising in:", 0.15},                      // the emulator's console and gRPC are up
	{"qemu_win32_discard_memory", 0.45},            // the guest kernel reports free pages to the balloon
	{"driver prefers a dedicated allocation", 0.6}, // the guest's first screen buffer (only some GPU drivers say so)
	{"Boot completed in", 0.95},                    // Android says it has booted
}

// BootLogShare is the share of the boot wait the emulator log at path shows done (0 when unreadable). Only the
// start of the log is read: the milestones come long before the log grows large.
func BootLogShare(path string) float64 {
	if path == "" {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 512<<10))
	if err != nil {
		return 0
	}
	share := 0.0
	for _, ms := range bootMilestones {
		if bytes.Contains(b, []byte(ms.text)) {
			share = max(share, ms.share)
		}
	}
	return share
}

// Progress turns the Progress of the setup's boots into one bar by completed stages (Timing adds elapsed time)
// (its own steps besides Start's: create, setup at the end of each boot, bridge, create_stop, done):
// the setup is a list of stages (Plan) weighted by what they usually take, and the step that starts a stage
// completes every stage before it. Within the boot wait the emulator's log tells how far the boot got
// (bootMilestones). A planned stage that does not happen counts as done once a later one starts; work the plan does
// not have (a bridge round more than planned) leaves the bar where it is. It never goes back, and it stays below
// 100 % until the setup is done. Done is per mille of contract.ProgressTotal.
type Progress struct {
	i       int
	fn      func(contract.Progress)
	bootLog func() string // the emulator log of the boot under way ("" when unknown)
	plan    []Stage
	pos     int     // the stage under way; len(plan) when all are done
	part    float64 // the share of plan[pos] done (the boot wait only)
}

// next is the index of the first stage from pos on whose step is one of steps, -1 when there is none.
func (p *Progress) next(steps ...string) int {
	for k := p.pos; k < len(p.plan); k++ {
		if slices.Contains(steps, p.plan[k].Step) {
			return k
		}
	}
	return -1
}

// advance makes stage k the one under way (every stage before it done).
func (p *Progress) advance(k int) {
	if k > p.pos {
		p.pos, p.part = k, 0
	}
}

// done is how much of the plan is done, per mille.
func (p *Progress) Done() int {
	var done, total float64
	for k, s := range p.plan {
		total += s.Seconds
		if k < p.pos {
			done += s.Seconds
		}
	}
	if p.pos < len(p.plan) {
		done += p.part * p.plan[p.pos].Seconds
	}
	if total == 0 {
		return 0
	}
	return int(float64(contract.ProgressTotal) * done / total)
}

// stage reports that step of the setup itself started ("create", "create_stop", "done").
func (p *Progress) Stage(step, msg string) {
	if step == "done" {
		p.pos = len(p.plan)
	} else if k := p.next(step); k >= 0 {
		p.advance(k)
	}
	p.send(step, msg, false)
}

// boot is the Progress of the boots inside the setup.
func (p *Progress) Boot(ev contract.Progress) {
	step, msg := ev.Step, ev.Message
	switch step {
	case "boot":
		// the boot wait (Start counts it by the clock) or its end (the tuning that follows starts the next stage)
		if !ev.BootComplete && p.pos < len(p.plan) && p.plan[p.pos].Step == "launch" && p.bootLog != nil {
			p.part = max(p.part, BootLogShare(p.bootLog()))
		}
	case "done":
		// one boot's setup is over: so is everything before the next bridge round or the shutdown. Not "ready":
		// the instance is still being created.
		step, msg = "setup", fmt.Sprintf("实例 %d 这次开机后的设置做完了", p.i)
		if k := p.next("bridge", "create_stop"); k >= 0 {
			p.advance(k)
		}
	default:
		if k := p.next(step); k >= 0 {
			p.advance(k)
		}
	}
	p.send(step, msg, ev.BootComplete && step == "boot")
}

// send reports the bar. It never goes back (stages only advance, the boot milestones only add up) and stays below
// 100 % until done: the shutdown is the last stage, and only done completes it.
func (p *Progress) send(step, msg string, bootComplete bool) {
	done := p.Done()
	if step == "done" {
		done = contract.ProgressTotal
	}
	if p.fn != nil {
		p.fn(contract.Progress{Step: step, Message: msg, Done: done, Total: contract.ProgressTotal, BootComplete: bootComplete})
	}
}

// NewProgress maps the selected stages and individual boot events onto a single bar.
func NewProgress(i int, plan []Stage, bootLog func() string) *Progress {
	return &Progress{i: i, plan: plan, bootLog: bootLog}
}
func (p *Progress) OnEvent(fn func(contract.Progress)) { p.fn = fn }
func (p *Progress) Position() int                      { return p.pos }

// PausedAt reports a failed stage's cleanup without claiming forward progress.
func (p *Progress) PausedAt(step, message string) { p.send(step, message, false) }

// NextPlan describes ordinary Next initialization and its optional extra boot.
func NextPlan(boot float64, extended bool) []Stage {
	plan := []Stage{{"create", StagePrepare}, {"launch", boot}}
	if extended {
		plan = append(plan, Stage{"ksu-install", StageTune}, Stage{"ksu-restart", StageShutdown}, Stage{"launch", StageColdBoot})
	}
	return append(plan, Stage{"first_boot", StageFirstBoot}, Stage{"ime", StageIme}, Stage{"create_stop", StageShutdown})
}
