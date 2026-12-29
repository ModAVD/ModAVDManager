package instsettings

import (
	"regexp"
	"strings"
)

var deviceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()+/-]{0,62}$`)

// ValidDeviceName: a CPU or GPU name the guest's early boot script takes.
func ValidDeviceName(s string) bool {
	return deviceNamePattern.MatchString(s) && strings.TrimSpace(s) == s
}
