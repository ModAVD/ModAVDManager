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
	h := newHarness()
	if out := h.run(t, nil, "create", "--count", "2", "--storage-dir", p); out.code != 0 || h.fake.indexStorage != p {
		t.Fatalf("batch selected indexes for %q, exit %d: %s", h.fake.indexStorage, out.code, out.stderr)
	}
}
