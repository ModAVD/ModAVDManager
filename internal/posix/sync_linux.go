package posix

import "os"

// SyncFile flushes the file to stable storage before a namespace change.
func SyncFile(f *os.File) error { return f.Sync() }
