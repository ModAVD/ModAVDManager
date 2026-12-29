//go:build linux || (darwin && arm64 && cgo)

package host

import "os"

// IsSparseFile reports whether the file takes less space than its size: there is no sparse attribute as on Windows.
func IsSparseFile(path string) (bool, error) {
	st, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	n, err := AllocatedFileBytes(path)
	return err == nil && n < uint64(st.Size()), err
}
