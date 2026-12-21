package contract

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// Shared progress scale and boot-readiness constants across emu and subpackages.
const (
	// ImportMaxSeconds keeps displayed/estimated import durations readable and integers small.
	ImportMaxSeconds = 100 * 3600

	// ProgressTotal is the per-mille scale shared by start, reclaim, bridgeboot, and overlay progress bars.
	ProgressTotal = 1000

	// DefaultBootTimeout is the default maximum wait for Android to finish booting.
	DefaultBootTimeout = 300 * time.Second

	// BootHistoryMax is how many recent durations boot/reclaim timing medians keep.
	BootHistoryMax = 5

	// BootEstimateShare is the fraction of a span reached when elapsed equals expect.
	BootEstimateShare = 0.85

	// BootOverrunScale controls the asymptotic tail past expect.
	BootOverrunScale = 1.0

	// Boot setup step names shared by bootready, status, afterboot, and overlay.
	ReadyStepBoot   = "boot"
	ReadyStepTune   = "tune"
	ReadyStepSDCard = "sdcard"
)

// ReadyStepText names a setup step in user-facing logs and boot overlay notes.
func ReadyStepText(step string) string {
	switch step {
	case "vulkan_fix":
		return "客体库补丁"
	case "ime":
		return "宿主输入法"
	case "first_boot":
		return "首次开机初始化"
	case ReadyStepSDCard:
		return "等 /sdcard 可写"
	case ReadyStepBoot:
		return "开机收尾"
	}
	return "开机后调优"
}

// BootSetupState summarizes whether an instance's post-boot setup is ready, in progress, or timed out at the cap.
type BootSetupState struct {
	Ready      bool
	Step       string
	Progress   int
	Unfinished string
}

// BridgeBootState tracks a multi-boot execution-bridge startup task so status and the boot overlay stay aligned.
type BridgeBootState struct {
	Round      string `json:"round"`
	Step       string `json:"step"`
	Done       int    `json:"done"`
	SetUp      bool   `json:"set_up"`
	Restarting bool   `json:"restarting"`
}

// BootProgressSnapshot is the per-mille progress published by a running start for the overlay and status.
type BootProgressSnapshot struct {
	Round string
	Step  string
	Done  int
}

// CreateETA lets a card keep counting down between events, including during
// shutdown and when it attaches to another process halfway through a create.
type CreateETA struct {
	EndMS   int64 `json:"end_ms"`
	TotalMS int64 `json:"total_ms"`
}

type Progress struct {
	CreateETA CreateETA `json:"create_eta,omitzero"`
	Step      string    // launch / boot / tune / first_boot / ime / vulkan_fix / done; a game import: precheck / start / estimate / copy / install
	Message   string    // Chinese, for people
	Done      int
	Total     int
	// StepPercent is the local percentage within a reclaim stage (CLI); Done/Total is the whole job.
	StepPercent int `json:"-"`
	// BootComplete distinguishes the end of an individual Android boot from a
	// waiting heartbeat after create has rescaled Done to the whole job.
	BootComplete bool `json:"-"`
	// A game import's copy step (importProgress): the bytes of the current app moved and in all, the bytes per second
	// now and the seconds left for the whole import. Speed and Remaining are 0 while they are not known: no
	// remaining time is made up for a stage that moves no bytes or the first seconds of a transfer.
	DoneBytes, TotalBytes int64
	Speed, Remaining      float64
	// Estimate is the seconds the import is expected to take, on the estimate step before it starts.
	Estimate int
}

// Percent is Done as a whole percentage of Total (0 without a Total).
func (p Progress) Percent() int {
	if p.Total <= 0 {
		return 0
	}
	return max(0, min(100, p.Done*100/p.Total))
}

// ImportDurationText is a time in the words of the dialog and the command line: "不到 1 分钟" below a minute, then
// "约 N 分钟", and from an hour on "约 N 小时 M 分钟" ("约 N 小时" on the hour).
func ImportDurationText(seconds float64) string {
	if !(seconds >= 60) {
		return "不到 1 分钟"
	}
	minutes := int(math.Round(min(seconds, ImportMaxSeconds) / 60))
	if minutes < 60 {
		return fmt.Sprintf("约 %d 分钟", minutes)
	}
	if m := minutes % 60; m > 0 {
		return fmt.Sprintf("约 %d 小时 %d 分钟", minutes/60, m)
	}
	return fmt.Sprintf("约 %d 小时", minutes/60)
}

// ImportEstimateText is the line before the start.
func ImportEstimateText(seconds float64) string {
	return fmt.Sprintf("预计用时：%s", ImportDurationText(seconds))
}

// Line is the message of a progress event for people: while the bytes of a game import move and the transfer has a
// time left to tell, the message is followed by it ("正在导入 …（5 / 10 MiB），剩余约 3 分钟"). The command line and the
// manager (cards, activity list) both show this one, so the time left is worked out and worded in one place; the
// stages that move no bytes (install, start, estimate) have none.
func (p Progress) Line() string {
	if p.Step == "copy" && p.Remaining > 0 {
		return fmt.Sprintf("%s，剩余%s", p.Message, ImportDurationText(p.Remaining))
	}
	return p.Message
}

// EstimatedDone maps elapsed/expect onto [0, span-1], reserving span for real completion.
func EstimatedDone(elapsed, expect time.Duration, span int) int {
	f := max(elapsed.Seconds(), 0) / expect.Seconds()
	share := BootEstimateShare * f
	if f > 1 {
		share = BootEstimateShare + (1-BootEstimateShare)*(1-math.Exp(-(f-1)/BootOverrunScale))
	}
	return min(int(float64(span)*share), span-1)
}

// MedianEstimate returns the median positive finite sample in seconds, or fallback when empty.
func MedianEstimate(seconds []float64, fallback time.Duration) time.Duration {
	s := slices.DeleteFunc(slices.Clone(seconds), func(v float64) bool { return !(v > 0) || math.IsInf(v, 0) })
	if len(s) == 0 {
		return fallback
	}
	slices.Sort(s)
	mid := s[len(s)/2]
	if len(s)%2 == 0 {
		mid = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	d := time.Duration(mid * float64(time.Second))
	if d <= 0 {
		return fallback
	}
	return d
}
