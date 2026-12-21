// Package bridgepayload identifies bridge files by their ordered host and guest digests.
// It never connects to a device, modifies a guest, or installs a payload.
package bridge

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/emu/contract"
)

type PayloadFile struct{ Name, Target string }

// bridgePayload are the payload files (as named in the package's payload directory) and where the script installs
// them in the guest (modavd-bridge.ps1 $script:Items).
var bridgePayload = [...]PayloadFile{
	{"libmodavd_bridge.so", "/system/lib64/libmodavd_bridge.so"},
	{"libmodavd_gate.so", "/system/lib64/libmodavd_gate.so"},
	{"modavd_bridge.rc", "/system/etc/init/modavd_bridge.rc"},
}

// PayloadFiles returns the fixed manifest by value, preserving install order.
func PayloadFiles() [len(bridgePayload)]PayloadFile { return bridgePayload }

// HostHashes is the SHA-256 (lowercase hex) of each payload file in dir, by its guest target; ok=false when one
// is missing or unreadable (the script then refuses to install anyway).
func HostHashes(dir string) (map[string]string, bool) {
	sums := map[string]string{}
	for _, f := range bridgePayload {
		b, err := os.ReadFile(filepath.Join(dir, f.Name))
		if err != nil {
			return nil, false
		}
		sum := sha256.Sum256(b)
		sums[f.Target] = hex.EncodeToString(sum[:])
	}
	return sums, true
}

// PayloadTargets are the guest paths of the payload files.
func PayloadTargets() []string {
	targets := make([]string, len(bridgePayload))
	for k, f := range bridgePayload {
		targets[k] = f.Target
	}
	return targets
}

// GuestID uses the same order as the host. A missing file is a
// known difference; a failed or incomplete probe never confirms an update.
func GuestID(out string, requireAll bool) string {
	got := ParseHashes(PayloadTargets(), out)
	if got == nil {
		return ""
	}
	if requireAll {
		for _, target := range PayloadTargets() {
			if got[target] == "-" {
				return ""
			}
		}
	}
	return PayloadID(got)
}

func ParseHashes(targets []string, out string) map[string]string {
	got := map[string]string{}
	for _, line := range contract.OutputLines(out) {
		if f := strings.Fields(line); len(f) == 2 {
			got[f[1]] = strings.ToLower(f[0])
		}
	}
	for _, target := range targets {
		g := got[target]
		if g != "-" && !IsDigest(g) {
			return nil
		}
	}
	return got
}

// IsDigest: s is 64 lowercase hex digits.
func IsDigest(s string) bool { return contract.IsSHA256Hex(s) }

func PayloadID(hashes map[string]string) string {
	h := sha256.New()
	for _, f := range bridgePayload {
		io.WriteString(h, hashes[f.Target])
	}
	return hex.EncodeToString(h.Sum(nil))
}
