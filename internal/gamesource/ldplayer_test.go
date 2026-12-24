// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gamesource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"modavd/internal/host"
)

func TestLDPlayerSourcesDistinguishSameIndex(t *testing.T) {
	dir14, dir9 := t.TempDir(), t.TempDir()
	found := ldInstallationsOf([]ldRecord{
		{version: "14", dir: dir14},
		{version: "9", dir: dir9},
	}, "")
	if len(found) != 2 {
		t.Fatalf("installations: %+v", found)
	}
	for k := range found {
		found[k].run = func(_ context.Context, args ...string) ([]byte, error) {
			if len(args) != 1 || args[0] != "list2" {
				t.Fatalf("unexpected command %v", args)
			}
			return []byte("0,Game,0,0,0,-1,-1\r\n"), nil
		}
	}
	// A second record for the same installation must not duplicate its rows.
	rows, err := listAll(t.Context(), append(found, found[0]))
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%+v, err=%v", rows, err)
	}
	for k, edition := range []string{"LDPlayer 14", "LDPlayer 9"} {
		want := Source{Kind: "ldplayer", Index: 0, Install: found[k].id()}
		if rows[k].Source != want || rows[k].Edition != edition {
			t.Errorf("row %d: %+v, want %+v (%s)", k, rows[k], want, edition)
		}
	}
}

func TestLDList2(t *testing.T) {
	rows, err := parseLDPlayers([]byte("2,Game, test,8,9,1,101,202,1920,1080,240\r\n0,Offline,0,0,0,-1,-1\r\n"))
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if rows[0].Index != 0 || rows[0].Running || rows[0].Ready {
		t.Fatal(rows[0])
	}
	r := rows[1]
	if r.Source != (Source{Kind: "ldplayer", Index: 2}) || r.Name != "Game, test" || !r.Ready || !r.Running || r.enginePID != 202 {
		t.Fatal(r)
	}
	starting, err := parseLDPlayers([]byte("1,Starting,16124758,2558758,2,57424,-1,0,0,0"))
	if err != nil || len(starting) != 1 || !starting[0].Running || starting[0].Ready || starting[0].enginePID != 0 {
		t.Fatalf("starting %v: %v", starting, err)
	}
	if _, err := parseLDPlayers([]byte("1,broken")); err == nil {
		t.Fatal("accepted incomplete row")
	}
}
func TestLDRuntimeForwarding(t *testing.T) {
	log := `00:00 [/Devices/nic/PortForwarding/0/] (level 7)
00:00   HostPort <integer> = 0x00000123
00:00   Name <string> = "other"
00:00 [/Devices/nic/PortForwarding/1/] (level 7)
00:00   GuestPort <integer> = 0x000015b3
00:00   HostPort <integer> = 0x0000476d (18 285)
00:00   Name <string> = "adb"
00:00 [/Devices/nic/PortForwarding/2/] (level 7)`
	if got := ldForwardedPort(strings.NewReader(log)); got != 18285 {
		t.Fatalf("port %d", got)
	}
	if got := ldForwardedPort(strings.NewReader(strings.ReplaceAll(log, `"adb"`, `"other"`))); got != 0 {
		t.Fatalf("unrelated port %d", got)
	}
}

// The default folder on the system drive is a guess for an install without registry records, never an alternative
// to a registered one.
func TestLDFallbackOnlyWithoutRegistryRecords(t *testing.T) {
	drive, dir14, dir9 := t.TempDir(), t.TempDir(), t.TempDir()
	exes := func(list []installation) []string {
		var out []string
		for _, i := range list {
			out = append(out, i.exe)
		}
		return out
	}
	none := []ldRecord{{version: "14"}, {version: "9"}}
	got := ldInstallationsOf(none, drive)
	if len(got) != 2 || !strings.Contains(got[0].exe, "LDPlayer14") || !strings.Contains(got[1].exe, "LDPlayer9") || !strings.HasPrefix(got[0].exe, drive) {
		t.Fatalf("no record: %v", exes(got))
	}
	if got[0].edition != "LDPlayer 14" || got[1].edition != "LDPlayer 9" {
		t.Fatalf("default editions: %+v", got)
	}
	for name, records := range map[string][]ldRecord{
		"both":     {{version: "14", dir: dir14, data: filepath.Join(dir14, "data")}, {version: "9", dir: dir9}},
		"only 9":   {{version: "14"}, {version: "9", dir: dir9}},
		"relative": {{version: "14", dir: `relative\LDPlayer14`}, {version: "9"}},
	} {
		for _, i := range ldInstallationsOf(records, drive) {
			if strings.HasPrefix(i.exe, drive) {
				t.Fatalf("%s: used the fallback next to a record: %v", name, i.exe)
			}
		}
	}
	got = ldInstallationsOf([]ldRecord{{version: "14", dir: dir14, data: filepath.Join(dir14, "data")}, {version: "9", dir: dir9}}, drive)
	if len(got) != 2 || got[0].exe != filepath.Join(dir14, "ldconsole.exe") || got[0].data != filepath.Join(dir14, "data") ||
		got[1].exe != filepath.Join(dir9, "ldconsole.exe") || got[1].data != filepath.Join(dir9, "vms") {
		t.Fatalf("registered: %+v", got)
	}
	if got := ldInstallationsOf(none, ""); len(got) != 0 {
		t.Fatalf("no system drive: %v", exes(got))
	}
}

const (
	ldNATTestServicePID uint32 = 101
	ldNATTestHelperPID  uint32 = 202
	ldNATTestEnginePID  uint32 = 303
)

// Synthetic VBox.log sections in the same shape as LDPlayer 14's. Driver and
// Network decoys in other sections make sure only virtio-net/0/LUN#0 is read.
func ldNATTestLog(network string) string {
	return fmt.Sprintf(`00:00:00.000000 [/Devices/other/0/LUN#0/] (level 3)
00:00:00.000000   Driver <string> = "VD" (cb=3)
00:00:00.000000   Network <string> = "not-this-network" (cb=15)
00:00:00.000000 [/Devices/virtio-net/0/LUN#0/] (level 4)
00:00:00.000000   Driver <string> = "IntNet" (cb=7)
00:00:00.000000   Network <string> = "not-in-driver-section" (cb=22)
00:00:00.000000 [/Devices/virtio-net/0/LUN#0/Config/] (level 5)
00:00:00.000000   IfPolicyPromisc <string> = "allow-network" (cb=14)
00:00:00.000000   Network <string> = %q (cb=14)
00:00:00.000000   TrunkType <integer> = 0x0000000000000002 (2)
00:00:00.000000 [/Devices/virtio-net/0/LUN#0/Config/PortForwarding/] (level 6)
00:00:00.000000   Network <string> = "not-in-nested-section" (cb=23)
00:00:00.000000 [/HGCM] (level 1)
00:00:00.000000 [/Devices/virtio-net/0/LUN#1/] (level 4)
00:00:00.000000   Driver <string> = "NAT" (cb=4)
00:00:00.000000 IntNet#0: szNetwork={%s} enmTrunkType=2 szTrunk={} fFlags=0x0
`, network, network)
}

const ldNATTestBuiltInLog = `00:00:00.000000 [/Devices/virtio-net/0/LUN#0/] (level 4)
00:00:00.000000   Driver <string> = "NAT" (cb=4)
00:00:00.000000 [/Devices/virtio-net/0/LUN#0/Config/] (level 5)
00:00:00.000000   Network <string> = "192.0.2.0/24" (cb=15)
`

type ldNATTestHost struct {
	procs     map[uint32]host.Process
	images    map[uint32]string
	imageErrs map[uint32]error
	args      map[uint32][]string
	argErrs   map[uint32]error
	dead      map[uint32]bool
	listener  func(int) (uint32, bool, error)
}

type ldNATTestFixture struct {
	host         *ldNATTestHost
	player       Player
	data         string
	dir          string
	network      string
	logPath      string
	expectedPort int
}

func newLDNATTestFixture(t *testing.T, index int) *ldNATTestFixture {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "engine")
	network := "LdNatNetwork" + strconv.Itoa(index)
	f := &ldNATTestFixture{
		player: Player{
			Source:    Source{Kind: "ldplayer", Index: index},
			Running:   true,
			Ready:     true,
			Edition:   "LDPlayer 14",
			enginePID: ldNATTestEnginePID,
		},
		data:         filepath.Join(root, "data"),
		dir:          dir,
		network:      network,
		expectedPort: 5555 + 2*index,
	}
	f.logPath = filepath.Join(f.data, "leidian"+strconv.Itoa(index), "Logs", "VBox.log")
	if err := os.MkdirAll(filepath.Dir(f.logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceImage := filepath.Join(dir, "Ld9BoxSVC.exe")
	engineImage := filepath.Join(dir, "Ld9BoxHeadless.exe")
	helperImage := filepath.Join(dir, "VBoxNetNAT.exe")
	f.host = &ldNATTestHost{
		procs: map[uint32]host.Process{
			ldNATTestServicePID: {PID: ldNATTestServicePID, PPID: 7, Name: "Ld9BoxSVC.exe", Created: 100},
			ldNATTestEnginePID:  {PID: ldNATTestEnginePID, PPID: ldNATTestServicePID, Name: "Ld9BoxHeadless.exe", Created: 150},
			ldNATTestHelperPID:  {PID: ldNATTestHelperPID, PPID: ldNATTestServicePID, Name: "VBoxNetNAT.exe", Created: 200},
		},
		images: map[uint32]string{
			ldNATTestServicePID: serviceImage,
			ldNATTestEnginePID:  engineImage,
			ldNATTestHelperPID:  helperImage,
		},
		imageErrs: map[uint32]error{},
		args: map[uint32][]string{
			ldNATTestHelperPID: {helperImage, "--network", network, "--trunk-type", "whatever", "--ip-address", "192.0.2.1", "--netmask", "255.255.255.0"},
		},
		argErrs: map[uint32]error{},
		dead:    map[uint32]bool{},
		listener: func(port int) (uint32, bool, error) {
			if port != f.expectedPort {
				return 0, false, nil
			}
			return ldNATTestHelperPID, true, nil
		},
	}
	f.writeLog(ldNATTestLog(network))
	return f
}

func (f *ldNATTestFixture) writeLog(text string) {
	if err := os.WriteFile(f.logPath, []byte(text), 0o644); err != nil {
		panic(err)
	}
}

func (f *ldNATTestFixture) editProc(pid uint32, edit func(*host.Process)) {
	p := f.host.procs[pid]
	edit(&p)
	f.host.procs[pid] = p
}

func (f *ldNATTestFixture) ops() ldPortHost {
	h := f.host
	return ldPortHost{
		listenerPID: func(port int) (uint32, bool, error) { return h.listener(port) },
		findProcess: func(pid uint32) (host.Process, bool) {
			p, ok := h.procs[pid]
			return p, ok
		},
		imagePath: func(p host.Process) (string, error) {
			if err := h.imageErrs[p.PID]; err != nil {
				return "", err
			}
			path, ok := h.images[p.PID]
			if !ok {
				return "", errors.New("image path unavailable")
			}
			return path, nil
		},
		commandLine: func(p host.Process) ([]string, error) {
			if err := h.argErrs[p.PID]; err != nil {
				return nil, err
			}
			args, ok := h.args[p.PID]
			if !ok {
				return nil, errors.New("command line unavailable")
			}
			return append([]string(nil), args...), nil
		},
		alive: func(p host.Process) bool {
			_, known := h.procs[p.PID]
			return known && !h.dead[p.PID]
		},
	}
}

func TestLDPortListenerTopology(t *testing.T) {
	acceptEngine := func(f *ldNATTestFixture) {
		delete(f.host.procs, ldNATTestHelperPID)
		delete(f.host.images, ldNATTestHelperPID)
		delete(f.host.args, ldNATTestHelperPID)
		f.writeLog(ldNATTestBuiltInLog)
		f.host.listener = func(port int) (uint32, bool, error) {
			if port != f.expectedPort {
				return 0, false, nil
			}
			return ldNATTestEnginePID, true, nil
		}
	}
	tests := []struct {
		name   string
		index  int
		mutate func(*testing.T, *ldNATTestFixture)
		want   int
	}{
		{name: "LDPlayer 14 fixed helper topology is accepted", mutate: func(_ *testing.T, _ *ldNATTestFixture) {}, want: 5557},
		{name: "index 10 exact helper network is accepted", index: 10, mutate: func(_ *testing.T, _ *ldNATTestFixture) {}, want: 5575},
		{name: "LDPlayer 14 built-in NAT owned by engine keeps original path", mutate: func(_ *testing.T, f *ldNATTestFixture) { acceptEngine(f) }, want: 5557},
		{name: "older edition built-in NAT owned by engine keeps original path", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.player.Edition = "LDPlayer 9"
			acceptEngine(f)
		}, want: 5557},

		{name: "older edition cannot use helper topology", mutate: func(_ *testing.T, f *ldNATTestFixture) { f.player.Edition = "LDPlayer 9" }, want: 0},
		{name: "missing edition cannot use helper topology", mutate: func(_ *testing.T, f *ldNATTestFixture) { f.player.Edition = "" }, want: 0},
		{name: "listener lookup error rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.listener = func(int) (uint32, bool, error) { return 0, false, errors.New("listener lookup failed") }
		}, want: 0},
		{name: "missing listener rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.listener = func(int) (uint32, bool, error) { return 0, false, nil }
		}, want: 0},
		{name: "zero listener PID rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.listener = func(int) (uint32, bool, error) { return 0, true, nil }
		}, want: 0},
		{name: "unrelated listener process rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.listener = func(int) (uint32, bool, error) { return 999, true, nil }
		}, want: 0},
		{name: "listener changing before confirmation rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			calls := 0
			f.host.listener = func(port int) (uint32, bool, error) {
				calls++
				if port != f.expectedPort {
					return 0, false, nil
				}
				if calls == 1 {
					return ldNATTestHelperPID, true, nil
				}
				return ldNATTestEnginePID, true, nil
			}
		}, want: 0},

		{name: "missing VBox.log rejects helper", mutate: func(t *testing.T, f *ldNATTestFixture) {
			if err := os.Remove(f.logPath); err != nil {
				t.Fatal(err)
			}
		}, want: 0},
		{name: "built-in NAT log rejects helper", mutate: func(_ *testing.T, f *ldNATTestFixture) { f.writeLog(ldNATTestBuiltInLog) }, want: 0},
		{name: "log missing IntNet driver rejects helper", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.writeLog(strings.Replace(ldNATTestLog(f.network), `Driver <string> = "IntNet"`, `Driver <string> = "NAT"`, 1))
		}, want: 0},
		{name: "log missing Config Network rejects helper", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			line := `  Network <string> = "` + f.network + `" (cb=14)`
			f.writeLog(strings.Replace(ldNATTestLog(f.network), line, `  Other <string> = "`+f.network+`" (cb=14)`, 1))
		}, want: 0},
		{name: "log Network for another instance rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.writeLog(ldNATTestLog("LdNatNetwork10"))
		}, want: 0},
		{name: "index 1 rejects log and helper naming instance 10", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.writeLog(ldNATTestLog("LdNatNetwork10"))
			f.host.args[ldNATTestHelperPID][2] = "LdNatNetwork10"
		}, want: 0},

		{name: "missing helper process rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) { delete(f.host.procs, ldNATTestHelperPID) }, want: 0},
		{name: "helper PID mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestHelperPID, func(p *host.Process) { p.PID = 999 })
		}, want: 0},
		{name: "helper executable name mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestHelperPID, func(p *host.Process) { p.Name = "VBoxNetDHCP.exe" })
		}, want: 0},
		{name: "helper creation time unknown rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestHelperPID, func(p *host.Process) { p.Created = 0 })
		}, want: 0},
		{name: "helper not alive rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) { f.host.dead[ldNATTestHelperPID] = true }, want: 0},
		{name: "helper image path read error rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.imageErrs[ldNATTestHelperPID] = errors.New("path denied")
		}, want: 0},
		{name: "helper relative image path rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.images[ldNATTestHelperPID] = "VBoxNetNAT.exe"
		}, want: 0},
		{name: "helper image basename mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.images[ldNATTestHelperPID] = filepath.Join(f.dir, "VBoxNetDHCP.exe")
		}, want: 0},
		{name: "helper command line read error rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.argErrs[ldNATTestHelperPID] = errors.New("command line denied")
		}, want: 0},
		{name: "empty helper command line rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.args[ldNATTestHelperPID] = nil
		}, want: 0},
		{name: "helper argv zero different executable rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.args[ldNATTestHelperPID][0] = filepath.Join(f.dir, "VBoxNetDHCP.exe")
		}, want: 0},
		{name: "helper argv zero relative path rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.args[ldNATTestHelperPID][0] = "VBoxNetNAT.exe"
		}, want: 0},
		{name: "missing helper network option rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.args[ldNATTestHelperPID] = f.host.args[ldNATTestHelperPID][:1]
		}, want: 0},
		{name: "helper network option missing value rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.args[ldNATTestHelperPID] = f.host.args[ldNATTestHelperPID][:2]
		}, want: 0},
		{name: "helper network equals form rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			args := f.host.args[ldNATTestHelperPID]
			f.host.args[ldNATTestHelperPID] = []string{args[0], "--network=" + f.network, args[3], args[4]}
		}, want: 0},
		{name: "helper repeated network option rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			args := f.host.args[ldNATTestHelperPID]
			f.host.args[ldNATTestHelperPID] = append(args, "--network", f.network)
		}, want: 0},
		{name: "helper network for another instance rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.args[ldNATTestHelperPID][2] = "LdNatNetwork10"
		}, want: 0},
		{name: "helper extra network suffix rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.args[ldNATTestHelperPID][2] = f.network + "0"
		}, want: 0},

		{name: "missing engine process rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) { delete(f.host.procs, ldNATTestEnginePID) }, want: 0},
		{name: "engine PID mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestEnginePID, func(p *host.Process) { p.PID = 998 })
		}, want: 0},
		{name: "engine executable name mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestEnginePID, func(p *host.Process) { p.Name = "Ld9BoxSVC.exe" })
		}, want: 0},
		{name: "engine creation time unknown rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestEnginePID, func(p *host.Process) { p.Created = 0 })
		}, want: 0},
		{name: "engine not alive rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) { f.host.dead[ldNATTestEnginePID] = true }, want: 0},
		{name: "engine image path read error rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.imageErrs[ldNATTestEnginePID] = errors.New("path denied")
		}, want: 0},
		{name: "engine image basename mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.images[ldNATTestEnginePID] = filepath.Join(f.dir, "Ld9BoxSVC.exe")
		}, want: 0},
		{name: "helper and engine with different parents reject", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestEnginePID, func(p *host.Process) { p.PPID = 8 })
		}, want: 0},
		{name: "zero helper parent rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestHelperPID, func(p *host.Process) { p.PPID = 0 })
			f.editProc(ldNATTestEnginePID, func(p *host.Process) { p.PPID = 0 })
		}, want: 0},

		{name: "missing shared Ld9BoxSVC parent rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) { delete(f.host.procs, ldNATTestServicePID) }, want: 0},
		{name: "shared parent executable name mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestServicePID, func(p *host.Process) { p.Name = "Ld9BoxHeadless.exe" })
		}, want: 0},
		{name: "shared parent creation time unknown rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestServicePID, func(p *host.Process) { p.Created = 0 })
		}, want: 0},
		{name: "shared parent not alive rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) { f.host.dead[ldNATTestServicePID] = true }, want: 0},
		{name: "shared parent image path read error rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.imageErrs[ldNATTestServicePID] = errors.New("path denied")
		}, want: 0},
		{name: "shared parent image basename mismatch rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.host.images[ldNATTestServicePID] = filepath.Join(f.dir, "VBoxNetNAT.exe")
		}, want: 0},
		{name: "shared parent created after engine rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestServicePID, func(p *host.Process) { p.Created = 175 })
		}, want: 0},
		{name: "shared parent created after helper rejects", mutate: func(_ *testing.T, f *ldNATTestFixture) {
			f.editProc(ldNATTestServicePID, func(p *host.Process) { p.Created = 250 })
			f.editProc(ldNATTestEnginePID, func(p *host.Process) { p.Created = 300 })
		}, want: 0},

		{name: "helper in another directory rejects", mutate: func(t *testing.T, f *ldNATTestFixture) {
			image := filepath.Join(t.TempDir(), "other", "VBoxNetNAT.exe")
			f.host.images[ldNATTestHelperPID] = image
			f.host.args[ldNATTestHelperPID][0] = image
		}, want: 0},
		{name: "engine in another directory rejects", mutate: func(t *testing.T, f *ldNATTestFixture) {
			f.host.images[ldNATTestEnginePID] = filepath.Join(t.TempDir(), "other", "Ld9BoxHeadless.exe")
		}, want: 0},
		{name: "shared parent in another directory rejects", mutate: func(t *testing.T, f *ldNATTestFixture) {
			f.host.images[ldNATTestServicePID] = filepath.Join(t.TempDir(), "other", "Ld9BoxSVC.exe")
		}, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			index := tc.index
			if index == 0 {
				index = 1
			}
			f := newLDNATTestFixture(t, index)
			tc.mutate(t, f)
			if got := ldPortWith(f.data, f.player, f.ops()); got != tc.want {
				t.Fatalf("ldPortWith() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLDNATNetworkLog(t *testing.T) {
	valid := ldNATTestLog("LdNatNetwork1")
	duplicateDriver := strings.Replace(valid, "[/Devices/virtio-net/0/LUN#0/Config/]", "  Driver <string> = \"NAT\" (cb=4)\n[/Devices/virtio-net/0/LUN#0/Config/]", 1)
	duplicateNetwork := strings.Replace(valid, "[/Devices/virtio-net/0/LUN#0/Config/PortForwarding/]", "  Network <string> = \"LdNatNetwork1\" (cb=14)\n[/Devices/virtio-net/0/LUN#0/Config/PortForwarding/]", 1)
	malformedDriver := strings.Replace(valid, `Driver <string> = "IntNet"`, `Driver <string> =`, 1)
	tests := []struct {
		name string
		log  string
		want string
		ok   bool
	}{
		{name: "IntNet driver and exact Config Network", log: valid, want: "LdNatNetwork1", ok: true},
		{name: "want empty", log: valid, want: "", ok: false},
		{name: "prefix must not match longer network", log: valid, want: "LdNatNetwork10", ok: false},
		{name: "longer network must not match prefix", log: ldNATTestLog("LdNatNetwork10"), want: "LdNatNetwork1", ok: false},
		{name: "runtime summary alone is not proof", log: "00:00 IntNet#0: szNetwork={LdNatNetwork1} enmTrunkType=2", want: "LdNatNetwork1", ok: false},
		{name: "built-in NAT is not helper mode", log: ldNATTestBuiltInLog, want: "LdNatNetwork1", ok: false},
		{name: "duplicate Driver is ambiguous", log: duplicateDriver, want: "LdNatNetwork1", ok: false},
		{name: "duplicate Network is ambiguous", log: duplicateNetwork, want: "LdNatNetwork1", ok: false},
		{name: "malformed Driver value is rejected", log: malformedDriver, want: "LdNatNetwork1", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ldNATNetworkLog(strings.NewReader(tc.log), tc.want); got != tc.ok {
				t.Fatalf("ldNATNetworkLog() = %v, want %v", got, tc.ok)
			}
		})
	}
}

func TestLDNATNetworkLogRejectsUnreadOrOversizedInput(t *testing.T) {
	valid := ldNATTestLog("LdNatNetwork1")
	unreadable := io.MultiReader(strings.NewReader(valid), iotest.ErrReader(errors.New("read failed")))
	if ldNATNetworkLog(unreadable, "LdNatNetwork1") {
		t.Fatal("accepted a log with a read error")
	}
	oversized := valid + strings.Repeat(strings.Repeat("x", 1023)+"\n", 4097)
	if ldNATNetworkLog(strings.NewReader(oversized), "LdNatNetwork1") {
		t.Fatal("accepted a log beyond the read bound")
	}
}
