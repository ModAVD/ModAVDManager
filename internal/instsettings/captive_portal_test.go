package instsettings

import (
	"strconv"
	"strings"
	"testing"

	"modavd/internal/engine"
)

func TestValidCaptivePortalHTTPSURL(t *testing.T) {
	for _, url := range []string{
		"https://probe.example.com/generate_204",
		"https://Probe.Example.com:8443/health%20check",
		"https://example.com/status-a'b;$name()&x",
	} {
		if !ValidCaptivePortalHTTPSURL(url) {
			t.Errorf("rejected valid URL %q", url)
		}
	}
	for _, url := range []string{
		"", "/generate_204", "https:///generate_204", "https:probe.example.com/generate_204",
		"http://probe.example.com/generate_204", "https://user@probe.example.com/generate_204",
		"https://user:pass@probe.example.com/generate_204", "https://probe.example.com/generate_204?q=secret",
		"https://probe.example.com/generate_204?", "https://probe.example.com/generate_204#",
		"https://probe.example.com/generate_204#private", "https://localhost/generate_204",
		"https://home.localhost/generate_204", "https://service.local/generate_204",
		"https://router.home.arpa/generate_204", "https://127.0.0.1/generate_204",
		"https://[::1]/generate_204", "https://10.0.2.2/generate_204",
		"https://probe.example.com:/generate_204", "https://probe.example.com:0/generate_204",
		"https://probe.example.com:99999/generate_204", "https://probe..example.com/generate_204",
		"https://-probe.example.com/generate_204", "https://probe.example.com/space here",
		"https://probe.example.com/\nnext-line", "https://probe.example.com\\host/route",
		"https://probe.example.com/generate_%XX", "https://probe.example.com/generate_204\000",
	} {
		if ValidCaptivePortalHTTPSURL(url) {
			t.Errorf("accepted bad URL %q", url)
		}
	}
}

func TestCaptivePortalHTTPSURLSettingsArePrivate(t *testing.T) {
	const hostname = "private-probe.example.com"
	const path = "private-204-check"
	url := "https://" + hostname + "/" + path
	dir := t.TempDir()
	for _, name := range []engine.Kind{engine.Classic, engine.Next} {
		if !strings.Contains(string(Template(name)), `# captive_portal_https_url = "auto"`) {
			t.Errorf("%s template lacks the opt-in setting", name)
		}
	}
	for _, tc := range []struct {
		name, file, want string
		invalid          bool
	}{
		{name: "unset", file: "[guest]\n"},
		{name: "auto", file: "[guest]\ncaptive_portal_https_url = \"auto\"\n"},
		{name: "custom", file: "[guest]\ncaptive_portal_https_url = " + strconv.Quote(url) + "\n", want: url},
		{name: "invalid", file: "[guest]\ncaptive_portal_https_url = " + strconv.Quote(url+"?private-token=1") + "\n", invalid: true},
		{name: "boolean", file: "[guest]\ncaptive_portal_https_url = false\n", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(t, dir, tc.file)
			settings, warns := Load(dir, nil)
			if got := settings.CaptivePortalHTTPSURL; got != tc.want ||
				settings.Invalid(KeyCaptivePortalHTTPSURL) != tc.invalid || (len(warns) > 0) != tc.invalid {
				t.Fatalf("URL = %q, invalid = %t, warnings = %q", got, settings.Invalid(KeyCaptivePortalHTTPSURL), warns)
			}
			if pinned := settings.Source(KeyCaptivePortalHTTPSURL) == File; pinned != (tc.want != "") {
				t.Errorf("pinned = %t with value %q", pinned, tc.want)
			}
			diagnostics := strings.Join(append(settings.Fixed(), settings.Origin(KeyCaptivePortalHTTPSURL),
				settings.Describe(KeyCaptivePortalHTTPSURL), strings.Join(warns, "\n"), strings.Join(Summary(dir, engine.Classic, nil), "\n")), "\n")
			for _, value := range []string{hostname, path, "private-token"} {
				if strings.Contains(diagnostics, value) {
					t.Errorf("diagnostics expose %q: %s", value, diagnostics)
				}
			}
			if tc.want != "" && !strings.Contains(diagnostics, "已隐藏的地址") {
				t.Errorf("diagnostics do not show a redacted pin: %s", diagnostics)
			}
		})
	}
}
