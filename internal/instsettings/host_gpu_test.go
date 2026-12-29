package instsettings

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostGPUExistsOnlyInFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	key := "vk:10de:28e0:" + strings.Repeat("ab", 16)
	getenv := func(name string) string {
		if name == "ANDROID_EMU_VK_SELECT_GPU" {
			return "0"
		}
		return ""
	}
	if err := os.WriteFile(path, []byte("[emulator]\nhost_gpu = \""+key+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, warnings := Load(dir, getenv)
	if s.HostGPU != key {
		t.Fatalf("HostGPU = %q, want %q, warnings = %v", s.HostGPU, key, warnings)
	}
	if err := os.WriteFile(path, []byte("[emulator]\nhost_gpu = \"auto\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, warnings = Load(dir, getenv)
	if s.HostGPU != "" {
		t.Fatalf("auto HostGPU = %q, warnings = %v", s.HostGPU, warnings)
	}
	if err := os.WriteFile(path, []byte("[emulator]\nhost_gpu = 123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, warnings = Load(dir, getenv)
	if s.HostGPU != "" || len(warnings) == 0 || !strings.Contains(warnings[0], "host_gpu") {
		t.Fatalf("invalid HostGPU = %q, warnings = %v", s.HostGPU, warnings)
	}
}

func TestWithHostGPUKeepsCommentsAndUnknownSettings(t *testing.T) {
	key := "vk:10de:28e0:" + strings.Repeat("ab", 16)
	key2 := "vk:8086:a788:" + strings.Repeat("cd", 16)
	base := append([]byte("\xef\xbb\xbf"), []byte("# top\r\n[emulator]\r\n# keep\r\nfoo = \"bar\"\r\n")...)
	out, err := WithHostGPU(base, key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out, []byte("\xef\xbb\xbf")) || !bytes.Contains(out, []byte("# top\r\n")) || !bytes.Contains(out, []byte("foo = \"bar\"\r\n")) {
		t.Fatalf("lost BOM, comment or unknown key: %q", out)
	}
	out, err = WithHostGPU(out, key2)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(out), "host_gpu") != 1 || !strings.Contains(string(out), key2) {
		t.Fatalf("update duplicated or lost key: %q", out)
	}
	vals, _ := parse(out)
	if fv := vals[KeyHostGPU]; fv.invalid || fv.value != key2 {
		t.Fatalf("host_gpu = %+v", fv)
	}
}

func TestWithHostGPUOtherTOMLForms(t *testing.T) {
	key := "vk:10de:28e0:" + strings.Repeat("ab", 16)
	for _, tc := range []struct{ name, in string }{
		{"missing table", "theme = \"dark\"\n"},
		{"dotted", "emulator.host_gpu = \"auto\"\nfoo = 1\n"},
		{"inline", "emulator = { foo = \"bar\" }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := WithHostGPU([]byte(tc.in), key)
			if err != nil {
				t.Fatal(err)
			}
			vals, _ := parse(out)
			if fv := vals[KeyHostGPU]; fv.invalid || fv.value != key {
				t.Fatalf("host_gpu = %+v in %q", fv, out)
			}
			if strings.HasPrefix(tc.name, "inline") && !strings.Contains(string(out), "foo") {
				t.Fatalf("unknown inline key lost: %q", out)
			}
			if tc.name == "dotted" && !strings.Contains(string(out), "foo = 1") {
				t.Fatalf("unknown key lost: %q", out)
			}
		})
	}
	if _, err := WithHostGPU([]byte("[emulator]\n"), "not a key"); err == nil {
		t.Fatal("invalid key accepted")
	}
}
