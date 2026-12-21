//go:build windows

package root

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"modavd/internal/host"
	"modavd/internal/jsonord"
)

func TestRetainedClassicReceiptInterruptedRefresh(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RetainedClassicFile)
	original := []byte("{\"identity\":\"old\"}")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	fault := errors.New("injected partial write")
	err := replaceRetainedReceipt(path, func(w io.Writer) error {
		if _, err := io.WriteString(w, "{\"identity\":"); err != nil {
			return err
		}
		return fault
	})
	if !errors.Is(err, fault) {
		t.Fatalf("expected partial-write failure, got %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(original) {
		t.Fatalf("previous receipt was not preserved: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("temporary receipt was not cleaned: %v", err)
	}
}

func TestRetainedClassicRefreshFailureStopsLockAttempts(t *testing.T) {
	r := &Root{Dir: t.TempDir()}
	sdk := filepath.Join(r.Dir, "sdk", "emulator")
	lockPath := UpdateLockPath(r.Dir)
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(lockPath, nil)
	write(filepath.Join(filepath.Dir(lockPath), "state.json"), []byte(`{"phase":"idle"}`))
	manifest := []byte(`{"version":"0.37.0"}`)
	write(r.ManifestPath(), manifest)
	fileContents := []byte("a verified classic file")
	digest := sha256.Sum256(fileContents)
	pub := sha256.Sum256(manifest)
	receipt := jsonord.NewObject()
	receipt.Obj().Set("schema", jsonord.NewInt(1))
	receipt.Obj().Set("kind", jsonord.NewString("retained-classic"))
	receipt.Obj().Set("installed_manifest_sha256", jsonord.NewString(hex.EncodeToString(pub[:])))
	receipt.Obj().Set("build", jsonord.NewInt(36))
	fileSpec := jsonord.NewObject()
	for _, path := range retainedClassicCore {
		write(filepath.Join(r.Dir, filepath.FromSlash(path)), fileContents)
		entry := jsonord.NewObject()
		entry.Obj().Set("size", jsonord.NewInt(int64(len(fileContents))))
		entry.Obj().Set("identity", jsonord.NewString("old fixture identity"))
		entry.Obj().Set("sha256", jsonord.NewString(hex.EncodeToString(digest[:])))
		fileSpec.Obj().Set(path, entry)
	}
	receipt.Obj().Set("files", fileSpec)
	path := filepath.Join(sdk, RetainedClassicFile)
	original := receipt.MarshalPython()
	write(path, original)
	build, _ := ManifestEmuBuild(jsonord.NewInt(36))

	// A conventional Windows file handle denies rename but not read. Exercise
	// the real optional replacement failure, then remove the blocker so any
	// further lock attempt would be able to refresh the fixture.
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	attempts := 0
	tryLock := func(path string) (*host.FileLock, bool, error) {
		attempts++
		return host.TryLock(path)
	}
	refresh := func() {
		t.Helper()
		proof, ok := verifyRetainedClassic(sdk, r.ManifestPath(), build)
		if !ok || !proof.refreshIDs {
			t.Fatal("valid old identities no longer verified")
		}
		r.refreshRetainedIDsWithLock(sdk, proof, tryLock)
	}
	refresh()
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	failure, loaded := retainedRefreshStates.Load(retainedRefreshKey(r.Dir))
	if attempts != 1 || !loaded || !failure.(*retainedRefreshState).failed.Load() {
		t.Fatalf("fixture did not produce and remember the real rename failure: attempts=%d", attempts)
	}
	t.Cleanup(r.ResetRetainedRefreshFailure)
	for i := 0; i < 3; i++ {
		refresh()
	}
	persisted, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(persisted, original) || attempts != 1 {
		t.Fatalf("failure was retried or changed the old receipt: attempts=%d, %v", attempts, err)
	}

	// Another coherent manifest observed on disk does not prove a successful
	// swap in this process. It may be a restore with the same failing writer.
	manifest = []byte(`{"version":"0.38.0"}`)
	pub = sha256.Sum256(manifest)
	write(r.ManifestPath(), manifest)
	receipt.Obj().Set("installed_manifest_sha256", jsonord.NewString(hex.EncodeToString(pub[:])))
	write(path, receipt.MarshalPython())
	refresh()
	if attempts != 1 {
		t.Fatalf("observing a different manifest alone retried the lock: %d", attempts)
	}
	// A successful transaction calls this while still holding the root lock.
	// Releasing only the file handle above is not sufficient to clear it.
	r.ResetRetainedRefreshFailure()
	refresh()
	proof, ok := verifyRetainedClassic(sdk, r.ManifestPath(), build)
	if !ok || proof.refreshIDs || attempts != 2 {
		t.Fatalf("successful-install reset did not permit a fresh attempt: ok=%t refresh=%t attempts=%d", ok, proof.refreshIDs, attempts)
	}
}

func TestRetainedClassicRefreshSuppressionSharesDirectoryAliases(t *testing.T) {
	target := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", alias, target)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture junction: %v %s", err, out)
	}
	key := retainedRefreshKey(target)
	if got := retainedRefreshKey(alias); got != key || key == retainedRefreshKey(t.TempDir()) {
		t.Fatalf("keys for alias/original differ or distinct root also matches: %q %q", got, key)
	}
	r := &Root{Dir: target}
	t.Cleanup(r.ResetRetainedRefreshFailure)
	state := &retainedRefreshState{}
	state.failed.Store(true)
	retainedRefreshStates.Store(key, state)
	(&Root{Dir: alias}).ResetRetainedRefreshFailure()
	if _, ok := retainedRefreshStates.Load(key); ok {
		t.Fatal("successful install via alias did not clear the shared suppression")
	}
}
