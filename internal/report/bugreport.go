package report

// `adb bugreport`: bugreportz writes a zip on the device, which is then copied here. Plain shell commands, no su;
// a failure is one summary line, never a failed report.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// bugReportTimeout is one instance's whole bug report (generating and copying it); a variable so tests can lower it.
var bugReportTimeout = 5 * time.Minute

// bugReport takes one running instance's full system report into live/<name>-bugreport.zip. It follows adb
// bugreport: bugreportz generates the zipped report on the device (its OK:<path> line names it), then the file is
// read back with cat over the exec service.
func (c *collector) bugReport(name, serial, liveDir string) {
	ctx, cancel := context.WithTimeout(c.ctx, bugReportTimeout)
	defer cancel()
	c.progress("正在收集：" + name + " 的 bugreport（可能要几分钟）")
	res, err := c.liveAdbCtx(ctx, name, serial, bugReportTimeout, nil, "shell", "bugreportz -p")
	if errors.Is(err, errLiveStopped) {
		return
	}
	if err != nil {
		c.L("  bugreport：读取失败：" + err.Error())
		return
	}
	if res.TimedOut {
		c.L("  bugreport：超时（5 分钟），已放弃")
		return
	}
	path := ""
	for _, line := range splitCRLF(decodeText(res.Stdout)) {
		line = netTrim(line)
		if p, ok := strings.CutPrefix(line, "OK:"); ok {
			path = netTrim(p)
		} else if p, ok := strings.CutPrefix(line, "BEGIN:"); ok && path == "" {
			path = netTrim(p)
		}
	}
	if path == "" {
		c.L(fmt.Sprintf("  bugreport：设备没有生成报告（退出码 %d %s）", res.ExitCode, netTrim(res.Stderr)))
		return
	}
	dst := filepath.Join(liveDir, name+"-bugreport.zip")
	f, err := os.Create(dst)
	if err != nil {
		c.L("  bugreport：建不了文件：" + errText(err))
		return
	}
	res, err = c.liveAdbCtx(ctx, name, serial, bugReportTimeout, f, "exec-out", "cat "+shellQuote(path))
	closeErr := f.Close()
	if err != nil || res.TimedOut || closeErr != nil {
		_ = os.Remove(dst)
		switch {
		case errors.Is(err, errLiveStopped):
		case res.TimedOut:
			c.L("  bugreport：超时（5 分钟），已放弃")
		case err != nil:
			c.L("  bugreport：读取失败：" + err.Error())
		default:
			c.L("  bugreport：写文件失败：" + errText(closeErr))
		}
		return
	}
	fi, err := os.Stat(dst)
	if err != nil || fi.Size() == 0 {
		_ = os.Remove(dst)
		c.L("  bugreport：没有收到内容")
		return
	}
	if !zipMagic(dst) {
		_ = os.Remove(dst)
		c.L("  bugreport：收到的不是 zip，没存")
		return
	}
	c.L(fmt.Sprintf("  bugreport：%s（%s）", formatSize(float64(fi.Size())), filepath.Base(dst)))
}

// zipMagic: the file starts like a zip (bugreportz's output is one).
func zipMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [4]byte
	n, _ := io.ReadFull(f, b[:])
	return n == len(b) && string(b[:2]) == "PK"
}
