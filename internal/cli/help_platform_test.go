package cli

import (
	"bytes"
	"strings"
	"testing"

	"modavd/internal/root"
)

func TestReportHelpMentionsPlatformSupport(t *testing.T) {
	windows := hostCapsOf(root.WindowsPlatform(), func() bool { return false })
	linux := "Linux 暂不支持"
	if root.LinuxPlatform().Capabilities().Reports {
		linux = "macOS 和 Linux"
	}
	reportCfg := commandHelp(findCommand("report-config"), windows)
	if strings.Contains(reportCfg.Details, "目前只支持 Windows") {
		t.Fatalf("report-config details still say Windows only: %s", reportCfg.Details)
	}
	for _, want := range []string{"Windows", "Apple Silicon macOS", linux} {
		if !strings.Contains(reportCfg.Details, want) {
			t.Errorf("report-config details missing %q: %s", want, reportCfg.Details)
		}
	}

	collectInfo := commandHelp(findCommand("collect-info"), windows)
	if strings.Contains(collectInfo.Details, "目前只支持 Windows") {
		t.Fatalf("collect-info details still say Windows only: %s", collectInfo.Details)
	}
	for _, want := range []string{"Windows", "Apple Silicon macOS", linux, "--bugreport 仅支持 Windows", "Finder"} {
		if !strings.Contains(collectInfo.Details, want) {
			t.Errorf("collect-info details missing %q: %s", want, collectInfo.Details)
		}
	}
	var foundBugReport, foundNoExplorer, foundStageDir bool
	for _, opt := range collectInfo.Options {
		flagName, _, _ := strings.Cut(opt.Flag, " ")
		switch flagName {
		case "--bugreport":
			foundBugReport = true
			if !strings.Contains(opt.Help, "仅 Windows") {
				t.Errorf("--bugreport help should state Windows only: %s", opt.Help)
			}
		case "--no-explorer":
			foundNoExplorer = true
			if !strings.Contains(opt.Help, "Finder") {
				t.Errorf("--no-explorer help should mention Finder: %s", opt.Help)
			}
		case "--stage-dir":
			foundStageDir = true
			if strings.Contains(opt.Help, "%TEMP%") {
				t.Errorf("--stage-dir help should avoid Windows-only %%TEMP%%: %s", opt.Help)
			}
		}
	}
	if !foundBugReport || !foundNoExplorer || !foundStageDir {
		t.Fatalf("missing expected collect-info options: bugreport=%v no-explorer=%v stage-dir=%v",
			foundBugReport, foundNoExplorer, foundStageDir)
	}
}

func TestComponentsKernelSUHelp(t *testing.T) {
	help := entryOf(findCommand("components"))
	if !root.CurrentPlatform().Windows() {
		if strings.Contains(help.Usage, "--kernelsu") {
			t.Fatalf("unexpected KernelSU download on this host: %s", help.Usage)
		}
		return
	}
	if !strings.Contains(help.Usage, "| fetch --kernelsu |") || strings.Contains(help.Usage, "[--kernelsu]") {
		t.Fatalf("expected a separate KernelSU download: %s", help.Usage)
	}
	t.Setenv(root.EnvRoot, t.TempDir())
	for _, args := range [][]string{
		{"components", "fetch", "--engine", "next", "--kernelsu"},
		{"components", "fetch", "--kernelsu", "--accept-license"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), args, strings.NewReader(""), &stdout, &stderr, defaultDeps())
		if code != 2 || !strings.Contains(stderr.String(), "--kernelsu 单独下载，不能与其他 fetch 选项一起使用") {
			t.Errorf("%v: code=%d stderr=%q", args, code, stderr.String())
		}
	}
}
