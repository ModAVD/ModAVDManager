package root

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// A reader can meet mas-avd.json while another step replaces it: Windows then refuses to open it for a moment.
func TestReadMetadataWaitsForAReplacement(t *testing.T) {
	r, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"portBase": 23000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(r.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	busy, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFileShared(r.MetadataPath()); !retryableReplaceError(err) {
		t.Fatalf("the file is not refused: %v", err)
	}
	time.AfterFunc(metadataReadWait/4, func() { syscall.CloseHandle(busy) })
	v, err := r.ReadMetadata()
	if err != nil {
		t.Fatal(err)
	}
	if port, _ := v.Obj().Get("portBase").Int(); port != 23000 {
		t.Fatalf("read %v", v)
	}
}
