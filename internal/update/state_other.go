//go:build !windows

package update

import (
	"errors"
	"os"
	"path/filepath"
)

func isReparsePoint(st os.FileInfo) bool { return st.Mode()&os.ModeSymlink != 0 }
func removeLink(p string) bool           { return os.Remove(p) == nil }

// fileInUse: a loaded library or an open file never stops a rename or an unlink here.
func fileInUse(string) bool { return false }

func resolvePath(path string) (string, error) { return filepath.EvalSymlinks(path) }

// Retaining Classic during the Windows whole-package swap is Windows-only.
func renameRetainedFile(string, string) error { return errors.ErrUnsupported }

func (l layout) copyPackageFile(rel string, _ bool) error {
	return copyFile(l.at(rel), l.pkgAt(rel))
}
