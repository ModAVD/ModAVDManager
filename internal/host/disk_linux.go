package host

import "syscall"

// AllocatedFileBytes counts the blocks the file system has given the file, without its holes.
func AllocatedFileBytes(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Blocks) * 512, nil
}

func VolumeFileSystem(string) (string, error) { return "", errUnsupported }
func ReplaceFileDurable(string, string) error { return errUnsupported }
