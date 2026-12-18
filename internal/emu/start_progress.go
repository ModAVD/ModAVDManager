package emu

import (
	"sync"
	"time"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
)

// Progress values: one scale for the whole call so they only ever grow (MCP requires strictly increasing progress).
// The boot wait spreads over bootProgressFrom..bootProgressTo by the instance's recent boot times (emuboot.WaitDone).
const (
	progressTotal      = contract.ProgressTotal
	progressLaunch     = 50
	bootProgressFrom   = emuboot.WaitFrom
	bootProgressTo     = emuboot.WaitTo
	progressBooted     = 610
	progressVulkanFix  = 615
	progressTune       = 620
	progressIme        = 700
	progressFirstBoot  = 800
	bootReportInterval = 5 * time.Second
	// how long a start waits for a boot lock nobody should hold (the start lock is ours)
	bootLockWait = 10 * time.Second
)

// bootTickInterval: how often the boot wait moves the bar (it names the time waited at least every bootReportInterval
// when the bar stands still).
const bootTickInterval = time.Second

// progressor sends Progress to the caller with Done strictly increasing.
type progressor struct {
	fn   func(Progress)
	last int
	// ready, once the setup of the boot has begun (Start), is told which step of it is running (readyTracker);
	// lazyReady starts it for a take-over at the first real work (needReady)
	ready     *readyTracker
	lazyReady func() *readyTracker
	lastStep  string // the last of those steps that was emitted
	// pub, when set, publishes every value sent (emuboot.go: the boot screen and status show the same bar), also
	// when fn is nil
	pub func(step string, done int)
	// bootExpect: how long the boot wait is expected to take (emuboot.WaitDone); zero: the default estimate
	bootExpect time.Duration
	// bootTick: how often the boot wait moves the bar; zero: bootTickInterval
	bootTick time.Duration
	// mu: the after-boot setup runs its steps in parallel lanes (afterBoot), each of which may report
	mu sync.Mutex
}

// readyPercent tells the setup's record that done of total after-boot steps are done.
func (p *progressor) readyPercent(done, total int) {
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.ready.Percent(done, total)
	}
}

func (p *progressor) emit(step, msg string, done int) {
	p.emitProgress(Progress{Step: step, Message: msg, Done: done})
}

func (p *progressor) emitBootComplete(msg string) {
	p.emitProgress(Progress{Step: "boot", Message: msg, Done: progressBooted, BootComplete: true})
}

func (p *progressor) emitProgress(event Progress) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	step, done := event.Step, event.Done
	switch step {
	case "vulkan_fix", "tune", "ime", "first_boot":
		p.lastStep = step
		p.ready.Step(step)
	}
	if p.fn == nil && p.pub == nil {
		return
	}
	if done <= p.last {
		done = p.last + 1
	}
	if step != "done" && done >= progressTotal {
		done = progressTotal - 1
	}
	if done > progressTotal {
		done = progressTotal
	}
	p.last = done
	if p.pub != nil {
		p.pub(step, done)
	}
	if p.fn != nil {
		event.Done, event.Total = done, progressTotal
		p.fn(event)
	}
}

// needReady starts the record of a take-over that finds it has real work to do (the instance is not initialized, or the
// host input method is installed or replaced), if it has none yet.
func (p *progressor) needReady() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ready == nil && p.lazyReady != nil {
		p.ready, p.lazyReady = p.lazyReady(), nil
		p.ready.Step(p.lastStep)
	}
}

// readySDCard tells the record the setup waits for /sdcard (readyTracker.sdcard).
func (p *progressor) readySDCard() {
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.ready.Sdcard()
	}
}

// readyStep tells the record the step the setup is at.
func (p *progressor) readyStep(step string) {
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.ready.Step(step)
	}
}
