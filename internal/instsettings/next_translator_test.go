package instsettings

import (
	"bytes"
	"strings"
	"testing"

	"modavd/internal/engine"
)

// Windows and Linux recommend Digitalis; a written choice always wins.
func TestNextTranslatorDefaultByPlatform(t *testing.T) {
	for p, want := range map[engine.ProcessModel]string{
		engine.WindowsNextProcess: "digitalis", engine.LinuxNextProcess: "digitalis", engine.DarwinNextProcess: "google",
	} {
		if got := translatorAutoFor(p); got.value != want {
			t.Errorf("process %v: auto is %s, want %s", p, got.value, want)
		}
	}
	for _, v := range []string{"google", "digitalis"} {
		file, _ := parse([]byte("[guest]\nnext_translator = \"" + v + "\"\n"))
		if s, _ := resolve(file, nil); s.NextTranslator != v || s.Source(KeyNextTranslator) != File {
			t.Errorf("%s: got %s", v, s.NextTranslator)
		}
	}
}

// An instance without the key keeps Android's own installer: InstallerX is written into new ones only.
func TestNextInstaller(t *testing.T) {
	if s := Defaults(); s.NextInstaller != "stock" || s.Source(KeyNextInstaller) != Auto {
		t.Fatal(s.NextInstaller)
	}
	data := []byte("# keep\r\n[guest]\r\nnext_app_root = false\r\n")
	for _, v := range []string{"installerx", "stock", "auto"} {
		out, err := WithNextInstaller(data, v)
		if err != nil || !bytes.Contains(out, []byte("next_installer = \""+v+"\"")) || !bytes.Contains(out, []byte("next_app_root = false\r\n")) {
			t.Fatalf("%q, %v", out, err)
		}
		want := map[string]string{"auto": "stock"}[v]
		if want == "" {
			want = v
		}
		file, _ := parse(out)
		if s, _ := resolve(file, nil); s.NextInstaller != want {
			t.Fatalf("%s reads back as %s", v, s.NextInstaller)
		}
	}
	if _, err := WithNextInstaller(data, "google"); err == nil {
		t.Fatal("unrecognized installer")
	}
	if got := strings.Contains(string(Template(engine.Next)), "# next_installer = \"auto\"   # auto | installerx | stock"); got != (engine.Next.Runtime().Setup == engine.SetupModules) {
		t.Fatal("in the template:", got)
	}
}

func TestWithNextTranslatorKeepsOtherSettings(t *testing.T) {
	data := []byte("# keep\r\n[guest]\r\nnext_app_root = false\r\nnext_translator = \"auto\" # keep this\r\n")
	for _, v := range []string{"google", "digitalis", "auto"} {
		out, err := WithNextTranslator(data, v)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out, bytes.Replace(data, []byte("\"auto\""), []byte("\""+v+"\""), 1)) {
			t.Fatalf("%q", out)
		}
	}
	if _, err := WithNextTranslator(data, "other"); err == nil {
		t.Fatal("unrecognized preference")
	}
	if _, err := WithNextTranslator([]byte("[broken"), "google"); err == nil {
		t.Fatal("overwrote corrupt file")
	}
	for _, src := range []string{"", "# empty\n", "guest = { next_app_root = false }\n"} {
		out, e := WithNextTranslator([]byte(src), "auto")
		if e != nil {
			t.Fatal(e)
		}
		fields, _ := parse(out)
		if f, ok := fields[KeyNextTranslator]; !ok || !f.auto {
			t.Fatalf("%q", out)
		}
	}
}
