package report

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"time"

	"modavd/internal/framerate"
	"modavd/internal/root"
)

// sectionFrameHistory is the frame rate while the instances ran, from the log the capture helper writes
// (framerate.Sample): the live sample above needs a running instance, and whoever sends a report has usually closed the
// game by then. collect-info.ps1 never had it (goOnlySections, goOnlyEntry).
const sectionFrameHistory = "以前的帧率（运行时每分钟一条）"

const (
	frameHistoryBoots = 10
	frameHistoryApps  = 3
	// frameHistoryFile: a full log is one line over framerate's limit at most.
	frameHistoryFile = 1<<20 + 64<<10
)

var frameHistoryName = regexp.MustCompile(`^(mas_[0-9]+)-fps\.log(?:\.1)?$`)

func (c *collector) frameRateLogs(dir string, files []fs.FileInfo) {
	c.sidecarLogs(dir, files, frameHistoryName, "帧率记录", frameHistoryFile)
}

// frameRateHistory summarizes the logs copied into the package.
func (c *collector) frameRateHistory() error {
	c.section(sectionFrameHistory)
	dir := filepath.Join(c.stage, root.LogsDir)
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var names []string
	for _, e := range entries {
		if m := frameHistoryName.FindStringSubmatch(e.Name()); m != nil && !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	if len(names) == 0 {
		c.L("没有记录（以前的版本不记；装上新版后重新开机才有）")
		return nil
	}
	c.L("画面不动时帧数也会低，不代表卡；逐条记录在 logs 文件夹的 mas_<编号>-fps.log")
	for _, name := range names {
		path := filepath.Join(dir, framerate.LogName(name))
		for _, l := range frameHistoryText(name, readFrameHistory(path+".1", path)) {
			c.L(l)
		}
	}
	return nil
}

// readFrameHistory reads the samples of the logs in order; a line that is not one is skipped.
func readFrameHistory(paths ...string) []framerate.Sample {
	var out []framerate.Sample
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var s framerate.Sample
			if json.Unmarshal(sc.Bytes(), &s) == nil && s.Time != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// frameHistoryMinute is one sample of one app.
type frameHistoryMinute struct {
	at time.Time
	framerate.App
}

// frameHistoryText is the lines of one instance: its last boots, the newest first, each with its busiest apps.
func frameHistoryText(name string, samples []framerate.Sample) []string {
	type boot struct {
		from, to time.Time
		samples  int
		apps     map[string][]frameHistoryMinute
	}
	var boots []*boot
	pid := uint32(0)
	for _, s := range samples {
		at, err := time.Parse(time.RFC3339, s.Time)
		if err != nil {
			continue
		}
		if len(boots) == 0 || s.QemuPID != pid {
			boots = append(boots, &boot{from: at.Add(-time.Duration(s.WindowS) * time.Second), apps: map[string][]frameHistoryMinute{}})
			pid = s.QemuPID
		}
		b := boots[len(boots)-1]
		b.to = at
		b.samples++
		for _, a := range s.Apps {
			b.apps[a.App] = append(b.apps[a.App], frameHistoryMinute{at: at, App: a})
		}
	}
	slices.Reverse(boots)
	var out []string
	for k, b := range boots {
		if k == frameHistoryBoots {
			out = append(out, fmt.Sprintf("%s 更早的 %d 次开机略过", name, len(boots)-k))
			break
		}
		out = append(out, fmt.Sprintf("%s %s 至 %s，%d 条：", name, b.from.Local().Format("2006-01-02 15:04"), b.to.Local().Format("15:04"), b.samples))
		apps := make([]string, 0, len(b.apps))
		frames := map[string]int{}
		for app, minutes := range b.apps {
			apps = append(apps, app)
			for _, m := range minutes {
				frames[app] += m.Frames
			}
		}
		sort.Slice(apps, func(i, j int) bool {
			if frames[apps[i]] != frames[apps[j]] {
				return frames[apps[i]] > frames[apps[j]]
			}
			return apps[i] < apps[j]
		})
		if len(apps) == 0 {
			out = append(out, "  画面没有更新")
		}
		for _, app := range apps[:min(len(apps), frameHistoryApps)] {
			out = append(out, "  "+app+"："+frameHistoryApp(b.apps[app]))
		}
	}
	return out
}

// frameHistoryApp sums up one app's samples of a boot. The first and the last are left out of the frame rates: the app
// was on the screen for only a part of them.
func frameHistoryApp(minutes []frameHistoryMinute) string {
	slow, longest := 0, 0
	for _, m := range minutes {
		slow, longest = slow+m.Slow, max(longest, m.MaxMS)
	}
	whole := minutes
	if len(minutes) >= 3 {
		whole = minutes[1 : len(minutes)-1]
	}
	byFPS := slices.Clone(whole)
	sort.SliceStable(byFPS, func(i, j int) bool { return byFPS[i].FPS < byFPS[j].FPS })
	p95 := make([]int, 0, len(whole))
	for _, m := range whole {
		p95 = append(p95, m.P95MS)
	}
	sort.Ints(p95)
	s := fmt.Sprintf("%d 条，每分钟平均帧率的中位数 %.1f，最低 %.1f（%s）；帧间隔 95%% %d ms", len(minutes),
		byFPS[len(byFPS)/2].FPS, byFPS[0].FPS, byFPS[0].at.Local().Format("15:04"), p95[len(p95)/2])
	if slow > 0 {
		s += fmt.Sprintf("；停顿 %d ms 以上的 %d 次，最长约 %d ms", framerate.SlowMS, slow, longest)
	}
	return s
}
