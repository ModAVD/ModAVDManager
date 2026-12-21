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
