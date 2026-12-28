package update

import (
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/hostproxy"
)

// The update finds the proxy where components fetch does: the Windows settings too, not only the environment.
func TestClientProxy(t *testing.T) {
	tr, ok := (&Updater{}).client().Transport.(*http.Transport)
	if !ok || reflect.ValueOf(tr.Proxy).Pointer() != reflect.ValueOf(hostproxy.ForRequest).Pointer() {
		t.Error("the update client does not use hostproxy.ForRequest")
	}
}

func TestUpdateProxyAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"127.0.0.1:7890":            "http://127.0.0.1:7890",
		"http://localhost:1/":       "http://localhost:1",
		"HTTPS://proxy.example:443": "https://proxy.example:443",
		"socks5://[::1]:65535":      "socks5://[::1]:65535",
	} {
		got, err := parseUpdateProxy(raw)
		if err != nil || got.String() != want {
			t.Errorf("parse %q: got %v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{
		"", "proxy", "http://:80", "host:0", "host:-1", "host:65536", "host:abc", "host:1:2",
		"ftp://host:80", "http://host:8080/path", "host:80?", "host:80#frag",
		"fixture@host:80", "http://fixture@host:80", "host:80/?key=fixture",
		"host:80\nother:80", "host:80;host:81", "::1:7890", strings.Repeat("a", 513) + ":80",
	} {
		if got, err := parseUpdateProxy(raw); got != nil || errs.CodeOf(err) != errs.InvalidArgument || strings.Contains(err.Error(), "fixture") {
			t.Errorf("unexpected proxy validation result for %q", raw)
		}
	}
}

func TestUpdateProxySelection(t *testing.T) {
	isolateRetrySettings(t)
	t.Setenv("NO_PROXY", "*")
	const address = "socks5://127.0.0.1:7890"
	if err := os.WriteFile(settingsPath(), []byte(`{"proxy":"`+address+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	original := &Updater{httpClient: download.NewHTTPClient(0)}
	run, err := original.forNetwork()
	if err != nil {
		t.Fatal(err)
	}
	tr := run.client().Transport.(*http.Transport)
	for _, tc := range []struct {
		host  string
		local bool
	}{
		{"127.5.6.7", true}, {"[::1]", true}, {"LOCALHOST", true}, {"localhost.", true},
		{"cdn.example", false}, {"127.0.0.1.example", false}, {"192.0.2.1", false},
	} {
		got, err := tr.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: tc.host}})
		if err != nil || (got == nil) != tc.local || got != nil && got.String() != address {
			t.Errorf("wrong proxy for %s: %v, %v", tc.host, got, err)
		}
	}
	for _, c := range []*http.Client{original.client(), download.NewHTTPClient(0)} {
		if reflect.ValueOf(c.Transport.(*http.Transport).Proxy).Pointer() != reflect.ValueOf(hostproxy.ForRequest).Pointer() {
			t.Fatal("the update changed the default transport")
		}
	}
	// Do not silently connect directly if a saved address is damaged.
	if err := os.WriteFile(settingsPath(), []byte(`{"proxy":"http://fixture@host:80"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := original.forNetwork(); errs.CodeOf(err) != errs.InvalidArgument || strings.Contains(err.Error(), "fixture") {
		t.Fatalf("invalid saved proxy: %v", err)
	}
}
