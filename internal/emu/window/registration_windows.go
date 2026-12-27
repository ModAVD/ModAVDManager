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
// sibling INI only during startup. An existing file can be read but never
// belongs to the current launch, even when identical to our temporary INI.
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
		return nil, &os.PathError{Op: "verify", Path: avd.IniPath(r, i), Err: fs.ErrInvalid}
	}
	path := filepath.Join(filepath.Dir(dir), root.AvdName(i)+".ini")
	data := "avd.ini.encoding=UTF-8\npath=" + dir + "\ntarget=android-37.0\n"
	release, err := openWindowRegistration(path, data)
	if err != nil {
		return nil, &os.PathError{Op: "prepare window registration", Path: path, Err: err}
	}
	return func() error {
		if err := release(); err != nil {
			return &os.PathError{Op: "release window registration", Path: path, Err: err}
		}
		return nil
	}, nil
}

func openWindowRegistration(path, data string) (func() error, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Do not allow another writer or rename while the SDK opens the file.
	// Delete-on-close is incompatible with the SDK reader's sharing mode.
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ, nil, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		// An interrupted startup can leave this file behind. Pin the actual
		// object against writes and replacement until the SDK has read it.
		existing, err := windows.CreateFile(name, windows.GENERIC_READ,
			windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return nil, err
		}
		file := os.NewFile(uintptr(existing), path)
		if err := verifyWindowRegistration(file, nil, data); err != nil {
			file.Close()
			return nil, err
		}
		return file.Close, nil
	}
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(h), path)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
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
	if n, err := file.WriteString(data); err != nil {
		// A full disk can leave only a prefix. Clean up only if the original
		// file still contains exactly the bytes this write reported.
		data = data[:n]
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
	if err := verifyWindowRegistration(file, original, data); err != nil {
		return err
	}
	disposition := [4]byte{1}
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &disposition[0], uint32(len(disposition)))
}

func verifyWindowRegistration(file *os.File, original fs.FileInfo, data string) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.NumberOfLinks != 1 {
		return fs.ErrInvalid
	}
	st, err := file.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || original != nil && !os.SameFile(original, st) {
		return fs.ErrInvalid
	}
	// A writer could have edited this same file during a retry.
	current, err := io.ReadAll(io.LimitReader(file, int64(len(data))+1))
	if err != nil {
		return err
	}
	if string(current) != data {
		return fs.ErrInvalid
	}
	return nil
}
