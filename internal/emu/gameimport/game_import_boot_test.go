// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// bootTestHooks replaces Start, Stop, the process scan and the idle timer, and restores them after the test.
func bootTestHooks(t *testing.T) *[]int {
	t.Helper()
	savedQemu, savedStart, savedStop, savedAfter := qemuScan, startForImport, stopForImport, tempBootAfter
	savedAlive, savedKill := bootLauncherAlive, bootKillTree
	t.Cleanup(func() {
		qemuScan, startForImport, stopForImport, tempBootAfter = savedQemu, savedStart, savedStop, savedAfter
		bootLauncherAlive, bootKillTree = savedAlive, savedKill
	})
	var stops []int
	stopForImport = func(_ *Service, _ context.Context, i int, _ host.Process) error {
		stops = append(stops, i)
		return nil
	}
	tempBootAfter = func(time.Duration, func()) *time.Timer { return time.NewTimer(time.Hour) }
	return &stops
}

// setTestVar sets *v for the test and restores it after (withVar lives in a Windows-only test file).
func setTestVar[T any](t *testing.T, v *T, val T) {
	t.Helper()
	old := *v
	*v = val
	t.Cleanup(func() { *v = old })
}

func bootRuns(q host.Process) {
	running := false
	qemuScan = func(indexes []int) map[int]host.Process {
		if !running {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
		running = true
		return StartOutcome{Launched: true, Qemu: q}, nil
	}
}

func newBootTestManager(t *testing.T) *Service {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Root: r, Log: logx.Nop()}
}

func TestTemporaryBootStopsOnlyItsOwnRound(t *testing.T) {
	stops := bootTestHooks(t)
	ours := host.Process{PID: 10, Created: 100}
	bootRuns(ours)
	m := newBootTestManager(t)
	ctx := context.Background()

	// Browsing starts it; closing the dialog shuts exactly that boot down.
	if started, err := m.ensureInstanceRunning(ctx, 3); err != nil || !started.known() {
		t.Fatalf("started=%v err=%v", started, err)
	}
	m.releaseTemporary(ctx, 3)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("stops=%v", *stops)
	}

	// The user shuts it down and starts the same instance again: the old record names another boot.
	*stops = nil
	bootRuns(ours)
	if _, err := m.ensureInstanceRunning(ctx, 3); err != nil {
		t.Fatal(err)
	}
	qemuScan = func(indexes []int) map[int]host.Process {
		return map[int]host.Process{3: {PID: 11, Created: 101}}
	}
	m.releaseTemporary(ctx, 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped the user's own boot: %v", *stops)
	}
}

func TestTemporaryBootClaimedByImportStopsOnce(t *testing.T) {
	stops := bootTestHooks(t)
	ours := host.Process{PID: 10, Created: 100}
	bootRuns(ours)
	m := newBootTestManager(t)
	ctx := context.Background()
	if _, err := m.ensureInstanceRunning(ctx, 3); err != nil {
		t.Fatal(err)
	}
	b, ok := m.claimTemporary(3)
	if !ok {
		t.Fatal("the browsing boot was not claimed")
	}
	// The dialog's end after the import took it over must not stop it a second time.
	m.releaseTemporary(ctx, 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped before the import ended: %v", *stops)
	}
	m.stopStarted(ctx, b)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("stops=%v", *stops)
	}
}

func TestTemporaryBootTimeoutReleasesIt(t *testing.T) {
	stops := bootTestHooks(t)
	ours := host.Process{PID: 10, Created: 100}
	bootRuns(ours)
	var expire func()
	tempBootAfter = func(_ time.Duration, f func()) *time.Timer {
		expire = f
		return time.NewTimer(time.Hour)
	}
	m := newBootTestManager(t)
	if _, err := m.ensureInstanceRunning(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if expire == nil {
		t.Fatal("no idle timer")
	}
	expire()
	if len(*stops) != 1 {
		t.Fatalf("stops=%v", *stops)
	}
}

// A start canceled while it waited for the lock of a start the user runs launched nothing, so it owns nothing:
// the setup marker on disk names the user's qemu, and that boot is not shut down.
func TestCanceledStartWaitingForTheLockOwnsNothing(t *testing.T) {
	stops := bootTestHooks(t)
	user := host.Process{PID: 10, Created: 100}
	running := false
	qemuScan = func(indexes []int) map[int]host.Process {
		if !running {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: user}
	}
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Service{Root: r, Log: logx.Nop()}
	b, err := json.Marshal(struct {
		QemuPID     uint32 `json:"qemu_pid"`
		QemuCreated uint64 `json:"qemu_created"`
	}{QemuPID: user.PID, QemuCreated: user.Created})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.AvdHome(), "."+root.AvdName(3)+".setup"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
		running = true // the user's start took the lock while this one waited
		return StartOutcome{}, context.Canceled
	}
	if _, err := m.ensureInstanceRunning(context.Background(), 3); err == nil {
		t.Fatal("the canceled start reported success")
	}
	m.releaseTemporary(context.Background(), 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped the user's own boot: %v", *stops)
	}
}

// A start canceled after the launcher ran but before qemu registered is still this round's: the launcher is
// kept, and the qemu that registers as its child is stopped.
func TestCanceledStartAfterLauncherStopsTheRegisteredQemu(t *testing.T) {
	stops := bootTestHooks(t)
	launcher := host.Process{PID: 30, Created: 300}
	q := host.Process{PID: 31, Created: 301, PPID: 30}
	bootLauncherAlive = func(host.Process) bool { return true }
	scans := 0
	qemuScan = func([]int) map[int]host.Process {
		scans++
		if scans < 3 {
			return map[int]host.Process{}
		}
		return map[int]host.Process{3: q}
	}
	startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
		return StartOutcome{Launched: true, Launcher: launcher}, context.Canceled
	}
	setTestVar(t, &startingQemuPoll, time.Millisecond)
	m := newBootTestManager(t)
	if _, err := m.ensureInstanceRunning(context.Background(), 3); err == nil {
		t.Fatal("the canceled start reported success")
	}
	m.releaseTemporary(context.Background(), 3)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("stops=%v", *stops)
	}
}

// Qemu may register after the scan but just before the launcher exits.
func TestLauncherExitChecksRegistrationOnceMore(t *testing.T) {
	b := startedBoot{index: 3, launcher: host.Process{PID: 30, Created: 300}}
	for _, tc := range []struct {
		name      string
		q         host.Process
		wantStops int
	}{
		{"child", host.Process{PID: 31, PPID: 30, Created: 301}, 1},
		{"another launcher", host.Process{PID: 31, PPID: 20, Created: 301}, 0},
		{"older boot", host.Process{PID: 31, PPID: 30, Created: 299}, 0},
		{"no registration", host.Process{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bootTestHooks(t)
			exited := false
			bootLauncherAlive = func(host.Process) bool {
				exited = true
				return false
			}
			bootKillTree = func(host.Process) error {
				t.Fatal("tried to end an exited launcher")
				return nil
			}
			scans, stops := 0, 0
			qemuScan = func([]int) map[int]host.Process {
				scans++
				if !exited || tc.q.PID == 0 {
					return nil
				}
				return map[int]host.Process{b.index: tc.q}
			}
			m := newBootTestManager(t)
			err := m.waitLauncherQemu(context.Background(), b, func(_ context.Context, q host.Process) {
				stops++
				if q != tc.q {
					t.Errorf("stopped %v, want %v", q, tc.q)
				}
			})
			if err != nil || scans != 2 || stops != tc.wantStops {
				t.Fatalf("scans=%d stops=%d err=%v, want 2 scans and %d stops", scans, stops, err, tc.wantStops)
			}
		})
	}
}

// A launcher whose qemu never registers is ended by the launcher's own identity after the wait.
func TestLauncherWithoutQemuIsEndedAfterTheWait(t *testing.T) {
	stops := bootTestHooks(t)
	launcher := host.Process{PID: 30, Created: 300}
	bootLauncherAlive = func(host.Process) bool { return true }
	var killed []host.Process
	bootKillTree = func(p host.Process) error {
		killed = append(killed, p)
		return nil
	}
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{} }
	setTestVar(t, &startingQemuWait, time.Millisecond)
	setTestVar(t, &startingQemuPoll, time.Millisecond)
	m := newBootTestManager(t)
	m.stopStarted(context.Background(), startedBoot{index: 3, launcher: launcher})
	if len(*stops) != 0 || len(killed) != 1 || killed[0] != launcher {
		t.Fatalf("stops=%v killed=%v", *stops, killed)
	}
}

func clearInMemoryTempBoots(dir string) {
	tempBootsMu.Lock()
	delete(tempBoots, dir)
	tempBootsMu.Unlock()
}

func TestTemporaryBootPersistsAcrossProcesses(t *testing.T) {
	stops := bootTestHooks(t)
	now := time.Unix(1700000000, 0)
	setTestVar(t, &tempBootNow, func() time.Time { return now })

	m1 := newBootTestManager(t)
	ours := startedBoot{
		index:    3,
		qemu:     host.Process{PID: 10, Created: 100, PPID: 5},
		launcher: host.Process{PID: 5, Created: 90, PPID: 1},
	}
	m1.rememberTemporary(ours)

	path := filepath.Join(m1.Root.AvdHome(), "."+root.AvdName(3)+".tempboot.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read persisted tempboot: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal tempboot: %v", err)
	}
	if int(decoded["index"].(float64)) != 3 {
		t.Fatalf("index = %v, want 3", decoded["index"])
	}
	if int64(decoded["expires_unix"].(float64)) != now.Add(tempBootTimeout).Unix() {
		t.Fatalf("expires_unix = %v, want %d", decoded["expires_unix"], now.Add(tempBootTimeout).Unix())
	}
	qMap := decoded["qemu"].(map[string]any)
	lMap := decoded["launcher"].(map[string]any)
	if uint32(qMap["pid"].(float64)) != 10 || uint64(qMap["created"].(float64)) != 100 || uint32(qMap["ppid"].(float64)) != 5 {
		t.Fatalf("qemu = %v", qMap)
	}
	if uint32(lMap["pid"].(float64)) != 5 || uint64(lMap["created"].(float64)) != 90 || uint32(lMap["ppid"].(float64)) != 1 {
		t.Fatalf("launcher = %v", lMap)
	}

	// Simulate another process with empty in-memory registry.
	clearInMemoryTempBoots(m1.Root.Dir)
	m2 := &Service{Root: m1.Root, Log: logx.Nop()}
	if !m2.hasTemporary(3) {
		t.Fatal("m2.hasTemporary(3) = false, want true")
	}
	if m2.hasTemporary(4) {
		t.Fatal("m2.hasTemporary(4) = true, want false")
	}

	qemuScan = func([]int) map[int]host.Process {
		return map[int]host.Process{3: {PID: 10, Created: 100}}
	}
	b, ok := m2.claimTemporary(3)
	if !ok || b.qemu.PID != 10 || b.qemu.Created != 100 || b.launcher.PID != 5 {
		t.Fatalf("claimTemporary = (%+v, %v)", b, ok)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("tempboot file still exists after claim: err=%v", err)
	}
	if m2.hasTemporary(3) {
		t.Fatal("m2.hasTemporary(3) = true after claim")
	}

	// Also verify releaseTemporary works from a fresh process.
	m1.rememberTemporary(ours)
	clearInMemoryTempBoots(m1.Root.Dir)
	m3 := &Service{Root: m1.Root, Log: logx.Nop()}
	m3.releaseTemporary(context.Background(), 3)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("stops = %v, want [3]", *stops)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("tempboot file still exists after release: err=%v", err)
	}
}

func TestTemporaryBootCrossProcessMismatchDropsRecord(t *testing.T) {
	stops := bootTestHooks(t)
	m1 := newBootTestManager(t)
	m1.rememberTemporary(startedBoot{index: 3, qemu: host.Process{PID: 10, Created: 100}})
	clearInMemoryTempBoots(m1.Root.Dir)

	qemuScan = func([]int) map[int]host.Process {
		return map[int]host.Process{3: {PID: 11, Created: 101}}
	}
	m2 := &Service{Root: m1.Root, Log: logx.Nop()}
	m2.releaseTemporary(context.Background(), 3)
	if len(*stops) != 0 {
		t.Fatalf("stopped mismatched boot: %v", *stops)
	}
	path := filepath.Join(m1.Root.AvdHome(), "."+root.AvdName(3)+".tempboot.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("mismatched tempboot file still exists: err=%v", err)
	}
}

func TestTemporaryBootHasTemporaryReadOnlyAndExpiredCleanup(t *testing.T) {
	stops := bootTestHooks(t)
	now := time.Unix(1700000000, 0)
	setTestVar(t, &tempBootNow, func() time.Time { return now })

	// Fresh root with no avd/ directory: hasTemporary must not create directories or lock files.
	m := newBootTestManager(t)
	beforeEmpty := snapshotTree(t, m.Root.Dir)
	if m.hasTemporary(3) {
		t.Fatal("hasTemporary(3) = true on empty root")
	}
	if afterEmpty := snapshotTree(t, m.Root.Dir); !slices.Equal(beforeEmpty, afterEmpty) {
		t.Fatalf("hasTemporary modified empty root:\nbefore %v\nafter  %v", beforeEmpty, afterEmpty)
	}

	// Remember a boot, then advance clock past expiry.
	m.rememberTemporary(startedBoot{index: 3, qemu: host.Process{PID: 10, Created: 100}})
	now = now.Add(tempBootTimeout + time.Second)
	beforeExpired := snapshotTree(t, m.Root.Dir)
	if m.hasTemporary(3) {
		t.Fatal("hasTemporary(3) = true for expired record")
	}
	if m.hasTemporary(2) {
		t.Fatal("hasTemporary(2) = true for absent record")
	}
	if afterExpired := snapshotTree(t, m.Root.Dir); !slices.Equal(beforeExpired, afterExpired) {
		t.Fatalf("hasTemporary modified root on expired probe:\nbefore %v\nafter  %v", beforeExpired, afterExpired)
	}

	// Even after expiry, if the process identity still matches, releaseTemporary/EndSourceBrowse claims and stops it.
	clearInMemoryTempBoots(m.Root.Dir)
	qemuScan = func([]int) map[int]host.Process {
		return map[int]host.Process{3: {PID: 10, Created: 100}}
	}
	m2 := &Service{Root: m.Root, Log: logx.Nop()}
	m2.releaseTemporary(context.Background(), 3)
	if len(*stops) != 1 || (*stops)[0] != 3 {
		t.Fatalf("expected expired matching boot to be stopped once, got stops=%v", *stops)
	}
	path := filepath.Join(m.Root.AvdHome(), "."+root.AvdName(3)+".tempboot.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expired tempboot file still exists after mutation: err=%v", err)
	}
}

func TestTemporaryBootTimerRespectsCrossProcessClaimAndReplacement(t *testing.T) {
	stops := bootTestHooks(t)
	var expire func()
	tempBootAfter = func(_ time.Duration, f func()) *time.Timer {
		expire = f
		return time.NewTimer(time.Hour)
	}

	b1 := host.Process{PID: 10, Created: 100}
	bootRuns(b1)
	m1 := newBootTestManager(t)
	if _, err := m1.ensureInstanceRunning(context.Background(), 3); err != nil {
		t.Fatal(err)
	}

	// Another process claims and deletes the file before m1's idle timer fires.
	m2 := &Service{Root: m1.Root, Log: logx.Nop()}
	clearInMemoryTempBoots(m1.Root.Dir)
	if _, ok := m2.claimTemporary(3); !ok {
		t.Fatal("m2 failed to claim boot")
	}
	expire()
	if len(*stops) != 0 {
		t.Fatalf("m1 timer stopped already-claimed boot: %v", *stops)
	}

	// Now m1 remembers b1, then another process replaces it with b2; m1's old timer must not touch b2.
	if _, err := m1.ensureInstanceRunning(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	oldExpire := expire
	clearInMemoryTempBoots(m1.Root.Dir)
	b2 := startedBoot{index: 3, qemu: host.Process{PID: 20, Created: 200}}
	m2.rememberTemporary(b2)
	qemuScan = func([]int) map[int]host.Process {
		return map[int]host.Process{3: b2.qemu}
	}
	oldExpire()
	if len(*stops) != 0 {
		t.Fatalf("m1 stale timer stopped replacement boot b2: %v", *stops)
	}
	if !m2.hasTemporary(3) {
		t.Fatal("m1 stale timer removed replacement boot b2")
	}
}

func TestFailedSourceBrowseOnlyStopsItsOwnBoot(t *testing.T) {
	source := gamesource.Source{Kind: "modavd", Index: 3}
	ours := host.Process{PID: 10, Created: 100}
	other := host.Process{PID: 20, Created: 200}
	errBrowse := errors.New("browse failed")
	for _, tc := range []struct {
		name      string
		mode      string
		wantStops []int
		keepOther bool
	}{
		{name: "connect failure with a fresh boot", mode: "connect", wantStops: []int{3}},
		{name: "app listing fails after connect", mode: "apps", wantStops: []int{3}},
		{name: "file listing fails after connect", mode: "files", wantStops: []int{3}},
		{name: "canceled after launch", mode: "cancel", wantStops: []int{3}},
		{name: "initially running user boot", mode: "user"},
		{name: "another browse already owns the running boot", mode: "preexisting", keepOther: true},
		{name: "restarted by the user before cleanup", mode: "restart"},
		{name: "new browser replaced ownership before cleanup", mode: "replace", keepOther: true},
		{name: "the import already took the boot", mode: "claim"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stops := bootTestHooks(t)
			bootRuns(ours)
			m := newBootTestManager(t)
			m.Instance = func(i int) (*avd.Instance, error) {
				kind := engine.Classic
				if i == 4 {
					kind = engine.Next
				}
				return &avd.Instance{Index: i, Engine: kind}, nil
			}
			m.ReadInstanceEngine = func(int, string) (engine.Kind, error) { return engine.Next, nil }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.mode == "user" || tc.mode == "preexisting" {
				qemuScan = func([]int) map[int]host.Process {
					return map[int]host.Process{3: other}
				}
				startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
					t.Fatal("started an already-running instance")
					return StartOutcome{}, nil
				}
				if tc.mode == "preexisting" {
					m.rememberTemporary(startedBoot{index: 3, qemu: other})
				}
			}
			if tc.mode == "cancel" {
				start := startForImport
				startForImport = func(s *Service, ctx context.Context, i int, opt BootOptions) (StartOutcome, error) {
					b, _ := start(s, ctx, i, opt)
					cancel()
					return b, errBrowse
				}
			}
			setTestVar(t, &connectSourceInstance, func(*Service, context.Context, int) (importDevice, error) {
				switch tc.mode {
				case "cancel":
					t.Fatal("connected after canceled start")
				case "restart", "replace":
					qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: other} }
					if tc.mode == "replace" {
						m.rememberTemporary(startedBoot{index: 3, qemu: other})
					}
				case "claim":
					if got, ok := m.claimTemporary(3); !ok || got.qemu != ours {
						t.Fatalf("import did not take original boot: %v %v", got, ok)
					}
				case "apps", "files":
					return importDevice{exec: func(context.Context, ...string) (string, error) { return "", errBrowse }}, nil
				}
				return importDevice{}, errBrowse
			})
			var err error
			if tc.mode == "files" {
				_, err = m.SourceFiles(ctx, source, "com.example.game", "", 4)
			} else {
				_, err = m.BrowseSourceApps(ctx, source, 4)
			}
			if !errors.Is(err, errBrowse) || !slices.Equal(*stops, tc.wantStops) {
				t.Fatalf("err=%v stops=%v, want original error and stops=%v", err, *stops, tc.wantStops)
			}
			if m.hasTemporary(3) != tc.keepOther {
				t.Fatalf("unexpected temporary record state (want present=%v)", tc.keepOther)
			}
			if tc.keepOther {
				if got, ok := m.claimTemporary(3); !ok || got.qemu != other {
					t.Fatalf("did not retain the other browser's boot: %v %v", got, ok)
				}
			}
		})
	}
}
