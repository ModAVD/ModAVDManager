//go:build darwin || linux

package posix

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestOpenDiagnosticStaysInTheRoot(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	for _, err := range []error{
		os.Mkdir(filepath.Join(dir, "logs"), 0o700),
		os.WriteFile(filepath.Join(dir, "logs", "a.log"), []byte("inside"), 0o600),
		os.WriteFile(filepath.Join(outside, "a.log"), []byte("outside"), 0o600),
		os.Symlink(filepath.Join(outside, "a.log"), filepath.Join(dir, "logs", "link.log")),
		os.Symlink(outside, filepath.Join(dir, "linked")),
		syscall.Mkfifo(filepath.Join(dir, "logs", "fifo.log"), 0o600),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	f, err := OpenDiagnostic(dir, filepath.Join("logs", "a.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(data) != "inside" {
		t.Fatalf("read %q, %v", data, err)
	}
	if f, err = OpenDiagnostic(dir, "logs", true); err != nil {
		t.Fatal(err)
	}
	f.Close()
	for _, tc := range []struct {
		name      string
		directory bool
	}{
		{"logs/link.log", false}, {"linked/a.log", false}, {"linked", true}, {"logs/fifo.log", false}, {"logs", false},
		{"../" + filepath.Base(outside) + "/a.log", false}, {filepath.Join(outside, "a.log"), false},
	} {
		if f, err := OpenDiagnostic(dir, tc.name, tc.directory); err == nil {
			f.Close()
			t.Errorf("opened %s", tc.name)
		}
	}
}
