package boot

import (
	"modavd/internal/adb"
	"strings"
	"testing"
	"time"
)

const createProbeBoot = "1\r\n12345678-1234-1234-1234-123456789abc\r\nusb="

func TestNextCreateUSBWindow(t *testing.T) {
	var s usbTransport
	check := func(out string, code int, wantReady, wantReplaced bool) {
		t.Helper()
		ready, replaced := s.observe(adb.Result{Code: code, Out: out})
		if ready != wantReady || replaced != wantReplaced {
			t.Fatalf("ready=%t replaced=%t for %q (exit %d)", ready, replaced, out, code)
		}
	}
	// On a slow first boot the configuration can still be mtp after 30 s.
	// Do not accept any of those 1-second samples; adb at second 58 can pass.
	for range 58 {
		check(createProbeBoot+"mtp/mtp", 0, false, false)
	}
	check(createProbeBoot+"adb/adb", 1, false, false) // complete-looking output from a failed shell
	check(createProbeBoot+"adb/none", 0, false, false)
	check(createProbeBoot+"mtp,adbd/mtp,adbd", 0, false, false)
	check(createProbeBoot+"mtp,adb/adb", 0, true, false)
	check(strings.Replace(createProbeBoot, "12345678", "87654321", 1)+"adb/adb", 0, false, true)

	s = usbTransport{}
	check(createProbeBoot+"/", 0, false, false) // may have no USB functions at all
	check(createProbeBoot+"none/none", 0, false, false)
	check("1\n", 0, false, false)
	check(createProbeBoot+"none/none", 0, false, false)
	check(createProbeBoot+"none/none", 0, true, false)
}

func TestNextCreateADBBudget(t *testing.T) {
	for _, tc := range []struct{ remaining, want time.Duration }{
		{-time.Second, 5 * time.Second},
		{0, 5 * time.Second},
		{time.Second, 5 * time.Second},
		{20 * time.Second, 20 * time.Second},
		{time.Hour, 60 * time.Second},
	} {
		if got := USBBudget(tc.remaining, 5*time.Second, 60*time.Second); got != tc.want {
			t.Errorf("budget for %v = %v, want %v", tc.remaining, got, tc.want)
		}
	}
}
