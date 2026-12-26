package diag

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

const (
	BootDiagSuffix = "-bootfail"
	BootDiagTotal  = 30 * time.Second
	BootDiagKeep   = 3
)

// BootDiagItem describes one file captured into a failed-boot directory.
type BootDiagItem struct {
	File    string
	Args    []string
	Timeout time.Duration
}

// BootDiagItems lists the guest diagnostics collected when a boot fails.
var BootDiagItems = []BootDiagItem{
	{"logcat.txt", []string{"logcat", "-d", "-b", "all"}, 15 * time.Second},
	{"dmesg.txt", []string{"shell", "su 0 dmesg || dmesg"}, 5 * time.Second},
	{"getprop.txt", []string{"shell", "getprop"}, 5 * time.Second},
	{"ps.txt", []string{"shell", "ps -A"}, 5 * time.Second},
	{"meminfo.txt", []string{"shell", "cat /proc/meminfo"}, 5 * time.Second},
	{"dumpsys-activity-processes.txt", []string{"shell", "dumpsys activity processes | head -n 300"}, 5 * time.Second},
}

// BootDiagRun executes adb args for at most timeout, writing stdout into w.
type BootDiagRun func(ctx context.Context, w io.Writer, timeout time.Duration, args ...string) adb.Result

// BootDiagSelfProcess resolves the current process identity; tests replace it.
var BootDiagSelfProcess = func() (host.Process, bool) { return host.FindProcess(uint32(os.Getpid())) }

// BootDiagNow is CollectBootDiag's clock; tests replace it.
var BootDiagNow = time.Now

// BootFailed reports whether err represents a boot failure (not a caller cancellation).
func BootFailed(ctx context.Context, err error) bool {
	return err != nil && !errors.Is(ctx.Err(), context.Canceled)
}

// SaveBootFailure captures guest state on a failed boot and attaches errs.BootDiagDir to err.
func (s *Service) SaveBootFailure(ctx context.Context, i int, err error, running bool) error {
	if !running || !BootFailed(ctx, err) || s.Stopping(i) {
		return err
	}
	dir := s.CollectBootFailure(i, err)
	if dir == "" {
		return err
	}
	s.log().Warnf("实例 %d 开机失败，客体现场存在 %s", i, dir)
	return errs.WithDetail(err, errs.BootDiagDir, dir)
}

// CollectBootFailure saves guest state into a new logs/mas_<i>-<time>-bootfail directory.
func (s *Service) CollectBootFailure(i int, cause error) string {
	logs := s.Root.LogsDir()
	stamp := time.Now().Truncate(time.Second)
	if err := os.MkdirAll(logs, 0o755); err != nil {
		s.log().Warnf("实例 %d 开机失败，建不了日志目录，不收客体现场: %v", i, err)
		return ""
	}
	self, ok := BootDiagSelfProcess()
	if !ok || self.Created == 0 {
		s.log().Warnf("实例 %d 读不到现场收集进程身份，继续保存客体现场", i)
		self = host.Process{PID: uint32(os.Getpid())}
	}
	prefix := fmt.Sprintf(".%s-%s-bootfail-%d-%d-", root.AvdName(i), stamp.Format("20060102-150405"), self.PID, self.Created)
	dir, err := os.MkdirTemp(logs, prefix)
	if err != nil {
		s.log().Warnf("实例 %d 开机失败，建不了临时现场目录: %v", i, err)
		return ""
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(dir)
		}
	}()
	serial := s.Root.Ports().Serial(i)
	run := func(ctx context.Context, w io.Writer, timeout time.Duration, args ...string) adb.Result {
		return s.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: timeout, Stdout: w}, args...)
	}
	e := errs.As(cause)
	header := fmt.Sprintf("实例 %d（%s）开机失败时的客体现场，%s\n错误（%s）：%s", i, serial,
		time.Now().Format("2006-01-02 15:04:05"), e.Code, e.Message)
	if out := errs.OutputOf(cause); out != "" {
		header += "\n" + out
	}
	if !CollectBootDiag(context.Background(), dir, header, BootDiagTotal, run) {
		s.log().Warnf("实例 %d 开机失败，客体现场一项也没读到", i)
		return ""
	}
	keep = true
	lock, err := s.RetentionLock()
	if err != nil {
		s.log().Warnf("实例 %d 取不到清理锁，仍发布已完成的开机失败现场: %v", i, err)
	}
	var published string
	for {
		published = filepath.Join(logs, root.AvdName(i)+"-"+stamp.Format("20060102-150405")+BootDiagSuffix)
		if _, err := os.Lstat(published); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			if lock != nil {
				lock.Unlock()
			}
			s.log().Warnf("实例 %d 发布开机失败现场失败: %v", i, err)
			return dir
		}
		stamp = stamp.Add(time.Second)
	}
	err = os.Rename(dir, published)
	if lock != nil {
		lock.Unlock()
	}
	if err != nil {
		s.log().Warnf("实例 %d 发布开机失败现场失败: %v", i, err)
		return dir
	}
	if lock != nil {
		s.PruneLogs(i)
	}
	return published
}

// CollectBootDiag writes each of BootDiagItems into dir and summarizes outcomes in summary.txt.
func CollectBootDiag(ctx context.Context, dir, header string, total time.Duration, run BootDiagRun) bool {
	deadline := BootDiagNow().Add(total)
	lines := []string{header, "这些文件可能带账号信息，只存在本机；要发给别人时按问题包的规矩来。", ""}
	got := false
	for _, it := range BootDiagItems {
		left := deadline.Sub(BootDiagNow())
		if left <= 0 || ctx.Err() != nil {
			lines = append(lines, it.File+"：没收（总时限到了）")
			continue
		}
		path := filepath.Join(dir, it.File)
		f, err := os.Create(path)
		if err != nil {
			lines = append(lines, it.File+"：建不了文件："+err.Error())
			continue
		}
		res := run(ctx, f, min(it.Timeout, left), it.Args...)
		f.Close()
		var n int64
		if st, err := os.Stat(path); err == nil {
			n = st.Size()
		}
		if n == 0 {
			os.Remove(path)
		} else {
			got = true
		}
		lines = append(lines, it.File+"："+BootDiagStatus(res, n))
	}
	os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o644)
	return got
}

// BootDiagStatus formats one item's summary.txt line.
func BootDiagStatus(res adb.Result, n int64) string {
	why := strings.Join(strings.Fields(res.Out), " ")
	if res.Code == 0 {
		if why != "" {
			return fmt.Sprintf("成功，%d 字节（%s）", n, why)
		}
		return fmt.Sprintf("成功，%d 字节", n)
	}
	if why == "" {
		why = "没有说明"
	}
	return fmt.Sprintf("退出码 %d（%s），收到 %d 字节", res.Code, why, n)
}
