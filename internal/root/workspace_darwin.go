//go:build darwin && arm64 && cgo

package root

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var workspaceArtifact = regexp.MustCompile("^[a-f0-9]{64}$")

// ValidWorkspacePath permits UTF-8 names on native macOS. Paths are
// serialized into JSON, AVD INI values and the helper's pipe protocol.
func ValidWorkspacePath(dir string) bool {
	if !filepath.IsAbs(dir) || dir == "/" || filepath.Clean(dir) != dir ||
		!utf8.ValidString(dir) || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(dir, "/") {
		if strings.TrimSpace(part) != part {
			return false
		}
	}
	return true
}

// OpenWorkspaceDir receives a filesystem path, never a quoted CLI string.
// Preserve the exact directory that the helper validated and locked.
func OpenWorkspaceDir(dir string) (*Root, error) {
	if !ValidWorkspacePath(dir) {
		return nil, errors.New("invalid_workspace_path")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("invalid_workspace_directory")
	}
	return openDir(dir, "")
}

// WithProgram binds the scheduler's authenticated, leased core for this
// process only. Do not use a path obtained from a socket or workspace file.
// A native workspace never overlays its SDK on the immutable program tree.
func (r *Root) WithProgram(workspaceID, coreID, payload string) (*Root, error) {
	if r.workspaceID != "" || workspaceID == "" || !workspaceArtifact.MatchString(coreID) || !ValidWorkspacePath(payload) ||
		!ValidWorkspacePath(r.Dir) {
		return nil, errors.New("invalid_workspace_binding")
	}
	info, err := os.Lstat(payload)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("invalid_core_directory")
	}
	if sdk, err := os.Lstat(r.SDK()); err != nil || !sdk.IsDir() {
		return nil, errors.New("invalid_workspace_sdk")
	}
	for _, name := range []string{"emulator", NextEngineDir} {
		if _, err = os.Lstat(filepath.Join(r.SDK(), name)); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("workspace_contains_portable_core")
		}
	}
	snapshot, err := r.SnapshotRuntime()
	if err != nil {
		return nil, err
	}
	if snapshot.LocalSDKRoot() != "" {
		return nil, errors.New("workspace_sdk_override")
	}
	result := *snapshot
	result.workspaceID = workspaceID
	result.coreID = coreID
	result.coreDir = payload
	return &result, nil
}
