//go:build linux && amd64

package linux

import "testing"

func TestParseMemInfo(t *testing.T) {
	const text = "MemTotal:       32768000 kB\nMemFree:          100000 kB\nMemAvailable:   20480000 kB\nSwapTotal:             0 kB\n"
	if total, available, err := ParseMemInfo(text); err != nil || total != 32768000<<10 || available != 20480000<<10 {
		t.Fatalf("%d, %d, %v", total, available, err)
	}
	for _, bad := range []string{
		"",
		"MemTotal: 100 kB\nMemFree: 50 kB\n", // before Linux 3.14
		"MemTotal: 0 kB\nMemAvailable: 0 kB\n",
		"MemTotal: 100 kB\nMemAvailable: 200 kB\n",
		"MemTotal: x kB\nMemAvailable: 200 kB\n",
		"MemTotal: 100 MB\nMemAvailable: 20 MB\n",
	} {
		if total, available, err := ParseMemInfo(bad); err == nil || total != 0 || available != 0 {
			t.Errorf("%q: %d, %d, %v", bad, total, available, err)
		}
	}
}
