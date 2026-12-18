package hostlaunch

import (
	"os"
	"path/filepath"
	"testing"
)

// TestHostPicturesDir: the real lookup answers with an existing folder (or says why not); it is only read.
func TestHostPicturesDir(t *testing.T) {
	dir, why := PicturesDir()
	if dir == "" {
		t.Skipf("no Pictures folder here: %s", why)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() || !filepath.IsAbs(dir) {
		t.Errorf("PicturesDir = %q: %v", dir, err)
	}
}
