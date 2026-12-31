//go:build windows

package ui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

func listHas(i int, st emu.Status) func(emu.ListResult) bool {
	return func(l emu.ListResult) bool {
		for _, in := range l.Instances {
			if in.Index == i {
				return in.Status == st
			}
		}
		return false
	}
}

// startResultJob is a Job with its result decoded as StartResult.
type startResultJob struct {
	jobView
	Result *emu.StartResult `json:"result"`
}

func TestStartJobWithEvents(t *testing.T) {
	h := newHarness(t, nil)
	gate := make(chan struct{})
	h.f.startGate = gate

	es := h.events()
	waitFor(es, "instances", listHas(3, emu.StatusOffline))

	var j jobView
	expect(t, h.do("POST", "/api/instances/3/start", `{}`), http.StatusAccepted, &j)
	if j.ID == "" || j.Kind != kindStart || j.Index != 3 || j.State != stateRunning || j.CreatedAt == "" ||
		j.FinishedAt != "" || j.Result != nil || j.Error != nil || j.Warnings == nil {
		t.Fatalf("new job %+v", j)
	}
	if _, err := time.Parse(time.RFC3339, j.CreatedAt); err != nil {
		t.Fatalf("created_at %q: %v", j.CreatedAt, err)
	}

	// emu's progress and warnings reach the job, its messages the log events, and the step a fresh list (in the
	// order the fake emits them: progress, then the warning as a log line, then the job carrying it)
	waitFor(es, "job", func(v jobView) bool {
		return v.ID == j.ID && v.Progress != nil && v.Progress.Step == "launch" && v.Progress.Done == 50 &&
			v.Progress.Total == 1000
	})
	waitFor(es, "log", func(l logEvent) bool {
		return l.JobID == j.ID && l.Level == "warn" && l.Msg == "测试警告 3" && l.Time != ""
	})
	waitFor(es, "job", func(v jobView) bool { return v.ID == j.ID && slices.Contains(v.Warnings, "测试警告 3") })
	waitFor(es, "instances", listHas(3, emu.StatusStarting))

	close(gate)
	done := waitFor(es, "job", func(v startResultJob) bool { return v.ID == j.ID && v.State == stateDone })
	if done.Result == nil || done.Result.Instance.Status != emu.StatusOnline || !done.Result.Launched ||
		done.Error != nil || done.FinishedAt == "" || done.Progress == nil || done.Progress.Step != "boot" {
		t.Fatalf("finished job %+v (result %+v)", done.jobView, done.Result)
	}
	waitFor(es, "instances", listHas(3, emu.StatusOnline))

	var got startResultJob
	expect(t, h.do("GET", "/api/jobs/"+j.ID, nil), http.StatusOK, &got)
	if got.State != stateDone || got.Result == nil || got.Result.Instance.Index != 3 {
		t.Fatalf("GET job %+v", got)
	}
	var all struct {
		Jobs []jobView `json:"jobs"`
	}
	expect(t, h.do("GET", "/api/jobs", nil), http.StatusOK, &all)
	if len(all.Jobs) != 1 || all.Jobs[0].ID != j.ID {
		t.Fatalf("jobs %+v", all.Jobs)
	}
	h.f.mu.Lock()
	window := h.f.starts[0].Window
	h.f.mu.Unlock()
	if !window {
		t.Fatal("window option not passed to Start")
	}
	expectError(t, h.do("GET", "/api/jobs/j999", nil), 404, errs.NotFound)
}

func TestPingAndPollOnlyWithClients(t *testing.T) {
	h := newHarness(t, nil)
	h.s.pingEvery = 50 * time.Millisecond

	time.Sleep(200 * time.Millisecond) // four poll periods without a client
	if n := h.f.listCalls.Load(); n != 0 {
		t.Fatalf("listed %d times without any event stream", n)
	}
	es := h.events()
	waitFor[emu.ListResult](es, "instances", nil)
	waitFor[struct{}](es, "ping", nil)
	waitFor[emu.ListResult](es, "instances", nil) // and again on the poll interval
	es.close()
	time.Sleep(150 * time.Millisecond) // let the server notice the disconnect
	before := h.f.listCalls.Load()
	time.Sleep(250 * time.Millisecond)
	if after := h.f.listCalls.Load(); after != before {
		t.Fatalf("still polling after the last stream left: %d -> %d", before, after)
	}
}

func TestBusyAndStopWhileStart(t *testing.T) {
	h := newHarness(t, nil)
	gate := make(chan struct{})
	h.f.startGate = gate

	var start jobView
	expect(t, h.do("POST", "/api/instances/3/start", nil), http.StatusAccepted, &start)

	e := expectError(t, h.do("POST", "/api/instances/3/start", "{}"), http.StatusConflict, errs.Busy)
	t.Logf("busy message: %s", e.Message)
	expectError(t, h.do("POST", "/api/instances/3/install", nil, withHeader("Content-Type", "multipart/form-data; boundary=x")),
		http.StatusConflict, errs.Busy)
	expectError(t, h.do("DELETE", "/api/instances/3?confirm=1", nil), http.StatusConflict, errs.Busy)
	// another instance is not affected
	expect(t, h.do("POST", "/api/instances/4/start", nil), http.StatusAccepted, nil)

	// the exception: a stop while booting; the start job is cancelled (only its waiting stops) and the stop runs
	stopGate := make(chan struct{})
	h.f.mu.Lock()
	h.f.stopGate = stopGate
	h.f.mu.Unlock()
	var stop jobView
	expect(t, h.do("POST", "/api/instances/3/stop", `{"force":true}`), http.StatusAccepted, &stop)
	canceled := h.waitJob(start.ID, stateIs(stateCanceled))
	if canceled.Error == nil || canceled.Error.Code != errs.Canceled || canceled.FinishedAt == "" ||
		canceled.Error.Message != "开机被关机打断" || canceled.Error.Details[errs.Reason] != "stopped" || canceled.Error.Advice != "" {
		t.Fatalf("cancelled start %+v", canceled)
	}
	// while the stop runs, nothing else starts on that instance, a second stop included
	expectError(t, h.do("POST", "/api/instances/3/stop", nil), http.StatusConflict, errs.Busy)
	expectError(t, h.do("POST", "/api/instances/3/start", nil), http.StatusConflict, errs.Busy)
	close(stopGate)
	stopped := h.waitJob(stop.ID, stateIs(stateDone))
	if stopped.Progress == nil || stopped.Progress.Step != "done" {
		t.Fatalf("stop job %+v", stopped)
	}
	h.f.mu.Lock()
	force := h.f.stops[0].Force
	h.f.mu.Unlock()
	if !force {
		t.Fatal("force option not passed to Stop")
	}
	close(gate)
}

func TestCancelJob(t *testing.T) {
	h := newHarness(t, nil)
	h.f.startGate = make(chan struct{})
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/start", nil), http.StatusAccepted, &j)
	var c jobView
	expect(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", nil), http.StatusOK, &c)
	if c.ID != j.ID {
		t.Fatalf("cancel answered %+v", c)
	}
	got := h.waitJob(j.ID, stateIs(stateCanceled))
	if got.Error == nil || got.Error.Code != errs.Canceled || got.Error.Details[errs.Reason] == "stopped" || got.Result != nil {
		t.Fatalf("cancelled job %+v", got)
	}
	// cancelling a finished job changes nothing
	expect(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", nil), http.StatusOK, &c)
	if c.State != stateCanceled {
		t.Fatalf("second cancel %+v", c)
	}
	expectError(t, h.do("POST", "/api/jobs/j77/cancel", nil), 404, errs.NotFound)
	expectError(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", nil, withHeader("Origin", "http://evil.example")),
		http.StatusForbidden, "forbidden")
}

func TestCompactJobLateCancel(t *testing.T) {
	h := newHarness(t, nil)
	finish := func(result any, failure error) jobView {
		t.Helper()
		j, err := h.s.startJob(kindDiskCompact, 3, func(ctx context.Context, _ *job, _ backend) (any, error) {
			<-ctx.Done()
			return result, failure
		})
		if err != nil {
			t.Fatal(err)
		}
		expect(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", nil), http.StatusOK, nil)
		return h.waitJob(j.ID, func(v jobView) bool { return v.State != stateRunning })
	}
	if v := finish(&emu.DiskCompactResult{Index: 3}, nil); v.State != stateDone || v.Result == nil || v.Error != nil {
		t.Fatalf("completed replacement: %+v", v)
	}
	if v := finish(nil, errs.New(errs.Busy, "blocked")); v.State != stateCanceled {
		t.Fatalf("canceled replacement: %+v", v)
	}
	changed := errs.WithDetail(errs.New(errs.Busy, "disk changed").WithAdvice("check both images"), errs.Reason, "compact_image_changed")
	v := finish(nil, changed)
	if v.State != stateFailed || v.Error == nil || v.Error.Code != errs.Busy || v.Error.Message != changed.Message ||
		v.Error.Advice != changed.Advice || v.Error.Details[errs.Reason] != "compact_image_changed" {
		t.Fatalf("disk recovery: state=%s error=%+v", v.State, v.Error)
	}
}

func TestStopCancelCreateOption(t *testing.T) {
	for _, body := range []string{`{}`, `{"force":true}`, `{"cancel_create":true}`} {
		t.Run(body, func(t *testing.T) {
			h := newHarness(t, nil)
			var j jobView
			expect(t, h.do("POST", "/api/instances/3/stop", body), http.StatusAccepted, &j)
			h.waitJob(j.ID, stateIs(stateDone))
			h.f.mu.Lock()
			opt := h.f.stops[0]
			h.f.mu.Unlock()
			if opt.CancelCreate != (body == `{"cancel_create":true}`) || opt.Force != (body == `{"force":true}`) {
				t.Fatalf("stop options %+v", opt)
			}
		})
	}
}

// 关机 of the page (grace): the job waits first; canceled in that time nothing is shut down, otherwise it goes on.
func TestStopGrace(t *testing.T) {
	old := stopGrace
	t.Cleanup(func() { stopGrace = old })
	h := newHarness(t, nil)
	stops := func() int {
		h.f.mu.Lock()
		defer h.f.mu.Unlock()
		return len(h.f.stops)
	}
	inGrace := func(v jobView) bool { return v.Progress != nil && v.Progress.Step == "grace" }

	stopGrace = time.Hour
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/stop", `{"grace":true}`), http.StatusAccepted, &j)
	if !inGrace(j) { // from the first moment: the page would show 正在关机 until the step arrives
		t.Fatalf("job %+v", j)
	}
	expect(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", nil), http.StatusOK, nil)
	h.waitJob(j.ID, stateIs(stateCanceled))
	if n := stops(); n != 0 {
		t.Fatalf("a shutdown taken back still stopped the instance (%d)", n)
	}

	stopGrace = time.Millisecond
	expect(t, h.do("POST", "/api/instances/3/stop", `{"grace":true}`), http.StatusAccepted, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	if n := stops(); n != 1 {
		t.Fatalf("stops = %d, want 1", n)
	}
}

func TestJobSaysDiskFull(t *testing.T) {
	h := newHarness(t, nil)
	fail := func(err error) *errorBody {
		t.Helper()
		j, e := h.s.startJob(kindClone, 3, func(context.Context, *job, backend) (any, error) { return nil, err })
		if e != nil {
			t.Fatal(e)
		}
		return h.waitJob(j.ID, stateIs(stateFailed)).Error
	}
	path := filepath.Join(t.TempDir(), "x")
	write := &os.PathError{Op: "write", Path: path, Err: diskFullErrors[0]}
	if e := fail(errs.Wrap(errs.Internal, write, "复制失败")); e.Details[errs.Reason] != reasonDiskFull || e.Details[detailVolume] != filepath.VolumeName(path) || e.Message != "复制失败" {
		t.Errorf("a full drive: %+v", e)
	}
	if e := fail(errs.WithDetail(errs.Wrap(errs.Busy, write, "x"), errs.Reason, "locked")); e.Details[errs.Reason] != "locked" {
		t.Errorf("another reason was replaced: %+v", e)
	}
	if e := fail(errs.New(errs.Internal, "x")); e.Details != nil {
		t.Errorf("no full drive: %+v", e)
	}
}

func TestCancelCreateJob(t *testing.T) {
	h := newHarness(t, nil)
	j, err := h.s.startJob(kindCreate, 3, func(ctx context.Context, _ *job, _ backend) (any, error) {
		<-ctx.Done()
		return nil, canceledErr(ctx)
	})
	if err != nil {
		t.Fatal(err)
	}
	expectError(t, h.do("POST", "/api/instances/3/stop", `{}`), http.StatusConflict, errs.Busy)
	expect(t, h.do("POST", "/api/jobs/"+j.ID+"/cancel", nil), http.StatusOK, nil)
	h.waitJob(j.ID, stateIs(stateCanceled))
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.stops) != 0 {
		t.Fatalf("job cancel sent stop: %+v", h.f.stops)
	}
}

func TestCanceledJobKeepsPartialResult(t *testing.T) {
	h := newHarness(t, nil)
	j, err := h.s.startJob(kindGameImport, 3, func(context.Context, *job, backend) (any, error) {
		return []emu.GameImportResult{{Package: "example.game", Incomplete: true, ResourcesDone: []string{"one"}}}, errs.New(errs.Canceled, "已取消")
	})
	if err != nil {
		t.Fatal(err)
	}
	got := h.waitJob(j.ID, stateIs(stateCanceled))
	if got.Result == nil {
		t.Fatalf("the partial result was dropped: %+v", got)
	}
}

// TestStartWithWindowAndFailedJob: the manager boots with the window unless the request says headless (no restart, no
// showing or hiding windows); emu's error becomes the job's.
func TestStartWithWindowAndFailedJob(t *testing.T) {
	h := newHarness(t, nil)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/start", `{}`), http.StatusAccepted, &j)
	if got := h.waitJob(j.ID, stateIs(stateDone)); got.Kind != kindStart {
		t.Fatalf("start job %+v", got)
	}
	h.f.mu.Lock()
	starts := slices.Clone(h.f.starts)
	h.f.mu.Unlock()
	if len(starts) != 1 || !starts[0].Window || starts[0].Headless {
		t.Fatalf("start options %+v", starts)
	}
	expect(t, h.do("POST", "/api/instances/4/start", `{"headless":true}`), http.StatusAccepted, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	h.f.mu.Lock()
	last := h.f.starts[len(h.f.starts)-1]
	h.f.mu.Unlock()
	if last.Window || !last.Headless {
		t.Fatalf("headless start options %+v", last)
	}
	expectError(t, h.do("POST", "/api/instances/4/start", `{"headless":true,"game":true,"launch":"com.example.app"}`), http.StatusUnprocessableEntity, errs.Unsupported)
	expectError(t, h.do("POST", "/api/instances/3/start", `{"window":false}`), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/instances/3/restart", `{}`), http.StatusNotFound, errs.NotFound)
	// the window can be brought to the front (zoom_test.go), not hidden
	expectError(t, h.do("POST", "/api/instances/3/window", `{"visible":false}`), http.StatusBadRequest, errs.Usage)

	// emu's error becomes the job's error
	expect(t, h.do("POST", "/api/instances/8/start", nil), http.StatusAccepted, &j)
	failed := h.waitJob(j.ID, stateIs(stateFailed))
	if failed.Error == nil || failed.Error.Code != errs.NotFound || failed.Result != nil {
		t.Fatalf("failed job %+v", failed)
	}
}

func TestJobsKeepLast50(t *testing.T) {
	h := newHarness(t, nil)
	var last jobView
	for k := 0; k < 60; k++ {
		expect(t, h.do("POST", "/api/instances/4/stop", nil), http.StatusAccepted, &last)
		h.waitJob(last.ID, stateIs(stateDone))
	}
	var all struct {
		Jobs []jobView `json:"jobs"`
	}
	expect(t, h.do("GET", "/api/jobs", nil), http.StatusOK, &all)
	if len(all.Jobs) != maxJobs || all.Jobs[0].ID != last.ID || all.Jobs[maxJobs-1].ID != fmt.Sprintf("j%d", 60-maxJobs+1) {
		t.Fatalf("%d jobs, first %s, last %s", len(all.Jobs), all.Jobs[0].ID, all.Jobs[len(all.Jobs)-1].ID)
	}
}

func TestLifetime(t *testing.T) {
	h := newHarness(t, nil)
	s := h.s
	s.exitEvery = 10 * time.Millisecond
	s.idleExit = 300 * time.Millisecond
	s.closeGrace = 50 * time.Millisecond

	returned := func(w *Window) chan struct{} {
		done := make(chan struct{})
		go func() {
			s.waitForExit(t.Context(), w)
			close(done)
		}()
		return done
	}
	within := func(ch chan struct{}, d time.Duration) bool {
		select {
		case <-ch:
			return true
		case <-time.After(d):
			return false
		}
	}

	// no stream ever connected: the idle rule ends it
	s.hub.mu.Lock()
	s.hub.changed = time.Now()
	s.hub.mu.Unlock()
	if !within(returned(nil), 2*time.Second) {
		t.Fatal("did not exit after the idle time")
	}

	// a connected stream keeps it; a running job keeps it after the stream left
	h.f.startGate = make(chan struct{})
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/start", nil), http.StatusAccepted, &j)
	es := h.events()
	done := returned(nil)
	if within(done, 600*time.Millisecond) {
		t.Fatal("exited with a stream connected")
	}
	es.close()
	if within(done, 800*time.Millisecond) {
		t.Fatal("exited with a job running")
	}
	close(h.f.startGate)
	if !within(done, 2*time.Second) {
		t.Fatal("did not exit after the job finished")
	}

	// the Edge window closing ends it after the short grace
	s.idleExit = time.Hour
	closed := make(chan struct{})
	close(closed)
	if !within(returned(&Window{Edge: true, Started: time.Now().Add(-time.Minute), Done: closed}), 2*time.Second) {
		t.Fatal("did not exit after the window closed")
	}
	// an Edge that exits at once handed its window over: not a close
	if within(returned(&Window{Edge: true, Started: time.Now(), Done: closed}), 500*time.Millisecond) {
		t.Fatal("took an Edge hand-off for a closed window")
	}
}

func TestCreateProgressClock(t *testing.T) {
	s := &server{hub: newHub()}
	j := &job{view: jobView{State: stateRunning, Kind: "create"}}
	eta := emu.CreateETA{EndMS: 50000, TotalMS: 42000}
	s.progressFn(j)(emu.Progress{Step: "launch", Done: 250, Total: 1000, CreateETA: eta, Remaining: 31.5})
	p := j.snapshot().Progress
	if p == nil || p.CreateETA != eta || p.Remaining != 31.5 || p.Done != 250 {
		t.Fatalf("job progress: %+v", p)
	}
}

type fakeDesktop struct{ window atomic.Pointer[Window] }

func (d *fakeDesktop) Open(string) (*Window, error) { return nil, nil }
func (d *fakeDesktop) Window() *Window              { return d.window.Load() }

// FlutterUI ends its event stream while it is minimized. The manager stays until it is closed, and then leaves a moment
// for another launch.
func TestDesktopWindowCountsAsPage(t *testing.T) {
	d := &fakeDesktop{}
	h := newHarness(t, nil)
	s := h.s
	s.desktop = d
	s.exitEvery, s.idleExit, s.closeGrace = 10*time.Millisecond, time.Minute, 200*time.Millisecond
	s.hub.mu.Lock()
	s.hub.changed = time.Now().Add(-time.Hour)
	s.hub.mu.Unlock()
	closed := make(chan struct{})
	d.window.Store(&Window{Done: closed})
	exited := make(chan struct{})
	go func() { s.waitForExit(t.Context(), nil); close(exited) }()
	select {
	case <-exited:
		t.Fatal("exited under an open window")
	case <-time.After(200 * time.Millisecond):
	}
	close(closed)
	at := time.Now()
	select {
	case <-exited:
		if after := time.Since(at); after < 150*time.Millisecond {
			t.Errorf("exited after %s, without the grace", after)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not exit after the window was closed")
	}
}
