package report

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func setBootOptions(t *testing.T, text string, err error) {
	t.Helper()
	old := hostBootOptions
	t.Cleanup(func() { hostBootOptions = old })
	hostBootOptions = func() (host.BootOptions, error) { return host.ParseBootOptions(text), err }
}

func TestCollectBootOptions(t *testing.T) {
	head := []string{"", "== " + sectionBootOptions + " =="}
	cases := []struct {
		name, text string
		err        error
		want       []string
	}{
		{"platform clock", " FLIGHTSIGNING  NOEXECUTE=OPTIN  HYPERVISORLAUNCHTYPE=AUTO  USEPLATFORMCLOCK", nil, []string{
			"HYPERVISORLAUNCHTYPE=AUTO  USEPLATFORMCLOCK",
			"警告：打开了 useplatformclock（默认不开）。它很可能让客体的时钟源退回 hpet，读时钟变慢，CPU 占用变高。",
			"  去掉它：用管理员身份运行 bcdedit /deletevalue useplatformclock，再重启 Windows"}},
		// the others stay on the computer: they say nothing about the clock
		{"default", " NOEXECUTE=OPTIN  FVEBOOT=2125824  HYPERVISORLAUNCHTYPE=AUTO", nil, []string{"HYPERVISORLAUNCHTYPE=AUTO"}},
		{"none", " NOEXECUTE=OPTIN", nil, []string{"没有"}},
		{"other system", "", errors.ErrUnsupported, []string{"只有 Windows 有"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setBootOptions(t, c.text, c.err)
			col := &collector{ctx: context.Background()}
			if err := col.bootOptions(); err != nil {
				t.Fatal(err)
			}
			if got, want := strings.Join(col.lines, "\n"), strings.Join(append(head, c.want...), "\n"); got != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
	setBootOptions(t, "", os.ErrPermission)
	if err := (&collector{ctx: context.Background()}).bootOptions(); !errors.Is(err, os.ErrPermission) {
		t.Errorf("unreadable: %v", err)
	}
}

func TestCollectClocksourceReason(t *testing.T) {
	const name = "mas_1-20261115-102030-clocksource.txt"
	const head = "# 实例 1 客体时钟源 hpet\n\n=== 和时钟有关的行，共 3 行 ===\n"
	record := `{"at":"2026-11-15T10:20:30Z","clocksource":"hpet","available":"hpet","arch":"x86_64","x86":true,"kernel_log":"` + name + `"}`
	cases := []struct{ name, log, want string }{
		{"warp", head + "[    0.024000] tsc: Detected 3000.144 MHz processor\n" +
			"[    0.351855] Measured 3556374 cycles TSC warp between CPUs, turning off TSC clock.\n" +
			"[    0.351867] tsc: Marking TSC unstable due to check_tsc_sync_source failed\n",
			"    退回的原因：开机时各核的 TSC 没对齐，差 3556374 周期（约 1.185 毫秒）"},
		{"warp without a frequency", head + "Measured 90 cycles TSC warp between CPUs, turning off TSC clock.\r\n",
			"    退回的原因：开机时各核的 TSC 没对齐，差 90 周期"},
		{"watchdog", head + "[  9.000000] tsc: Marking TSC unstable due to clocksource watchdog\r\n",
			"    退回的原因：clocksource watchdog"},
		{"only in the whole log", head + "\n=== su 0 dmesg 全文（9 字节）===\ntsc: Marking TSC unstable due to x\n", ""},
		{"no log", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := clockRoot(t, map[string]string{"mas_1": record})
			if c.log != "" {
				if err := os.MkdirAll(filepath.Join(r, root.LogsDir), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(r, root.LogsDir, name), []byte(c.log), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			col := &collector{root: r, stage: testutil.TempDir(t)}
			if err := col.instanceFiles(); err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, l := range col.lines {
				if strings.Contains(l, "退回的原因") {
					got += l
				}
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
