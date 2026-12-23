package diag

import (
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/errs"
)

// kernelConsoleLine is a guest kernel console line ("[    1.234567] ..."), which the new engine's log has
// (-show-kernel, launch_next.go). LogTail leaves them out: the failure message keeps the engine's own lines, the
// kernel's stay in the log and the problem report.
var kernelConsoleLine = regexp.MustCompile(`^\s*\[\s*\d+\.\d+\]`)

// LogTail returns the last n non-empty non-kernel lines of the log, reading at most 64 KiB.
func LogTail(path string, n int) string {
	return LogTailFrom(path, 0, n)
}

// LogTailFrom is LogTail over what was appended at or after from (a launch's
// output, leaving an older log out). A file that did not grow past from has
// nothing to show: its old content is not this run's.
func LogTailFrom(path string, from int64, n int) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= from {
		return ""
	}
	const window = 64 << 10
	start := from
	if st.Size()-start > window {
		start = st.Size() - window
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	var lines []string
	for _, line := range contract.OutputLines(strings.ToValidUTF8(string(b), "\uFFFD")) {
		if strings.TrimSpace(line) != "" && !kernelConsoleLine.MatchString(line) {
			lines = append(lines, line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// LogSize is path's size now, 0 when it does not exist or cannot be read.
func LogSize(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return 0
}

// emulatorMemoryMarkers are what the emulator writes before it quits for lack of host memory: util/oslib-win32.c and
// oslib-posix.c (the guest RAM does not fit in what the host can still commit), exec.c (the guest RAM could not be set
// up), qemu_oom_check and android/utils (any other allocation).
var emulatorMemoryMarkers = []string{
	"Insufficient RAM free for launching emulator",
	"cannot set up guest memory",
	"Failed to allocate memory",
	"PANIC: not enough memory",
}

// bootOutOfMemory: the emulator log of this boot (a new file per boot) says the host could not give it memory.
func bootOutOfMemory(logPath string) bool {
	for _, marker := range emulatorMemoryMarkers {
		if FileContains(logPath, marker) {
			return true
		}
	}
	return false
}

// whpxAccessDenied matches what the emulator writes when Windows refuses to create its virtual machine with access
// denied (ModAVD/ModAVD#301): qemu's WHPX setup, WHvCreatePartition or WHvSetupPartition returning E_ACCESSDENIED
// ("WHPX: Failed to setup partition, hr=80070005"). Seen while a game with kernel anti-cheat (EA AntiCheat) ran, the
// acceleration check passing; once the game had quit, the next boot worked. Other hr values of these calls have other
// causes and stay ordinary failures, as does every other WHPX message. report/collect.go has the same pattern.
var whpxAccessDenied = regexp.MustCompile(`(?i)WHPX: Failed to (?:create|setup) partition, hr=(?:0x)?80070005\b`)

// bootHypervisorDenied: the emulator log of this boot says Windows refused to create the virtual machine
// (whpxAccessDenied).
func bootHypervisorDenied(logPath string) bool {
	if logPath == "" {
		return false
	}
	b, err := os.ReadFile(logPath)
	return err == nil && whpxAccessDenied.Match(b)
}

// hypervisorDeniedAdvice is what to do about a boot whose virtual machine Windows refused: no setting of ours helps,
// and the user's games are left alone.
const hypervisorDeniedAdvice = "先退出带反作弊的游戏（比如用 EA AntiCheat 的），它的反作弊后台服务还在的话也关掉，再开机，不用重启电脑；" +
	"没开这类游戏的话，看看安全软件有没有拦着虚拟化"

// hypervisorDenied is e with hypervisorDeniedAdvice and the reason HypervisorAccessDenied, for callers (AUTO-MAS)
// that show it and try again later rather than count an ordinary failure.
func hypervisorDenied(e *errs.Error) error {
	return errs.WithDetail(e.WithAdvice(hypervisorDeniedAdvice), errs.Reason, errs.HypervisorAccessDenied)
}

// BootTimeoutError is the boot wait's error when Android did not finish booting within timeout: a timeout, which
// names Windows refusing the virtual machine when the emulator log of this boot says so (bootHypervisorDenied).
func BootTimeoutError(i int, timeout time.Duration, logsDir, logPath string) error {
	if bootHypervisorDenied(logPath) {
		return hypervisorDenied(errs.Newf(errs.Timeout, "ModAVD 实例 %d 启动超时（%.0f 秒内安卓没有启动完成）："+
			"模拟器日志里 Windows 拒绝了创建虚拟机（WHPX 返回拒绝访问，hr=80070005），多半是电脑上开着带内核级反作弊的游戏，或者安全软件在阻止；日志见 %s",
			i, timeout.Seconds(), logsDir))
	}
	return errs.Newf(errs.Timeout, "ModAVD 实例 %d 启动超时（%.0f 秒内安卓没有启动完成），日志见 %s", i, timeout.Seconds(), logsDir)
}

// EmulatorExitedError is the error of a boot whose emulator.exe exited before qemu showed up (code: its exit code, or
// "未知"): Windows refusing the virtual machine (bootHypervisorDenied) or insufficient memory (bootOutOfMemory) when
// its log says so, else launch failed. Host memory is not checked before a boot, so this is where a boot that does
// not get its memory is told apart.
func EmulatorExitedError(i int, code, logPath string) error {
	if bootHypervisorDenied(logPath) {
		return hypervisorDenied(errs.Newf(errs.LaunchFailed, "ModAVD 实例 %d 启动失败：Windows 拒绝了创建虚拟机（WHPX 返回拒绝访问，hr=80070005），"+
			"多半是电脑上开着带内核级反作弊的游戏，或者安全软件在阻止（emulator.exe 退出码 %s）：%s", i, code, LogTail(logPath, 8)))
	}
	if bootOutOfMemory(logPath) {
		return errs.Newf(errs.InsufficientMemory, "ModAVD 实例 %d 启动失败：电脑内存不足，模拟器分不到实例的内存（emulator.exe 退出码 %s）：%s",
			i, code, LogTail(logPath, 8)).WithAdvice("请关闭部分程序、调小实例内存，或调大虚拟内存（页面文件）")
	}
	return errs.WithBootResult(
		errs.Newf(errs.LaunchFailed, "ModAVD 实例 %d 启动失败（emulator.exe 退出码 %s）：%s", i, code, LogTail(logPath, 8)),
		errs.BootResultEmulatorExitedBeforeBoot)
}

// FileContains reports whether the file holds needle (the emulator log's modavd_ime line).
func FileContains(path, needle string) bool {
	if path == "" {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), needle)
}
