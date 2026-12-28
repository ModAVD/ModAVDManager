package root

import (
	"errors"
	"os"
	"path/filepath"
)

// NextGuestDir selects a single guest component tree for this installation.
// Older packages and standalone CLIs use the separately prepared SDK.
func (r *Root) NextGuestDir() string {
	dir := filepath.Join(r.Dir, LinuxGuestDir)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return r.EngineEmulatorDir()
	}
	return dir
}
