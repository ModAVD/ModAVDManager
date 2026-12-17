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
