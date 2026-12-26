//go:build windows

package disk

import (
	"os"
	"syscall"

	"modavd/internal/errs"
)

// CheckCompactOverlayLinks refuses Windows reparse points and multi-link hardlinks before compact/grow.
func CheckCompactOverlayLinks(path string, st os.FileInfo) error {
	reparseError := func() error {
		return errs.New(errs.Unsupported, "数据盘文件使用了链接或重定向，不能安全整理").WithOutput(path).
			WithAdvice("请先备份实例，再把这个文件换成它的完整副本")
	}
	if st.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return reparseError()
	}
	if !st.Mode().IsRegular() {
		return nil
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法确认数据盘文件是否独立，不能安全整理").WithOutput(path + ": " + err.Error())
	}
	h, err := syscall.CreateFile(p, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法确认数据盘文件是否独立，不能安全整理").WithOutput(path + ": " + err.Error())
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return errs.Wrap(errs.Internal, err, "无法确认数据盘文件是否独立，不能安全整理").WithOutput(path + ": " + err.Error())
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return reparseError()
	}
	if info.NumberOfLinks > 1 {
		return errs.Newf(errs.Unsupported, "同一数据盘文件有 %d 个名称，不能安全整理", info.NumberOfLinks).WithOutput(path).
			WithAdvice("请先备份实例，再把这个文件换成它的完整副本")
	}
	return nil
}
