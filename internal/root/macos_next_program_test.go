package root

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDarwinNextMarker(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		EngineProps:      "Pkg.Path=modavd;engine-next\nPkg.Revision=37.1.11\nPkg.BuildId=0.62.0\nModAVD.Build=" + DarwinNextBuild + "\n",
		"emulator":       "launcher ANDROID_EMU_SHARE_VID " + DarwinNextBuild,
		"emulator-check": "probe",
		DarwinNextQEMU:   "qemu",
	}
	marker := EngineMarker{Version: "0.62.0", BaseCommit: DarwinNextBase, SHA256: map[string]string{}}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	save := func() {
		t.Helper()
		for name, contents := range files {
			write(name, contents)
			sum, err := fileSHA256(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			marker.SHA256[name] = sum
		}
		raw, err := json.Marshal(marker)
		if err != nil {
			t.Fatal(err)
		}
		write(EngineMarkerFile, string(raw))
	}
	save()
	if m, ok := DarwinNextMarker(dir); !ok || m.Version != "0.62.0" {
		t.Fatal("verified marker rejected")
	}
	reject := func() {
		t.Helper()
		if _, ok := DarwinNextMarker(dir); ok {
			t.Fatal("unexpected Next capabilities")
		}
	}
	probe := filepath.Join(dir, "emulator-check")
	st, _ := os.Stat(probe)
	write("emulator-check", "other")
	if err := os.Chtimes(probe, time.Now(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	reject()
	marker.BaseCommit = strings.Repeat("0", 40)
	save()
	reject()
	marker.BaseCommit = DarwinNextBase
	marker.Version = "0.63.0"
	save()
	reject()
	marker.Version = "0.62.0"
	marker.SHA256["../bad"] = strings.Repeat("0", 64)
	save()
	reject()
	delete(marker.SHA256, "../bad")
	write(DarwinNextQEMU, "changed")
	reject()
	for _, name := range []string{"emulator", EngineProps} {
		original := files[name]
		files[name] = "stock"
		save()
		reject()
		files[name] = original
	}
	save()
	if err := os.Rename(probe, probe+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(probe+".real", probe); err != nil {
		t.Skip("cannot create test symlink")
	}
	reject()
}
