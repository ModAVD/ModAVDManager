package sharedisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"modavd/internal/emu/disk"
	"modavd/internal/win"
)

// On NTFS, qemu-img 2.12 can reserve the entire logical size of a
// writable sparse raw file while reading it as the new rebase backing.
// Never change the live file's attributes, even briefly: a killed writer
// must leave the original instance usable.
func (v Volume) rawBacking(ctx context.Context, obj object, target string, need int64) (string, func() error, error) {
	st, err := regular(target)
	if err != nil {
		return "", nil, err
	}
	// A merge can reuse another instance's base. Neither its name nor
	// the hash of the guest-visible disk proves its raw seed is ours.
	if obj.Seed != "" && st.Size() == obj.SeedLength {
		seed := obj.path(obj.Seed)
		if equalRaw(ctx, target, seed, st.Size()) {
			return seed, nil, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	// Flattened objects have no seed. Make a sparse, read-only copy
	// for the transfer only. The final header always names the local seed.
	parent, pattern := filepath.Dir(target), ".modavd-rebase-"
	if target == v.Local {
		// Detach owns the pool lock. A crash leaves a normal build stage
		// for the next sweep. A private clone owns only its new directory.
		parent, pattern = filepath.Dir(obj.dir), ".build-"
	}
	dir, err := os.MkdirTemp(parent, pattern)
	if err != nil {
		return "", nil, err
	}
	release := func() error { return removeStage(dir) }
	path := filepath.Join(dir, filepath.Base(target))
	n := st.Size()
	if v.CopyBase != nil {
		n, err = allocated(target)
	}
	if err == nil {
		err = v.spaceAt(parent, n+need)
	}
	if err == nil {
		if v.CopyBase != nil {
			err = v.CopyBase(ctx, target, path)
		} else {
			err = disk.CopyFileSync(ctx, target, path, make([]byte, batch), func(int64) {})
		}
	}
	if err == nil {
		// A filesystem may have fallen back to a dense copy.
		err = v.spaceAt(parent, need)
	}
	if err == nil {
		err = unchanged(target, st)
	}
	if err == nil {
		err = sealFile(path)
	}
	if err == nil {
		var copyInfo os.FileInfo
		copyInfo, err = regular(path)
		if err == nil && (copyInfo.Size() != st.Size() || copyInfo.Mode().Perm()&0222 != 0) {
			err = errors.New("invalid temporary raw backing")
		}
	}
	if err != nil {
		return "", nil, errors.Join(err, release())
	}
	return path, release, nil
}

type rawRange = win.FileRange

func rawRanges(ctx context.Context, f *os.File, size int64) ([]rawRange, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ranges, err := win.FileAllocatedRanges(f, size)
	if err == windows.ERROR_INVALID_FUNCTION || err == windows.ERROR_NOT_SUPPORTED {
		return []rawRange{{Offset: 0, Length: size}}, nil
	}
	return ranges, err
}
