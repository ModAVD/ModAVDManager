package instsettings

import (
	"bytes"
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
