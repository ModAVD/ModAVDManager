//go:build windows

package framegen

import (
	"bytes"
	"debug/pe"
	"os"
	"sync"
	"time"
)

// Supported is whether the window program was built with this feature: it then carries the marker of the private
// frame transport.
func Supported(exe string) bool {
	st, err := os.Stat(exe)
	if err != nil {
		return false
	}
	key := fileKey{exe, st.Size(), st.ModTime()}
	supported.Lock()
	defer supported.Unlock()
	if supported.key != key {
		supported.key, supported.ok = key, HasTransport(exe)
	}
	return supported.ok
}

type fileKey struct {
	path string
	size int64
	mod  time.Time
}

var supported struct {
	sync.Mutex
	key fileKey
	ok  bool
}

// HasTransport is whether a program (the engine's launcher or the window program) speaks the private frame transport.
func HasTransport(exe string) bool {
	f, err := pe.Open(exe)
	if err != nil {
		return false
	}
	defer f.Close()
	section := f.Section(".mdpr")
	if section == nil || section.Size > 4096 {
		return false
	}
	b, err := section.Data()
	return err == nil && bytes.HasPrefix(b, []byte("MAVDPR1\x00"))
}
