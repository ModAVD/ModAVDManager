// SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"strconv"

	"golang.org/x/sys/windows"

	"modavd/internal/errs"
)

// The existence of the named object is the lease. No thread ever owns the
// mutex, so a different goroutine may close it on release or idle timeout.
func lockPlayer(key Source) (func(), error) {
	name, err := windows.UTF16PtrFromString(`Local\ModAVD.Player.` + key.Kind + "." + key.Install + "." + strconv.Itoa(key.Index))
	if err == nil {
		var h windows.Handle
		h, err = windows.CreateMutex(nil, false, name)
		if err == nil {
			return func() { windows.CloseHandle(h) }, nil
		}
		if err == windows.ERROR_ALREADY_EXISTS {
			windows.CloseHandle(h)
			return nil, errs.Newf(errs.Busy, "源模拟器实例 %d 正被其他导入操作使用，请稍后重试", key.Index)
		}
	}
	return nil, errs.Wrap(errs.Internal, err, "无法确认源模拟器实例是否正在使用")
}
