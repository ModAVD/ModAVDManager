package pagestate

import (
	"syscall"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/testutil"
)

// Another program holds the file so that it cannot be read but could be replaced: replacing it would drop what the other
// installations have in it.
func TestAHeldFileIsNotWrittenOver(t *testing.T) {
	path := useTempFile(t)
	a, b := testutil.TempDir(t), testutil.TempDir(t)
	seen := []string{"drive"}
	save(t, a, Change{See: seen})
	written := contents(t, path)

	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, loadErr := Load(a)
	_, saveErr := Save(b, Change{See: seen})
	syscall.CloseHandle(h)
	if errs.CodeOf(loadErr) != errs.Internal || errs.CodeOf(saveErr) != errs.Internal {
		t.Fatalf("load: %v, save: %v", loadErr, saveErr)
	}
	if got := contents(t, path); got != written {
		t.Fatalf("the file was written over:\n%s", got)
	}
}

// A backup or a virus scanner has it for a moment only: that is waited for.
func TestABusyFileIsReadAgain(t *testing.T) {
	path := useTempFile(t)
	dir := testutil.TempDir(t)
	want := save(t, dir, Change{See: []string{"drive"}})
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(readWait/4, func() { syscall.CloseHandle(h) })
	is(t, load(t, dir), want)
}
