package report

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/framerate"
	"modavd/internal/host"
	"modavd/internal/root"
)

// The frame rate each running instance actually shows: SurfaceFlinger's refresh rate and a short timestats sample of
// what it presented, per layer. A user who says "it stutters" cannot tell whether the game draws 15 frames or the
// screen runs at 30 Hz; this says which (ModAVD/ModAVD#180 lets users pick any rate, so the two often differ).
// collect-info.ps1 never had it: a Go-only section and fps\ entries (goOnlySections, goOnlyEntry).

const sectionFrameRate = "实际帧率（SurfaceFlinger 采样）"

// frameRateSample is how long timestats records; the instances are sampled at the same time.
var frameRateSample = 10 * time.Second

// frameRateLockWait: the capture helper holds the lock for one adb command.
var frameRateLockWait = nativeTimeout

type liveSerial struct{ name, serial string }

// frameRateCommand: the display's refresh rate and vsync period, then a timestats sample of frameRateSample seconds
// (cleared first; afterwards the recording is stopped, or started afresh when recorded says that the capture helper
// keeps one). One argument: adbLive joins a shell command's arguments as they are. grep reads to the end, so dumpsys
// gets no broken pipe.
func frameRateCommand(sample time.Duration, recorded bool) []string {
	after := framerate.StopCommand
	if recorded {
		after = framerate.StartCommand + " 2>&1"
	}
	ts := "dumpsys SurfaceFlinger --timestats "
	return []string{"dumpsys SurfaceFlinger 2>/dev/null | grep -E 'refresh-rate|VSYNC period'; " +
		ts + "-disable -clear >/dev/null 2>&1; " +
		ts + "-enable >/dev/null 2>&1 && sleep " + strconv.Itoa(int(sample.Seconds())) + " && " +
		ts + "-dump -maxlayers 5; " + after}
}

func (c *collector) frameRate() error {
	c.section(sectionFrameRate)
	if len(c.liveSerials) == 0 {
		c.L("没有能连上的实例，跳过")
		return nil
	}
	dir := filepath.Join(c.stage, "fps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	c.progress(fmt.Sprintf("正在采样实际帧率（%d 秒）", int(frameRateSample.Seconds())))
	results := make([]adbResult, len(c.liveSerials))
	skipped := make([]bool, len(c.liveSerials))
	busy := make([]bool, len(c.liveSerials))
	var wg sync.WaitGroup
	for i, t := range c.liveSerials {
		wg.Add(1)
		go func(i int, t liveSerial) {
			defer wg.Done()
			// Whoever clears the statistics holds the lock; without it this sample would cut another one short.
			if l, free, err := host.Lock(framerate.LockPath(filepath.Join(c.root, root.LogsDir), t.name), frameRateLockWait); err == nil {
				if !free {
					busy[i] = true
					return
				}
				defer l.Unlock()
			}
			recorded := c.frameRateRecorded(t.name)
			// The identity is rechecked when the sample really starts, not when it was queued:
			// liveAdb passes the gate first, and a stopped instance is not read.
			res, err := c.liveAdb(t.name, t.serial, frameRateSample+nativeTimeout, nil, "shell",
				frameRateCommand(frameRateSample, recorded)...)
			if err != nil {
				skipped[i] = true
				return
			}
			results[i] = res
		}(i, t)
	}
	wg.Wait()
	for i, t := range c.liveSerials {
		if busy[i] {
			c.L(t.name + "：另一次帧率采样还没结束，跳过")
			continue
		}
		if skipped[i] {
			continue
		}
		res := results[i]
		if res.TimedOut {
			c.L(t.name + "：超时，已放弃")
			continue
		}
		text := adbTextMode(decodeText(res.Stdout))
		if netTrim(res.Stderr) != "" {
			text += "\r\n# stderr:\r\n" + adbTextMode(res.Stderr)
		}
		if err := os.WriteFile(filepath.Join(dir, t.name+".txt"), []byte(text), 0o644); err != nil {
			return err
		}
		c.L(t.name + "：" + summarizeFrameRate(decodeText(res.Stdout), frameRateSample, res.ExitCode))
	}
	return nil
}

// frameRateRecorded: the capture helper is keeping the frame rate of the instance name (sectionFrameHistory).
func (c *collector) frameRateRecorded(name string) bool {
	st, err := os.Stat(filepath.Join(c.root, root.LogsDir, framerate.LogName(name)))
	return err == nil && framerate.Recording(st.ModTime(), time.Now())
}

var refreshRateLine = regexp.MustCompile(`refresh-rate\s*:\s*([0-9.]+)\s*Hz`)

// summarizeFrameRate turns the command's output into one line: the refresh rate, then the busiest layers with their
// average frame rate and how even the intervals were (median and 95th percentile of present-to-present).
func summarizeFrameRate(out string, sample time.Duration, exit int) string {
	var parts []string
	if m := refreshRateLine.FindStringSubmatch(out); m != nil {
		parts = append(parts, "屏幕刷新率 "+trimFloat(m[1])+" Hz")
	} else {
		parts = append(parts, "读不到屏幕刷新率")
	}
	layers := framerate.ParseTimestats(out)
	sort.SliceStable(layers, func(i, j int) bool { return layers[i].Frames > layers[j].Frames })
	shown := 0
	for _, l := range layers {
		if l.Frames == 0 || shown == 2 {
			continue
		}
		shown++
		s := fmt.Sprintf("%s %d 秒 %d 帧，平均 %.1f 帧/秒", l.Name, int(sample.Seconds()), l.Frames, l.AverageFPS)
		if med, p95, ok := framerate.Percentiles(l.Intervals); ok {
			s += fmt.Sprintf("，帧间隔中位 %d ms、95%% %d ms", med, p95)
		}
		parts = append(parts, s)
	}
	if shown == 0 {
		if len(layers) == 0 && exit != 0 {
			parts = append(parts, fmt.Sprintf("采样失败，退出码 %d", exit))
		} else {
			parts = append(parts, "采样期间画面没有更新")
		}
	}
	return strings.Join(parts, "；")
}

func trimFloat(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}
