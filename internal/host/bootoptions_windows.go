//go:build windows

package host

import (
	"syscall"
	"unsafe"
)

// ReadBootOptions reads the options the running Windows was started with. The registry has them for every user;
// bcdedit itself needs an administrator.
func ReadBootOptions() (BootOptions, error) {
	path, err := syscall.UTF16PtrFromString(`SYSTEM\CurrentControlSet\Control`)
	if err != nil {
		return nil, err
	}
	name, err := syscall.UTF16PtrFromString("SystemStartOptions")
	if err != nil {
		return nil, err
	}
	var k syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, path, 0, syscall.KEY_QUERY_VALUE, &k); err != nil {
		return nil, err
	}
	defer syscall.RegCloseKey(k)
	var typ, n uint32
	if err := syscall.RegQueryValueEx(k, name, nil, &typ, nil, &n); err != nil {
		return nil, err
	}
	buf := make([]uint16, n/2+2) // never empty, and ends in a zero whatever the registry holds
	n = uint32(len(buf)-1) * 2
	if err := syscall.RegQueryValueEx(k, name, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &n); err != nil {
		return nil, err
	}
	if typ != syscall.REG_SZ {
		return nil, syscall.ERROR_FILE_NOT_FOUND
	}
	return ParseBootOptions(syscall.UTF16ToString(buf)), nil
}
