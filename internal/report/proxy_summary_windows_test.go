//go:build windows

package report

import (
	"strings"
	"testing"
)

func TestCollectSummaryNamesProxyModeWithoutCredentials(t *testing.T) {
	const (
		proxyAddress = "http://report-user:CANARY_REPORT_PROXY_PASSWORD@proxy.invalid:7890/private?token=CANARY_REPORT_PROXY_TOKEN"
		wantLine     = "代理类型：环境变量"
	)
	t.Setenv("HTTPS_PROXY", proxyAddress)
	useGoldenZone(t, "full")
	f := newFixture(t, "full", testTempDir(t), "")
	guardDials(t, f.adbPort)
	res, _, files := runCollect(t, f)
	summary := summaryOf(t, files)
	if summary != res.Summary {
		t.Error("summary.txt and the collected result differ")
	}
	lineCount := 0
	for _, line := range strings.Split(strings.ReplaceAll(summary, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "代理类型：") {
			lineCount++
			if line != wantLine {
				t.Errorf("proxy summary line = %q, want %q", line, wantLine)
			}
		}
	}
	if lineCount != 1 {
		t.Errorf("proxy summary appears %d times in summary.txt, want once", lineCount)
	}
	for _, secret := range []string{"CANARY_REPORT_PROXY_PASSWORD", "CANARY_REPORT_PROXY_TOKEN", "proxy.invalid", "7890", "report-user"} {
		if strings.Contains(summary, secret) {
			t.Errorf("summary.txt contains proxy detail %q", secret)
		}
	}
}
