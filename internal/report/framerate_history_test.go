package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/framerate"
)

func frameHistoryLog(t *testing.T, samples ...framerate.Sample) string {
	t.Helper()
	var b strings.Builder
	for _, s := range samples {
		line, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// The report is collected with no instance running: the logs are copied for the selected instances only and summarized.
func TestFrameRateHistory(t *testing.T) {
	at := func(minute int) string {
		return time.Date(2026, 12, 24, 17, minute, 0, 0, time.Local).Format(time.RFC3339)
	}
	game := func(fps float64, p95, slow, longest int) framerate.App {
		return framerate.App{App: "com.example.game", Frames: int(fps * 60), FPS: fps, P50MS: 16, P95MS: p95, Slow: slow, MaxMS: longest}
	}
	logs, stage := t.TempDir(), t.TempDir()
	putDiagnosticFile(t, filepath.Join(logs, "mas_0-fps.log.1"), frameHistoryLog(t,
		framerate.Sample{Time: at(1), QemuPID: 7, WindowS: 60}))
	putDiagnosticFile(t, filepath.Join(logs, "mas_0-fps.log"), "cut off\n"+frameHistoryLog(t,
		framerate.Sample{Time: at(11), QemuPID: 8, WindowS: 60, Apps: []framerate.App{game(3, 16, 1, 1000)}},
		framerate.Sample{Time: at(12), QemuPID: 8, WindowS: 60, Apps: []framerate.App{game(12.3, 100, 40, 500)}},
		framerate.Sample{Time: at(13), QemuPID: 8, WindowS: 60, Apps: []framerate.App{game(59.8, 17, 0, 40), {App: "StatusBar", Frames: 2}}},
		framerate.Sample{Time: at(14), QemuPID: 8, WindowS: 60, Apps: []framerate.App{game(60, 17, 0, 40)}},
		framerate.Sample{Time: at(15), QemuPID: 8, WindowS: 60, Apps: []framerate.App{game(5, 16, 0, 40)}}))
	putDiagnosticFile(t, filepath.Join(logs, "mas_1-fps.log"), frameHistoryLog(t, framerate.Sample{Time: at(1), QemuPID: 9, WindowS: 60}))
	c := &collector{ctx: t.Context(), stage: stage, opt: CollectOptions{Instances: []int{0}}}
	c.frameRateLogs(logs, mustShutdownTimingFiles(t, logs))
	if _, err := os.Stat(filepath.Join(stage, "logs", "mas_1-fps.log")); !os.IsNotExist(err) {
		t.Errorf("an instance that was not selected is in the package: %v", err)
	}
	if err := c.frameRateHistory(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"mas_0 2026-12-24 17:10 至 17:15，5 条：",
		// 59.8 is the middle of the whole minutes 12.3, 59.8 and 60; the first and the last count only for the hitches
		"  com.example.game：5 条，每分钟平均帧率的中位数 59.8，最低 12.3（17:12）；每分钟帧间隔 P95 的中位数 17 ms；停顿 100 ms 以上的 41 次，最长约 1000 ms",
		"mas_0 2026-12-24 17:00 至 17:01，1 条：",
		"  画面没有更新",
	}
	if got := strings.Join(c.lines, "\n"); !strings.HasSuffix(got, strings.Join(want, "\n")) {
		t.Errorf("got\n%s\nwant it to end with\n%s", got, strings.Join(want, "\n"))
	}
}

// A game that hangs for a whole minute has no frames to report, so its sample does not name it.
func TestFrameHistoryHang(t *testing.T) {
	bar := framerate.App{App: "StatusBar", Frames: 1}
	game := framerate.App{App: "com.example.game", Frames: 1800, FPS: 30, P50MS: 33, P95MS: 34, MaxMS: 40}
	other := framerate.App{App: "com.example.other", Frames: 600, FPS: 10, P50MS: 100, P95MS: 100, MaxMS: 90}
	var samples []framerate.Sample
	for k, apps := range [][]framerate.App{{bar}, {game}, {game}, {bar}, {}, {other}, {game, bar}, {game}, {bar}} {
		samples = append(samples, framerate.Sample{Time: time.Date(2026, 12, 24, 13, k, 0, 0, time.Local).Format(time.RFC3339), QemuPID: 1, WindowS: 60, Apps: apps})
	}
	got := strings.Join(frameHistoryText("mas_0", samples)[1:], "\n")
	// 13:03 and 13:04 count as the hang; 13:05 was another app's, 13:00 and 13:08 are before and after the game.
	want := "  com.example.game：6 条，每分钟平均帧率的中位数 30.0，最低 0.0（13:03）；每分钟帧间隔 P95 的中位数 34 ms；有 2 条一帧都没有\n" +
		"  com.example.other：1 条，每分钟平均帧率的中位数 10.0，最低 10.0（13:05）；每分钟帧间隔 P95 的中位数 100 ms"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestFrameRateHistoryNone(t *testing.T) {
	c := &collector{ctx: t.Context(), stage: t.TempDir()}
	putDiagnosticFile(t, filepath.Join(c.stage, "logs", "mas_0-fps.log"), "") // a recording in its first minute
	if err := c.frameRateHistory(); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(c.lines, "\n"); !strings.Contains(out, "没有记录") {
		t.Errorf("summary %q", out)
	}
}

func TestFrameHistoryTextOldBoots(t *testing.T) {
	var samples []framerate.Sample
	for k := range frameHistoryBoots + 2 {
		samples = append(samples, framerate.Sample{Time: time.Unix(int64(k)*3600, 0).Format(time.RFC3339), QemuPID: uint32(k + 1), WindowS: 60})
	}
	got := frameHistoryText("mas_0", samples)
	if last := got[len(got)-1]; last != "mas_0 更早的 2 次开机略过" {
		t.Errorf("last line %q", last)
	}
	if first := fmt.Sprint(time.Unix(int64(frameHistoryBoots+1)*3600, 0).Format("15:04")); !strings.Contains(got[0], "至 "+first) {
		t.Errorf("the newest boot is not first: %q", got[0])
	}
}
