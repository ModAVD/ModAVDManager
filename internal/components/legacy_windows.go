package components

import (
	"io/fs"
	"syscall"
)

// Junctions and other reparse tags must never be treated as plain folders.
func legacyReparse(st fs.FileInfo) bool {
	attrs, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attrs.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
