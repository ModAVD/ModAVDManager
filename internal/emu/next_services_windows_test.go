package emu

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"modavd/internal/appproxy"
	"modavd/internal/guestpatch"
	"modavd/internal/jsonord"
)

// No emulator or real adb. Use an existing Play fixture with an intact
// installed module and no eligible optional libraries.
func TestE25ModuleLifecycle(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	off := noServices(t)
	on, err := (nextServices{clean: true}).payload("", nil)
	if err != nil {
		t.Fatal(err)
	}
	live := off
	var pending *nextServicePayload
	var writes, receipts int
	f := &nextBootFake{}
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(cmd, nextProbe):
			orig, fix := guestpatch.SHA256Hex([]byte("stock")), guestpatch.SHA256Hex([]byte(fakeAliasData))
			write := func(p nextServicePayload) {
				fmt.Fprintf(out, "original=%s\nalias=%s\nversionCode=%d\n%s  linker64.alias\n", orig, fix, nextModuleVersion, fix)
				for name, sum := range p.sums {
					fmt.Fprintf(out, "%s  %s\n", sum, name)
				}
			}
			fmt.Fprintln(out, "installed")
			write(live)
			if pending != nil {
				fmt.Fprintln(out, nextPendingMarker)
				write(*pending)
			}
		case strings.Contains(cmd, "ksud module install"):
			writes++
			fmt.Fprintln(out, "MODAVD_MODULE_INSTALLED")
		case strings.Contains(cmd, "services.ready"):
			receipts++
		case strings.Contains(cmd, "modavd-proxyd start") || strings.Contains(cmd, " daemon off"):
			t.Errorf("started a guest daemon via adb: %s", cmd)
		default:
			return f.exec(ctx, args, out, stderr)
		}
		return 0
	}
	run := func(mode bootSetup, restart bool, n int) {
		t.Helper()
		got, err := m.ensureNextKernelSU(t.Context(), inst, mode, &progressor{}, guestpatch.Options{})
		if err != nil || got.restart != restart || writes != n {
			t.Fatalf("boot=%+v writes=%d error=%v", got, writes, err)
		}
	}
	run(setupLaunched, false, 0)
	keep := func(value bool) {
		if err := m.Root.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{appKeepaliveKey: jsonord.NewBool(value)}); err != nil {
			t.Fatal(err)
		}
	}
	keep(false)
	run(setupAdopted, false, 1)
	pending = &on
	run(setupAdopted, false, 1)
	run(setupLaunched, true, 1)
	live, pending = on, nil
	run(setupLaunched, false, 1)
	if receipts != 1 {
		t.Fatalf("missing live receipt: %d", receipts)
	}
	keep(true)
	run(setupLaunched, true, 2)
	live = off
	run(setupLaunched, false, 2)
}

func TestE25NextProxySave(t *testing.T) {
	noQemuProcesses(t)
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	m.ADB.Exec = func(context.Context, []string, io.Writer, io.Writer) int {
		t.Error("Next proxy setting must not touch the running guest")
		return 1
	}
	off := false
	got, err := m.SetAppProxy(t.Context(), inst.Index, appproxy.Change{Enabled: &off})
	if err != nil || got.Applied != "next_boot" || got.Enabled {
		t.Fatalf("saved=%+v error=%v", got, err)
	}
}
