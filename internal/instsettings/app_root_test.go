package instsettings

import (
	"strings"
	"testing"

	"modavd/internal/engine"
)

func TestNextAppRoot(t *testing.T) {
	dir := t.TempDir()
	if s, _ := Load(dir, nil); s.NextAppRoot || strings.Contains(string(Template(engine.Classic)), "next_app_root") {
		t.Fatal("unexpected default")
	}
	for _, original := range []string{
		string(Template(engine.Next)), "", "[guest]", "\ufeff[guest] # keep\r\nnext_app_root = 'auto' # keep\r\n",
		"[host]\nqos_boost = false\n", "guest.next_app_root = false\n", "guest.resource_watch = true\n",
		"guest = {resource_watch=true}", "guest = {next_app_root=false,resource_watch=true}",
		// a value the switch does not take is replaced like any other
		"[guest]\nnext_app_root = \"yes\"\n", "[guest]\nnext_app_root = 1\n",
	} {
		data := []byte(original)
		for _, v := range []string{"true", "false", "auto"} {
			out, err := WithNextAppRoot(data, v)
			if err != nil || strings.Count(string(out), "# keep") != strings.Count(original, "# keep") || strings.HasPrefix(original, "\ufeff") && !strings.HasPrefix(string(out), "\ufeff") {
				t.Fatalf("%q: %v %q", original, err, out)
			}
			write(t, dir, string(out))
			s, w := Load(dir, nil)
			if len(w) != 0 || s.NextAppRoot != (v == "true") || (s.Source(KeyNextAppRoot) == Auto) != (v == "auto") {
				t.Fatal(v, w, s, string(out))
			}
			data = out
		}
	}
	if _, err := WithNextAppRoot([]byte("[guest"), "true"); err == nil {
		t.Fatal("overwriting broken TOML")
	}
}

func TestAppRootMisspellingIsNotConsentToRevoke(t *testing.T) {
	for _, tc := range []struct {
		text        string
		invalid, on bool
	}{
		{"[guest]\nnext_app_rooot = true", true, false},
		{"[guest]\nnext_ap_root = true", true, false},
		{"[guest]\nnext_app_oot = true", true, false},
		{"[guest]\nNext-App-Root = false", true, false},
		{"[guets]\nnext_app_root = true", true, false},
		{"[host]\nnext_app_root = true", true, false},
		{"guest = {next_app_rot = true}", true, false},
		{"guest.next_app_roto = true", true, false},
		{"[guest]\nnext_app_orot = true", true, false},
		{"guest = {next_app_ort = false}", true, false},
		{"[guest]\nnext_app_orot = true\nnext_app_root = false", false, false},
		{"[guest]\nnext_app_zzzt = true", false, false},
		{"[guest]\napp_root = true", true, false},
		{"[guest]\nnext_app_rooot = true\nnext_app_root = false", false, false},
		{"[guest]\nnext_app_root = true\nnext_app_rooot = false", false, true},
		{"[guest]\nnext_app_root = \"auto\"\nnext_app_rooot = true", false, false},
		{"[guest]\nnext_app_proxy = false", false, false},
	} {
		dir := t.TempDir()
		write(t, dir, tc.text)
		s, w := Load(dir, noEnv)
		if tc.text == "[guest]\nnext_app_orot = true" &&
			(len(w) != 1 || !strings.Contains(w[0], "是不是要写 guest.next_app_root")) {
			t.Fatalf("missing corrective key hint: %v", w)
		}
		if len(w) != 1 || s.Unreadable() || s.Invalid(KeyNextAppRoot) != tc.invalid || s.NextAppRoot != tc.on {
			t.Errorf("%q: invalid=%t on=%t warnings=%v", tc.text, s.Invalid(KeyNextAppRoot), s.NextAppRoot, w)
		}
	}
}
