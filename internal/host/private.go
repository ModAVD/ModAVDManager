package host

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// WritePrivateJSON replaces a 0600 journal under the caller's lock.
// A directory sync failure can be reported after a successful rename.
func WritePrivateJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".next-")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = syncPrivateFile(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return SyncParent(path)
}

// SyncParent persists the change to the directory entry for path.
func SyncParent(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return syncPrivateFile(dir)
}
