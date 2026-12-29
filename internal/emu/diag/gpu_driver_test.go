package diag

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/testutil"
)

func TestGPUDriverRefused(t *testing.T) {
	const (
		nvidia = "GPU driver is not supported to run avd: `mas_0`. Your `NVIDIA GeForce GTX 750 Ti` GPU has Vulkan API " +
			"version `1.3.224`, driver version `526.47.0` and is not supported for Vulkan. Minimum driver version required: `553.35.0`."
		intel = "GPU driver is not supported to run avd: `mas_0`. Your `Intel(R) Iris(R) Xe Graphics` GPU has Vulkan API " +
			"version `1.3.215`, driver version `0.404.4091` and is not supported for Vulkan. Minimum Vulkan API version required: `1.3.240`."
	)
	for _, c := range []struct{ name, log, message, result string }{
		{"driver", "WARNING | AVD compatibility check [hw_gpu] error: " + nvidia + "\r\nFATAL   | " + nvidia + "\r\n",
			"ModAVD 实例 0 启动失败：NVIDIA GeForce GTX 750 Ti 的显卡驱动过旧（当前 526.47），需要更新到 553.35 或以上", errs.GraphicsDriverTooOld},
		{"api", "FATAL   | " + intel + "\n",
			"ModAVD 实例 0 启动失败：Intel(R) Iris(R) Xe Graphics 的显卡驱动过旧（当前 101.4091），需要更新到 101.4255 或以上", errs.GraphicsDriverTooOld},
		{"card", "FATAL   | " + strings.Replace(nvidia, "GTX 750 Ti", "GTX 660", 1) + "\n",
			"ModAVD 实例 0 启动失败：显卡 NVIDIA GeForce GTX 660 过旧，更新驱动也达不到要求", errs.GraphicsCardTooOld},
		{"software fallback is not the reason", "WARNING | Falling back to software rendering: " + nvidia + "\nFATAL   | other\n", "",
			errs.BootResultEmulatorExitedBeforeBoot},
	} {
		path := filepath.Join(testutil.TempDir(t), "mas_0.log")
		if err := os.WriteFile(path, []byte(c.log), 0o644); err != nil {
			t.Fatal(err)
		}
		err := EmulatorExitedError(0, "1", path)
		e := errs.As(err)
		if e.Code != errs.LaunchFailed || errs.BootResultOf(err) != c.result {
			t.Errorf("%s: %s %q", c.name, e.Code, errs.BootResultOf(err))
		}
		if d := errs.DetailsOf(err); c.message != "" && d[errs.Reason] != c.result || c.message == "" && d != nil {
			t.Errorf("%s: details %v", c.name, d)
		}
		if c.message != "" && (e.Message != c.message || strings.Contains(e.Advice, "显卡厂商官网") != (c.result == errs.GraphicsDriverTooOld)) || c.message == "" && e.Advice != "" {
			t.Errorf("%s: %q %q", c.name, e.Message, e.Advice)
		}
	}
}
