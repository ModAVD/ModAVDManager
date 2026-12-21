//go:build windows

package root

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const retainedFileIDInfo = 18 // FILE_INFO_BY_HANDLE_CLASS.FileIdInfo

var retainedFileInfoEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFileInformationByHandleEx")

// RetainedFileIdentity is an additional cheap check for a replaced file,
// including a same-size rename. It does not authenticate content.
func RetainedFileIdentity(path string) string {
	f, err := OpenShared(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return retainedFileIdentity(f)
}

func retainedFileIdentity(f *os.File) string {
	var info struct {
		Volume uint64
		ID     [16]byte
	}
	ok, _, _ := retainedFileInfoEx.Call(f.Fd(), retainedFileIDInfo, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 || info.ID == [16]byte{} {
		return ""
	}
	return fmt.Sprintf("%016x:%x", info.Volume, info.ID)
}
