package report

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"modavd/internal/host"
	"modavd/internal/root"
)

// sectionBootOptions: what Windows was started with, as far as it is about clocks and the hypervisor. A computer with
// useplatformclock took three test programs to find (ModAVD/ModAVD#888); the package now says it at once.
const sectionBootOptions = "Windows 启动选项（只列和时钟、处理器、虚拟化有关的）"

// hostBootOptions reads them (a variable so tests can give their own).
var hostBootOptions = host.ReadBootOptions

func (c *collector) bootOptions() error {
	c.section(sectionBootOptions)
	o, err := hostBootOptions()
	if errors.Is(err, errors.ErrUnsupported) {
		c.L("只有 Windows 有")
		return nil
	}
	if err != nil {
		return err
	}
	if list := o.Clock(); len(list) > 0 {
		c.L(strings.Join(list, "  "))
	} else {
		c.L("没有")
	}
	if o.PlatformClock() {
		c.L("警告：打开了 useplatformclock（默认不开）。它很可能让客体的时钟源退回 hpet，读时钟变慢，CPU 占用变高。")
		c.L("  去掉它：用管理员身份运行 " + host.PlatformClockFix + "，再重启 Windows")
	}
	return nil
}

var (
	clockWarp   = regexp.MustCompile(`Measured (\d+) cycles TSC warp`)
	clockTSC    = regexp.MustCompile(`tsc: Detected (\d+(?:\.\d+)?) MHz`)
	clockReason = regexp.MustCompile(`Marking TSC unstable due to (.+)$`)
)

// clocksourceReason says why the guest kernel gave the TSC up, from the kernel log saved in logs\; "" when the log
// does not tell. Only its first part is read: the lines about the clock, before the whole log.
func clocksourceReason(logDir, name string) string {
	f, err := os.Open(filepath.Join(logDir, filepath.Base(name)))
	if err != nil {
		return ""
	}
	defer f.Close()
	var cycles, mhz float64
	reason := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for heads := 0; sc.Scan(); {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "=== ") {
			if heads++; heads == 2 {
				break
			}
			continue
		}
		if m := clockWarp.FindStringSubmatch(line); m != nil && cycles == 0 {
			cycles, _ = strconv.ParseFloat(m[1], 64)
		}
		if m := clockTSC.FindStringSubmatch(line); m != nil {
			mhz, _ = strconv.ParseFloat(m[1], 64)
		}
		if m := clockReason.FindStringSubmatch(line); m != nil && reason == "" {
			reason = m[1]
		}
	}
	switch {
	case cycles > 0 && mhz > 0:
		return fmt.Sprintf("开机时各核的 TSC 没对齐，差 %.0f 周期（约 %.3f 毫秒）", cycles, cycles/mhz/1000)
	case cycles > 0:
		return fmt.Sprintf("开机时各核的 TSC 没对齐，差 %.0f 周期", cycles)
	}
	return reason
}

// clocksourceDetail is the line under a fallen back instance's clock source line, "" when there is nothing to say.
func clocksourceDetail(rootDir, kernelLog string) string {
	if kernelLog == "" {
		return ""
	}
	if r := clocksourceReason(filepath.Join(rootDir, root.LogsDir), kernelLog); r != "" {
		return "退回的原因：" + r
	}
	return ""
}
