package instsettings

import (
	"os"
	"strings"
	"testing"

	"modavd/internal/engine"
)

func TestResolution(t *testing.T) {
	for _, tc := range []struct {
		value, want string
		source      Source
		invalid     bool
	}{
		{`"auto"`, AutoValue, Auto, false},
		{`"1600x900"`, "1600x900", File, false},
		{`" 1600X0900 "`, "1600x900", File, false},
		{`"1920x1080"`, "1920x1080", File, false},
		{`"900x1600"`, "900x1600", File, false},
		{`"1601x900"`, AutoValue, Auto, true},
		{`"4098x2160"`, AutoValue, Auto, true},
		{`"2160x4098"`, AutoValue, Auto, true},
		{`"1600x900x2"`, AutoValue, Auto, true},
		{`"1600"`, AutoValue, Auto, true},
		{`1080`, AutoValue, Auto, true},
	} {
		dir := t.TempDir()
		write(t, dir, "[emulator]\nresolution = "+tc.value+"\n")
		s, warnings := Load(dir, nil)
		if s.Resolution != tc.want || s.Source(KeyResolution) != tc.source || s.Invalid(KeyResolution) != tc.invalid || (len(warnings) > 0) != tc.invalid {
			t.Errorf("%s: %q, source %v, invalid %t, warnings %q", tc.value, s.Resolution, s.Source(KeyResolution), s.Invalid(KeyResolution), warnings)
		}
	}
	for _, k := range []engine.Kind{engine.Classic, engine.Next} {
		if !strings.Contains(string(Template(k)), "\n# resolution = \"auto\"") {
			t.Errorf("%v: no resolution in the template", k)
		}
	}
}

func TestSaveResolutionKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	before := "# mine\r\n[emulator]\r\nnext_render_mode = \"software\" # keep\r\n"
	write(t, dir, before)
	for _, want := range []string{"1600x900", "1920x1200", AutoValue} {
		if err := Save(dir, engine.Next, [][2]string{{KeyResolution, want}}); err != nil {
			t.Fatal(err)
		}
		if s, warnings := Load(dir, nil); s.Resolution != want || s.NextRenderMode != "software" || len(warnings) != 0 {
			t.Fatalf("%q: %q, %q, %q", want, s.Resolution, s.NextRenderMode, warnings)
		}
	}
	data, err := os.ReadFile(Path(dir))
	if err != nil || !strings.Contains(string(data), "# mine\r\n") || !strings.Contains(string(data), "next_render_mode = \"software\" # keep") {
		t.Fatalf("%v\n%s", err, data)
	}
}
