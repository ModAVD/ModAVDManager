//go:build windows

package win

import (
	"errors"
	"syscall"
)

func checkPresentPipeHandles(h []syscall.Handle) error {
	if len(h) == 0 {
		return nil
	}
	if len(h) != 2 || h[0] == h[1] {
		return errors.New("invalid private present pipe pair")
	}
	for _, x := range h {
		if x == 0 || x == syscall.InvalidHandle {
			return errors.New("invalid private present pipe handle")
		}
		t, err := syscall.GetFileType(x)
		if err != nil || t != syscall.FILE_TYPE_PIPE {
			return errors.New("present transport requires pipe handles")
		}
	}
	return nil
}
