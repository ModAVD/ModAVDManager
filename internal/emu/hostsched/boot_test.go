package hostsched

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestLaunchChild(t *testing.T) {
	launcher := host.Process{PID: 13, Created: 20}
	q := host.Process{PID: 23, PPID: 13, Created: 21}
	if !LaunchChild(launcher, q) {
		t.Fatal("missing direct child")
	}
	for _, other := range []host.Process{
		{PID: 13}, {Created: 20}, {PID: 13, Created: 22}, {PID: 14, Created: 20},
	} {
		if LaunchChild(other, q) {
			t.Errorf("accepted launcher %+v", other)
		}
	}
	for _, other := range []host.Process{
		{PPID: 13, Created: 21}, {PID: 23, PPID: 13}, {PID: 13, PPID: 13, Created: 21},
	} {
		if LaunchChild(launcher, other) {
			t.Errorf("accepted child %+v", other)
		}
	}
}

func TestUnobservedBootOnlyComputesBudget(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	p := host.Process{}
	cores := 4
	got := (BootSession{
		Root: r, Index: 3, LogPath: filepath.Join(r.Dir, "tune.log"),
		Log: logx.New(func(_ logx.Level, msg string) { t.Fatalf("unobserved process wrote a tuning message: %s", msg) }),
	}).Tune(p, false, cores, instsettings.Settings{})
	want := PlanAffinity(nil, CPUCount(host.L3Groups()), OtherProcesses(r, p, cores, emuboot.IsQemu, emuboot.CommandNamesInstance), cores).Spare
	if got != want {
		t.Errorf("spare %d; want %d", got, want)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "tune.log")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected tuning log: %v", err)
	}
}
