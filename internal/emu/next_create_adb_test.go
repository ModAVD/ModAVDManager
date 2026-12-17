package emu

import (
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
)

const createProbeBoot = "1\r\n12345678-1234-1234-1234-123456789abc\r\nusb="

func TestNextCreateUSBWindow(t *testing.T) {
	at := time.Unix(1, 0)
	var s nextCreateTransport
	check := func(sec int, out string, code int, wantReady, wantReplaced bool) {
		t.Helper()
		ready, replaced := s.observe(adb.Result{Code: code, Out: out}, at.Add(time.Duration(sec)*time.Second))
		if ready != wantReady || replaced != wantReplaced {
			t.Fatalf("at %d: got ready=%t replaced=%t for %q", sec, ready, replaced, out)
		}
	}
	check(0, createProbeBoot+"mtp/mtp", 0, false, false)
	check(20, createProbeBoot+"mtp/mtp", 0, false, false)
	check(21, createProbeBoot+"adb/adb", 1, false, false) // complete-looking output from a failed shell
	check(22, createProbeBoot+"none/none", 0, false, false)
	check(23, createProbeBoot+"adb/none", 0, false, false)
	check(24, "1\n", 0, false, false)
	check(25, createProbeBoot+"adb/adb", 0, true, false)
	check(26, strings.Replace(createProbeBoot, "12345678", "87654321", 1)+"adb/adb", 0, false, true)

	// A non-USB private connection may have no USB properties, disabled USB
	// or a stable MTP configuration. A gap resets the latter's quiet time.
	s = nextCreateTransport{}
	check(0, createProbeBoot+"/", 0, true, false)
	check(1, createProbeBoot+"none/none", 0, false, false)
	check(2, createProbeBoot+"none/none", 0, true, false)
	check(3, createProbeBoot+"mtp/mtp", 0, false, false)
	check(32, "device offline", 1, false, false)
	check(33, createProbeBoot+"mtp/mtp", 0, false, false)
	check(63, createProbeBoot+"mtp/mtp", 0, true, false)
	check(64, createProbeBoot+"mtp,adb/mtp,adb", 0, true, false)
}

func TestNextCreateInstallNeverReplayed(t *testing.T) {
	for _, r := range []adb.Result{
		{Out: "Module installed successfully!"},
		{Code: 1, Out: "MODAVD_MODULE_INSTALLED"},
		{Code: -1, Out: "timeout"},
		{Out: "MODAVD_MODULE_INSTALLED\nconnection reset"},
	} {
		installs := 0
		g := guestIO{
			shell: func(cmd string, _ time.Duration) adb.Result {
				if strings.Contains(cmd, "ksud module install") {
					installs++
					return r
				}
				return adb.Result{}
			},
			adb: func(time.Duration, ...string) adb.Result { return adb.Result{} },
		}
		started, err := installNextModule(g, []byte("daemon"), []byte("module"))
		if !started || err == nil || installs != 1 {
			t.Fatalf("ambiguous install %+v: started=%t err=%v calls=%d", r, started, err, installs)
		}
	}
}
