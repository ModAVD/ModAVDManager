//go:build !windows

package components

import "io/fs"

func legacyReparse(st fs.FileInfo) bool { return st.Mode()&fs.ModeSymlink != 0 }
