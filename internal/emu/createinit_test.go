//go:build windows

package emu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/testutil"
	"modavd/internal/win"
)

// createHooks replaces the setup's boot, check and shutdown (and the qemu scan of resume) for one test.
type createHooks struct {
	start   func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error)
	check   error
	stopped int
	stopErr error
	onStop  func(m *Manager, i int)
	running bool     // a qemu of the instance runs (until a stop)
	order   []string // "stop" / "start", as called
	opts    []StartOptions
}

func (h *createHooks) install(t *testing.T) {
	t.Helper()
	savedStart, savedStop, savedCheck, savedRunning := createStart, createStop, createCheck, createRunning
	t.Cleanup(func() {
		createStart, createStop, createCheck, createRunning = savedStart, savedStop, savedCheck, savedRunning
	})
	createStart = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		h.opts = append(h.opts, opt)
		h.order = append(h.order, "start")
		if h.start != nil {
			return h.start(m, ctx, i, opt)
		}
		return &StartResult{HostIME: true, LogFile: `D:\r\logs\mas_6-boot.log`}, nil
	}
	createCheck = func(*Manager, context.Context, int, bool, *StartResult) error { return h.check }
	createStop = func(m *Manager, _ context.Context, i int) error {
		h.stopped++
		h.order = append(h.order, "stop")
		if h.onStop != nil {
			h.onStop(m, i)
		}
		if h.stopErr != nil {
			return h.stopErr
		}
		h.running = false
		return nil
	}
	createRunning = func(*Manager, int) (bool, error) { return h.running, nil }
}

type trimGuest struct {
	discard             int64
	probes, trims, code int
	trimOut             string // printed by the trim request
	onTrim              func(context.Context)
}

func (g *trimGuest) exec(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	switch args[len(args)-1] {
	case "su 0 sh -c 'cat " + vdcDiscardMaxPath + "'":
		g.probes++
		fmt.Fprintln(stdout, g.discard)
		return 0
	case "su 0 sh -c 'sm idle-maint run'":
		g.trims++
		if g.onTrim != nil {
			g.onTrim(ctx)
		}
		if g.trimOut != "" {
			fmt.Fprint(stdout, g.trimOut)
		}
		return g.code
	default:
		return fakeAdbInProcess(ctx, args, stdout, stderr)
	}
}

func TestCreateBridgeDefersFirstAutoTrim(t *testing.T) {
	for _, noBridge := range []bool{false, true} {
		t.Run(fmt.Sprintf("noBridge=%v", noBridge), func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			g := &trimGuest{discard: 1 << 31}
			m.ADB.Exec = g.exec
			i := 6
			check := func(want int) {
				t.Helper()
				at, _ := r.InstanceMeta(i).Get(diskTrimAtKey).Int()
				if g.probes != want || g.trims != want || (at > 0) != (want > 0) {
					t.Fatalf("probes=%d trims=%d diskTrimAt=%d, want %d attempts", g.probes, g.trims, at, want)
				}
			}
			var h createHooks
			h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
				// Failure to place the writable marker does not cancel the
				// boot. Only a later resume can finish installing the bridge.
				if h.check != nil {
					if err := os.Remove(bridgeMarker(r, i)); err != nil {
						t.Fatal(err)
					}
				} else if !noBridge {
					if err := writeBridgeMarker(r, i); err != nil {
						t.Fatal(err)
					}
				}
				m.autoTrim(ctx, i, setupLaunched)
				if noBridge {
					check(1)
				} else {
					check(0)
					// After a guest-only reboot the independent boot watch has
					// neither the creator's context nor its StartOptions.
					watch := New(r, nil)
					watch.ADB.Exec = g.exec
					watch.autoTrim(t.Context(), i, setupOwed)
					check(0)
					// The bridge installer restarts the instance during the same create.
					m.autoTrim(ctx, i, setupLaunched)
					check(0)
				}
				return &StartResult{Launched: true, HostIME: true}, nil
			}
			h.onStop = func(*Manager, int) {
				if h.check == nil {
					check(1)
				} else {
					check(0)
				}
			}
			h.install(t)
			ctx := t.Context()
			if !noBridge {
				h.check = errs.New(errs.NotReady, "bridge install failed")
			}
			_, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: noBridge})
			if !noBridge {
				if errs.CodeOf(err) != errs.NotReady {
					t.Fatalf("bridge failure: %v", err)
				}
				check(0)
				// A failed create can still boot for installer recovery, or
				// the boot watch can pick up a guest reboot before --resume.
				recovery := New(r, nil)
				recovery.ADB.Exec = g.exec
				recovery.autoTrim(ctx, i, setupOwed)
				recovery.autoTrim(ctx, i, setupLaunched)
				check(0)
				h.check = nil
				_, err = m.Create(ctx, CreateRequest{Index: &i, Resume: true})
			}
			if err != nil {
				t.Fatal(err)
			}
			check(1)
			m.autoTrim(ctx, i, setupLaunched)
			m.autoTrim(ctx, i, setupOwed)
			check(1)
		})
	}
}

func TestCreateTrimCanceledAfterCheck(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	g := &trimGuest{discard: 1 << 31}
	m.ADB.Exec = g.exec
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := createHooks{start: func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{Launched: true, HostIME: true}, nil
	}}
	h.install(t)
	createCheck = func(*Manager, context.Context, int, bool, *StartResult) error {
		cancel()
		return nil
	}
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i}); errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("create: %v", err)
	}
	if g.probes != 0 || g.trims != 0 || r.InstanceMeta(i).Has(diskTrimAtKey) || h.stopped != 1 {
		t.Fatal("canceled create attempted a trim or skipped shutdown")
	}
}

func TestCreateBridgeTrimBudget(t *testing.T) {
	const reserve = createStopTimeout + stopLockWait
	for _, tc := range []struct {
		name     string
		timeout  time.Duration
		cancel   bool
		attempts int
	}{
		{"short deadline", 2 * time.Second, false, 0},
		{"slow request", reserve + 2*time.Second, false, 1},
		{"caller cancels during request", DefaultCreateTimeout, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var createDeadline time.Time
			h := createHooks{start: func(_ *Manager, boot context.Context, _ int, _ StartOptions) (*StartResult, error) {
				createDeadline, _ = boot.Deadline()
				return &StartResult{Launched: true, HostIME: true}, nil
			}}
			h.install(t)
			g := &trimGuest{discard: 1 << 31}
			g.onTrim = func(request context.Context) {
				if tc.cancel {
					cancel()
				}
				select {
				case <-request.Done():
				case <-time.After(5 * time.Second):
					t.Error("slow request did not stop within the trim budget")
				}
				if deadline, ok := request.Deadline(); !ok || deadline.After(createDeadline.Add(-reserve)) {
					t.Error("trim did not reserve time for shutdown and completion")
				}
			}
			m.ADB.Exec = g.exec
			i := 6
			info, err := m.Create(ctx, CreateRequest{Index: &i, Timeout: tc.timeout})
			if tc.cancel {
				if errs.CodeOf(err) != errs.Canceled {
					t.Errorf("cancel: %v", err)
				}
			} else if err != nil || info.Creation != "" || info.Status != StatusOffline {
				t.Errorf("create: %+v %v", info, err)
			}
			if h.stopped != 1 || g.probes != tc.attempts || g.trims != tc.attempts || r.InstanceMeta(i).Has(diskTrimAtKey) {
				t.Fatalf("stops=%d probes=%d trims=%d recorded=%v", h.stopped, g.probes, g.trims, r.InstanceMeta(i).Has(diskTrimAtKey))
			}
		})
	}
}

func TestAutoTrimRetryAfterCreate(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	ctx := t.Context()
	i := 6
	g := &trimGuest{code: 1}
	m.ADB.Exec = g.exec
	// The default create hook returns Launched=false. Passing the final check
	// must not turn an adopted boot into a trim opportunity.
	var h createHooks
	h.install(t)
	if _, err := m.Create(ctx, CreateRequest{Index: &i}); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	trimAt := func() int64 {
		at, _ := r.InstanceMeta(i).Get(diskTrimAtKey).Int()
		return at
	}
	m.autoTrim(canceled, i, setupLaunched)
	m.autoTrim(ctx, i, setupAdopted)
	if g.probes != 0 || g.trims != 0 || trimAt() != 0 {
		t.Fatal("cancellation or adoption triggered a trim")
	}
	m.tryAutoTrim(ctx, i, true)
	if g.probes != 0 {
		t.Fatal("post-install attempt without a creation state")
	}
	m.autoTrim(ctx, i, setupLaunched)
	if g.probes != 1 || g.trims != 0 || trimAt() != 0 {
		t.Fatal("missing discard support consumed an attempt")
	}
	g.discard = 1 << 31
	m.autoTrim(ctx, i, setupOwed)
	at := trimAt()
	m.autoTrim(ctx, i, setupLaunched)
	if g.probes != 2 || g.trims != 1 || at == 0 || trimAt() != at {
		t.Fatalf("failed request: probes=%d trims=%d at=%d", g.probes, g.trims, at)
	}
	// An older manager may already have tried before a failed installation.
	// A due retry on --resume keeps its usual place during boot.
	if err := m.setCreation(i, creationFailed, "failed", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.writeDiskTrimAt(ctx, i, time.Now().Add(-autoTrimInterval).Unix()); err != nil {
		t.Fatal(err)
	}
	h.start = func(m *Manager, ctx context.Context, i int, _ StartOptions) (*StartResult, error) {
		m.autoTrim(ctx, i, setupLaunched)
		if g.trims != 2 {
			t.Fatal("resume delayed a due retry")
		}
		return &StartResult{Launched: true, HostIME: true}, nil
	}
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); err != nil || g.trims != 2 {
		t.Fatalf("resume: trims=%d err=%v", g.trims, err)
	}
}

// The end of an automatic trim is a line of its own, apart from the manual
// trim's CLI text: the elapsed round trip on success, the reason on failure.
func TestAutoTrimLogsOutcome(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		out  string
		want *regexp.Regexp
	}{
		{"success", 0, "", regexp.MustCompile(`^实例 6 开机后自动回收磁盘空间完成：命令往返 \d+\.\d 秒`)},
		{"failure", 1, "boom", regexp.MustCompile(`^实例 6 开机后自动回收磁盘空间失败：24 小时后再试；boom$`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			var msgs []string
			m := New(r, logx.New(func(_ logx.Level, msg string) { msgs = append(msgs, msg) }))
			h := createHooks{}
			h.install(t)
			i := 6
			if _, err := m.Create(t.Context(), CreateRequest{Index: &i}); err != nil {
				t.Fatal(err)
			}
			g := &trimGuest{discard: 1 << 31, code: tc.code, trimOut: tc.out}
			m.ADB.Exec = g.exec
			m.autoTrim(t.Context(), i, setupLaunched)
			var got string
			for _, msg := range msgs {
				if strings.Contains(msg, "自动回收磁盘空间") {
					got = msg
				}
			}
			if !tc.want.MatchString(got) {
				t.Fatalf("trim log %q, want %s (all: %q)", got, tc.want, msgs)
			}
		})
	}
}

// TestCreateResumeStopsLeftover: --resume shuts down (normally) the emulator the failed setup left running, then sets
// the instance up; when that shutdown fails it changes nothing.
func TestCreateResumeStopsLeftover(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	var h createHooks
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	h.install(t)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: true}); errs.CodeOf(err) != errs.NotReady {
		opsSkipIfNotImplemented(t, err)
		t.Fatalf("create: %v", err)
	}
	h.check, h.running, h.order = nil, true, nil
	h.stopErr = errs.New(errs.Timeout, "关机超时")
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); errs.CodeOf(err) != errs.Timeout ||
		!strings.Contains(err.Error(), "modavd stop 6") {
		t.Fatalf("resume with a qemu that does not stop: %v", err)
	}
	if !slices.Equal(h.order, []string{"stop"}) {
		t.Fatalf("calls %v", h.order)
	}
	if info, _ := m.Info(ctx, 6); info == nil || info.Status != StatusCreateFailed {
		t.Fatalf("after a resume that could not stop: %+v", info)
	}
	h.stopErr, h.order = nil, nil
	info, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err != nil || info.Status != StatusOffline || info.Creation != "" {
		t.Fatalf("resume: %+v %v", info, err)
	}
	if !slices.Equal(h.order, []string{"stop", "start", "stop"}) {
		t.Fatalf("calls %v, want the leftover stopped first", h.order)
	}
}

func TestResumePreBootFailureDetails(t *testing.T) {
	for _, phase := range []string{"probe", "shutdown", "canceled shutdown"} {
		t.Run(phase, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := 6
			if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
				t.Fatal(err)
			}
			if err := m.setCreation(i, creationFailed, "old failure", ""); err != nil {
				t.Fatal(err)
			}
			h := &createHooks{running: true}
			h.install(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cause := errors.New("leftover operation failed")
			failure := errs.Wrap(errs.Timeout, cause, "leftover shutdown timed out")
			running := "true"
			if phase == "probe" {
				failure = errs.Wrap(errs.Unsupported, cause, "qemu snapshot unavailable")
				createRunning = func(*Manager, int) (bool, error) { return false, failure }
				running = unknownState
			} else if phase == "shutdown" {
				h.stopErr = failure
			} else {
				failure = errs.Wrap(errs.Canceled, cause, "leftover shutdown canceled")
				createRunning = func(*Manager, int) (bool, error) { cancel(); return true, nil }
				createStop = func(_ *Manager, sctx context.Context, _ int) error {
					if sctx.Err() != context.Canceled {
						t.Fatalf("lost caller cancellation: %v", sctx.Err())
					}
					h.stopped++
					return failure
				}
			}
			// The cleanup did not end this qemu, or the snapshot failed; #105
			// must preserve true / unknown rather than infer offline.
			saved := errorRunning
			t.Cleanup(func() { errorRunning = saved })
			errorRunning = func(*Manager, int) string { return running }
			_, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
			if !errors.Is(err, cause) || errs.CodeOf(err) != failure.Code || m.creationRecorded(i) != creationFailed ||
				!strings.Contains(metaText(m.Root.InstanceMeta(i).Get("creationError")), failure.Message) {
				t.Fatalf("resume failure: %v, meta %v", err, m.Root.InstanceMeta(i))
			}
			if len(h.opts) != 0 || h.stopped != map[string]int{"probe": 0, "shutdown": 1, "canceled shutdown": 1}[phase] {
				t.Fatalf("resume continued after failure: starts %d, stops %d", len(h.opts), h.stopped)
			}
			for key, want := range map[string]string{errs.InstanceExists: "true", errs.InstanceStatus: "create_failed", errs.QemuRunning: running} {
				if got := errs.DetailsOf(err)[key]; got != want {
					t.Errorf("error detail %s = %q, want %q", key, got, want)
				}
			}
		})
	}
}

func TestResumeStopCancellationStillStopsLeftover(t *testing.T) {
	m, _ := opsTestManager(t)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.setCreation(i, creationFailed, "old failure", ""); err != nil {
		t.Fatal(err)
	}
	h := &createHooks{}
	h.install(t)
	createRunning = func(m *Manager, i int) (bool, error) {
		if _, err := New(m.Root, nil).Stop(context.Background(), i, StopOptions{CancelCreate: true}); err != nil {
			t.Fatal(err)
		}
		return true, nil
	}
	createStop = func(_ *Manager, sctx context.Context, _ int) error {
		if sctx.Err() != nil {
			t.Fatalf("leftover shutdown inherited cancellation: %v", sctx.Err())
		}
		h.stopped++
		return nil
	}
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		return m.Start(ctx, i, opt)
	}
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, Resume: true})
	if errs.CodeOf(err) != errs.Canceled || h.stopped != 2 || m.creationRecorded(i) != creationFailed {
		t.Fatalf("canceled resume: %v, stops %d, state %s", err, h.stopped, m.creationRecorded(i))
	}
}

// TestCreateResumeDropsOldProgress: --resume of a killed setup does not show the percentage that setup left on disk
// while it shuts the leftover emulator down: from the moment it holds the lock, status reads creating at 0%.
func TestCreateResumeDropsOldProgress(t *testing.T) {
	m, _ := opsTestManager(t)
	other := New(m.Root, nil)
	ctx := context.Background()
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, filesOnly: true}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	// killed at 63%: "creating" recorded, its progress file and its emulator left behind
	if err := m.Root.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Set("creationState", jsonord.NewString("creating"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m.writeCreateProgress(6, Progress{Step: "boot", Done: 630, Total: progressTotal})
	if got, _ := other.Info(ctx, 6); got == nil || got.Status != StatusCreateFailed {
		t.Fatalf("killed: %+v", got)
	}
	var h createHooks
	var during []*InstanceInfo
	h.running = true
	h.onStop = func(*Manager, int) {
		info, _ := other.Info(ctx, 6)
		during = append(during, info)
	}
	h.install(t)
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true, NoBridge: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.order, []string{"stop", "start", "stop"}) {
		t.Fatalf("calls %v", h.order)
	}
	if left := during[0]; left == nil || left.Status != StatusCreating || left.CreationProgress != 0 {
		t.Fatalf("while the leftover shuts down: %+v", left)
	}
	if fileOrDirExists(m.createProgressPath(6)) {
		t.Fatal("progress file left")
	}
}

// TestStatusCreatingThroughGetprop: a status whose getprop waits while the setup ends (the setup's shutdown is what
// makes it wait) reads creating with the percentage, as at its process snapshot, not a "starting" qemu.
func TestStatusCreatingThroughGetprop(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, filesOnly: true}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	if err := m.setCreation(6, creationCreating, "", ""); err != nil {
		t.Fatal(err)
	}
	l, ok, err := win.TryLock(m.lockPath(6, "create"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	unlocked := false
	t.Cleanup(func() {
		if !unlocked {
			l.Unlock()
		}
	})
	m.writeCreateProgress(6, Progress{Step: "create_stop", Done: 880, Total: progressTotal})
	savedScan, savedBooted := qemuScan, statusBooted
	t.Cleanup(func() { qemuScan, statusBooted = savedScan, savedBooted })
	qemuScan = func([]int) map[int]win.Process { return map[int]win.Process{6: {PID: 4242}} }
	statusBooted = func(m *Manager, _ context.Context, i int) (bool, bool) {
		// the setup is over while the guest shuts down
		m.removeCreateProgress(i)
		if err := m.setCreation(i, "", "", ""); err != nil {
			t.Error(err)
		}
		l.Unlock()
		unlocked = true
		return false, false
	}
	info, err := m.Info(ctx, 6)
	if err != nil || !info.Running || info.Status != StatusCreating || info.Busy != "creating" || info.CreationProgress != 88 {
		t.Fatalf("a setup that ends during the getprop: %+v %v", info, err)
	}
}

// TestCreateSetsUp: create sets the instance up before it returns; meanwhile it is "creating" and every other
// operation on it is refused as busy; afterwards nothing of the creation state is left.
func TestCreateSetsUp(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	var h createHooks
	var during *InstanceInfo
	var refused []error
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		during, _ = m.Info(ctx, i)
		_, e1 := m.Start(ctx, i, StartOptions{})
		_, e2 := m.Update(ctx, i, UpdateRequest{Title: new("x")})
		_, e3 := m.Delete(ctx, i)
		_, e4 := m.Bridge(ctx, i, "verify")
		j := i
		_, e5 := m.Create(ctx, CreateRequest{Index: &j})
		_, e6 := m.Stop(ctx, i, StopOptions{})
		refused = []error{e1, e2, e3, e4, e5, e6}
		return &StartResult{HostIME: true}, nil
	}
	h.install(t)
	var steps []Progress
	i := 6
	info, err := m.Create(ctx, CreateRequest{Index: &i, Progress: func(p Progress) { steps = append(steps, p) }})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if during == nil || during.Status != StatusCreating || during.Busy != "creating" || during.Creation != "creating" {
		t.Fatalf("during the setup: %+v", during)
	}
	for k, e := range refused {
		if errs.CodeOf(e) != errs.Busy {
			t.Errorf("operation %d during the setup: %v", k, e)
		}
	}
	if info.Status != StatusOffline || info.Creation != "" || info.CreationError != "" || h.stopped != 1 {
		t.Fatalf("after: %+v (stopped %d)", info, h.stopped)
	}
	if meta := m.Root.InstanceMeta(6); meta == nil || meta.Get("creationState") != nil || meta.Get("creationError") != nil {
		t.Fatal("creation keys left in mas-avd.json")
	}
	if len(h.opts) != 1 || !h.opts[0].creating || h.opts[0].NoBridge {
		t.Fatalf("setup boot options %+v", h.opts)
	}
	if got := h.opts[0].Timeout; got != 10*time.Minute {
		t.Fatalf("initialization boot timeout = %v, want 10m", got)
	}
	if len(steps) < 3 || steps[0].Step != "create" || steps[len(steps)-1].Step != "done" || steps[len(steps)-1].Done != progressTotal {
		t.Fatalf("progress %+v", steps)
	}
	if _, err := m.Start(ctx, 6, StartOptions{watchQemu: &win.Process{}}); errs.CodeOf(err) == errs.Busy &&
		strings.Contains(err.Error(), "新建") {
		t.Fatal("a created instance is still refused")
	}
}

// TestCreateFailsThenResumes: a failed setup shuts the instance down, leaves create_failed with the reason and the
// log; start / set say not ready, delete may go; --resume (with the bridge setting recorded at create) sets it up.
func TestCreateFailsThenResumes(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	history := jsonord.NewObject()
	history.Obj().Set("keep", jsonord.NewInt(1234))
	if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error {
		o.Set("createStageMs", history)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var h createHooks
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{HostIME: true, LogFile: `D:\r\logs\mas_6-x.log`}, nil
	}
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	h.install(t)
	i := 6
	_, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: true})
	opsSkipIfNotImplemented(t, err)
	if errs.CodeOf(err) != errs.NotReady || !strings.Contains(err.Error(), "新建失败") || !strings.Contains(err.Error(), "--resume 6") {
		t.Fatalf("failed create: %v", err)
	}
	if h.stopped != 1 {
		t.Fatalf("a failed setup did not shut down (%d)", h.stopped)
	}
	info, err := m.Info(ctx, 6)
	if err != nil || info.Status != StatusCreateFailed || info.Creation != "failed" ||
		!strings.Contains(info.CreationError, "宿主输入法") || info.CreationLog != `D:\r\logs\mas_6-x.log` {
		t.Fatalf("after the failure: %+v %v", info, err)
	}
	if _, err := m.Start(ctx, 6, StartOptions{}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("start of a failed instance: %v", err)
	}
	if _, err := m.Update(ctx, 6, UpdateRequest{Title: new("x")}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("set of a failed instance: %v", err)
	}

	h.check = nil
	h.opts = nil
	info2, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err != nil || info2.Status != StatusOffline || info2.Creation != "" {
		t.Fatalf("resume: %+v %v", info2, err)
	}
	if got := m.Root.MetadataLoose().Obj().Get("createStageMs"); string(got.MarshalPython()) != string(history.MarshalPython()) {
		t.Fatalf("--resume changed timing history: %s", got.MarshalPython())
	}
	if len(h.opts) != 1 || !h.opts[0].NoBridge {
		t.Fatalf("resume did not keep --no-bridge: %+v", h.opts)
	}
	if got := h.opts[0].Timeout; got != 10*time.Minute {
		t.Fatalf("resumed initialization boot timeout = %v, want 10m", got)
	}
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("resume of a ready instance: %v", err)
	}
	if _, err := m.Create(ctx, CreateRequest{Resume: true}); errs.CodeOf(err) != errs.Usage {
		t.Fatalf("resume without index: %v", err)
	}
	seven := 7
	if _, err := m.Create(ctx, CreateRequest{Index: &seven, Resume: true}); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("resume of a missing instance: %v", err)
	}
	if _, err := m.Delete(ctx, 6); err != nil {
		t.Fatal(err)
	}
}

func TestCreateKeepsGuestAvailableForInstallerRecovery(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	h := createHooks{
		start: func(m *Manager, _ context.Context, i int, _ StartOptions) (*StartResult, error) {
			if err := m.beginInstallerX(i, ""); err != nil {
				t.Fatal(err)
			}
			return &StartResult{Launched: true}, installerXRecoveryError(i, "true", errInstallerXUnsafe)
		},
	}
	h.install(t)
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i}); errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason ||
		!strings.Contains(err.Error(), "recover-installer") {
		t.Fatalf("create recovery error: %v", err)
	}
	if h.stopped != 0 || m.creationRecorded(i) != creationFailed {
		t.Fatalf("unsafe create did not preserve recovery: stopped=%d state=%s", h.stopped, m.creationRecorded(i))
	}
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); errs.DetailsOf(err)[errs.Reason] != installerXUnsafeReason {
		t.Fatalf("resume recovery error: %v", err)
	}
	if h.stopped != 0 || len(h.opts) != 1 {
		t.Fatalf("resumed while recovery was pending: stopped=%d starts=%d", h.stopped, len(h.opts))
	}
}

// TestCreateFailureLogIsThisAttempts: a create that fails before the emulator is launched (no adb, no system image)
// does not point at a log an earlier boot of the index left; one the attempt wrote is named (ModAVD/ModAVD#174).
func TestCreateFailureLogIsThisAttempts(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	logs := m.Root.LogsDir()
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(logs, "mas_6-20260101-080000.log")
	if err := os.WriteFile(old, []byte("old boot\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	twoDaysAgo := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, twoDaysAgo, twoDaysAgo); err != nil {
		t.Fatal(err)
	}
	var h createHooks
	var fresh string // set: the failed start wrote this log but did not return it
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		if fresh != "" {
			if err := os.WriteFile(fresh, []byte("this boot\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return nil, errs.New(errs.NotReady, "根目录缺 adb")
	}
	h.install(t)
	i := 6
	_, err := m.Create(ctx, CreateRequest{Index: &i, NoBridge: true})
	opsSkipIfNotImplemented(t, err)
	if err == nil || strings.Contains(err.Error(), "日志见") {
		t.Fatalf("pre-launch failure names a log: %v", err)
	}
	if info, _ := m.Info(ctx, 6); info == nil || info.CreationLog != "" {
		t.Fatalf("pre-launch failure recorded a log: %+v", info)
	}

	fresh = filepath.Join(logs, "mas_6-20260110-080000.log")
	_, err = m.Create(ctx, CreateRequest{Index: &i, Resume: true})
	if err == nil || !strings.Contains(err.Error(), "日志见 "+fresh) {
		t.Fatalf("failure after a launch does not name its log: %v", err)
	}
}

// TestCreateKilled: "creating" that nobody works on (the create was killed, its lock went with it) reads as failed and
// can be resumed or deleted.
func TestCreateKilled(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	i := 6
	if _, err := m.Create(ctx, CreateRequest{Index: &i, filesOnly: true}); err != nil {
		opsSkipIfNotImplemented(t, err)
		t.Fatal(err)
	}
	if err := m.Root.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Set("creationState", jsonord.NewString("creating"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	info, err := m.Info(ctx, 6)
	if err != nil || info.Status != StatusCreateFailed || info.CreationError != interruptedCreation {
		t.Fatalf("killed create: %+v %v", info, err)
	}
	if _, err := m.Start(ctx, 6, StartOptions{}); errs.CodeOf(err) != errs.NotReady ||
		!strings.Contains(err.Error(), "新建时初始化失败，不能开机："+interruptedCreation+"。") {
		t.Errorf("start after a killed create: %v", err)
	}
	// while somebody holds the lock it is creating
	l, ok, err := win.TryLock(m.lockPath(6, "create"))
	if err != nil || !ok {
		t.Fatalf("TryLock: %v %v", ok, err)
	}
	info, _ = m.Info(ctx, 6)
	if _, derr := m.Delete(ctx, 6); errs.CodeOf(derr) != errs.Busy {
		t.Errorf("delete while creating: %v", derr)
	}
	l.Unlock()
	if info.Status != StatusCreating {
		t.Fatalf("with the lock held: %+v", info)
	}
	var h createHooks
	h.install(t)
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true}); err != nil {
		t.Fatal(err)
	}
}

// TestCreateTimeout: --timeout bounds the whole setup; on the deadline the instance is shut down (on a context of its
// own) and marked failed with a timeout.
func TestCreateTimeout(t *testing.T) {
	m, _ := opsTestManager(t)
	var h createHooks
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		<-ctx.Done()
		return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
	h.install(t)
	i := 6
	t0 := time.Now()
	_, err := m.Create(context.Background(), CreateRequest{Index: &i, Timeout: 50 * time.Millisecond})
	opsSkipIfNotImplemented(t, err)
	if errs.CodeOf(err) != errs.Timeout || time.Since(t0) > 5*time.Second || h.stopped != 1 {
		t.Fatalf("timeout: %v after %v, stopped %d", err, time.Since(t0), h.stopped)
	}
	if info, _ := m.Info(context.Background(), 6); info == nil || info.Status != StatusCreateFailed {
		t.Fatalf("after the timeout: %+v", info)
	}

	// Ctrl+C: canceled, shut down all the same
	h.stopped = 0
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Create(cctx, CreateRequest{Index: &i, Resume: true}); errs.CodeOf(err) != errs.Canceled || h.stopped != 1 ||
		errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled: %v, stopped %d", err, h.stopped)
	}
}

// A bridge restart can embed Start's "emulator left running" advice in its error.
// The creation's cleanup changes that fact, so its final error must describe the
// state after cleanup, while retaining the original cause for diagnostics.
func TestCreateCanceledReportsFinalShutdown(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		t.Run(fmt.Sprint(stopped), func(t *testing.T) {
			m, _ := opsTestManager(t)
			startErr := errs.New(errs.Canceled, "装执行桥时关机再开机失败: 已取消。模拟器没有关：稍后再启动")
			h := &createHooks{running: true}
			h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
				return nil, startErr
			}
			if !stopped {
				h.stopErr = errs.New(errs.Timeout, "关机超时")
			}
			h.install(t)
			i := 6
			_, err := m.Create(context.Background(), CreateRequest{Index: &i})
			if errs.CodeOf(err) != errs.Canceled || !errors.Is(err, startErr) || h.stopped != 1 {
				t.Fatalf("create: %v; shutdown calls %d", err, h.stopped)
			}
			if got := m.Root.MetadataLoose().Obj().Get("createStageMs"); got != nil {
				t.Fatalf("canceled create wrote timing history: %s", got.MarshalPython())
			}
			info, ierr := m.Info(context.Background(), i)
			if ierr != nil || info.Status != StatusCreateFailed || info.Creation != creationFailed {
				t.Fatalf("persisted state: %+v %v", info, ierr)
			}
			if stopped {
				if strings.Contains(info.CreationError, "模拟器没有关") || !strings.Contains(info.CreationError, "已关机") ||
					!strings.Contains(errs.As(err).Message, "已关机") {
					t.Fatalf("stale startup state after successful cleanup: %q; %v", info.CreationError, err)
				}
			} else if strings.Contains(info.CreationError, "已关机") || !strings.Contains(info.CreationError, "关机未确认") {
				t.Fatalf("must not claim a failed cleanup stopped Android: %q", info.CreationError)
			}
		})
	}
}

// A cancel whose cleanup cannot confirm the shutdown keeps the cancellation code,
// but must say the shutdown is unconfirmed and ask to confirm it first: the
// background emulator may still be running, so resuming or deleting comes later.
func TestCreateCanceledCleanupTimeoutReportsUnconfirmedShutdown(t *testing.T) {
	m, _ := opsTestManager(t)
	cancelErr := errs.New(errs.Canceled, "已取消")
	stopErr := errs.Newf(errs.Timeout, "实例 %d 的启动器（pid %d）还在运行，但 qemu 一直没登记，关机状态不确定", 6, 1234).
		WithAdvice("稍后用 modavd stop 6 确认")
	h := &createHooks{running: true, stopErr: stopErr}
	h.start = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return nil, cancelErr
	}
	h.install(t)
	i := 6
	_, err := m.Create(context.Background(), CreateRequest{Index: &i})
	if errs.CodeOf(err) != errs.Canceled || !errors.Is(err, cancelErr) || h.stopped != 1 {
		t.Fatalf("create: %v; shutdown calls %d", err, h.stopped)
	}
	e := errs.As(err)
	if !strings.Contains(e.Message, "关机未确认") || !strings.Contains(e.Message, "关机状态不确定") {
		t.Errorf("message must keep the unconfirmed shutdown: %q", e.Message)
	}
	if !strings.Contains(e.Advice, "modavd stop") || strings.Contains(e.Advice, "--resume") {
		t.Errorf("advice must ask to confirm the shutdown first: %q", e.Advice)
	}
	info, ierr := m.Info(context.Background(), i)
	if ierr != nil || info.Status != StatusCreateFailed || !strings.Contains(info.CreationError, "关机未确认") {
		t.Fatalf("persisted state: %+v %v", info, ierr)
	}
}

// oneBoot is what Start reports for one boot of the setup: the boot wait (polled by the clock), then the steps after
// it, the guest library fixes first. firstBoot adds the first-boot setup; a later boot mounts the fixes during the
// boot wait already (earlyGuestFixes), and the step after it only finds them mounted.
func oneBoot(firstBoot bool) []Progress {
	evs := []Progress{{Step: "launch", Done: progressLaunch}, {Step: "boot", Done: 150}}
	if !firstBoot {
		evs = append(evs, Progress{Step: "vulkan_fix", Done: 151})
	}
	evs = append(evs, Progress{Step: "boot", Done: 200}, Progress{Step: "boot", Done: progressBooted},
		Progress{Step: "vulkan_fix", Done: progressVulkanFix}, Progress{Step: "tune", Done: progressTune},
		Progress{Step: "ime", Done: progressIme})
	if firstBoot {
		evs = append(evs, Progress{Step: "first_boot", Done: progressFirstBoot})
	}
	return append(evs, Progress{Step: "done", Message: "实例 6 已就绪（共 45.7 秒）", Done: progressTotal})
}

// runCreateProgress feeds a setup's events into a createProgress with plan and returns what it sent. bridgeRounds
// rounds with a cold boot follow the first boot; check adds the bridge round that only finds it installed.
func runCreateProgress(plan []createStage, bridgeRounds int, check bool, bootLog func() string) []Progress {
	var got []Progress
	p := &createProgress{i: 6, plan: plan, bootLog: bootLog, fn: func(e Progress) { got = append(got, e) }}
	p.stage("create", "开始")
	for _, ev := range oneBoot(true) {
		p.boot(ev)
	}
	for range bridgeRounds {
		p.boot(Progress{Step: "bridge", Total: progressTotal})
		for _, ev := range oneBoot(false) {
			p.boot(ev)
		}
	}
	if check {
		p.boot(Progress{Step: "bridge", Total: progressTotal})
	}
	p.stage("create_stop", "关机")
	p.stage("done", "完成")
	return got
}

// checkBar: Done never goes back, stays below 100 % until the last event, which is done at 100 %; the setup's own
// boots never say ready.
func checkBar(t *testing.T, got []Progress) {
	t.Helper()
	last := -1
	for k, e := range got {
		if e.Done < last || e.Total != progressTotal {
			t.Fatalf("event %d went back or has the wrong total: %+v", k, got)
		}
		if k < len(got)-1 && (e.Done >= progressTotal-9 || e.Step == "done") {
			t.Fatalf("event %d at %d before the end: %+v", k, e.Done, e)
		}
		if strings.Contains(e.Message, "已就绪") {
			t.Fatalf("event %d says ready while creating: %+v", k, e)
		}
		last = e.Done
	}
	if end := got[len(got)-1]; end.Done != progressTotal || end.Step != "done" || end.Percent() != 100 {
		t.Fatalf("end %+v", end)
	}
}

// doneAt is the Done of the first event of step.
func doneAt(t *testing.T, got []Progress, step string) int {
	t.Helper()
	for _, e := range got {
		if e.Step == step {
			return e.Done
		}
	}
	t.Fatalf("no %s in %+v", step, got)
	return 0
}

// TestCreateProgress: the bar counts the steps done, weighted by what they take; the boot wait does not move it by
// the clock.
func TestCreateProgress(t *testing.T) {
	got := runCreateProgress(createPlan(stageBoot, true, false, false), 0, false, nil)
	checkBar(t, got)
	// the shares follow the stage weights: the boot is about half of a create without the bridge
	total := stagePrepare + stageBoot + stageTune + stageIme + stageFirstBoot + stageVulkanFix + stageShutdown
	for _, c := range []struct {
		step string
		want float64 // seconds done when it starts
	}{
		{"launch", stagePrepare},
		{"vulkan_fix", stagePrepare + stageBoot},
		{"tune", stagePrepare + stageBoot + stageVulkanFix},
		{"first_boot", stagePrepare + stageBoot + stageVulkanFix + stageTune + stageIme},
		{"create_stop", total - stageShutdown},
	} {
		if d, want := doneAt(t, got, c.step), int(float64(progressTotal)*c.want/total); d != want {
			t.Errorf("%s starts at %d, want %d", c.step, d, want)
		}
	}
	// the boot wait events (Start counts them by the clock) leave the bar where the launch put it
	for _, e := range got {
		if e.Step == "boot" && e.Done != doneAt(t, got, "launch") {
			t.Errorf("the clock moved the bar: %+v", e)
		}
	}
	if d := doneAt(t, got, "setup"); d != doneAt(t, got, "create_stop") {
		t.Errorf("the end of the boot (%d) is not where the shutdown starts (%d)", d, doneAt(t, got, "create_stop"))
	}
}

// TestCreateProgressBridge: the bridge rounds of a new instance (two with a cold boot, then the check) are part of
// the bar; an unplanned round leaves it where it is; planned ones that do not happen are passed over.
func TestCreateProgressBridge(t *testing.T) {
	planned := runCreateProgress(createPlan(stageBoot, true, true, false), 2, true, nil)
	checkBar(t, planned)
	if d := doneAt(t, planned, "bridge"); d < 250 || d > 450 {
		t.Errorf("the bridge starts at %d", d)
	}
	// each cold boot moves the bar like the first boot
	var cold, rounds []int
	for _, e := range planned[slices.IndexFunc(planned, func(e Progress) bool { return e.Step == "bridge" }):] {
		switch e.Step {
		case "launch", "tune":
			cold = append(cold, e.Done)
		case "bridge":
			rounds = append(rounds, e.Done)
		}
	}
	increasing := len(cold) == 4
	for k := 1; k < len(cold); k++ {
		increasing = increasing && cold[k] > cold[k-1]
	}
	if !increasing {
		t.Errorf("the cold boots of the bridge rounds: %v", cold)
	}
	// the check is a stage of its own, just before the shutdown
	if stop := doneAt(t, planned, "create_stop"); len(rounds) != 3 || rounds[2] >= stop || stop-rounds[2] > 10 {
		t.Errorf("bridge rounds start at %v, the shutdown at %d", rounds, doneAt(t, planned, "create_stop"))
	}
	checkBar(t, runCreateProgress(createPlan(stageBoot, true, false, false), 2, false, nil)) // two rounds, none planned
	checkBar(t, runCreateProgress(createPlan(stageBoot, true, true, false), 3, true, nil))   // one more than planned
	checkBar(t, runCreateProgress(createPlan(stageBoot, true, true, false), 1, true, nil))   // the first remount was done before
	skipped := runCreateProgress(createPlan(stageBoot, true, true, false), 0, false, nil)
	checkBar(t, skipped)
	if d := doneAt(t, skipped, "create_stop"); d < 900 {
		t.Errorf("the shutdown after bridge rounds that never came starts at %d", d)
	}
	// a resume of an instance that is initialized plans no first-boot setup
	if plan := createPlan(stageBoot, false, false, false); slices.ContainsFunc(plan, func(s createStage) bool { return s.step == "first_boot" }) {
		t.Errorf("plan %+v", plan)
	}
}

// TestCreatePlanOfSetup: the setup plans the boot of a new instance as its first boot, the boot of a resume as a
// later one, and the first-boot setup only while the instance is not initialized. A setup that fails leaves the bar
// where it got to for its shutdown.
func TestCreatePlanOfSetup(t *testing.T) {
	m, _ := opsTestManager(t)
	ctx := context.Background()
	var h createHooks
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		for _, ev := range oneBoot(true) {
			opt.Progress(ev)
		}
		return &StartResult{HostIME: true}, nil
	}
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	h.install(t)
	// where the boot ends (the tuning starts), per mille
	tuneAt := func(req CreateRequest) int {
		var sent []Progress
		req.Progress = func(p Progress) { sent = append(sent, p) }
		if _, err := m.Create(ctx, req); errs.CodeOf(err) != errs.NotReady {
			opsSkipIfNotImplemented(t, err)
			t.Fatalf("create %+v: %v", req, err)
		}
		if stop := doneAt(t, sent, "create_stop"); stop != doneAt(t, sent, "setup") {
			t.Errorf("the shutdown of a failed setup moved the bar to %d", stop)
		}
		return doneAt(t, sent, "tune")
	}
	// the fixes after the boot: mounted there on a first boot, only checked after a later one
	want := func(boot, firstBoot float64) int {
		fix := stageFixCheck
		if firstBoot > 0 {
			fix = stageVulkanFix
		}
		total := stagePrepare + boot + fix + stageTune + stageIme + firstBoot + stageShutdown
		return int(float64(progressTotal) * (stagePrepare + boot + fix) / total)
	}
	i := 6
	if d, w := tuneAt(CreateRequest{Index: &i, NoBridge: true}), want(stageBoot, stageFirstBoot); d != w {
		t.Errorf("create: the boot ends at %d, want %d", d, w)
	}
	if err := m.Root.EditInstanceMeta(6, func(meta *jsonord.Obj) error {
		meta.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if d, w := tuneAt(CreateRequest{Index: &i, Resume: true}), want(stageColdBoot, 0); d != w {
		t.Errorf("resume of an initialized instance: the boot ends at %d, want %d", d, w)
	}
	// a boot that fails in its wait (canceled from the manager: a normal shutdown)
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		opt.Progress(Progress{Step: "launch", Done: progressLaunch})
		return nil, errs.New(errs.LaunchFailed, "emulator.exe 退出码 1")
	}
	var sent []Progress
	if _, err := m.Create(ctx, CreateRequest{Index: &i, Resume: true, Progress: func(p Progress) { sent = append(sent, p) }}); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("resume with a failing boot: %v", err)
	}
	if stop, launch := doneAt(t, sent, "create_stop"), doneAt(t, sent, "launch"); stop != launch {
		t.Errorf("the shutdown after a boot that failed moved the bar from %d to %d", launch, stop)
	}
}

// TestCreateProgressBootLog: within the boot wait the emulator's log moves the bar, milestone by milestone, and
// only there.
func TestCreateProgressBootLog(t *testing.T) {
	log := filepath.Join(testutil.TempDir(t), "mas_6.log")
	write := func(s string) {
		if err := os.WriteFile(log, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("INFO | Android emulator version 37.2.10.0\n")
	var got []Progress
	p := &createProgress{i: 6, plan: createPlan(stageBoot, true, false, false), bootLog: func() string { return log },
		fn: func(e Progress) { got = append(got, e) }}
	p.stage("create", "开始")
	p.boot(Progress{Step: "launch", Done: progressLaunch})
	launched := got[len(got)-1].Done
	wait := func() int {
		p.boot(Progress{Step: "boot", Done: 150})
		return got[len(got)-1].Done
	}
	if d := wait(); d != launched {
		t.Fatalf("no milestone yet, the bar moved to %d", d)
	}
	write("Windows Hypervisor Platform accelerator is operational\nINFO | Advertising in: x\n")
	mid := wait()
	if mid <= launched {
		t.Fatalf("console up: %d", mid)
	}
	write("x is operational\nAdvertising in: x\nqemu-system-x86_64-headless.exe: info: qemu_win32_discard_memory: using DiscardVirtualMemory\n")
	guest := wait()
	if guest <= mid {
		t.Fatalf("guest kernel up: %d (console %d)", guest, mid)
	}
	write("x is operational\nAdvertising in: x\nqemu_win32_discard_memory\n" +
		"INFO | ColorBuffer 4 (1280x720 VK_FORMAT_R8G8B8A8_UNORM): driver prefers a dedicated allocation, using one\n" +
		"INFO | Boot completed in 19637 ms\n")
	late := wait()
	total := stagePrepare + stageBoot + stageTune + stageIme + stageFirstBoot + stageVulkanFix + stageShutdown
	booted := int(float64(progressTotal) * (stagePrepare + stageBoot) / total)
	if late <= guest || late >= booted {
		t.Fatalf("boot completed in the log: %d (guest %d, booted %d)", late, guest, booted)
	}
	// a log that cannot be read for a moment takes nothing back
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if d := wait(); d != late {
		t.Fatalf("unreadable log: %d, was %d", d, late)
	}
	write("x is operational\nAdvertising in: x\nINFO | Initialized handle: videmulator20060\nINFO | Boot completed in 19637 ms\n")
	// the log is only read in the boot wait: the guest library fixes start their own stage
	p.boot(Progress{Step: "vulkan_fix", Done: progressVulkanFix})
	p.boot(Progress{Step: "boot", Done: 150})
	if d := got[len(got)-1].Done; d != booted {
		t.Fatalf("after the boot: %d, want %d", d, booted)
	}
	if bootLogShare(filepath.Join(testutil.TempDir(t), "missing.log")) != 0 || bootLogShare("") != 0 {
		t.Fatal("a missing log has milestones")
	}
}

// TestCreateBootHasNoBridgeTask (ModAVD/ModAVD#327 review P2): a create's boot that wants the bridge, through the real
// Start (fake adb, fake qemu, temporary root), is no bridge startup task: create has its own plan, which goes by each
// boot's own steps. The end of the boot's setup moves the plan on to the bridge at once; nothing holds it back to jump
// later, and the bar never goes back.
func TestCreateBootHasNoBridgeTask(t *testing.T) {
	s := newStartRun(t)
	setCap(t, time.Hour)
	s.owedMarker()
	var sent []Progress
	prog := &createProgress{i: s.i, plan: createPlan(stageColdBoot, false, true, false), fn: func(p Progress) {
		sent = append(sent, p)
		if _, err := os.Stat(s.m.bridgeBootPath(s.i)); err == nil || s.m.lockHeld(s.i, bridgeTaskLock) {
			t.Errorf("a bridge task during the create's boot (at %s)", p.Step)
		}
	}}
	if _, err := s.m.Start(context.Background(), s.i, StartOptions{creating: true, Timeout: time.Minute,
		Progress: prog.boot}); err != nil {
		t.Fatal(err)
	}
	steps := make([]string, len(sent))
	for k, p := range sent {
		steps[k] = p.Step
		if k > 0 && p.Done < sent[k-1].Done {
			t.Errorf("the bar went back at %d: %+v", k, sent)
		}
	}
	tune := slices.Index(steps, "tune")
	if tune < 0 || steps[len(steps)-1] != "setup" || slices.Contains(steps[tune:], "boot") {
		t.Errorf("steps %v: want the boot's own steps, its setup ending them", steps)
	}
	if prog.pos >= len(prog.plan) || prog.plan[prog.pos].step != "bridge" || prog.pos != prog.next("bridge") {
		t.Errorf("the plan stays at %d of %v, want the bridge's first stage", prog.pos, prog.plan)
	}
}

// TestCreateProgressOnDisk: while the setup runs, status / list of another process (another Manager on the root)
// read its percentage; afterwards the file is gone and the field is 0.
func TestCreateProgressOnDisk(t *testing.T) {
	m, _ := opsTestManager(t)
	other := New(m.Root, nil)
	var logs strings.Builder
	m.Log = logx.New(logx.TextSink(&logs, logx.Info))
	var h createHooks
	var during *InstanceInfo
	var sent []Progress
	logFile := filepath.Join(t.TempDir(), "create-setup.log")
	const booted = "实例 6 安卓已开机（12.3 秒）"
	h.start = func(m *Manager, ctx context.Context, i int, opt StartOptions) (*StartResult, error) {
		for _, ev := range oneBoot(true) {
			if ev.Step == "launch" {
				ev.Message = "pid 34348"
			}
			if ev.Step == "boot" && ev.Done == progressBooted {
				// The real Start emitter nudges repeated values upward.
				// Drive a heartbeat to 610 and past it before actual completion.
				start := &progressor{fn: opt.Progress}
				start.emit("boot", "extra heartbeat sentinel", progressBooted-1)
				start.emit("boot", "extra heartbeat sentinel", progressBooted-1)
				start.emit("boot", "extra heartbeat sentinel", progressBooted-1)
				start.emitBootComplete(booted)
			} else {
				opt.Progress(ev)
			}
		}
		during, _ = other.Info(ctx, i)
		return &StartResult{HostIME: true, LogFile: logFile}, nil
	}
	h.install(t)
	i := 6
	info, err := m.Create(context.Background(), CreateRequest{Index: &i, NoBridge: true, LogToInstance: true,
		Progress: func(p Progress) { sent = append(sent, p) }})
	opsSkipIfNotImplemented(t, err)
	if err != nil {
		t.Fatal(err)
	}
	checkBar(t, sent)
	if during == nil || during.Status != StatusCreating || during.CreationProgress < 50 || during.CreationProgress > 95 {
		t.Fatalf("seen from another process during the setup: %+v", during)
	}
	if during.CreateETA.TotalMS != 63500 || during.CreateETA.EndMS == 0 || info.CreateETA != (CreateETA{}) {
		t.Fatalf("clock during/after: %+v %+v", during.CreateETA, info.CreateETA)
	}
	for _, part := range []string{"create instance 6 [launch] pid 34348", "create instance 6 [boot] elapsed=", "create instance 6 [create_stop] elapsed="} {
		if !strings.Contains(logs.String(), part) {
			t.Errorf("missing %q in %s", part, logs.String())
		}
	}
	trace, err := os.ReadFile(logFile)
	if err != nil || strings.Count(string(trace), booted) != 1 || strings.Contains(string(trace), "extra heartbeat sentinel") {
		t.Fatalf("setup trace: %v %q", err, trace)
	}
	if strings.Count(logs.String(), booted) != 1 ||
		!slices.ContainsFunc(sent, func(p Progress) bool { return p.Message == booted && p.BootComplete }) {
		t.Fatalf("missing boot completion: %s", logs.String())
	}
	if strings.Contains(logs.String(), "extra heartbeat sentinel") {
		t.Fatalf("repeat boot polls reached the info logs: %s", logs.String())
	}
	if !slices.ContainsFunc(sent, func(p Progress) bool { return p.Message == "extra heartbeat sentinel" }) {
		t.Fatal("a boot poll no longer reaches progress consumers")
	}
	history := func() string { return string(m.Root.MetadataLoose().Obj().Get("createStageMs").MarshalPython()) }
	saved := history()
	if !strings.Contains(saved, "launch.1") {
		t.Fatalf("missing launch: %s", saved)
	}
	if info.CreationProgress != 0 || fileOrDirExists(m.createProgressPath(6)) {
		t.Fatalf("after: %d, file left: %v", info.CreationProgress, fileOrDirExists(m.createProgressPath(6)))
	}
	// a failed setup removes it too
	h.check = errs.New(errs.NotReady, "没做完：宿主输入法")
	j := 7
	if _, err := m.Create(context.Background(), CreateRequest{Index: &j, NoBridge: true}); err == nil {
		t.Fatal("create did not fail")
	}
	if history() != saved {
		t.Fatal("failed create changed history")
	}
	if fileOrDirExists(m.createProgressPath(7)) {
		t.Fatal("progress file left after a failure")
	}
	if got, _ := m.Info(context.Background(), 7); got == nil || got.Status != StatusCreateFailed || got.CreationProgress != 0 {
		t.Fatalf("failed: %+v", got)
	}
}

// TestStopAndWaitLateRegistration: a launched emulator whose qemu has not registered yet is not "already shut
// down". stopAndWait waits for the registration or for the launcher to exit; when neither is confirmed it reports
// an unknown shutdown state. This test process stands in for the launcher.
func TestStopAndWaitLateRegistration(t *testing.T) {
	savedWait, savedRunning := createLaunchGoneWait, createRunning
	createLaunchGoneWait = 100 * time.Millisecond
	t.Cleanup(func() { createLaunchGoneWait, createRunning = savedWait, savedRunning })

	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Skip("cannot find this process")
	}
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.writeSetupMarker(6, setupMarker{EmulatorPID: me.PID, EmulatorCreated: me.Created}); err != nil {
		t.Fatal(err)
	}

	// The launcher is alive (this test process) and qemu never registers: unknown, not "shut down".
	createRunning = func(*Manager, int) (bool, error) { return false, nil }
	if err := m.stopAndWait(context.Background(), 6); err == nil || !strings.Contains(err.Error(), "关机状态不确定") {
		t.Fatalf("err = %v, want an unknown shutdown state", err)
	}

	// qemu registers while waiting: the wait says so.
	runs := 0
	createRunning = func(*Manager, int) (bool, error) {
		runs++
		return runs > 1, nil
	}
	if registered, err := m.waitLaunchRegistration(context.Background(), 6); err != nil || !registered {
		t.Fatalf("registered=%v err=%v", registered, err)
	}

	// The launcher is gone: nothing to wait for.
	if err := m.writeSetupMarker(6, setupMarker{EmulatorPID: 0xFFFFFFF0, EmulatorCreated: 1}); err != nil {
		t.Fatal(err)
	}
	createRunning = func(*Manager, int) (bool, error) { return false, nil }
	if err := m.stopAndWait(context.Background(), 6); err != nil {
		t.Fatalf("launcher gone: %v", err)
	}
}

func TestCreateTimingRejectsInvalidHistoricalStage(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
	}{
		{`{"classic":{"launch.1":1200001}}`, 1750},
		{`{"classic":{"launch.1":1200000}}`, 1200000},
		{`{"classic":{"launch.1":0}}`, 1750},
		{`{"classic":{"launch.1":-1}}`, 1750},
		{`{"classic":{"launch.1":"3000"}}`, 1750},
		{`{"classic":{"launch.2":3000}}`, 1750},
		{`{"classic":99}`, 1750},
		{`99`, 1750},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			m, _ := opsTestManager(t)
			prior, err := jsonord.Parse([]byte(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error {
				o.Set("createStageMs", prior)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			now := time.Unix(1, 0)
			got := m.createTiming(engine.Classic, []createStage{{"launch", 1.75}}, now)
			if got.eta.TotalMS != tc.want || got.eta.EndMS != now.UnixMilli()+tc.want {
				t.Fatalf("got %+v, want %d ms", got.eta, tc.want)
			}
		})
	}
}
