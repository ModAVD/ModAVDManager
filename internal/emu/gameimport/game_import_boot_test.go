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
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// bootTestHooks replaces Start, Stop, the process scan and the idle timer, and restores them after the test.
func bootTestHooks(t *testing.T) *[]int {
	t.Helper()
	savedQemu, savedStart, savedStop, savedAfter := qemuScan, startForImport, stopForImport, tempBootAfter
	savedAlive := bootLauncherAlive
	t.Cleanup(func() {
		qemuScan, startForImport, stopForImport, tempBootAfter = savedQemu, savedStart, savedStop, savedAfter
		bootLauncherAlive = savedAlive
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

// A child can register after the launcher exits, but the parent's reusable
// numeric PID is never proof. A receipt with both creation times can prove it.
func TestLauncherExitDoesNotTrustReusedParentPID(t *testing.T) {
	b := startedBoot{index: 3, launcher: host.Process{PID: 30, Created: 300}}
	for _, tc := range []struct {
		name      string
		q         host.Process
		receipt   bool
		wantCode  string
		wantStops int
	}{
		{"reused parent PID", host.Process{PID: 31, PPID: 30, Created: 420}, false, errs.NotReady, 0},
		{"registration during launcher exit with exact receipt", host.Process{PID: 31, PPID: 30, Created: 301}, true, "", 1},
		{"exact receipt without reported parent", host.Process{PID: 31, Created: 301}, true, "", 1},
		{"missing child creation time", host.Process{PID: 31, PPID: 30}, false, errs.NotReady, 0},
		{"another launcher", host.Process{PID: 31, PPID: 20, Created: 301}, false, "", 0},
		{"older boot", host.Process{PID: 31, PPID: 30, Created: 299}, false, "", 0},
		{"no registration", host.Process{}, false, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bootTestHooks(t)
			setTestVar(t, &startingQemuWait, 30*time.Millisecond)
			setTestVar(t, &startingQemuPoll, time.Millisecond)
			exited := false
			bootLauncherAlive = func(host.Process) bool { exited = true; return false }
			scans, stops := 0, 0
			qemuScan = func([]int) map[int]host.Process {
				scans++
				if !exited || tc.q.PID == 0 {
					return nil
				}
				return map[int]host.Process{b.index: tc.q}
			}
			m := newBootTestManager(t)
			m.LauncherOwnsQemu = func(i int, l, q host.Process) bool {
				return tc.receipt && i == b.index && l == b.launcher && q == tc.q
			}
			err := m.waitLauncherQemu(context.Background(), b, func(_ context.Context, q host.Process) error {
				stops++
				if q != tc.q {
					t.Errorf("stopped %v, want %v", q, tc.q)
				}
				return nil
			})
			if (err != nil || tc.wantCode != "") && errs.CodeOf(err) != tc.wantCode || scans < 2 || stops != tc.wantStops {
				t.Fatalf("scans=%d stops=%d err=%v, want registration retry and %d stops", scans, stops, err, tc.wantStops)
			}
		})
	}
}

func TestUnregisteredLauncherKeepsRetryableMarker(t *testing.T) {
	stops := bootTestHooks(t)
	launcher := host.Process{PID: 30, Created: 300}
	bootLauncherAlive = func(host.Process) bool { return true }
	qemuScan = func([]int) map[int]host.Process { return nil }
	setTestVar(t, &startingQemuWait, time.Millisecond)
	setTestVar(t, &startingQemuPoll, time.Millisecond)
	m := newBootTestManager(t)
	m.rememberTemporary(startedBoot{index: 3, launcher: launcher})
	err := m.releaseTemporary(context.Background(), 3)
	if errs.CodeOf(err) != errs.Timeout || len(*stops) != 0 || !m.hasTemporary(3) {
		t.Fatalf("launcher state not retained: stops=%v err=%v", *stops, err)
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
	m3 := m2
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

	// Another process stops the boot and deletes the file before m1's idle timer fires.
	m2 := &Service{Root: m1.Root, Log: logx.Nop()}
	clearInMemoryTempBoots(m1.Root.Dir)
	if err := m2.releaseTemporary(context.Background(), 3); err != nil || len(*stops) != 1 {
		t.Fatalf("second process did not stop the boot: stops=%v err=%v", *stops, err)
	}
	*stops = nil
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
				rec, valid, _ := readTempBootFile(m.tempBootPath(3), 3)
				if !valid || rec.toBoot().qemu != other {
					t.Fatalf("did not retain the other browser's boot: %v %v", rec, valid)
				}
			}
		})
	}
}

func TestManagedBrowseStopKeepsExactMarkerThroughFailureAndRetry(t *testing.T) {
	bootTestHooks(t)
	m := newBootTestManager(t)
	ctx := WithManagedSourceBrowse(context.Background())
	ours := host.Process{PID: 10, Created: 100}
	bootRuns(ours)
	unlock, err := m.LockSourceBrowse(3)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	source := gamesource.Source{Kind: "modavd", Index: 3}
	if _, err := m.ensureInstanceRunning(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if err := m.EndSourceBrowse(context.Background(), source); err == nil {
		t.Fatal("standalone CLI was allowed to end a borrowed boot")
	}
	attempts := 0
	failure := errors.New("simulated stop failure")
	stopForImport = func(_ *Service, _ context.Context, i int, q host.Process) error {
		attempts++
		rec, valid, _ := readTempBootFile(m.tempBootPath(3), 3)
		if i != 3 || q != ours || !valid || rec.toBoot().qemu != ours {
			t.Fatalf("stop received a different boot or lost its marker: %v %v %+v", i, q, rec)
		}
		if attempts == 1 {
			return failure
		}
		return nil
	}
	if err := m.EndSourceBrowse(ctx, source); !errors.Is(err, failure) {
		t.Fatalf("cleanup failure lost: %v", err)
	}
	if _, valid, _ := readTempBootFile(m.tempBootPath(3), 3); !valid {
		t.Fatal("removed marker before stop was confirmed")
	}
	if err := m.EndSourceBrowse(ctx, source); err != nil || attempts != 2 {
		t.Fatalf("cleanup retry: attempts=%d err=%v", attempts, err)
	}
	if _, _, exists := readTempBootFile(m.tempBootPath(3), 3); exists {
		t.Fatal("marker remains after successful stop")
	}
}

func TestManagedBrowsePartialLaunchRetainsExactIdentity(t *testing.T) {
	stops := bootTestHooks(t)
	m := newBootTestManager(t)
	ctx := WithManagedSourceBrowse(context.Background())
	ours := host.Process{PID: 10, Created: 100}
	qemuScan = func([]int) map[int]host.Process { return nil }
	startForImport = func(*Service, context.Context, int, BootOptions) (StartOutcome, error) {
		qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: ours} }
		return StartOutcome{Launched: true, Qemu: ours}, context.Canceled
	}
	if _, err := m.ensureInstanceRunning(ctx, 3); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(*stops) != 0 {
		t.Fatal("listing unilaterally cleaned a boot another borrower could be using")
	}
	if err := m.EndSourceBrowse(ctx, gamesource.Source{Kind: "modavd", Index: 3}); err != nil || !slices.Equal(*stops, []int{3}) {
		t.Fatalf("cleanup of canceled launch: stops=%v err=%v", *stops, err)
	}
}

func TestManagedCleanupDoesNotConsumeStandaloneKeptBrowse(t *testing.T) {
	stops := bootTestHooks(t)
	m := newBootTestManager(t)
	standalone := startedBoot{index: 3, qemu: host.Process{PID: 10, Created: 100}}
	m.rememberTemporary(standalone)
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: standalone.qemu} }
	if err := m.EndSourceBrowse(WithManagedSourceBrowse(context.Background()), gamesource.Source{Kind: "modavd", Index: 3}); err != nil {
		t.Fatal(err)
	}
	rec, ok, _ := readTempBootFile(m.tempBootPath(3), 3)
	if len(*stops) != 0 || !ok || rec.toBoot() != standalone {
		t.Fatalf("failed unrelated managed browse consumed standalone receipt: stops=%v record=%+v", *stops, rec)
	}
}

func TestManagedCleanupDoesNotLoseExactNewBootOnMarkerWriteFailure(t *testing.T) {
	stops := bootTestHooks(t)
	m := newBootTestManager(t)
	old := startedBoot{index: 3, qemu: host.Process{PID: 10, Created: 100}}
	fresh := startedBoot{index: 3, qemu: host.Process{PID: 10, Created: 200}}
	m.rememberTemporary(old)
	setTestVar(t, &writeTempBoot, func(string, []byte, string) error { return errors.New("simulated interrupted replace") })
	m.recordTemporary(fresh, true)
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: fresh.qemu} }
	defaultStop := stopForImport
	stopForImport = func(m *Service, ctx context.Context, i int, q host.Process) error {
		if q != fresh.qemu {
			t.Fatalf("attempted stale/reused identity %v, want %v", q, fresh.qemu)
		}
		return defaultStop(m, ctx, i, q)
	}
	if err := m.EndSourceBrowse(WithManagedSourceBrowse(context.Background()), gamesource.Source{Kind: "modavd", Index: 3}); err != nil {
		t.Fatal(err)
	}
	rec, ok, _ := readTempBootFile(m.tempBootPath(3), 3)
	if !slices.Equal(*stops, []int{3}) || !ok || rec.toBoot() != old {
		t.Fatalf("fresh boot leaked or unrelated disk marker removed: stops=%v record=%+v", *stops, rec)
	}
}

func TestFailedImportRecoversOnlyAbandonedImportTarget(t *testing.T) {
	for _, tc := range []struct {
		name      string
		marked    bool
		restarted bool
		wantStops []int
	}{
		{"previous import target", true, false, []int{4}},
		{"unrelated existing browse", false, false, nil},
		{"user restarted old target", true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stops := bootTestHooks(t)
			m := newBootTestManager(t)
			owned := startedBoot{index: 4, qemu: host.Process{PID: 100, Created: 200}}
			m.recordTemporaryFor(owned, false, tc.marked)
			clearInMemoryTempBoots(m.Root.Dir)
			m.Instance = func(i int) (*avd.Instance, error) {
				k := engine.Classic
				if i == 4 {
					k = engine.Next
				}
				return &avd.Instance{Index: i, Engine: k}, nil
			}
			m.RequireBootableEngine = func(*avd.Instance) error { return nil }
			m.QemuOf = func(i int) (host.Process, bool, error) {
				switch i {
				case 3:
					return host.Process{PID: 201, Created: 300}, true, nil
				case 4:
					if tc.restarted {
						return host.Process{PID: owned.qemu.PID, Created: owned.qemu.Created + 1}, true, nil
					}
					return owned.qemu, true, nil
				}
				return host.Process{}, false, nil
			}
			failure := errors.New("simulated early import precheck failure")
			setTestVar(t, &hostSystemMemory, func() (host.SystemMemory, error) { return host.SystemMemory{}, failure })
			_, err := m.importFromInstance(context.Background(), 4, gamesource.Source{Kind: "modavd", Index: 3}, []ImportGame{{Package: "example.game"}}, nil)
			if !errors.Is(err, failure) || !slices.Equal(*stops, tc.wantStops) {
				t.Fatalf("stops=%v err=%v want stops=%v with original failure", *stops, err, tc.wantStops)
			}
		})
	}
}

func TestTemporaryBootRetryUsesDurablyVerifiedChildAfterLauncherExits(t *testing.T) {
	bootTestHooks(t)
	m := newBootTestManager(t)
	launcher := host.Process{PID: 30, Created: 300}
	child := host.Process{PID: 31, Created: 301, PPID: launcher.PID}
	bootLauncherAlive = func(p host.Process) bool { return p == launcher }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: child} }
	m.rememberTemporary(startedBoot{index: 3, launcher: launcher})
	failure := errors.New("simulated temporary stop failure")
	calls := 0
	stopForImport = func(_ *Service, _ context.Context, i int, q host.Process) error {
		calls++
		if i != 3 || q != child {
			t.Fatalf("stopping unproven child: %v", q)
		}
		if calls == 1 {
			return failure
		}
		return nil
	}
	if err := m.releaseTemporary(context.Background(), 3); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	rec, valid, _ := readTempBootFile(m.tempBootPath(3), 3)
	if !valid || rec.VerifiedChild.PID != child.PID || rec.VerifiedChild.Created != child.Created {
		t.Fatalf("did not persist exact child before failed stop: %+v", rec)
	}
	clearInMemoryTempBoots(m.Root.Dir)
	bootLauncherAlive = func(host.Process) bool { return false }
	if err := m.releaseTemporary(context.Background(), 3); err != nil || calls != 2 {
		t.Fatalf("lost safe retry after launcher exit: calls=%d err=%v", calls, err)
	}
}

func TestTemporaryBootRetriesChildReceiptWriteBeforeStopping(t *testing.T) {
	stops := bootTestHooks(t)
	m := newBootTestManager(t)
	launcher := host.Process{PID: 30, Created: 300}
	child := host.Process{PID: 31, Created: 301, PPID: launcher.PID}
	bootLauncherAlive = func(p host.Process) bool { return p == launcher }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: child} }
	m.rememberTemporary(startedBoot{index: 3, launcher: launcher})
	failure := errors.New("simulated child receipt disk failure")
	write := writeTempBoot
	allowWrite := false
	setTestVar(t, &writeTempBoot, func(path string, data []byte, tag string) error {
		if !allowWrite {
			return failure
		}
		return write(path, data, tag)
	})
	if err := m.releaseTemporary(context.Background(), 3); !errors.Is(err, failure) || len(*stops) != 0 {
		t.Fatalf("attempted stop before persisting child: stops=%v err=%v", *stops, err)
	}
	if rec, valid, _ := readTempBootFile(m.tempBootPath(3), 3); !valid || rec.VerifiedChild.PID != 0 {
		t.Fatalf("original launcher receipt was lost on failure: %+v", rec)
	}
	allowWrite = true
	bootLauncherAlive = func(host.Process) bool { return false }
	if err := m.releaseTemporary(context.Background(), 3); err != nil || !slices.Equal(*stops, []int{3}) {
		t.Fatalf("did not retry exact known child after persistence returned: stops=%v err=%v", *stops, err)
	}
}

func TestManagedBrowseRecoversOnlyExactReceiptFromDeadManager(t *testing.T) {
	for _, tc := range []struct {
		name                                                                                         string
		owner, replaced, launcherOnly, priorProof, liveLauncher, setupProof, missingParent, wantStop bool
	}{
		{name: "same owned boot", owner: true, wantStop: true},
		{name: "same exact verified child", owner: true, launcherOnly: true, priorProof: true, wantStop: true},
		{name: "exact live original launcher", owner: true, launcherOnly: true, liveLauncher: true, wantStop: true},
		{name: "exact setup receipt without reported parent", owner: true, launcherOnly: true, setupProof: true, missingParent: true, wantStop: true},
		{name: "ownerless CLI receipt", launcherOnly: true, liveLauncher: true, setupProof: true},
		{name: "user replaced boot", owner: true, replaced: true, liveLauncher: true},
		{name: "replacement uses same numeric launcher PID", owner: true, launcherOnly: true, replaced: true},
		{name: "unmatched setup receipt", owner: true, launcherOnly: true, setupProof: true, replaced: true},
		{name: "uncertain child", owner: true, launcherOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stops := bootTestHooks(t)
			m := newBootTestManager(t)
			q := host.Process{PID: 31, Created: 301, PPID: 30}
			if tc.missingParent {
				q.PPID = 0
			}
			b := startedBoot{index: 3, launcher: host.Process{PID: 30, Created: 300}}
			original := q
			if !tc.launcherOnly {
				b.qemu = q
			}
			m.rememberTemporary(b)
			rec, valid, _ := readTempBootFile(m.tempBootPath(3), 3)
			if !valid {
				t.Fatal("missing previous receipt")
			}
			if tc.owner {
				rec.Owner = tempBootProc{PID: 0xfffffff0, Created: 1}
			}
			if tc.priorProof {
				rec.VerifiedChild = tempBootProc{PID: q.PID, Created: q.Created, PPID: q.PPID}
			}
			raw, err := json.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(m.tempBootPath(3), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			clearInMemoryTempBoots(m.Root.Dir)
			if tc.replaced {
				q.Created++
			}
			bootLauncherAlive = func(p host.Process) bool { return tc.liveLauncher && p == b.launcher }
			m.LauncherOwnsQemu = func(index int, parent, child host.Process) bool {
				return tc.setupProof && index == b.index && parent == b.launcher && child == original
			}
			qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{3: q} }
			ctx := WithManagedSourceBrowse(context.Background())
			src := gamesource.Source{Kind: "modavd", Index: 3}
			unlock, err := m.LockSourceBrowse(3)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			// A request that never accepted this source must not adopt.
			if err := m.EndSourceBrowse(ctx, src); err != nil || len(*stops) != 0 {
				t.Fatalf("unrelated browse stops=%v err=%v", *stops, err)
			}
			if _, err := m.ensureInstanceRunning(ctx, 3); err != nil {
				t.Fatal(err)
			}
			adopted, valid, _ := readTempBootFile(m.tempBootPath(3), 3)
			if !valid || (adopted.Owner.PID == uint32(os.Getpid())) != tc.wantStop {
				t.Fatalf("wrong owner receipt after browse: %+v", adopted)
			}
			if tc.wantStop && tc.launcherOnly && (adopted.VerifiedChild.PID != q.PID || adopted.VerifiedChild.Created != q.Created) {
				t.Fatalf("new owner did not persist exact child: %+v", adopted)
			}
			if !tc.wantStop && adopted != rec {
				t.Fatalf("uncertain/foreign receipt changed: got %+v, want %+v", adopted, rec)
			}
			// Simulate the proof source disappearing before close: the new
			// owner must use its own persisted exact receipt.
			bootLauncherAlive = func(host.Process) bool { return false }
			m.LauncherOwnsQemu = nil
			clearInMemoryTempBoots(m.Root.Dir)
			if err := m.EndSourceBrowse(ctx, src); err != nil {
				t.Fatal(err)
			}
			if (len(*stops) == 1) != tc.wantStop {
				t.Fatalf("stops=%v want stop=%v", *stops, tc.wantStop)
			}
		})
	}
}

func TestStandaloneImportOnlyTakesKeptSourceAfterTargetAdmission(t *testing.T) {
	for _, tc := range []struct {
		name                                           string
		target                                         int
		busy, badEngine, restarted, admitted, wantStop bool
	}{
		{name: "classic target", target: 5},
		{name: "missing target", target: 6},
		{name: "same instance", target: 3},
		{name: "engine validation denied", target: 4, badEngine: true},
		{name: "target locked", target: 4, busy: true},
		{name: "accepted target takes kept browse", target: 4, admitted: true, wantStop: true},
		{name: "accepted target cannot stop replacement", target: 4, admitted: true, restarted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stops := bootTestHooks(t)
			m := newBootTestManager(t)
			prior := startedBoot{index: 3, qemu: host.Process{PID: 31, Created: 301}}
			m.rememberTemporary(prior)
			clearInMemoryTempBoots(m.Root.Dir) // separate CLI that kept browsing exited.
			m.Instance = func(i int) (*avd.Instance, error) {
				switch i {
				case 3, 5:
					return &avd.Instance{Index: i, Engine: engine.Classic}, nil
				case 4:
					return &avd.Instance{Index: i, Engine: engine.Next}, nil
				}
				return nil, errs.New(errs.NotFound, "missing fixture")
			}
			m.RequireBootableEngine = func(*avd.Instance) error {
				if tc.badEngine {
					return errs.New(errs.Unsupported, "broken fixture engine")
				}
				return nil
			}
			q := prior.qemu
			if tc.restarted {
				q.Created++
			}
			m.QemuOf = func(i int) (host.Process, bool, error) {
				if i == prior.index {
					return q, true, nil
				}
				return host.Process{}, false, nil
			}
			if tc.busy {
				unlock, err := m.LockSourceBrowse(tc.target)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			}
			precheck := errors.New("simulated failure after target admission")
			setTestVar(t, &hostSystemMemory, func() (host.SystemMemory, error) { return host.SystemMemory{}, precheck })
			src := gamesource.Source{Kind: "modavd", Index: prior.index}
			_, err := m.importFromInstance(context.Background(), tc.target, src, []ImportGame{{Package: "example.game"}}, nil)
			if err == nil || errors.Is(err, precheck) != tc.admitted {
				t.Fatalf("admission=%v, got %v", tc.admitted, err)
			}
			rec, valid, _ := readTempBootFile(m.tempBootPath(prior.index), prior.index)
			if tc.wantStop {
				if !slices.Equal(*stops, []int{prior.index}) || valid {
					t.Fatalf("admitted import stopped %v, record still exists=%v", *stops, valid)
				}
			} else if len(*stops) != 0 || !valid || rec.toBoot() != prior {
				t.Fatalf("rejected import or replacement changed prior browse: stops=%v receipt=%+v", *stops, rec)
			}
		})
	}
}

func TestAdmittedStandaloneImportStillCleansItsOwnPartialLaunch(t *testing.T) {
	stops := bootTestHooks(t)
	m := newBootTestManager(t)
	m.Instance = func(i int) (*avd.Instance, error) {
		k := engine.Classic
		if i == 4 {
			k = engine.Next
		}
		return &avd.Instance{Index: i, Engine: k}, nil
	}
	m.RequireBootableEngine = func(*avd.Instance) error { return nil }
	child := host.Process{PID: 31, Created: 301}
	running := false
	m.QemuOf = func(i int) (host.Process, bool, error) {
		if i == 3 && running {
			return child, true, nil
		}
		return host.Process{}, false, nil
	}
	setTestVar(t, &hostSystemMemory, func() (host.SystemMemory, error) {
		return host.SystemMemory{AvailPhys: 64 << 30, CommitLimit: 64 << 30}, nil
	})
	startForImport = func(_ *Service, _ context.Context, i int, _ BootOptions) (StartOutcome, error) {
		if i != 3 {
			t.Fatalf("started unexpected instance %d", i)
		}
		running = true
		return StartOutcome{Launched: true, Qemu: child}, context.Canceled
	}
	src := gamesource.Source{Kind: "modavd", Index: 3}
	_, err := m.importFromInstance(context.Background(), 4, src, []ImportGame{{Package: "example.game"}}, nil)
	_, valid, _ := readTempBootFile(m.tempBootPath(3), 3)
	if !errors.Is(err, context.Canceled) || !slices.Equal(*stops, []int{3}) || valid {
		t.Fatalf("partial launch not cleaned: err=%v stops=%v valid receipt=%v", err, *stops, valid)
	}
}
