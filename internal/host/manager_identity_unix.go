//go:build (darwin && arm64) || (linux && amd64)

package host

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// managerRootIdentity identifies aliases of one root on both case-sensitive
// and case-insensitive volumes, without conflating distinct case-sensitive roots.
func managerRootIdentity(path string) string {
	if info, err := os.Stat(path); err == nil {
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
		}
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return filepath.Clean(path)
}
