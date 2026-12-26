//go:build windows && amd64

package window

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"modavd/internal/avd"
	"modavd/internal/root"
)

// Fishtank replaces ANDROID_AVD_HOME with the parent of the discovered
// avd.dir. The real registration stays in the bundle. Expose a minimal
// sibling INI only during startup, never adopting an existing sibling.
func prepareWindowRegistration(r *root.Root, in *avd.Instance) (func() error, error) {
	i := in.Index
	dir, err := r.ResolveInstanceDir(i)
	if err != nil || dir == r.DefaultInstanceDir(i) {
		return nil, err
	}
	reg, err := avd.ReadIni(avd.IniPath(r, i))
	if err != nil {
		return nil, err
	}
	if dir != in.Dir || !avd.ManagedPathEqual(reg.Value("path"), dir) || reg.Value("path.rel") != "" ||
		reg.Value(root.ExternalStorageKey) != "true" || reg.Value("target") != "android-37.0" {
		return nil, fs.ErrInvalid
	}
	path := filepath.Join(filepath.Dir(dir), root.AvdName(i)+".ini")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Do not allow another writer or rename while the SDK opens the file.
	// Delete-on-close is incompatible with the SDK reader's sharing mode.
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ, nil, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(h), path)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	data := "avd.ini.encoding=UTF-8\npath=" + dir + "\ntarget=android-37.0\n"
	release := func() error {
		if err := file.Close(); err != nil {
			return err
		}
		// The SDK may still have its INI open briefly when the first
		// window appears. Each retry opens and checks the original ID.
		for wait := 20 * time.Millisecond; ; wait *= 2 {
			err := removeWindowRegistration(path, info, data)
			if wait > 700*time.Millisecond || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
				return err
			}
			time.Sleep(wait)
		}
	}
	if _, err := file.WriteString(data); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Reopen without following a replacement link. Verify and delete on the
// same handle so a name swap cannot make us unlink another file.
func removeWindowRegistration(path string, original fs.FileInfo, data string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.DELETE|windows.GENERIC_READ,
		windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(h), path)
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(original, st) {
		return fs.ErrInvalid
	}
	// A writer could have edited this same file during a retry.
	current, err := io.ReadAll(io.LimitReader(file, int64(len(data))+1))
	if err != nil || string(current) != data {
		return fs.ErrInvalid
	}
	disposition := [4]byte{1}
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &disposition[0], uint32(len(disposition)))
}
