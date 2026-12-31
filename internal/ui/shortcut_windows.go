package ui

import (
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The .lnk files of Windows, through IShellLinkW and IPersistFile: the format is the shell's own.

const desktopShortcuts = true

var (
	clsidShellLink = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLinkW  = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

type shellLink struct {
	vt *struct {
		query, addRef, release                            uintptr
		getPath, getIDList, setIDList                     uintptr
		getDescription, setDescription                    uintptr
		getWorkingDirectory, setWorkingDirectory          uintptr
		getArguments, setArguments                        uintptr
		getHotkey, setHotkey, getShowCmd, setShowCmd      uintptr
		getIconLocation, setIconLocation, setRelativePath uintptr
		resolve, setPath                                  uintptr
	}
}

type persistFile struct {
	vt *struct {
		query, addRef, release, getClassID, isDirty, load, save, saveCompleted, getCurFile uintptr
	}
}

func comError(what string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s: 0x%08X", what, uint32(hr))
	}
	return nil
}

// withShellLink gives use a new, empty shell link and its file side, on a thread with COM.
func withShellLink(use func(link *shellLink, file *persistFile) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// a failure shows in CoCreateInstance, except that the thread has COM of the other kind, which serves as well
	if hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentOle1); int32(hr) >= 0 {
		defer procCoUninitialize.Call()
	}
	var link *shellLink
	hr, _, _ := modole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&link)))
	if err := comError("CoCreateInstance(ShellLink)", hr); err != nil {
		return err
	}
	p := uintptr(unsafe.Pointer(link))
	defer syscall.SyscallN(link.vt.release, p)
	var file *persistFile
	hr, _, _ = syscall.SyscallN(link.vt.query, p, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&file)))
	if err := comError("QueryInterface(IPersistFile)", hr); err != nil {
		return err
	}
	defer syscall.SyscallN(file.vt.release, uintptr(unsafe.Pointer(file)))
	return use(link, file)
}

// newShortcutTemp makes an empty hidden file in dir for writeShortcut, which leaves it hidden: nothing shows on the
// desktop before the shortcut has its name.
func newShortcutTemp(dir string) (string, error) {
	path := filepath.Join(dir, ".modavd-"+rand.Text()+".tmp")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_HIDDEN, 0)
	if err != nil {
		return "", err
	}
	return path, windows.CloseHandle(h)
}

var setFileAttributes = windows.SetFileAttributes // for tests

// publishShortcut renames temp to file and shows it. A file that is there is replaced only with replace, otherwise the
// error is fs.ErrExist. One that cannot be shown gets the name temp again, so that no hidden file stays.
func publishShortcut(temp, file string, replace bool) error {
	from, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	var flags uint32
	if replace {
		flags = windows.MOVEFILE_REPLACE_EXISTING
	}
	if err := windows.MoveFileEx(from, to, flags); err != nil {
		return err
	}
	if err := setFileAttributes(to, windows.FILE_ATTRIBUTE_NORMAL); err != nil {
		return errors.Join(err, windows.MoveFileEx(to, from, 0))
	}
	return nil
}

// writeShortcut writes path, over a file that is there.
func writeShortcut(path string, sc shortcut) error {
	args := make([]string, len(sc.Args))
	for k, a := range sc.Args {
		args[k] = windows.EscapeArg(a)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	icon, err := windows.UTF16PtrFromString(sc.Icon)
	if err != nil {
		return err
	}
	return withShellLink(func(link *shellLink, file *persistFile) error {
		p := uintptr(unsafe.Pointer(link))
		for _, set := range []struct {
			what   string
			method uintptr
			value  string
		}{
			{"SetPath", link.vt.setPath, sc.Target},
			{"SetArguments", link.vt.setArguments, strings.Join(args, " ")},
			{"SetWorkingDirectory", link.vt.setWorkingDirectory, sc.Dir},
		} {
			value, err := windows.UTF16PtrFromString(set.value)
			if err != nil {
				return err
			}
			hr, _, _ := syscall.SyscallN(set.method, p, uintptr(unsafe.Pointer(value)))
			if err := comError(set.what, hr); err != nil {
				return err
			}
		}
		hr, _, _ := syscall.SyscallN(link.vt.setIconLocation, p, uintptr(unsafe.Pointer(icon)), uintptr(sc.IconIndex))
		if err := comError("SetIconLocation", hr); err != nil {
			return err
		}
		hr, _, _ = syscall.SyscallN(file.vt.save, uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(name)), 1)
		return comError("IPersistFile::Save", hr)
	})
}

// readShortcut reads path as it is stored: the target is not looked for.
func readShortcut(path string) (sc shortcut, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return sc, err
	}
	err = withShellLink(func(link *shellLink, file *persistFile) error {
		hr, _, _ := syscall.SyscallN(file.vt.load, uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(name)), 0) // STGM_READ
		if err := comError("IPersistFile::Load", hr); err != nil {
			return err
		}
		p := uintptr(unsafe.Pointer(link))
		buf := make([]uint16, 32768)
		size := uintptr(len(buf))
		text := func(what string, hr uintptr) (string, error) {
			s := windows.UTF16ToString(buf)
			clear(buf)
			return s, comError(what, hr)
		}
		var err error
		hr, _, _ = syscall.SyscallN(link.vt.getPath, p, uintptr(unsafe.Pointer(&buf[0])), size, 0, 4) // SLGP_RAWPATH
		if sc.Target, err = text("GetPath", hr); err != nil {
			return err
		}
		hr, _, _ = syscall.SyscallN(link.vt.getWorkingDirectory, p, uintptr(unsafe.Pointer(&buf[0])), size)
		if sc.Dir, err = text("GetWorkingDirectory", hr); err != nil {
			return err
		}
		var index int32
		hr, _, _ = syscall.SyscallN(link.vt.getIconLocation, p, uintptr(unsafe.Pointer(&buf[0])), size, uintptr(unsafe.Pointer(&index)))
		if sc.Icon, err = text("GetIconLocation", hr); err != nil {
			return err
		}
		sc.IconIndex = int(index)
		hr, _, _ = syscall.SyscallN(link.vt.getArguments, p, uintptr(unsafe.Pointer(&buf[0])), size)
		line, err := text("GetArguments", hr)
		if err != nil {
			return err
		}
		// the first word of a command line is read by other rules: it stands for the program
		args, err := windows.DecomposeCommandLine("x " + line)
		if err != nil {
			return err
		}
		sc.Args = args[1:]
		return nil
	})
	return sc, err
}
