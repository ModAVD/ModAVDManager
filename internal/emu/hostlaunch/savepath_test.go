package hostlaunch

import (
	"os"
	"path/filepath"
	"testing"
)

// TestHostFolders: the real lookups answer with an existing folder (or say why not); they are only read.
func TestHostFolders(t *testing.T) {
	for name, find := range map[string]func() (string, string){"Pictures": PicturesDir, "Downloads": DownloadsDir} {
		dir, why := find()
		if dir == "" {
			t.Logf("no %s folder here: %s", name, why)
			continue
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() || !filepath.IsAbs(dir) {
			t.Errorf("%s = %q: %v", name, dir, err)
		}
	}
}
