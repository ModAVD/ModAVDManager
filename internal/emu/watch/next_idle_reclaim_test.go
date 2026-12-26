package watch

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/jsonord"
)

func TestSmartMemoryOptionDefaultsOff(t *testing.T) {
	for _, input := range []string{`{}`, `{"smartMemoryOptimization":"true"}`, `{"smartMemoryOptimization":1}`, `{"smartMemoryOptimization":false}`, `{"smartMemoryOptimization":true}`} {
		v, err := jsonord.Parse([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		if got := SmartMemoryEnabled(v.Obj()); got != (input == `{"smartMemoryOptimization":true}`) {
			t.Fatalf("%s: got %v", input, got)
		}
	}
}

func TestSmartMemorySchedule(t *testing.T) {
	now := time.Unix(100, 0)
	var s smartMemorySchedule
	const first = "11111111-2222-3333-4444-555555555555"
	const second = "11111111-2222-3333-4444-666666666666"
	if b, p := s.due(now, first); !b || p {
		t.Fatal("first observed boot must check startup GC immediately")
	}
	if b, p := s.due(now.Add(119*time.Second), first); b || p {
		t.Fatal("early periodic check")
	}
	if b, p := s.due(now.Add(120*time.Second), first); b || !p {
		t.Fatal("missing periodic check")
	}
	s.coldAfter = 400
	if b, p := s.due(now.Add(121*time.Second), second); !b || p || s.coldAfter != 0 {
		t.Fatal("guest reboot must start a fresh schedule")
	}
}

func TestSmartMemoryRunBindsCommandsToReadyBoot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		const first = "11111111-2222-3333-4444-555555555555"
		const second = "11111111-2222-3333-4444-666666666666"
		ids := []string{"", "invalid", first, first, second}
		polls, commands := 0, 0
		memory := SmartMemory{
			Active:     func() bool { return true },
			Background: func() bool { return false },
			Shell: func(cmd string, _ time.Duration) string {
				commands++
				if polls != 3 && polls != 5 || !strings.Contains(cmd, "/proc/sys/kernel/random/boot_id)\" = "+ids[polls-1]+" ]") {
					t.Fatal("unexpected command at poll", polls, cmd)
				}
				return "smart-gc 123"
			},
		}
		start := time.Now()
		memory.Run(ctx, func() string {
			if polls == len(ids) {
				cancel()
				return ""
			}
			polls++
			return ids[polls-1]
		})
		if commands != 2 || time.Since(start) != 25*time.Second {
			t.Fatalf("got %d commands in %v", commands, time.Since(start))
		}
	})
}

func TestSmartMemoryCycleSharedSwitch(t *testing.T) {
	tests := []struct {
		name                                 string
		boot, on, foreground, disableAfterGC bool
		io, gc                               string
		want                                 []string
	}{
		{"disabled boot", true, false, false, false, "", "", nil},
		{"enabled boot", true, true, false, false, "", "smart-gc 99", []string{"gc", "trim"}},
		{"startup keeps foreground trim off", true, true, true, false, "", "smart-gc 99", []string{"gc"}},
		{"busy", false, true, false, false, "", "", []string{"probe"}},
		{"foreground", false, true, true, false, "", "", nil},
		{"periodic idle", false, true, false, false, "smart-idle", "smart-gc 101", []string{"probe", "gc", "trim"}},
		{"cold guest cache", false, true, false, false, "smart-idle", "smart-gc-skip 101", []string{"probe", "gc", "trim-only"}},
		{"disable while GC completes", false, true, false, true, "smart-idle", "smart-gc 101", []string{"probe", "gc"}},
		{"guest root failure", false, true, false, false, "smart-idle", "", []string{"probe", "gc"}},
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			enabled := c.on
			var steps []string
			memory := SmartMemory{
				Active:     func() bool { return enabled },
				Background: func() bool { return !c.foreground },
				Shell: func(script string, _ time.Duration) string {
					if strings.Contains(script, "smart-idle") {
						steps = append(steps, "probe")
						return c.io
					}
					steps = append(steps, "gc")
					if c.disableAfterGC {
						enabled = false
					}
					return c.gc
				},
				Trim: func(gc bool) {
					if gc {
						steps = append(steps, "trim")
					} else {
						steps = append(steps, "trim-only")
					}
				},
			}
			const bootID = "11111111-2222-3333-4444-555555555555"
			if !c.boot {
				memory.schedule.boot = bootID
			}
			memory.Tick(time.Unix(100, 0), bootID)
			if !reflect.DeepEqual(steps, c.want) {
				t.Fatalf("got %v, want %v", steps, c.want)
			}
		})
	}
}

func TestSmartMemoryIOGate(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	tests := []struct {
		name, after string
		rc          int
	}{
		{"normal background", "T 1500\nD vda 1150 120\nP 20000", 0},
		{"three exact boundaries allowed", "T 1500\nD vda 41960 850\nP 251000", 0},
		{"over throughput", "T 1500\nD vda 41961 100\nP 1000", 1},
		{"over disk busy", "T 1500\nD vda 1150 851\nP 1000", 1},
		{"over PSI stalls", "T 1500\nD vda 1150 100\nP 251001", 1},
		{"missing data", "T 1500\nD vda 1150 100", 2},
		{"counter reset", "T 1500\nD vda 999 100\nP 1000", 2},
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			script := smartMemoryGuestChecks + `
phase=0
sleep() { phase=1; }
modavd_reclaim_sample() {
 if [ "$phase" = 0 ]; then printf 'T 1000\nD vda 1000 100\nP 1000\n'; else printf '%s\n' "$AFTER"; fi
}
modavd_reclaim_quiet
`
			cmd := exec.Command(sh, "-c", script)
			cmd.Env = append(cmd.Environ(), "AFTER="+c.after)
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				if ee, ok := err.(*exec.ExitError); ok {
					code = ee.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if code != c.rc {
				t.Fatalf("got %d want %d: %s", code, c.rc, out)
			}
		})
	}
}
