package host

import "strings"

// BootOptions are the options Windows was started with (bcdedit), upper case as Windows keeps them: NAME or NAME=VALUE.
type BootOptions []string

// clockBootOptions are the bcdedit options that change how Windows, or the hypervisor under it, keeps time or runs
// processors. The report lists only these.
var clockBootOptions = []string{"USEPLATFORMCLOCK", "USEPLATFORMTICK", "DISABLEDYNAMICTICK", "TSCSYNCPOLICY",
	"USELEGACYAPICMODE", "X2APICPOLICY", "NUMPROC", "HYPERVISOR", "VSMLAUNCHTYPE"}

// PlatformClockFix is what turns useplatformclock off, in an administrator's terminal; it takes a restart of Windows.
const PlatformClockFix = "bcdedit /deletevalue useplatformclock"

// ParseBootOptions splits the text of SystemStartOptions.
func ParseBootOptions(text string) BootOptions {
	var out BootOptions
	for _, f := range strings.Fields(text) {
		out = append(out, strings.ToUpper(strings.TrimPrefix(f, "/")))
	}
	return out
}

// PlatformClock reports whether Windows was started with useplatformclock, which is off by default. With it a Windows
// 10 host's hypervisor lets the vCPUs' TSCs drift apart, the guest finds that at boot and falls back to the HPET
// (ModAVD/ModAVD#888).
func (o BootOptions) PlatformClock() bool {
	for _, f := range o {
		name, value, _ := strings.Cut(f, "=")
		if name == "USEPLATFORMCLOCK" {
			return value != "NO" && value != "FALSE" && value != "0"
		}
	}
	return false
}

// Clock are the options about clocks, processors and the hypervisor.
func (o BootOptions) Clock() []string {
	var out []string
	for _, f := range o {
		for _, name := range clockBootOptions {
			if strings.HasPrefix(f, name) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}
