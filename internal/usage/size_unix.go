//go:build !windows

// Copyright 2026 jinghero

package usage

import (
	"io/fs"
	"os"
	"syscall"

	"modavd/internal/posix"
)

type fileID struct {
	dev uint64
	ino uint64
}

func isLink(info fs.FileInfo) bool { return info.Mode()&fs.ModeSymlink != 0 }

func allocation(_ *os.File, _ string, info fs.FileInfo) (uint64, fileID, error) {
	st := info.Sys().(*syscall.Stat_t)
	var id fileID
	if st.Nlink > 1 {
		id = fileID{uint64(st.Dev), uint64(st.Ino)}
	}
	return uint64(st.Blocks) * 512, id, nil
}

func available(dir string) (uint64, error) {
	return posix.AvailableBytes(dir)
}
