package guestfix

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
)

// backingFile and writableMarker are the execution bridge's records in the instance directory (bridge_backing.go,
// bridge.go): the recorded base image hashes and the boot marker that makes the system image writable.
const (
	backingFile    = "modavd-bridge-backings.json"
	writableMarker = contract.WritableSystemMarker
)

// imageArg is libfix.sh's image=<id> argument, "" without an id.
func imageArg(id string) string {
	if id == "" {
		return ""
	}
	return " image=" + id
}

// BakeImageID is the id of the base images of i's overlays: the start of the recorded SHA-256 of system.img and
// vendor.img ("" without both).
func BakeImageID(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, backingFile))
	if err != nil {
		return ""
	}
	var proofs map[string]struct {
		SHA256 string `json:"sha256"`
	}
	if json.Unmarshal(data, &proofs) != nil {
		return ""
	}
	var ids []string
	for _, name := range []string{"system.img", "vendor.img"} {
		sum := proofs[name].SHA256
		if !emubridge.IsDigest(sum) {
			return ""
		}
		ids = append(ids, sum[:16])
	}
	return strings.Join(ids, "-")
}

// BakeWritable: i boots with a writable system image (the bridge's boot marker).
func BakeWritable(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, writableMarker))
	return err == nil && st.Mode().IsRegular()
}

// BakeCommand runs `libfix.sh unbake` for the targets in unbake and then `libfix.sh bake` for profiles, as root,
// in one adb call; either part is left out when it has nothing.
func BakeCommand(remote, image string, profiles []guestpatch.Profile, unbake []string) string {
	var parts []string
	if len(unbake) > 0 {
		parts = append(parts, "su 0 sh "+remote+" unbake "+strings.Join(unbake, " "))
	}
	if len(profiles) > 0 {
		var b strings.Builder
		b.WriteString("su 0 sh " + remote + " bake" + imageArg(image))
		for _, p := range profiles {
			for _, a := range []string{p.GuestPath, p.CachePath, p.OrigSHA256, p.FixSHA256} {
				b.WriteString(" " + a)
			}
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "; ")
}

// BakePlan is what one boot does about the overlay: the profiles to bake and the targets to unbake. profiles are this
// boot's fixes (guestLibFixes); every target any fix of the image and ABI may have is unbaked when baking is switched
// off, the ones no fix of this boot has otherwise.
func BakePlan(image guestpatch.Image, abi string, profiles []guestpatch.Profile, on bool) (bake []guestpatch.Profile, unbake []string) {
	used := map[string]bool{}
	if on {
		bake = profiles
		for _, p := range profiles {
			used[p.GuestPath] = true
		}
	}
	seen := map[string]bool{}
	for _, p := range guestpatch.AllForImage(image, abi) {
		if !used[p.GuestPath] && !seen[p.GuestPath] {
			seen[p.GuestPath] = true
			unbake = append(unbake, p.GuestPath)
		}
	}
	return bake, unbake
}

// ChainSwitchRC is the init script baked for direct chaining's master switch, ChainSwitchProfile its entry for
// libfix.sh bake: no original in the image ("-"), the cache written by the bake command itself.
const ChainSwitchRC = "# ModAVD: the master switch of direct chaining, set before the first zygote (ModAVD/ModAVD#520)\n" +
	"on post-fs-data\n    setprop modavd.chain 1\n"

var ChainSwitchProfile = guestpatch.Profile{
	Name:       "转译层直接链接总开关（开机脚本）",
	Image:      guestpatch.ImageAPI34,
	GuestPath:  "/system/etc/init/modavd-chain.rc",
	CachePath:  "/data/local/tmp/modavd-chain.rc",
	OrigSHA256: "-",
	FixSHA256:  guestpatch.SHA256Hex([]byte(ChainSwitchRC)),
}

// ChainSwitchPlan adds direct chaining's switch to BakePlan's result: baked with the fixes while ndk_direct_chain has
// a target that fits (chainTarget), unbaked otherwise. Nothing for a guest without the translation layer (ARM64,
// API 37).
func ChainSwitchPlan(image guestpatch.Image, abi string, bake []guestpatch.Profile, unbake []string, on bool, chainTarget string) ([]guestpatch.Profile, []string) {
	if len(guestpatch.AllForImage(image, abi)) == 0 {
		return bake, unbake
	}
	if on && chainTarget != "" {
		return append(bake, ChainSwitchProfile), unbake
	}
	return bake, append(unbake, ChainSwitchProfile.GuestPath)
}

// ChainSwitchWrite is the shell command that writes ChainSwitchRC to its cache (no % or ' in it).
func ChainSwitchWrite() string {
	return "printf '" + strings.ReplaceAll(ChainSwitchRC, "\n", `\n`) + "' > " + ChainSwitchProfile.CachePath
}

// BakeReports turns libfix.sh's unbake / bake lines into log lines: what was written or taken away is an info, a
// failure a warning; what had nothing to do (BAKED_ALREADY, NOT_BAKED, NO_OVERLAY) goes to the debug log only.
func BakeReports(i int, out string, bake []guestpatch.Profile, unbake []string) []Report {
	names := map[string]string{}
	for _, p := range bake {
		names[p.GuestPath] = p.Name
	}
	var reports []Report
	for _, line := range contract.OutputLines(out) {
		target, status, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !strings.HasPrefix(target, "/") {
			continue
		}
		name := names[target]
		if name == "" {
			name = target
		}
		word, rest, _ := strings.Cut(status, " ")
		switch word {
		case "BAKED":
			reports = append(reports, Report{false, fmt.Sprintf("实例 %d %s已写进实例自己的覆盖层（sha256 %s），下次开机起不用再挂、不重启 zygote",
				i, name, rest)})
		case "UNBAKED":
			reports = append(reports, Report{false, fmt.Sprintf("实例 %d 已从覆盖层删掉写进去的 %s，下次开机起用镜像原版", i, target)})
		case "FAILED":
			reports = append(reports, Report{true, fmt.Sprintf("实例 %d %s没写进覆盖层（下次开机照旧挂）: %s", i, name, status)})
		case "SKIPPED":
			reports = append(reports, Report{false, fmt.Sprintf("实例 %d %s这次不写进覆盖层: %s", i, name, status)})
		}
	}
	return reports
}

// BakedOld are the targets of libfix.sh mount's BAKED_OLD lines.
func BakedOld(out string) map[string]bool {
	old := map[string]bool{}
	for _, line := range contract.OutputLines(out) {
		if f := strings.Fields(line); len(f) >= 2 && f[1] == "BAKED_OLD" {
			old[f[0]] = true
		}
	}
	return old
}
