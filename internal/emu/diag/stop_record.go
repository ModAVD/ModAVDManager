package diag

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	HGDownloadCommand     = "dumpsys activity services com.hypergryph.arknights com.hypergryph.endfield"
	HGDownloadService     = "HGDownloadService"
	HGDownloadTimeout     = 1500 * time.Millisecond
	ShutdownKernelLogMax  = 4 << 20
	ShutdownKernelLogKeep = 5
	ShutdownKernelSuffix  = "-kernel.txt"
	ShutdownKernelMinTime = 500 * time.Millisecond
	GracefulWindowMin     = 14 * time.Second
	BeforeShutdownMin     = time.Second
)

// BeforeShutdownMax and BeforeShutdownGrace bound pre-shutdown recording; tests replace them.
var (
	BeforeShutdownMax   = 3 * time.Second
	BeforeShutdownGrace = time.Second
)

// BeforeShutdownBudget computes the time budget left for pre-shutdown recording.
func BeforeShutdownBudget(elapsed time.Duration) time.Duration {
	return min(BeforeShutdownMax,
		contract.GracefulDeadline-GracefulWindowMin-BeforeShutdownGrace-contract.HomeTimeout-contract.HomeWait-contract.ShutdownSyncTimeout-elapsed)
}

// BeforeShutdown executes step within its computed budget and grace window.
func BeforeShutdown(ctx context.Context, log *logx.Logger, i int, elapsed time.Duration, step func(budget time.Duration)) error {
	if step == nil {
		return nil
	}
	budget := BeforeShutdownBudget(elapsed)
	if budget < BeforeShutdownMin {
		log.Debugf("ModAVD 实例 %d 关机前前面已经用了 %.1f 秒，不再查下载和存内核日志", i, elapsed.Seconds())
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		step(budget)
	}()
	timer := time.NewTimer(budget + BeforeShutdownGrace)
	defer timer.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-timer.C:
		log.Debugf("ModAVD 实例 %d 关机前查下载、存内核日志 %.0f 秒内没做完，不等了，照常关机", i, budget.Seconds())
	}
	return contract.StopCanceled(ctx, i)
}

// RecordBeforeShutdown checks Hypergryph downloads and saves the guest kernel log within budget.
func (s *Service) RecordBeforeShutdown(i int, budget time.Duration, run func(command string, timeout time.Duration) adb.Result,
	now func() time.Time) {
	started := time.Now()
	s.LogHGDownloads(i, run(HGDownloadCommand, min(HGDownloadTimeout, budget)))
	left := budget - time.Since(started)
	if left < ShutdownKernelMinTime {
		s.log().Debugf("ModAVD 实例 %d 关机前没时间存内核日志了（剩 %.1f 秒）", i, left.Seconds())
		return
	}
	res := run(ClocksourceKernelCommand, left)
	path, err := s.SaveShutdownKernelLog(i, res, now())
	if err != nil {
		s.log().Debugf("ModAVD 实例 %d 关机前的客体内核日志没存下: %v", i, err)
		return
	}
	s.log().Debugf("ModAVD 实例 %d 关机前的客体内核日志已存到 %s", i, path)
}

// HGDownload describes one running HGDownloadService record from dumpsys activity services.
type HGDownload struct {
	Package        string
	Component      string
	Foreground     bool
	StartRequested bool
	Bindings       int
	Details        []string
}

var hgRecordDetailKeys = []string{"app=", "isForeground=", "createTime=", "lastActivity=", "startRequested=",
	"restartCount=", "executeNesting="}

const hgDetailMax = 160

// LogHGDownloads logs the parsed HGDownloadService state from res.
func (s *Service) LogHGDownloads(i int, res adb.Result) {
	running, known := ParseHGDownloads(res.Out)
	switch {
	case res.Code != 0 || !known:
		s.log().Debugf("ModAVD 实例 %d 关机前查不了游戏是不是在下载: %s", i,
			contract.OrText(contract.Tail(strings.Join(strings.Fields(res.Out), " "), 200), fmt.Sprintf("退出码 %d", res.Code)))
	case len(running) == 0:
		s.log().Debugf("ModAVD 实例 %d 关机时没有游戏在下载（没有 %s 在跑）", i, HGDownloadService)
	default:
		for _, d := range running {
			s.log().Infof("ModAVD 实例 %d 关机时 %s 在跑：已启动 %v，前台服务 %v，绑定 %d 个；%s", i, d.Component,
				d.StartRequested, d.Foreground, d.Bindings, contract.OrText(strings.Join(d.Details, " | "), "记录里没有别的字段"))
			if d.StartRequested || d.Foreground {
				s.log().Warnf("ModAVD 实例 %d 关机时 %s 正在下载（%s 在跑），这次下载会被打断", i, d.Package, HGDownloadService)
			}
		}
	}
}

var serviceRecordLine = regexp.MustCompile(`^\s*\*\s*(?:(Pending|Restarting|Destroy)\s+)?ServiceRecord\{[0-9a-fA-F]+\s+u\d+\s+([^\s}]+)[^}]*\}`)

// ParseHGDownloads parses `dumpsys activity services` output for active HGDownloadService records.
func ParseHGDownloads(out string) (running []HGDownload, known bool) {
	section := ""
	current := -1
	for _, line := range contract.OutputLines(out) {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(trimmed, "ACTIVITY MANAGER SERVICES") || trimmed == "(nothing)":
			known, current = true, -1
			continue
		case !strings.HasPrefix(trimmed, "*") && strings.HasSuffix(lower, "services:"):
			known, section, current = true, lower, -1
			continue
		}
		if mm := serviceRecordLine.FindStringSubmatch(line); mm != nil {
			current = -1
			component := mm[2]
			if mm[1] != "" || !strings.Contains(strings.ToLower(component), strings.ToLower(HGDownloadService)) ||
				strings.Contains(section, "pending") || strings.Contains(section, "restarting") ||
				strings.Contains(section, "destroying") {
				continue
			}
			current = slices.IndexFunc(running, func(d HGDownload) bool { return d.Component == component })
			if current < 0 {
				pkg, _, _ := strings.Cut(component, "/")
				running = append(running, HGDownload{Package: pkg, Component: component})
				current = len(running) - 1
			}
			continue
		}
		if current < 0 {
			continue
		}
		d := &running[current]
		switch {
		case strings.HasPrefix(trimmed, "* IntentBindRecord"):
			d.Bindings++
			continue
		case strings.HasPrefix(trimmed, "* Client"):
			continue
		case strings.HasPrefix(trimmed, "*"):
			current = -1
			continue
		}
		if strings.Contains(trimmed, "isForeground=true") {
			d.Foreground = true
		}
		if strings.Contains(trimmed, "startRequested=true") {
			d.StartRequested = true
		}
		for _, key := range hgRecordDetailKeys {
			if strings.HasPrefix(trimmed, key) {
				d.Details = append(d.Details, CutRunes(trimmed, hgDetailMax))
				break
			}
		}
	}
	return running, known
}

// CutRunes cuts s to at most n runes, appending "…" when truncated.
func CutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// SaveShutdownKernelLog writes the bounded guest kernel log to logs/mas_<i>-<now>-kernel.txt.
func (s *Service) SaveShutdownKernelLog(i int, res adb.Result, now time.Time) (string, error) {
	if res.Code != 0 || strings.TrimSpace(res.Out) == "" {
		return "", fmt.Errorf("logcat -b kernel -d: %s", contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
	}
	b := ShutdownKernelLogContent(i, res.Out, now, ShutdownKernelLogMax)
	dir := s.Root.LogsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, root.AvdName(i)+"-"+now.Format("20060102-150405")+ShutdownKernelSuffix)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return "", err
	}
	PruneInstanceLogs(dir, i, ShutdownKernelSuffix, ShutdownKernelLogKeep)
	return path, nil
}

// ShutdownKernelLogContent formats the bounded kernel log keeping the newest bytes up to limit.
func ShutdownKernelLogContent(i int, out string, now time.Time, limit int) []byte {
	full := strings.ReplaceAll(out, "\r\n", "\n")
	head := fmt.Sprintf("# 实例 %d 关机前的客体内核日志，读于 %s；来源 adb shell %s\n", i, now.Format(time.RFC3339),
		ClocksourceKernelCommand)
	const note = "# 原文 %d 字节，超过上限 %d 字节，截掉了最旧的 %d 字节\n"
	var b strings.Builder
	b.WriteString(head)
	if len(head)+1+len(full) <= limit {
		b.WriteString("\n")
		b.WriteString(full)
		return []byte(b.String())
	}
	room := max(limit-len(head)-len(fmt.Sprintf(note, len(full), limit, len(full)))-1, 0)
	start := len(full) - room
	if start > 0 && full[start-1] != '\n' {
		if nl := strings.IndexByte(full[start:], '\n'); nl >= 0 && start+nl+1 < len(full) {
			start += nl + 1
		} else {
			for start < len(full) && (full[start]&0xC0) == 0x80 {
				start++
			}
		}
	}
	fmt.Fprintf(&b, note, len(full), limit, start)
	b.WriteString("\n")
	b.WriteString(full[start:])
	return []byte(b.String())
}

// PruneInstanceLogs keeps the newest keep files named mas_<i>-<YYYYMMDD-HHMMSS><suffix> in dir.
func PruneInstanceLogs(dir string, i int, suffix string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(root.AvdName(i)) + `-[0-9]{8}-[0-9]{6}` + regexp.QuoteMeta(suffix) + `$`)
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && re.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, n := range names[min(keep, len(names)):] {
		os.Remove(filepath.Join(dir, n))
	}
}
