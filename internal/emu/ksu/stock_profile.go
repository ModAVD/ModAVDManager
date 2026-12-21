package ksu

import (
	"fmt"

	"modavd/internal/kernelsu"
)

// Keep this subset separate from the full ModAVD package. The stock host
// needs only the existing Build profile hook, never the linker or GPU fixes.
const profileSuffix = "_profile"
const profileModuleID = NextModuleID + profileSuffix
const profileVersion = "1"

const profileProperties = "id=" + profileModuleID + "\nname=ModAVD device profile\n" +
	"version=" + profileVersion + "\nversionCode=" + profileVersion + "\n" +
	"author=ModAVD\ndescription=Optional Android Build profile\n"

func profileZip() ([]byte, error) {
	return zipNextFiles([]ModuleFile{
		{"module.prop", []byte(profileProperties)},
		{"post-fs-data.sh", []byte("#!/system/bin/sh\n" + nextDeviceProfileScript())},
	})
}

// Only read the profile module's metadata. Treat a partial installation
// as an error, so a damaged or disabled module is never silently replaced.
const stockProfileProbe = `su 0 sh -c '
live=` + NextModuleDir + profileSuffix + `
pending=` + NextUpdateDir + profileSuffix + `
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
done'`

// Stage once, then let Start handle the single, bounded cold restart.
// A failed probe must not overwrite an installation or a user's disable flag.
func EnsureStockProfile(g GuestIO, p kernelsu.Profile, dir string, trace Trace) (bool, error) {
	st, err := readModule(g, stockProfileProbe)
	if err != nil {
		return false, err
	}
	if st.Disabled || st.Removed {
		return false, fmt.Errorf("ModAVD device profile module is disabled or removed")
	}
	if st.Pending != nil {
		if st.Pending.Version == profileVersion {
			return true, nil
		}
		return false, fmt.Errorf("unexpected pending device profile module")
	}
	if st.Version == profileVersion {
		return false, nil
	}
	if st.Version != "" {
		return false, fmt.Errorf("unsupported device profile module version")
	}
	var daemon []byte
	if !st.Installed {
		daemon, err = p.ReadVerified(dir, "ksud")
		if err != nil {
			return false, err
		}
	}
	data, err := profileZip()
	if err != nil {
		return false, err
	}
	_, err = InstallNextModule(g, daemon, data, trace)
	return err == nil, err
}
