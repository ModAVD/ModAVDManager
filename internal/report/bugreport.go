package report

// `adb bugreport`: bugreportz writes a zip on the device, which is then copied here. Plain shell commands, no su;
// a failure is one summary line, never a failed report.

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// bugReportTimeout is one instance's whole bug report (generating and copying it); a variable so tests can lower it.
var bugReportTimeout = 5 * time.Minute

// bugReport takes one running instance's full system report into crash/android/<name>-bugreport.zip, which is
// never meant to be published. It follows adb bugreport: bugreportz generates the zipped report on the device (its
// final OK:<path> line names it), then the file is read back with cat over the exec service.
func (c *collector) bugReport(name, serial, androidDir string) {
	ctx, cancel := context.WithTimeout(c.ctx, bugReportTimeout)
	defer cancel()
	c.progress("正在收集：" + name + " 的 bugreport（可能要几分钟）")
	var errLog strings.Builder // raw error text: crash/android/<name>-bugreport-errors.txt, never the summary
	defer func() {
		if errLog.Len() == 0 {
			return
		}
		if err := os.MkdirAll(androidDir, 0o755); err != nil {
			c.L("  bugreport：建不了目录：" + errText(err))
			return
		}
		text := "# " + name + " 的 bugreport 错误原文（不要公开）\n" + errLog.String()
		if err := os.WriteFile(filepath.Join(androidDir, name+"-bugreport-errors.txt"), []byte(text), 0o644); err != nil {
			c.L("  bugreport：写错误原文失败：" + errText(err))
		}
	}()
	res, err := c.liveAdbCtx(ctx, name, serial, bugReportTimeout, nil, "shell", "bugreportz -p")
	if errors.Is(err, errLiveStopped) {
		return
	}
	if err != nil {
		c.L("  bugreport：读取失败（读取中断）")
		fmt.Fprintf(&errLog, "bugreportz -p：%s\n", err.Error())
		return
	}
	if res.TimedOut {
		c.L("  bugreport：超时（5 分钟），已放弃")
		return
	}
	// only the final OK: a BEGIN means the report is still being written, and a file copied then is half a zip
	path := ""
	for _, line := range splitCRLF(decodeText(res.Stdout)) {
		if p, ok := strings.CutPrefix(netTrim(line), "OK:"); ok {
			path = netTrim(p)
		}
	}
	if path == "" {
		c.L(fmt.Sprintf("  bugreport：设备没有生成完整的报告（退出码 %d）", res.ExitCode))
		// the official reason is sometimes only on stdout (a "FAIL:..." line): keep both, privately
		fmt.Fprintf(&errLog, "bugreportz -p：退出码 %d\nstdout：\n%s\nstderr：\n%s\n", res.ExitCode, netTrim(decodeText(res.Stdout)), netTrim(res.Stderr))
		return
	}
	if err := os.MkdirAll(androidDir, 0o755); err != nil {
		c.L("  bugreport：建不了目录：" + errText(err))
		return
	}
	dst := filepath.Join(androidDir, name+"-bugreport.zip")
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
			c.L("  bugreport：读取失败（读取中断）")
			fmt.Fprintf(&errLog, "cat %s：%s\n", path, err.Error())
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
	if err := completeZip(dst); err != nil {
		_ = os.Remove(dst)
		c.L("  bugreport：收到的 zip 不完整，没存")
		fmt.Fprintf(&errLog, "校验 zip：%s\n", err.Error())
		return
	}
	c.L(fmt.Sprintf("  bugreport：%s（%s）", formatSize(float64(fi.Size())), filepath.Base(dst)))
}

// completeZip: the file is a whole zip, not just a zip header: its central directory reads back. A copy cut
// short may still start with PK.
func completeZip(path string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	return z.Close()
}
