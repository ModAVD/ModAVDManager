//go:build windows && amd64

package root

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"modavd/internal/errs"
	"modavd/internal/host"
)

const hasStorageIdentity = true

// Only interpret these errors at the volume root, never on a child path.
func storageVolumeOffline(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_DRIVE) || errors.Is(err, windows.ERROR_NOT_READY)
}

func fixedVolume(path string) bool {
	drive, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	return err == nil && windows.GetDriveType(drive) == windows.DRIVE_FIXED
}

var storageVolumeFileSystem = host.VolumeFileSystem

// New destinations must support the same atomic replacements as disk growth and compaction.
func checkStorageVolume(parent string) error {
	name, err := storageVolumeFileSystem(parent)
	if err != nil {
		return err
	}
	switch strings.ToUpper(name) {
	case "NTFS", "REFS":
		return nil
	default:
		return errs.Newf(errs.Unsupported, "实例存放目录所在卷是 %s，请选择 NTFS 或 ReFS 卷上的文件夹", name)
	}
}

func storageLink(st fs.FileInfo) bool {
	attr, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func storageIdentity(dir string) (string, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || storageLink(st) {
		return "", fs.ErrInvalid
	}
	return storageEntryID(dir, true)
}

func storageEntryID(path string, directory bool) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return storageHandleID(h, directory)
}

func storageHandleID(h windows.Handle, directory bool) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		return "", fs.ErrInvalid
	}
	return fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}

// LocalRemovalID identifies an empty default directory with both registrations
// still intact. A missing config alone is never permission to retry a delete.
func (r *Root) LocalRemovalID(i int) string {
	id, _ := r.localRemoval(i, "", false)
	return id
}

// RemoveRegisteredLocal handles the first delete of a standard default
// instance under the config lock. Only an old or incomplete registration
// may use the legacy cleanup path. Never fall back after touching any data.
func (r *Root) RemoveRegisteredLocal(i int) (bool, error) {
	if !ValidIndex(i) {
		return false, nil
	}
	dir := r.DefaultInstanceDir(i)
	id, err := r.localRemoval(i, "", true)
	if err != nil {
		return true, err
	}
	if id == "" {
		// A previously validated attempt must never fall back to RemoveAll
		// if the INI or metadata disappeared before the retry.
		if _, err := os.Lstat(filepath.Join(dir, deletePendingName)); !errors.Is(err, fs.ErrNotExist) {
			return true, storageChanged(i)
		}
		return false, nil
	}
	tree, err := os.OpenRoot(dir)
	if err != nil {
		return true, err
	}
	defer tree.Close()
	pinned, err := tree.Stat(".")
	if err != nil {
		return true, err
	}
	check := func() error {
		if st, err := os.Lstat(dir); err != nil || !os.SameFile(st, pinned) {
			return storageChanged(i)
		}
		if _, err := os.Lstat(filepath.Join(dir, StorageOwner)); !errors.Is(err, fs.ErrNotExist) {
			return storageChanged(i)
		}
		if current, err := r.localRemoval(i, "", true); err != nil || current != id {
			return storageChanged(i)
		}
		return nil
	}
	if err := check(); err != nil {
		return true, err
	}
	remove := retryStorageRemoval(check)
	if err := clearStorageContents(tree, remove); err != nil {
		return true, err
	}
	if err := remove(func() error { return clearDeletePending(tree) }); err != nil {
		return true, err
	}
	// OpenRoot pins the directory without sharing deletion. Release it
	// before opening the original directory and INI for deletion by ID.
	if err := tree.Close(); err != nil {
		return true, err
	}
	return true, remove(func() error { return r.FinishLocalRemoval(i, id) })
}

// FinishLocalRemoval runs with the instance config lock held.
func (r *Root) FinishLocalRemoval(i int, id string) error {
	if id == "" {
		return fs.ErrInvalid
	}
	_, err := r.localRemoval(i, id, false)
	return err
}

func openRemovalPath(path string, directory, deleting bool) (*os.File, string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, "", err
	}
	access, share := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if deleting {
		access |= windows.DELETE
		share = windows.FILE_SHARE_READ
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	id, err := storageHandleID(h, directory)
	if err != nil {
		windows.CloseHandle(h)
		return nil, "", err
	}
	return os.NewFile(uintptr(h), path), id, nil
}

// Check and remove on the same handles. Acquire deletion rights on both
// entries before changing either, so a busy INI leaves the card usable.
// Only the initial probe (preparing) may inspect a populated directory.
// Neither the status card nor its confirmation grants recursive deletion.
func (r *Root) localRemoval(i int, expected string, preparing bool) (string, error) {
	if !ValidIndex(i) {
		return "", fs.ErrInvalid
	}
	if _, err := os.Lstat(r.StorageRecord(i)); !errors.Is(err, fs.ErrNotExist) {
		return "", storageChanged(i)
	}
	if st, err := os.Lstat(r.AvdHome()); err != nil || !st.IsDir() || storageLink(st) {
		return "", storageChanged(i)
	}
	dir, dirID, err := openRemovalPath(r.DefaultInstanceDir(i), true, expected != "")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if !preparing || expected != "" {
		if _, err := dir.Readdirnames(1); err != io.EOF {
			return "", storageChanged(i)
		}
	}
	ini, iniID, err := openRemovalPath(filepath.Join(r.AvdHome(), AvdName(i)+".ini"), false, expected != "")
	if preparing && errors.Is(err, fs.ErrNotExist) {
		return "", nil // creation stopped before publishing the INI
	}
	if err != nil {
		return "", err
	}
	defer ini.Close()
	data, err := io.ReadAll(io.LimitReader(ini, 32769))
	if err != nil || len(data) > 32768 {
		return "", storageChanged(i)
	}
	_, values := ReadKeyValues(data, true)
	if _, external := values[ExternalStorageKey]; external {
		return "", storageChanged(i)
	}
	meta, err := r.ReadInstanceMeta(i)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", storageChanged(i)
	}
	if meta == nil || !strings.EqualFold(filepath.Clean(values["path"]), dir.Name()) ||
		!strings.EqualFold(filepath.Clean(values["path.rel"]), filepath.Join(AvdDir, AvdName(i)+".avd")) {
		if preparing {
			return "", nil // legacy registration, not eligible for a recovery card
		}
		return "", storageChanged(i)
	}
	// Do not expose volume or file IDs through the status API.
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(dirID+"\n"+iniID+"\n"+string(data))))
	if expected == "" {
		return id, nil
	}
	if expected != id {
		return "", storageChanged(i)
	}
	// Deletion takes effect on close. Revoke the pending deletions if the
	// directory gained a file, the INI is read-only or metadata cannot be saved.
	mark := func(f *os.File, remove byte) error {
		disposition := [4]byte{remove}
		return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &disposition[0], uint32(len(disposition)))
	}
	if err := mark(dir, 1); err != nil {
		return "", err
	}
	if err := mark(ini, 1); err != nil {
		return "", errors.Join(err, mark(dir, 0))
	}
	if err := r.RemoveInstanceMeta(i); err != nil {
		return "", errors.Join(err, mark(ini, 0), mark(dir, 0))
	}
	return id, nil
}

func publishStorageRecord(temp, path string) error {
	src, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// No MOVEFILE_REPLACE_EXISTING: a conflicting file belongs to someone else.
	if err := windows.MoveFileEx(src, dst, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: temp, New: path, Err: err}
	}
	return nil
}
