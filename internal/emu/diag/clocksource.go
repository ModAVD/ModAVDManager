package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/root"
)

const (
	ClocksourceScript = "su 0 sh -c 'cat /sys/devices/system/clocksource/clocksource0/current_clocksource; echo ---; " +
		"cat /sys/devices/system/clocksource/clocksource0/available_clocksource; echo ---; uname -m'"
	ClocksourceTimeout       = 10 * time.Second
	ClocksourceKernelCommand = "su 0 logcat -b kernel -d"
	ClocksourceKernelTimeout = 20 * time.Second
	ClocksourceKernelMax     = 4 << 20
	ClocksourceMatchMax      = 256 << 10
	ClocksourceKernelKeep    = 5
	ClocksourceSuffix        = "-clocksource.txt"
)

var clocksourceLine = regexp.MustCompile(`(?i)clocksource|tsc|watchdog|hpet`)
var clocksourceReason = regexp.MustCompile(`(?i)unstable|warp|skew|read-back delay`)
var clocksourceName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ClocksourceRecord is the content of .mas_<i>.clocksource.json.
type ClocksourceRecord struct {
	At          string `json:"at"`
	Clocksource string `json:"clocksource"`
	Available   string `json:"available,omitempty"`
	Arch        string `json:"arch,omitempty"`
	X86         bool   `json:"x86"`
	KernelLog   string `json:"kernel_log,omitempty"`
	Error       string `json:"error,omitempty"`
}

// Fallback reports whether an x86 guest fell back from tsc to another clocksource.
func (r ClocksourceRecord) Fallback() bool {
	return r.X86 && r.Clocksource != "" && r.Clocksource != "tsc"
}

// ClocksourcePath is <avd>/.mas_<i>.clocksource.json.
func (s *Service) ClocksourcePath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".clocksource.json")
}

// ParseClocksource parses ClocksourceScript's output.
func ParseClocksource(out string) (current, available, arch string, ok bool) {
	var parts [3][]string
	k := 0
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		if line == "---" {
			if k < 2 {
				k++
			}
			continue
		}
		if line != "" {
			parts[k] = append(parts[k], line)
		}
	}
	if len(parts[0]) == 1 && clocksourceName.MatchString(parts[0][0]) {
		current, ok = parts[0][0], true
	}
	if len(parts[1]) == 1 {
		available = strings.Join(strings.Fields(parts[1][0]), " ")
	}
	if len(parts[2]) == 1 && clocksourceName.MatchString(parts[2][0]) {
		arch = parts[2][0]
	}
	return current, available, arch, ok
}

// X86Guest reports whether the guest architecture is x86/x86_64.
func X86Guest(arch string, cfg *avd.Ini) bool {
	switch a := strings.ToLower(arch); {
	case a == "x86_64" || a == "amd64" || a == "x86" || a == "i386" || a == "i686":
		return true
	case a != "":
		return false
	}
	return contract.BridgeGuestSupported(cfg)
}

// RecordClocksource reads and records the guest clocksource after boot.
func (s *Service) RecordClocksource(ctx context.Context, inst *avd.Instance) {
	i := inst.Index
	s.CheckClocksource(i, inst.Config, func(command string, timeout time.Duration) adb.Result {
		return s.Shell(ctx, i, command, timeout)
	}, time.Now())
}

// CheckClocksource reads the clocksource via run, logs it, saves kernel logs on fallback, and writes the record.
func (s *Service) CheckClocksource(i int, cfg *avd.Ini, run func(command string, timeout time.Duration) adb.Result,
	now time.Time) ClocksourceRecord {
	rec := ClocksourceRecord{At: now.Format(time.RFC3339)}
	res := run(ClocksourceScript, ClocksourceTimeout)
	current, available, arch, ok := ParseClocksource(res.Out)
	rec.Available, rec.Arch, rec.X86 = available, arch, X86Guest(arch, cfg)
	switch {
	case !ok:
		rec.Available = ""
		rec.Error = contract.OrText(contract.Tail(strings.Join(strings.Fields(res.Out), " "), 200), fmt.Sprintf("退出码 %d", res.Code))
		s.log().Warnf("实例 %d 读不到客体时钟源（%s），这次开机不判断", i, rec.Error)
	case !rec.X86 || current == "tsc":
		rec.Clocksource = current
		s.log().Infof("实例 %d 客体时钟源: %s（可选 %s，客体 %s）", i, current, contract.OrText(available, "?"), contract.OrText(arch, "?"))
	default:
		rec.Clocksource = current
		path, reasons, err := s.SaveClocksourceKernelLog(i, rec, run, now)
		msg := fmt.Sprintf("实例 %d 客体时钟源是 %s，不是 tsc（可选 %s，客体 %s）：这次开机读时钟都要退出到模拟器，"+
			"整体会慢，关机再开才恢复", i, current, contract.OrText(available, "?"), contract.OrText(arch, "?"))
		if err != nil {
			rec.Error = err.Error()
			msg += fmt.Sprintf("；客体内核日志没存下: %v", err)
		} else {
			rec.KernelLog = filepath.Base(path)
			msg += "；客体内核日志已存到 " + path
			if len(reasons) > 0 {
				msg += "；原因行: " + contract.PyList(reasons)
			} else {
				msg += "；内核日志里没找到停用 tsc 的原因行"
			}
		}
		s.log().Warnf("%s", msg)
	}
	s.WriteClocksourceRecord(i, rec)
	return rec
}

// WriteClocksourceRecord replaces .mas_<i>.clocksource.json; failures are debug-logged.
func (s *Service) WriteClocksourceRecord(i int, rec ClocksourceRecord) {
	b, err := json.Marshal(rec)
	if err == nil {
		err = os.MkdirAll(s.Root.AvdHome(), 0o755)
	}
	if err == nil {
		err = contract.WriteFileReplace(s.ClocksourcePath(i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		s.log().Debugf("实例 %d 记不下这次开机的时钟源: %v", i, err)
	}
}

// SaveClocksourceKernelLog saves the guest kernel log with clocksource lines promoted to the top.
func (s *Service) SaveClocksourceKernelLog(i int, rec ClocksourceRecord, run func(string, time.Duration) adb.Result,
	now time.Time) (path string, reasons []string, err error) {
	res := run(ClocksourceKernelCommand, ClocksourceKernelTimeout)
	if res.Code != 0 || strings.TrimSpace(res.Out) == "" {
		return "", nil, fmt.Errorf("logcat -b kernel -d: %s", contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
	}
	var matched []string
	for _, line := range contract.OutputLines(res.Out) {
		if !clocksourceLine.MatchString(line) {
			continue
		}
		matched = append(matched, line)
		if len(reasons) < 3 && clocksourceReason.MatchString(line) {
			reasons = append(reasons, contract.Tail(line, 300))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 实例 %d 客体时钟源 %s（可选 %s，客体 %s），读于 %s\n", i, rec.Clocksource, contract.OrText(rec.Available, "?"),
		contract.OrText(rec.Arch, "?"), rec.At)
	fmt.Fprintf(&b, "# 来源: adb shell %s；见 ModAVD/ModAVD#110\n\n", ClocksourceKernelCommand)
	fmt.Fprintf(&b, "=== 和时钟有关的行（clocksource|tsc|watchdog|hpet，不分大小写），共 %d 行 ===\n", len(matched))
	written := 0
	for k, line := range matched {
		if written+len(line)+1 > ClocksourceMatchMax {
			fmt.Fprintf(&b, "……（后面还有 %d 行，超过 %d KB 没写）\n", len(matched)-k, ClocksourceMatchMax>>10)
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		written += len(line) + 1
	}
	full := strings.ReplaceAll(res.Out, "\r\n", "\n")
	head := fmt.Sprintf("\n=== %s 全文（%d 字节）===\n", ClocksourceKernelCommand, len(full))
	room := ClocksourceKernelMax - b.Len() - len(head) - 128
	b.WriteString(head)
	if len(full) > room {
		cut := max(room, 0)
		for cut > 0 && (full[cut]&0xC0) == 0x80 {
			cut--
		}
		b.WriteString(full[:cut])
		fmt.Fprintf(&b, "\n……（超过 %d MB，后面 %d 字节没写）\n", ClocksourceKernelMax>>20, len(full)-cut)
	} else {
		b.WriteString(full)
	}
	dir := s.Root.LogsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", reasons, err
	}
	path = filepath.Join(dir, root.AvdName(i)+"-"+now.Format("20060102-150405")+ClocksourceSuffix)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", reasons, err
	}
	PruneClocksourceLogs(dir, i, ClocksourceKernelKeep)
	return path, reasons, nil
}

// PruneClocksourceLogs keeps the newest keep saved clocksource kernel logs for instance i.
func PruneClocksourceLogs(dir string, i, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(root.AvdName(i)) + `-[0-9]{8}-[0-9]{6}` + regexp.QuoteMeta(ClocksourceSuffix) + `$`)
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
