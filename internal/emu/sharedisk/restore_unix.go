//go:build !windows

package sharedisk

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func openRestored(path string, seal bool) (*os.File, error) {
	if seal {
		return os.OpenFile(path, os.O_RDWR, 0)
	}
	return os.Open(path)
}

func restoreChange(f *os.File) string {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil {
		return ""
	}
	return strconv.FormatInt(st.Ctim.Nano(), 10)
}
