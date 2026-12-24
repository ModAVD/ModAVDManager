//go:build darwin && arm64

package components

import (
	"path/filepath"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestMacStoreIsPartOfImage(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	want := root.DarwinNextImage()
	for _, state := range []PlayStoreStatus{BuiltInPlayStore(r), PlayStoreState(r)} {
		if state.Archive != filepath.Base(want.URL) || state.Dir != want.Dir(r.RuntimeSDK()) ||
			state.DownloadBytes != want.Size || state.Ready || state.InstallSupported {
			t.Fatalf("wrong store for missing ARM image: %+v", state)
		}
	}
	if _, err := ImportPlayStore(t.Context(), r, nil, Options{}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("standalone import reached file validation: %v", err)
	}
}
