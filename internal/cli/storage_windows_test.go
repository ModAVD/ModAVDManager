package cli

import "testing"

func TestCreateStorageDir(t *testing.T) {
	p := t.TempDir()
	r, err := buildCreateRequest(mustParse(t, "create", "--storage-dir", p))
	if err != nil || r.StorageDir != p {
		t.Fatalf("storage: %q, %v", r.StorageDir, err)
	}
	if _, err := buildCreateRequest(mustParse(t, "create", "--resume", "1", "--storage-dir", p)); err == nil {
		t.Fatal("changed storage during resume")
	}
}
