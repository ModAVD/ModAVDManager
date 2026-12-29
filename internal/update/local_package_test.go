//go:build windows

package update

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/testutil"
)

// A package on disk is staged and installed without asking any source, and the caller's file stays.
func TestInstallLocalPackage(t *testing.T) {
	if platform != "win-x64" {
		t.Skip("Windows package")
	}
	for _, tc := range []struct {
		name    string
		version int
		digest  string // "" = the file's own
		code    string
	}{
		{name: "newer", version: 37},
		{name: "wrong digest", version: 37, digest: hex.EncodeToString(make([]byte, 32)), code: errs.UpdateRejected},
		{name: "malformed digest", version: 37, digest: "abc", code: errs.Usage},
		{name: "not newer", version: 36, code: errs.UpdateRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withSettings(t, SourceGitHub, "")
			r := writeRoot(t, 36, nil)
			body := zipOf(t, tc.version, pkgFiles(tc.version, nil), false)
			path := filepath.Join(testutil.TempDir(t), "package.zip")
			if err := os.WriteFile(path, body, 0o644); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(body)
			f := newSources(t, 99, nil)
			f.dl = func(w http.ResponseWriter, req *http.Request) { t.Error("downloaded") }
			u := f.updater(r)
			u.Opt.PackagePath, u.Opt.PackageSHA256 = path, tc.digest
			if tc.digest == "" {
				u.Opt.PackageSHA256 = hex.EncodeToString(sum[:])
			}
			u.Opt.AutoMASVersion = "5.10.0"
			st, err := u.Install(t.Context())
			if f.requests.Load() != 0 {
				t.Error("asked a source")
			}
			if !lexists(path) {
				t.Error("the caller's package is gone")
			}
			if tc.code != "" {
				if errs.CodeOf(err) != tc.code || read(t, r, "sdk/emulator/emulator.exe") != "emulator mas-36" {
					t.Fatalf("install: %+v %v", st, err)
				}
				return
			}
			if err != nil || !st.Updated || st.CurrentVersion != "v0.37.0" {
				t.Fatalf("install: %+v %v", st, err)
			}
			if got := read(t, r, "sdk/emulator/emulator.exe"); got != "emulator mas-37" {
				t.Fatalf("emulator = %q", got)
			}
		})
	}
}
