package emu

import (
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
)

const createProbeBoot = "1\r\n12345678-1234-1234-1234-123456789abc\r\nusb="

func TestNextCreateUSBWindow(t *testing.T) {
	var s nextCreateTransport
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

	s = nextCreateTransport{}
	check(createProbeBoot+"/", 0, false, false) // may have no USB functions at all
	check(createProbeBoot+"none/none", 0, false, false)
	check("1\n", 0, false, false)
	check(createProbeBoot+"none/none", 0, false, false)
	check(createProbeBoot+"none/none", 0, true, false)
}

func TestNextCreateADBBudget(t *testing.T) {
	for _, tc := range []struct{ remaining, want time.Duration }{
		{-time.Second, statusAdbTimeout},
		{0, statusAdbTimeout},
		{time.Second, statusAdbTimeout},
		{20 * time.Second, 20 * time.Second},
		{time.Hour, 60 * time.Second},
	} {
		if got := nextCreateADBBudget(tc.remaining); got != tc.want {
			t.Errorf("budget for %v = %v, want %v", tc.remaining, got, tc.want)
		}
	}
}

func TestNextCreateADBScope(t *testing.T) {
	for _, tc := range []struct {
		name string
		opt  StartOptions
		mode bootSetup
		next bool
		play bool
		ksu  string
		want bool
	}{
		{"create launches rooted Play", StartOptions{creating: true}, setupLaunched, true, true, "on", true},
		{"normal start", StartOptions{}, setupLaunched, true, true, "on", false},
		{"adopt", StartOptions{creating: true}, setupAdopted, true, true, "on", false},
		{"owed", StartOptions{creating: true}, setupOwed, true, true, "on", false},
		{"post-install reboot", StartOptions{creating: true, nextRestarted: true}, setupLaunched, true, true, "on", false},
		{"classic", StartOptions{creating: true}, setupLaunched, false, true, "on", false},
		{"non-Play", StartOptions{creating: true}, setupLaunched, true, false, "on", false},
		{"root off", StartOptions{creating: true}, setupLaunched, true, true, "off", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &avd.Instance{Engine: engine.Classic, Config: avd.NewIni()}
			if tc.next {
				in.Engine = engine.Next
			}
			if tc.play {
				in.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64")
			}
			if got := nextCreateNeedsADB(tc.opt, tc.mode, in, tc.ksu); got != tc.want {
				t.Fatalf("should probe = %t, want %t", got, tc.want)
			}
		})
	}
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
		trace := &bootTrace{start: time.Now(), request: "fixture", instance: 3}
		trace.enterRound()
		started, err := installNextModule(g, []byte("daemon"), []byte("module"), trace)
		if !started || err == nil || installs != 1 {
			t.Fatalf("ambiguous install %+v: started=%t err=%v calls=%d", r, started, err, installs)
		}
		seen := trace.lines.String()
		staged := strings.Index(seen, "phase=kernel-su-module-stage return status=ok")
		failed := strings.Index(seen, "phase=kernel-su-module-install return status=error")
		if staged < 0 || failed < staged || strings.Contains(seen, r.Out) {
			t.Fatalf("unsequenced or unredacted staging/install trace: %s", seen)
		}
	}
}
