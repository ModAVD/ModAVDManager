//go:build !windows

package root

import "os"

func RetainedFileIdentity(string) string { return "" }

func retainedFileIdentity(*os.File) string { return "" }
