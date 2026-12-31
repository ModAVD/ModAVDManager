package diag

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

const (
	clocksourceRead = "cat /sys/devices/system/clocksource/clocksource0/current_clocksource; echo ---; " +
		"cat /sys/devices/system/clocksource/clocksource0/available_clocksource; echo ---; uname -m"
	// ClocksourceScript reads as root: the files are world readable, but SELinux keeps the shell user out of them (seen
	// on the Android 14 image).
	ClocksourceScript = "su 0 sh -c '" + clocksourceRead + "'"
	// NextClocksourceScript is ClocksourceScript for a guest without su (a Play image started without KernelSU). Where
	// SELinux denies the files it still tells the architecture.
	NextClocksourceScript    = clocksourceRead
	ClocksourceTimeout       = 10 * time.Second
	ClocksourceKernelCommand = "su 0 logcat -b kernel -d"
	// NextClocksourceKernelCommand: logd keeps no kernel buffer on a user build, which the Play images are.
	NextClocksourceKernelCommand = "su 0 dmesg"
	ClocksourceKernelTimeout     = 20 * time.Second
	ClocksourceKernelMax         = 4 << 20
	ClocksourceMatchMax          = 256 << 10
	ClocksourceKernelKeep        = 5
	ClocksourceSuffix            = "-clocksource.txt"
)

var clocksourceLine = regexp.MustCompile(`(?i)clocksource|tsc|watchdog|hpet`)
var clocksourceReason = regexp.MustCompile(`(?i)unstable|warp|skew|read-back delay`)
var clocksourceName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// clocksourceSwitch is what the guest kernel prints whenever it changes its clock source.
var clocksourceSwitch = regexp.MustCompile(`clocksource: Switched to clocksource ([A-Za-z0-9_.-]+)`)

// clocksourceWarp: the vCPUs' TSCs were apart when the guest brought them up.
var clocksourceWarp = regexp.MustCompile(`cycles TSC warp|check_tsc_sync_source failed`)

// hostBootOptions reads what Windows was started with (a variable so tests can give their own).
var hostBootOptions = host.ReadBootOptions

// clocksourceAdvice says whether another start helps. Every start of an instance fails alike where Windows runs with
// useplatformclock (ModAVD/ModAVD#888).
func clocksourceAdvice(reasons []string) string {
	if o, err := hostBootOptions(); err == nil && o.PlatformClock() {
		return "Windows 启动选项里打开了 useplatformclock，很可能就是原因，重开实例没有用；用管理员身份运行 " +
			host.PlatformClockFix + "，再重启 Windows"
	}
	if slices.ContainsFunc(reasons, clocksourceWarp.MatchString) {
		return "开机时各核的 TSC 没对齐，重开实例不一定能恢复"
	}
	return "关机再开才恢复"
}

// ClocksourceRecord is the content of .mas_<i>.clocksource.json.
type ClocksourceRecord struct {
	At          string `json:"at"`
	Clocksource string `json:"clocksource"`
	Available   string `json:"available,omitempty"`
	Arch        string `json:"arch,omitempty"`
	X86         bool   `json:"x86"`
	KernelLog   string `json:"kernel_log,omitempty"`
	Error       string `json:"error,omitempty"`
	// Console: the guest did not tell; Clocksource is what its kernel console in the emulator log says.
	Console bool `json:"console,omitempty"`
}

// Fallback reports whether an x86 guest fell back from tsc to another clocksource.
func (r ClocksourceRecord) Fallback() bool {
	return r.X86 && r.Clocksource != "" && r.Clocksource != "tsc" && r.Clocksource != "tsc-early"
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
	s.CheckClocksource(ctx, i, inst.Config, time.Now())
}

// RecordNextClocksource is RecordClocksource for the new engine (ModAVD/ModAVD#821). rooted says whether this boot has
// su; emulatorLog is its emulator log, where the guest's kernel console goes (-show-kernel).
func (s *Service) RecordNextClocksource(ctx context.Context, inst *avd.Instance, rooted bool, emulatorLog string) {
	i := inst.Index
	s.CheckNextClocksource(ctx, i, inst.Config, rooted, emulatorLog, time.Now())
}

// tsc-early is provisional. Give calibration one more second, but don't hold
// up a canceled boot or wait a full adb timeout again (ModAVD/ModAVD#1097).
func (s *Service) readClocksource(ctx context.Context, i int, script string, now time.Time) (adb.Result, time.Time) {
	res := s.Shell(ctx, i, script, ClocksourceTimeout)
	if current, _, _, _ := ParseClocksource(res.Out); current != "tsc-early" {
		return res, now
	}
	select {
	case <-ctx.Done():
		return res, now
	case <-time.After(time.Second):
	}
	// Include starting the private adb server in the retry budget.
	const timeout = 2 * time.Second
	retry, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res = s.Shell(retry, i, script, timeout)
	return res, time.Now()
}

// CheckClocksource reads the clocksource, logs it, saves kernel logs on fallback, and writes the record.
func (s *Service) CheckClocksource(ctx context.Context, i int, cfg *avd.Ini, now time.Time) ClocksourceRecord {
	res, now := s.readClocksource(ctx, i, ClocksourceScript, now)
	return s.checkClocksource(i, cfg, res, "", now, func(rec ClocksourceRecord) (string, []string, error) {
		return s.SaveClocksourceKernelLog(i, rec, func(command string, timeout time.Duration) adb.Result {
			return s.Shell(ctx, i, command, timeout)
		}, now)
	})
}

// CheckNextClocksource is CheckClocksource for the new engine. What the guest does not tell (no su and SELinux in the
// way) is taken from its kernel console in emulatorLog.
func (s *Service) CheckNextClocksource(ctx context.Context, i int, cfg *avd.Ini, rooted bool, emulatorLog string,
	now time.Time) ClocksourceRecord {
	script := NextClocksourceScript
	if rooted {
		script = ClocksourceScript
	}
	res, now := s.readClocksource(ctx, i, script, now)
	return s.checkClocksource(i, cfg, res, emulatorLog, now,
		func(rec ClocksourceRecord) (string, []string, error) {
			if rooted {
				res := s.Shell(ctx, i, NextClocksourceKernelCommand, ClocksourceKernelTimeout)
				if res.Code == 0 && strings.TrimSpace(res.Out) != "" {
					source, lines := "adb shell "+NextClocksourceKernelCommand, contract.OutputLines(res.Out)
					if !slices.ContainsFunc(lines, isClocksourceReason) {
						// The kernel gives a clock up in its first second, and the guest keeps printing: the ring
						// buffer may have lost that line, the emulator log has it. Without it the emulator log
						// would only repeat the lines, unless the ring buffer has lost them all.
						_, early := ConsoleClocksource(emulatorLog)
						if slices.ContainsFunc(early, isClocksourceReason) || len(early) > 0 && !slices.ContainsFunc(lines, clocksourceLine.MatchString) {
							source += "，" + filepath.Base(emulatorLog)
							lines = append(early, lines...)
						}
					}
					return s.writeClocksourceKernelLog(i, rec, source, lines, res.Out, now)
				}
			}
			_, lines := ConsoleClocksource(emulatorLog)
			if len(lines) == 0 {
				return "", nil, errors.New("客体里读不到内核日志，模拟器日志里也没有和时钟有关的内核输出")
			}
			return s.writeClocksourceKernelLog(i, rec, filepath.Base(emulatorLog), lines, "", now)
		})
}

// checkClocksource judges what the guest answered in res; with an emulatorLog, the guest's kernel console there answers
// for a guest that did not. save stores the kernel log on fallback.
func (s *Service) checkClocksource(i int, cfg *avd.Ini, res adb.Result, emulatorLog string, now time.Time,
	save func(ClocksourceRecord) (path string, reasons []string, err error)) ClocksourceRecord {
	rec := ClocksourceRecord{At: now.Format(time.RFC3339)}
	current, available, arch, ok := ParseClocksource(res.Out)
	rec.Available, rec.Arch, rec.X86 = available, arch, X86Guest(arch, cfg)
	if !ok && emulatorLog != "" {
		if current, _ = ConsoleClocksource(emulatorLog); current != "" {
			ok, rec.Console = true, true
			available, rec.Available = "", "" // cat's error at most
		}
	}
	rec.Clocksource = current
	switch {
	case !ok:
		rec.Available = ""
		rec.Error = contract.OrText(contract.Tail(strings.Join(strings.Fields(res.Out), " "), 200), fmt.Sprintf("退出码 %d", res.Code))
		s.log().Warnf("实例 %d 读不到客体时钟源（%s），这次开机不判断", i, rec.Error)
	case !rec.Fallback() && rec.Console:
		s.log().Infof("实例 %d 客体时钟源: %s（客体里读不到，取自模拟器日志里的内核输出）", i, current)
	case !rec.Fallback():
		s.log().Infof("实例 %d 客体时钟源: %s（可选 %s，客体 %s）", i, current, contract.OrText(available, "?"), contract.OrText(arch, "?"))
	default:
		path, reasons, err := save(rec)
		msg := fmt.Sprintf("实例 %d 客体时钟源是 %s，不是 tsc（可选 %s，客体 %s）：这次开机读时钟都要退出到模拟器，"+
			"整体会慢；%s", i, current, contract.OrText(available, "?"), contract.OrText(arch, "?"), clocksourceAdvice(reasons))
		if err != nil {
			rec.Error = errs.LogText(err)
			msg += fmt.Sprintf("；客体内核日志没存下: %v", rec.Error)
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

// ConsoleClocksource reads the emulator log of a new engine's boot, where the guest's kernel console goes: lines are its
// kernel lines about the clock, current the last clock source the kernel switched to ("" when it says none, or only
// the provisional tsc-early of the first second or two). Only the newest guest boot in the log counts.
func ConsoleClocksource(emulatorLog string) (current string, lines []string) {
	f, err := os.Open(emulatorLog)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	size := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if !kernelConsoleLine.Match(sc.Bytes()) {
			continue
		}
		line := strings.TrimSpace(sc.Text())
		if strings.Contains(line, "] Linux version ") { // the guest booted (again)
			current, lines, size = "", nil, 0
		}
		if !clocksourceLine.MatchString(line) {
			continue
		}
		if m := clocksourceSwitch.FindStringSubmatch(line); m != nil {
			current = m[1]
		}
		if size += len(line) + 1; size <= ClocksourceKernelMax {
			lines = append(lines, line)
		}
	}
	if current == "tsc-early" {
		current = ""
	}
	return current, lines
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
		return "", nil, kernelLogError(res)
	}
	return s.writeClocksourceKernelLog(i, rec, "adb shell "+ClocksourceKernelCommand, contract.OutputLines(res.Out), res.Out, now)
}

// isClocksourceReason: a kernel line that says why a clock was given up.
func isClocksourceReason(line string) bool {
	return clocksourceLine.MatchString(line) && clocksourceReason.MatchString(line)
}

// writeClocksourceKernelLog saves the lines about the clock of a guest kernel log, then all of it (none when full is
// empty). source says where it was read.
func (s *Service) writeClocksourceKernelLog(i int, rec ClocksourceRecord, source string, lines []string, full string,
	now time.Time) (path string, reasons []string, err error) {
	var matched []string
	for _, line := range lines {
		if !clocksourceLine.MatchString(line) {
			continue
		}
		matched = append(matched, line)
		if len(reasons) < 3 && isClocksourceReason(line) {
			reasons = append(reasons, contract.Tail(line, 300))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 实例 %d 客体时钟源 %s（可选 %s，客体 %s），读于 %s\n", i, rec.Clocksource, contract.OrText(rec.Available, "?"),
		contract.OrText(rec.Arch, "?"), rec.At)
	fmt.Fprintf(&b, "# 来源: %s；见 ModAVD/ModAVD#110\n\n", source)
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
	if full != "" {
		full = strings.ReplaceAll(full, "\r\n", "\n")
		command, _, _ := strings.Cut(strings.TrimPrefix(source, "adb shell "), "，") // the other source has no full text
		head := fmt.Sprintf("\n=== %s 全文（%d 字节）===\n", command, len(full))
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

func kernelLogError(res adb.Result) error {
	return errs.New(errs.Internal, "无法读取安卓内核日志").WithOutput(fmt.Sprintf("logcat -b kernel -d: %s (exit %d)", contract.Tail(res.Out, 200), res.Code))
}
