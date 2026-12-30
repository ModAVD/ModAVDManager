package report

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// testOpen stands in for posix.OpenDiagnostic, so that the shared report's tests run on Windows too.
func testOpen(rootDir, relative string, _ bool) (*os.File, error) {
	path := rootDir
	for _, part := range strings.Split(filepath.Clean(relative), string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, errors.New("link")
		}
	}
	return os.Open(path)
}
