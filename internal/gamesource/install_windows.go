// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Expand 8.3 names without resolving junctions or changing the path used for I/O.
// The default vms directory may not exist yet, so try its parent as well.
func longInstallPath(path string) string {
	if !strings.Contains(path, "~") {
		return path
	}
	buf := make([]uint16, 32768)
	for _, dir := range []string{path, filepath.Dir(path)} {
		p, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			return path
		}
		n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
		if err == nil && n > 0 && int(n) < len(buf) {
			long := windows.UTF16ToString(buf[:n])
			if dir != path {
				return filepath.Join(long, filepath.Base(path))
			}
			return long
		}
	}
	return path
}

func regString(hive syscall.Handle, key, value string, view uint32) string {
	sub, _ := syscall.UTF16PtrFromString(key)
	name, _ := syscall.UTF16PtrFromString(value)
	var h syscall.Handle
	if syscall.RegOpenKeyEx(hive, sub, 0, syscall.KEY_QUERY_VALUE|view, &h) != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)
	buf := make([]uint16, 32768)
	size := uint32(len(buf) * 2)
	var typ uint32
	if syscall.RegQueryValueEx(h, name, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil || typ != syscall.REG_SZ {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

const uninstallKey = "SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\"

// mumuRecords is replaced in tests.
var mumuRecords = func() []mumuRecord {
	return mumuRegistryRecords(func(key, name string, view uint32) string {
		return regString(syscall.HKEY_LOCAL_MACHINE, key, name, view)
	})
}

func mumuRegistryRecords(value func(key, name string, view uint32) string) []mumuRecord {
	views := [...]uint32{syscall.KEY_WOW64_64KEY, syscall.KEY_WOW64_32KEY}
	var records []mumuRecord
	for _, entry := range []string{
		"MuMuPlayer",
		"MuMuPlayer-15.0",
		"MuMuPlayer-12.0",
		"MuMuPlayerGlobal-15.0",
		"MuMuPlayerGlobal-12.0",
		"YXArkNights-12.0",
		"MuMuPlayerGlobal",
	} {
		key := uninstallKey + entry
		// The product name of the installation, or the name of its registry key.
		edition := func(view uint32) string {
			if name := value(key, "DisplayName", view); name != "" {
				return name
			}
			return entry
		}
		for _, view := range views {
			if dir := value(key, "InstallLocation", view); dir != "" {
				records = append(records, mumuRecord{dir, edition(view)})
			}
		}
		for _, view := range views {
			if dir := mumuUninstallDir(value(key, "UninstallString", view)); dir != "" {
				records = append(records, mumuRecord{dir, edition(view)})
			}
		}
	}
	return records
}

// mumuUninstallDir extracts the install directory from the registered uninstaller path.
func mumuUninstallDir(command string) string {
	const filename = "uninstall.exe"
	exe := strings.TrimSpace(command)
	if rest, quoted := strings.CutPrefix(exe, "\""); quoted {
		var closed bool
		exe, _, closed = strings.Cut(rest, "\"")
		if !closed {
			return ""
		}
	} else {
		for i, r := range exe {
			if (r == ' ' || r == '\t') && strings.EqualFold(filepath.Base(exe[:i]), filename) {
				exe = exe[:i]
				break
			}
		}
	}
	if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Base(exe), filename) {
		return ""
	}
	return filepath.Dir(exe)
}

func ldInstallations() []installation {
	var records []ldRecord
	for _, version := range []string{"14", "9"} {
		key := `Software\leidian\LDPlayer` + version
		records = append(records, ldRecord{
			version: version,
			dir:     regString(syscall.HKEY_CURRENT_USER, key, "InstallDir", 0),
			data:    regString(syscall.HKEY_CURRENT_USER, key, "DataDir", 0),
		})
	}
	return ldInstallationsOf(records, os.Getenv("SystemDrive"))
}

// A custom installation folder need not contain the version in its name.
// Keep the LDPlayer 14 NAT checks restricted to that edition.
func ldFolderEdition(exe string) string {
	var handle windows.Handle
	if size, err := windows.GetFileVersionInfoSize(exe, &handle); err == nil && size > 0 && size <= 1<<20 {
		buf := make([]byte, size)
		ptr := unsafe.Pointer(&buf[0])
		var info *windows.VS_FIXEDFILEINFO
		var n uint32
		if windows.GetFileVersionInfo(exe, 0, size, ptr) == nil &&
			windows.VerQueryValue(ptr, `\`, unsafe.Pointer(&info), &n) == nil && info != nil && uintptr(n) >= unsafe.Sizeof(*info) {
			switch info.ProductVersionMS >> 16 {
			case 14:
				return ldPlayer14Edition
			case 9:
				return "LDPlayer 9"
			}
		}
	}
	for _, version := range []string{"14", "9"} {
		if strings.EqualFold(filepath.Base(filepath.Dir(exe)), "LDPlayer"+version) {
			return "LDPlayer " + version
		}
	}
	return "LDPlayer"
}
