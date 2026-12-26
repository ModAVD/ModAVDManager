package host

import (
	"slices"
	"testing"
)

func TestBootOptions(t *testing.T) {
	cases := []struct {
		name, text    string
		platformClock bool
		clock         []string
	}{
		{"reported", " FLIGHTSIGNING  NOEXECUTE=OPTIN  HYPERVISORLAUNCHTYPE=AUTO  USEPLATFORMCLOCK", true,
			[]string{"HYPERVISORLAUNCHTYPE=AUTO", "USEPLATFORMCLOCK"}},
		{"default", " NOEXECUTE=OPTIN  FVEBOOT=2125824  NOVGA  HYPERVISORLAUNCHTYPE=AUTO  VSMLAUNCHTYPE=AUTO", false,
			[]string{"HYPERVISORLAUNCHTYPE=AUTO", "VSMLAUNCHTYPE=AUTO"}},
		{"lower case", "useplatformclock tscsyncpolicy=enhanced", true, []string{"USEPLATFORMCLOCK", "TSCSYNCPOLICY=ENHANCED"}},
		{"tick is another option", "USEPLATFORMTICK", false, []string{"USEPLATFORMTICK"}},
		{"turned off", "USEPLATFORMCLOCK=NO", false, []string{"USEPLATFORMCLOCK=NO"}},
		{"empty", "", false, nil},
	}
	for _, c := range cases {
		o := ParseBootOptions(c.text)
		if o.PlatformClock() != c.platformClock || !slices.Equal(o.Clock(), c.clock) {
			t.Errorf("%s: PlatformClock %v, Clock %q; want %v, %q", c.name, o.PlatformClock(), o.Clock(), c.platformClock, c.clock)
		}
	}
}
