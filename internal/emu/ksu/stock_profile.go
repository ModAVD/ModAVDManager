package ksu

import (
	"fmt"

	"modavd/internal/kernelsu"
)

// A device profile is independent of the optional linker module. It only
// needs the existing Build profile hook.
const profileSuffix = "_profile"
const profileModuleID = NextModuleID + profileSuffix

// Version 2 adds the iqoo-13 selector. The Linux package 0.61.2 already installed it in instances.
const profileVersion = "2"
const previousProfileVersion = "1"

const profileProperties = "id=" + profileModuleID + "\nname=ModAVD device profile\n" +
	"version=" + profileVersion + "\nversionCode=" + profileVersion + "\n" +
	"author=ModAVD\ndescription=Optional Android Build profile\n"

func profileZip() ([]byte, error) {
	return zipNextFiles([]ModuleFile{
		{"module.prop", []byte(profileProperties)},
		{"post-fs-data.sh", []byte("#!/system/bin/sh\n" + nextDeviceProfileScript())},
	})
}

// Only read the selected module's metadata. Treat a partial installation
// as an error, so a damaged or disabled module is never silently replaced.
func stockModuleProbe(suffix string) string {
	var payload string
	if suffix == digitalisSuffix {
		payload = `  (cd "$dir" && sha256sum payload/SHA256SUMS) || exit 1
`
	}
	return `su 0 sh -c '
live=` + NextModuleDir + suffix + `
pending=` + NextUpdateDir + suffix + `
if ! test -x /data/adb/ksud; then
  test ! -e "$live" && test ! -e "$pending" || exit 1
  echo missing
  exit 0
fi
echo installed
for dir in "$live" "$pending"; do
  test -e "$dir" || continue
  test ! -e "$dir/disable" && test ! -e "$dir/remove" || exit 1
  test "$dir" != "$pending" || echo ` + NextPendingMarker + `
  grep -E "^versionCode=[0-9]+$" "$dir/module.prop" || exit 1
` + payload + `done'`
}

// Stage once, then let Start handle the single, bounded cold restart.
// A failed probe must not overwrite an installation or a user's disable flag.
func EnsureStockProfile(g GuestIO, p kernelsu.Profile, dir string, trace Trace, profileID string) (bool, error) {
	return ensureStockModule(g, p, dir, trace, stockModuleSpec{
		suffix: profileSuffix, version: profileVersion, archive: profileZip,
		previous: previousProfileVersion, keepPrevious: profileID != "iqoo-13",
	})
}

type stockModuleSpec struct {
	suffix, version string
	digest          string // Digitalis modules with the same version can have different payloads.
	archive         func() ([]byte, error)
	// previous is the only other live version accepted. keepPrevious boots with it as is, so that a
	// selection it already covers does not cost a restart. A pending module is never replaced for it.
	previous     string
	keepPrevious bool
}

func ensureStockModule(g GuestIO, p kernelsu.Profile, dir string, trace Trace, spec stockModuleSpec) (bool, error) {
	st, err := readModule(g, stockModuleProbe(spec.suffix))
	if err != nil {
		return false, err
	}
	if st.Disabled || st.Removed {
		return false, fmt.Errorf("KernelSU module is disabled or removed")
	}
	target := &st.ModuleFiles
	if st.Pending != nil {
		target = st.Pending
		if target.Version != spec.version {
			return false, fmt.Errorf("unexpected pending KernelSU module version")
		}
	} else if target.Version != "" && target.Version != spec.version {
		if target.Version != spec.previous {
			return false, fmt.Errorf("unsupported KernelSU module version")
		}
		if spec.keepPrevious {
			return false, nil
		}
	}
	if target.Version == spec.version {
		if spec.digest == "" || target.PayloadDigest == spec.digest {
			return st.Pending != nil, nil
		}
		if target.PayloadDigest == "" {
			return false, fmt.Errorf("missing Digitalis payload digest")
		}
	}
	// A stale pending payload takes priority over the live one. Replace it
	// before requesting the same single cold restart used for first install.
	var daemon []byte
	if !st.Installed {
		daemon, err = p.ReadVerified(dir, "ksud")
		if err != nil {
			return false, err
		}
	}
	data, err := spec.archive()
	if err != nil {
		return false, err
	}
	_, err = InstallNextModule(g, daemon, data, trace)
	return err == nil, err
}
