package report

import (
	"strings"
	"testing"
)

// The report names only the selected proxy source; its address, port and credentials never enter the summary.
func TestProxyTypeSummaryNamesModeWithoutCredentials(t *testing.T) {
	const (
		proxyAddress = "http://proxy-user:CANARY_PROXY_PASSWORD@proxy.invalid:7890/private?token=CANARY_PROXY_TOKEN"
		want         = "代理类型：环境变量"
	)
	t.Setenv("HTTPS_PROXY", proxyAddress)
	if got := proxyTypeSummary(); got != want {
		t.Fatalf("proxyTypeSummary() = %q, want %q", got, want)
	}
	if strings.ContainsAny(proxyTypeSummary(), "\r\n") {
		t.Fatal("proxy summary must be a single line")
	}
	for _, secret := range []string{"CANARY_PROXY_PASSWORD", "CANARY_PROXY_TOKEN", "proxy.invalid", "7890", "proxy-user"} {
		if strings.Contains(proxyTypeSummary(), secret) {
			t.Errorf("proxy summary contains %q: %q", secret, proxyTypeSummary())
		}
	}
}
