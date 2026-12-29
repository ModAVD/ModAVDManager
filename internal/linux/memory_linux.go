//go:build linux && amd64

package linux

import (
	"errors"
	"strconv"
	"strings"
)

// ParseMemInfo takes MemTotal and MemAvailable, in bytes, out of /proc/meminfo.
func ParseMemInfo(text string) (total, available uint64, err error) {
	found := 0
	for line := range strings.Lines(text) {
		key, value, _ := strings.Cut(line, ":")
		var to *uint64
		switch key {
		case "MemTotal":
			to = &total
		case "MemAvailable":
			to = &available
		default:
			continue
		}
		number, unit, _ := strings.Cut(strings.TrimSpace(value), " ")
		kb, err := strconv.ParseUint(number, 10, 54)
		if err != nil || unit != "kB" {
			return 0, 0, errors.New("meminfo: " + strings.TrimSpace(line))
		}
		*to = kb << 10
		found++
	}
	if found != 2 || total == 0 || available > total {
		return 0, 0, errors.New("meminfo: MemTotal or MemAvailable missing or wrong")
	}
	return total, available, nil
}
