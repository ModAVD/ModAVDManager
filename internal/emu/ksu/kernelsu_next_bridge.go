package ksu

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/guestpatch"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

const (
	NextShimName     = "libmodavd_bridge.so"
	NextGateName     = "libmodavd_gate_next.so"
	NextShimPath     = "bridge/" + NextShimName
	NextGatePath     = "bridge/" + NextGateName
	NextBridgeMarker = "MODAVD_BRIDGE_FILES"
)

// NextBridgeProfile uses only the manifest's Next files. A classic shim
// with the same basename is stored elsewhere and cannot satisfy this profile.
func NextBridgeProfile(r *root.Root) (kernelsu.Profile, error) {
	component, err := r.PackagedComponent("bridge")
	if err != nil {
		return kernelsu.Profile{}, err
	}
	dir := root.SDKDir + "/emulator/" + root.NextEngineDir + "/bridge-next/"
	p := kernelsu.Profile{}
	for _, name := range []string{NextShimName, NextGateName} {
		f, ok := component.Files[dir+name]
		if !ok {
			return kernelsu.Profile{}, fmt.Errorf("package manifest: Next bridge file %s is missing", name)
		}
		p.Files = append(p.Files, kernelsu.File{Name: name, Size: f.Size, SHA256: f.SHA256})
	}
	return p, nil
}

type NextBridgePair struct {
	Shim, Gate       []byte
	ShimSHA, GateSHA string
}

// No bridge-next directory is the normal case. If the optional bundle is
// incomplete or stale, keep the rest of the module and withdraw both files.
func ReadNextBridge(dir string, profile kernelsu.Profile) (*NextBridgePair, error) {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
		len(profile.Files) != 2 || profile.Files[0].Name != NextShimName || profile.Files[1].Name != NextGateName {
		return nil, fmt.Errorf("invalid Next bridge directory or profile")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != NextShimName || entries[1].Name() != NextGateName {
		return nil, fmt.Errorf("expected the exact Next bridge pair")
	}
	for _, f := range profile.Files {
		st, err := os.Lstat(filepath.Join(dir, f.Name))
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("missing or non-regular file: %s", f.Name)
		}
	}
	shim, err := profile.ReadVerified(dir, NextShimName)
	if err != nil {
		return nil, err
	}
	gate, err := profile.ReadVerified(dir, NextGateName)
	if err != nil {
		return nil, err
	}
	return &NextBridgePair{shim, gate, profile.Files[0].SHA256, profile.Files[1].SHA256}, nil
}

func (b *NextBridgePair) Valid() bool {
	return len(b.Shim) != 0 && len(b.Gate) != 0 &&
		guestpatch.SHA256Hex(b.Shim) == b.ShimSHA && guestpatch.SHA256Hex(b.Gate) == b.GateSHA
}

func (s ModuleFiles) MatchesBridge(r LinkerAliasRecord, libs []Library, b *NextBridgePair, services ServicePayload) bool {
	if s.Version != strconv.Itoa(NextModuleVersion) || !s.VerifiedLinker(r) || s.SEPolicy != NextSEPolicySHA256 ||
		len(s.BridgeFiles) != 5 || s.BridgeFiles[NextShimPath] != b.ShimSHA || s.BridgeFiles[NextGatePath] != b.GateSHA {
		return false
	}
	prop, post := NextModuleScripts(r, libs, b)
	return s.BridgeFiles["module.prop"] == guestpatch.SHA256Hex([]byte(prop)) &&
		s.BridgeFiles["post-fs-data.sh"] == guestpatch.SHA256Hex([]byte(post)) &&
		s.BridgeFiles["boot-completed.sh"] == services.Sums["boot-completed.sh"]
}

// Check both the source and its read-only tmpfs copy. Reject links and
// extra entries (including dot files) rather than publishing anything else.
// Also used in nextProbe, inside a single-quoted guest shell command.
const NextBridgeDirCheck = `
bridge_pair_dir() (
  [ -d "$1" ] && [ ! -L "$1" ] || exit 1
  for f in "$1"/* "$1"/.[!.]* "$1"/..?*; do
    [ ! -L "$f" ] || exit 1
    [ -e "$f" ] || continue
    case "$f" in
      "$1/libmodavd_bridge.so"|"$1/libmodavd_gate_next.so") ;;
      *) exit 1 ;;
    esac
  done
  [ -f "$1/libmodavd_bridge.so" ] && [ -f "$1/libmodavd_gate_next.so" ]
)
`

// Probe the actual live and staged bytes separately. Even an empty or
// invalid directory must not be mistaken for an uninstalled bridge.
const NextBridgeProbe = NextBridgeDirCheck + `
  if [ -e bridge ] || [ -L bridge ]; then
    echo ` + NextBridgeMarker + `
    if bridge_pair_dir bridge; then
      sha256sum module.prop post-fs-data.sh boot-completed.sh ` + NextShimPath + ` ` + NextGatePath + ` 2>/dev/null || true
    fi
  fi`

//go:embed kernelsu_next_bridge.sh
var NextBridgePostFS string

func (b *NextBridgePair) PostFS() string {
	return NextBridgeDirCheck + strings.NewReplacer("@SHIM_SHA@", b.ShimSHA, "@GATE_SHA@", b.GateSHA).Replace(NextBridgePostFS)
}

// A boot that never reached boot-completed must not retry automatically.
// The next cold boot uses the stock entry; replacing the module clears
// the guard. This only records boot completion, not application health.
const NextBridgeBootCompleted = `
MODDIR=${0%/*}
if [ "$(getprop sys.boot_completed)" = 1 ] &&
    [ "$(getprop ro.dalvik.vm.native.bridge)" = libmodavd_bridge.so ] &&
    [ -d "$MODDIR/.bridge-starting" ]; then
  rmdir "$MODDIR/.bridge-starting" || echo "<4>modavd: bridge trial not cleared" > /dev/kmsg
fi
`
