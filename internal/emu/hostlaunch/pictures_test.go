package hostlaunch

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/testutil"
)

// A second screenshot in the same second gets a number; nothing is ever written over.
func TestSavePictureNumbers(t *testing.T) {
	dir := testutil.TempDir(t)
	for n, want := range []string{"主号.png", "主号 (2).png", "主号 (3).png"} {
		got, err := SavePicture(dir, "主号", []byte{byte(n)})
		if err != nil || got != want {
			t.Fatalf("%q %v, want %q", got, err, want)
		}
	}
	for n, name := range []string{"主号.png", "主号 (2).png", "主号 (3).png"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || len(b) != 1 || b[0] != byte(n) {
			t.Errorf("%s: %v %v", name, b, err)
		}
	}
}
