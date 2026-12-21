//go:build darwin || linux

package posix

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Presentation delays only the first show of a newly spawned window.
// An unlocked, missing or unreadable file always means "show". The
// kernel releases the lock even if the manager exits before Release.
type Presentation struct {
	file *os.File
	once sync.Once
}

func HoldGameWindow() (*Presentation, error) {
	dir, err := filepath.Abs(os.TempDir())
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "modavd-game-*")
	if err != nil {
		return nil, err
	}
	p := &Presentation{file: f}
	if err := LockFile(context.Background(), f, syscall.LOCK_EX, false); err != nil {
		p.Release()
		return nil, err
	}
	return p, nil
}

func (p *Presentation) Path() string { return p.file.Name() }

func (p *Presentation) Release() {
	p.once.Do(func() {
		f := p.file
		// Never remove a replacement path in a shared temporary directory.
		if mine, err := f.Stat(); err == nil {
			if current, err := os.Lstat(f.Name()); err == nil && os.SameFile(mine, current) {
				_ = os.Remove(f.Name())
			}
		}
		_ = f.Close()
	})
}
