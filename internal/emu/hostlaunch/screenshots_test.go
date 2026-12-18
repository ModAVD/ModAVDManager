package hostlaunch

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/logx"
	"modavd/internal/testutil"
)

// TestScreenshotSavePath: <Pictures>\ModAVD, made when missing and kept when there; "" without a Pictures folder or
// when the folder cannot be made (a file in its place).
func TestScreenshotSavePath(t *testing.T) {
	log := logx.Nop()
	picturesDir := func() (string, string) { return "", "not found" }
	if got := ScreenshotSavePath(log, picturesDir); got != "" {
		t.Errorf("no Pictures folder: %q", got)
	}
	pictures := testutil.TempDir(t)
	picturesDir = func() (string, string) { return pictures, "" }
	want := filepath.Join(pictures, "ModAVD")
	for range 2 {
		if got := ScreenshotSavePath(log, picturesDir); got != want {
			t.Errorf("screenshotSavePath = %q, want %q", got, want)
		}
		if st, err := os.Stat(want); err != nil || !st.IsDir() {
			t.Errorf("%s not made: %v", want, err)
		}
	}
	blocked := testutil.TempDir(t)
	if err := os.WriteFile(filepath.Join(blocked, "ModAVD"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	picturesDir = func() (string, string) { return blocked, "" }
	if got := ScreenshotSavePath(log, picturesDir); got != "" {
		t.Errorf("ModAVD is a file: %q", got)
	}
}
