//go:build windows

package root

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"

	"modavd/internal/host"
	"modavd/internal/jsonord"
)

// Refresh is best effort. A valid read remains valid even when another caller,
// a package transaction, or the file system prevents this optional write.
func (r *Root) refreshRetainedIDs(sdk string, proof retainedProof) {
	lockPath := UpdateLockPath(r.Dir)
	if !plainRetentionDir(filepath.Dir(lockPath)) || !plainRetentionFile(lockPath) || !receiptUpdateIdle(r.Dir) {
		return
	}
	lock, ok, err := host.TryLock(lockPath)
	if err != nil || !ok {
		return
	}
	defer lock.Unlock()
	if !receiptUpdateIdle(r.Dir) || !plainRetentionDir(filepath.Dir(sdk)) || !plainRetentionDir(sdk) {
		return
	}

	path := filepath.Join(sdk, RetainedClassicFile)
	current, ok := readSmallRetainedFile(path, 256<<10)
	if !ok || !bytes.Equal(current, proof.raw) {
		return // Another reader or a completed update already changed it.
	}
	publisher, ok := readSmallRetainedFile(r.ManifestPath(), 8<<20)
	if !ok || sha256.Sum256(publisher) != proof.publisher {
		return
	}
	for _, file := range proof.core {
		f, info, ok := openRetainedRegular(sdk, file.rel[len(retainedSDKPrefix):])
		if !ok {
			return
		}
		id := retainedFileIdentity(f)
		f.Close()
		if id == "" || id != file.id || info.Size() != file.size || info.ModTime().UnixNano() != file.mtime {
			return
		}
	}
	files := proof.receipt.Obj().Get("files").Obj()
	for _, file := range proof.core {
		files.Get(file.rel).Obj().Set("identity", jsonord.NewString(file.id))
	}
	_ = replaceRetainedReceipt(path, func(w io.Writer) error {
		_, err := w.Write(proof.receipt.MarshalPython())
		return err
	})
}

func plainRetentionDir(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0
}

func plainRetentionFile(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}

func receiptUpdateIdle(dir string) bool {
	path := filepath.Join(filepath.Dir(UpdateLockPath(dir)), "state.json")
	data, ok := readSmallRetainedFile(path, 256<<10)
	if !ok {
		return false // Missing or malformed state cannot prove idle.
	}
	state, err := jsonord.Parse(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if err != nil || state.Kind() != jsonord.Object {
		return false
	}
	phase, _ := state.Obj().Get("phase").Str()
	return phase == "idle" && state.Obj().Get("swap").Kind() == jsonord.Null
}

func replaceRetainedReceipt(path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".retained-classic-refresh-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = write(tmp)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// The root updater lock is held. A sharing violation means skip, not wait.
	return os.Rename(tmp.Name(), path)
}
