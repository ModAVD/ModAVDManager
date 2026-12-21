//go:build windows

package root

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/windows"

	"modavd/internal/host"
	"modavd/internal/jsonord"
)

// This process remembers a failed optional write, never a successful check.
// A different manifest on disk alone is not evidence that this process
// committed an update and must not clear the suppression.
type retainedRefreshState struct{ failed atomic.Bool }

var retainedRefreshStates sync.Map // cleaned root path -> *retainedRefreshState

func retainedRefreshKey(dir string) string {
	// The handle follows directory aliases; volume serial plus the directory's
	// FileIdInfo identifies the same root through junctions, short names and SUBST.
	if p, err := syscall.UTF16PtrFromString(dir); err == nil {
		h, err := syscall.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
			syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
			nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err == nil {
			f := os.NewFile(uintptr(h), dir)
			id := retainedFileIdentity(f)
			f.Close()
			if id != "" {
				return "id:" + id
			}
		}
	}
	return "path:" + strings.ToLower(filepath.Clean(dir))
}

// ResetRetainedRefreshFailure is called only after a successful Windows swap
// has committed. In-flight readers may finish against the old state object
// without writing a failure into the new generation.
func (r *Root) ResetRetainedRefreshFailure() {
	retainedRefreshStates.Delete(retainedRefreshKey(r.Dir))
}

// Refresh is best effort. A valid read remains valid even when another caller,
// a package transaction, or the file system prevents this optional write.
func (r *Root) refreshRetainedIDs(sdk string, proof retainedProof) {
	r.refreshRetainedIDsWithLock(sdk, proof, host.TryLock)
}

func (r *Root) refreshRetainedIDsWithLock(sdk string, proof retainedProof, tryLock func(string) (*host.FileLock, bool, error)) {
	key := retainedRefreshKey(r.Dir)
	currentState, _ := retainedRefreshStates.LoadOrStore(key, &retainedRefreshState{})
	attempt := currentState.(*retainedRefreshState)
	if attempt.failed.Load() {
		return
	}
	lockPath := UpdateLockPath(r.Dir)
	if !plainRetentionDir(filepath.Dir(lockPath)) || !plainRetentionFile(lockPath) || !receiptUpdateIdle(r.Dir) {
		return
	}
	lock, ok, err := tryLock(lockPath)
	if err != nil {
		attempt.failed.Store(true)
		return
	}
	if !ok {
		return // Another updater holds the lock; no write was attempted.
	}
	defer lock.Unlock()
	// A concurrent reader may have failed while this reader was checking data.
	latest, _ := retainedRefreshStates.Load(key)
	if latest != attempt || attempt.failed.Load() || !receiptUpdateIdle(r.Dir) || !plainRetentionDir(filepath.Dir(sdk)) || !plainRetentionDir(sdk) {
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
	err = replaceRetainedReceipt(path, func(w io.Writer) error {
		_, err := w.Write(proof.receipt.MarshalPython())
		return err
	})
	if err != nil {
		attempt.failed.Store(true)
	}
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
