package ksu

import (
	"fmt"
	"strings"

	"modavd/internal/avd"
)

// Match only complete built-in selectors. The hook performs no writes to
// persistent properties and does not touch hardware or attestation values.
func nextDeviceProfileScript() string {
	var b strings.Builder
	b.WriteString("\n# Optional public Android Build identity, before zygote.\ncase \" $(cat /proc/cmdline) \" in\n")
	for _, p := range avd.DeviceProfiles() {
		fmt.Fprintf(&b, "  *\" %s%s \"*)\n", avd.DeviceProfileBootArg, p.ID)
		for _, field := range [][2]string{{"manufacturer", p.Manufacturer}, {"brand", p.Brand}, {"model", p.Model}} {
			value := strings.ReplaceAll(field[1], "'", "'\\''")
			fmt.Fprintf(&b, "    /data/adb/ksu/bin/resetprop -n ro.product.%s '%s'\n", field[0], value)
		}
		b.WriteString("    ;;\n")
	}
	b.WriteString("esac\n")
	return b.String()
}
