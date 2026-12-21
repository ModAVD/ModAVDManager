package appctl

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
)

func TestCheckAPKPath(t *testing.T) {
	dir := t.TempDir()
	apk := filepath.Join(dir, "Game.APK")
	if err := os.WriteFile(apk, []byte("PK"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := checkAPKPath(`"` + apk + `"`); err != nil || got != apk {
		t.Fatalf("checkAPKPath(%q) = %q, %v", apk, got, err)
	}
	for _, bad := range []string{"", "   ", filepath.Join(dir, "missing.apk"), filepath.Join(dir, "a.xapk"), dir + `\sub.apk`} {
		if _, err := checkAPKPath(bad); errs.CodeOf(err) != errs.InvalidArgument {
			t.Errorf("checkAPKPath(%q) = %v", bad, err)
		}
	}
	sub := filepath.Join(dir, "d.apk")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := checkAPKPath(sub); errs.CodeOf(err) != errs.InvalidArgument {
		t.Errorf("directory .apk accepted: %v", err)
	}
}

func TestResultLine(t *testing.T) {
	if got := resultLine("Performing Streamed Install\r\nSuccess\r\n\r\n"); got != "Success" {
		t.Errorf("got %q", got)
	}
	if got := resultLine("  \n"); got != "" {
		t.Errorf("got %q", got)
	}
}
