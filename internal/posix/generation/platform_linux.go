package generation

import "os"

func syncFile(f *os.File) error { return f.Sync() }
