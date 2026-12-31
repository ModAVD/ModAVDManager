package root

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// This is the patched Goldfish profile. Keep Google's Preview and its
// original hashes independent. Its launcher must never receive -share-vid.
const (
	DarwinNextBase  = "e5796de409e8e612fa969f313ceabb4a9ea61d93"
	DarwinNextBuild = "modavd-17124834"
	DarwinNextQEMU  = "bin/qemu-system-aarch64"
)

// DarwinNextMarker validates the same program identities on disk, during
// update verification and on a new launch. The marker is an inventory of a
// trusted installation, not authentication of a download. The updater also
// checks the transport digest, signatures, slices and HVF entitlement.
func DarwinNextMarker(dir string) (EngineMarker, bool) {
	var marker EngineMarker
	bin, err := os.Lstat(filepath.Join(dir, "bin"))
	if err != nil || !bin.IsDir() {
		return marker, false
	}
	file := filepath.Join(dir, EngineMarkerFile)
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 || st.Size() == 0 {
		return marker, false
	}
	data, err := ReadFileShared(file)
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &marker) != nil || marker.BaseCommit != DarwinNextBase || len(marker.SHA256) != 4 {
		return EngineMarker{}, false
	}
	build, ok := parseEmuBuildVersion(marker.Version)
	if !ok || build.String() != marker.Version {
		return EngineMarker{}, false
	}
	for _, name := range []string{EngineProps, "emulator", "emulator-check", DarwinNextQEMU} {
		hash := marker.SHA256[name]
		if len(hash) != 64 || !matchesProgramFile(filepath.Join(dir, name), hash) {
			return EngineMarker{}, false
		}
	}
	props := readProperties(filepath.Join(dir, EngineProps))
	if props["Pkg.Path"] != "modavd;engine-next" || props["Pkg.Revision"] != StockPreviewVersion ||
		props["Pkg.BuildId"] != marker.Version || props["ModAVD.Build"] != DarwinNextBuild ||
		!hasBinaryMark(filepath.Join(dir, "emulator"), "ANDROID_EMU_SHARE_VID", marker.SHA256["emulator"]) ||
		!hasBinaryMark(filepath.Join(dir, "emulator"), DarwinNextBuild, marker.SHA256["emulator"]) {
		return EngineMarker{}, false
	}
	return marker, true
}

// DarwinSharedVideo is a program capability, never inferred from a package
// version, a UI setting, or the mere presence of a dylib.
func (r *Root) DarwinSharedVideo() bool {
	if !NativeDarwin || !r.EmulatorPresentFor(NextEngineName) {
		return false
	}
	_, ok := DarwinNextMarker(r.EngineEmulatorDir())
	return ok
}

// NextProgramReady includes both the pinned Preview and the independently
// checked local build. Linux keeps its existing Preview-only contract.
func (r *Root) NextProgramReady() bool {
	return r.DarwinSharedVideo() || r.StockPreviewReady()
}
