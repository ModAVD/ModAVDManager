package guestctl

import "strings"

// DigitalisTryArg on the kernel command line names one launch that may try Digitalis again although the boot before it
// never finished (ModAVD/ModAVD#1085). The host decides that before the launch (internal/emu/ksu).
const DigitalisTryArg = "modavd.digitalis_try="

const (
	// DigitalisModule is the installed KernelSU module of the translator.
	DigitalisModule = "/data/adb/modules/modavd_digitalis"
	// DigitalisStarting is the module's marker of a boot that has not finished. While it is there, the module's hook
	// leaves the boot on the Google translator.
	DigitalisStarting = ".digitalis-starting"
	// digitalisTried holds the ID of the last launch that this program has seen.
	digitalisTried = ".digitalis-try"
)

// DigitalisTry is the argument of a new launch.
func DigitalisTry() string { return DigitalisTryArg + newID() }

// digitalisTry reads the kernel command line, "" without a valid ID.
func digitalisTry(cmdline string) string {
	for _, arg := range strings.Fields(cmdline) {
		if id, ok := strings.CutPrefix(arg, DigitalisTryArg); ok && validID(id) {
			return id
		}
	}
	return ""
}
