package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/emu/provision"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Only create and its preflight are implemented. An accidental Stop or Delete of an instance is a test failure.
type batchTestBackend struct {
	backend
	free               func(int, string) ([]int, error)
	reservationManager *emu.Manager
	space              func() error
	create             func(context.Context, emu.CreateRequest) (*emu.InstanceInfo, error)
}

func (b *batchTestBackend) FreeIndexesAt(n int, storageDir string) ([]int, error) {
	if b.free != nil {
		return b.free(n, storageDir)
	}
	return []int{0, 1, 2, 3, 4, 6, 7, 8, 9}[:n], nil
}

func (b *batchTestBackend) ReserveCreateIndexes(ctx context.Context, indexes []int) ([]*emu.CreateReservation, error) {
	return b.reservationManager.ReserveCreateIndexes(ctx, indexes)
}

func (b *batchTestBackend) CreateSpaceError(string) error {
	if b.space != nil {
		return b.space()
	}
	return nil
}

func (b *batchTestBackend) Create(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
	return b.create(ctx, req)
}

func newBatchTestServer(t *testing.T, b *batchTestBackend) *server {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.reservationManager = emu.New(r, logx.Nop())
	s := &server{
		mgr: b, newBackend: func(*logx.Logger) backend { return b }, jobCtx: ctx,
		log: logx.Nop(), hub: newHub(), port: 17655, token: "test-session",
	}
	s.routes()
	t.Cleanup(func() {
		cancel()
		s.jobs.waitIdle(time.Second)
	})
	return s
}

func batchRequest(s *server, method, path, body string, auth bool, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", s.port, path), strings.NewReader(body))
	if auth {
		r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.token})
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func batchJSON(t *testing.T, s *server, method, path, body string, code int, out any) {
	t.Helper()
	w := batchRequest(s, method, path, body, true, fmt.Sprintf("http://127.0.0.1:%d", s.port))
	if w.Code != code {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, code, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("bad response for %s: %s: %v", path, w.Body, err)
		}
	}
}

func batchStart(t *testing.T, s *server, n int) createBatchView {
	t.Helper()
	var v createBatchView
	batchJSON(t, s, "POST", "/api/instances", fmt.Sprintf(`{"count":%d,"title":"T"}`, n), http.StatusAccepted, &v)
	if v.BatchID == "" || len(v.Jobs) != n || v.CancelRequested {
		t.Fatalf("unidentified or incomplete batch: %+v", v)
	}
	for _, j := range v.Jobs {
		if j.BatchID != v.BatchID || j.Kind != kindCreate || j.State != stateRunning || j.BatchStage != batchQueued {
			t.Fatalf("unidentified or already started member of admission response: %+v", j)
		}
	}
	return v
}

func batchURL(id string) string { return "/api/create-batches/" + id }

func batchWait[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for the fixture")
		var zero T
		return zero
	}
}

func batchDone(t *testing.T, s *server, id, state string) jobView {
	t.Helper()
	j, err := s.jobByID(id)
	if err != nil {
		t.Fatal(err)
	}
	batchWait(t, j.done)
	var v jobView
	batchJSON(t, s, "GET", "/api/jobs/"+id, "", http.StatusOK, &v)
	if v.State != state {
		t.Fatalf("%s state: %+v, want %s", id, v, state)
	}
	return v
}

func TestCreateSelectsIndexesAtStorageDir(t *testing.T) {
	for _, count := range []int{1, 2} {
		called := false
		s := newBatchTestServer(t, &batchTestBackend{free: func(n int, dir string) ([]int, error) {
			called = true
			if n != count || dir != "target" {
				t.Errorf("selection: got %d %q, want %d target", n, dir, count)
			}
			return nil, errs.New(errs.Busy, "no free slot")
		}})
		body := fmt.Sprintf(`{"count":%d,"storage_dir":"target"}`, count)
		batchJSON(t, s, "POST", "/api/instances", body, http.StatusConflict, nil)
		if !called {
			t.Error("create did not select an index")
		}
	}
}

func TestBatchCancelLeavesCompletedAndNeverStartsQueued(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "existing-user-instance")
	if err := os.WriteFile(sentinel, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	started := make(chan int, 4)
	progressSet := make(chan struct{})
	cleaning := make(chan struct{}, 1)
	clean := make(chan struct{})
	b := &batchTestBackend{create: func(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
		i := *req.Index
		started <- i
		switch i {
		case 0:
			if err := os.WriteFile(filepath.Join(dir, "completed"), []byte("kept"), 0600); err != nil {
				return nil, err
			}
			return &emu.InstanceInfo{Index: i, Title: req.Title}, nil
		case 1:
			if err := os.WriteFile(filepath.Join(dir, "resumable"), []byte("keep userdata"), 0600); err != nil {
				return nil, err
			}
			req.Progress(emu.Progress{Step: "boot"})
			close(progressSet)
			<-ctx.Done()
			cleaning <- struct{}{}
			select {
			case <-clean: // production setup stops on a separate cleanup context before returning
			case <-t.Context().Done():
			}
			return nil, errs.New(errs.Canceled, "已取消")
		default:
			return &emu.InstanceInfo{Index: i}, nil
		}
	}}
	s := newBatchTestServer(t, b)
	initial := batchStart(t, s, 4)
	if first, second := batchWait(t, started), batchWait(t, started); first != 0 || second != 1 {
		t.Fatalf("wrong initial create order: %d, %d", first, second)
	}
	// Compare two cancel responses at the same progress checkpoint. The worker
	// can still publish its ordinary progress after announcing its index.
	batchWait(t, progressSet)
	path := batchURL(initial.BatchID) + "/cancel"
	if w := batchRequest(s, "POST", path, "{}", false, "http://127.0.0.1:17655"); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request: %d", w.Code)
	}
	if w := batchRequest(s, "POST", path, "{}", true, "http://untrusted.example"); w.Code != http.StatusForbidden {
		t.Fatalf("foreign-origin request: %d", w.Code)
	}
	batchJSON(t, s, "POST", batchURL("stale-batch")+"/cancel", "{}", http.StatusNotFound, nil)
	for _, bad := range []string{"{", strings.Repeat(" ", maxJSONBody+1)} {
		batchJSON(t, s, "POST", path, bad, http.StatusBadRequest, nil)
	}
	var v createBatchView
	batchJSON(t, s, "GET", batchURL(initial.BatchID), "", http.StatusOK, &v)
	if v.CancelRequested {
		t.Fatal("bad request canceled a batch")
	}
	batchJSON(t, s, "POST", path, "{}", http.StatusOK, &v)
	batchWait(t, cleaning)
	if !v.CancelRequested || v.Jobs[0].State != stateDone || v.Jobs[0].Result == nil ||
		v.Jobs[1].State != stateRunning || v.Jobs[1].BatchStage != batchActive {
		t.Fatalf("not a safe cancellation handoff: %+v", v)
	}
	for _, j := range v.Jobs[2:] {
		if j.State != stateCanceled || j.BatchStage != batchNotStarted || j.Result != nil || !j.BatchCancelRequested {
			t.Fatalf("queued item was not skipped: %+v", j)
		}
	}
	var repeated createBatchView
	batchJSON(t, s, "POST", path, "", http.StatusOK, &repeated)
	if !reflect.DeepEqual(v, repeated) {
		t.Fatalf("retry changed batch: %+v vs %+v", v, repeated)
	}
	close(clean)
	batchDone(t, s, initial.Jobs[1].ID, stateCanceled)

	var after createBatchView
	batchJSON(t, s, "GET", batchURL(initial.BatchID), "", http.StatusOK, &after)
	if !after.CancelRequested || after.Jobs[1].BatchStage != batchActive || after.Jobs[1].State != stateCanceled {
		t.Fatalf("wrong active cancellation result: %+v", after)
	}
	select {
	case i := <-started:
		t.Fatalf("queued instance %d started after cancel", i)
	default:
	}
	for file, content := range map[string]string{"existing-user-instance": "untouched", "completed": "kept", "resumable": "keep userdata"} {
		if got, err := os.ReadFile(filepath.Join(dir, file)); string(got) != content || err != nil {
			t.Fatalf("%s not preserved: %q (%v)", file, got, err)
		}
	}
}

func TestBatchIndividualQueuedCancelRemainsSerial(t *testing.T) {
	started := make(chan int, 3)
	firstDone := make(chan struct{}, 1)
	b := &batchTestBackend{create: func(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
		i := *req.Index
		started <- i
		if i == 0 {
			select {
			case <-firstDone:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &emu.InstanceInfo{Index: i}, nil
	}}
	s := newBatchTestServer(t, b)
	v := batchStart(t, s, 3)
	if i := batchWait(t, started); i != 0 {
		t.Fatalf("first create index %d", i)
	}
	var skipped jobView
	batchJSON(t, s, "POST", "/api/jobs/"+v.Jobs[1].ID+"/cancel", "{}", http.StatusOK, &skipped)
	if skipped.State != stateCanceled || skipped.BatchStage != batchNotStarted || skipped.BatchCancelRequested {
		t.Fatalf("incorrect individual cancel: %+v", skipped)
	}
	var waiting createBatchView
	batchJSON(t, s, "GET", batchURL(v.BatchID), "", http.StatusOK, &waiting)
	if waiting.Jobs[2].BatchStage != batchQueued {
		t.Fatalf("the successor bypassed the active predecessor: %+v", waiting.Jobs[2])
	}
	select {
	case i := <-started:
		t.Fatalf("unexpected concurrent create for %d", i)
	case <-time.After(25 * time.Millisecond):
	}
	firstDone <- struct{}{}
	if i := batchWait(t, started); i != 2 {
		t.Fatalf("after individual cancellation next create index %d", i)
	}
	batchDone(t, s, v.Jobs[0].ID, stateDone)
	batchDone(t, s, v.Jobs[2].ID, stateDone)
}

func TestBatchCancelAfterCommitKeepsSuccessAndOtherBatch(t *testing.T) {
	committed := make(chan struct{}, 1)
	separate := make(chan struct{}, 1)
	releaseOther := make(chan struct{}, 1)
	var allocations, canceledOther atomic.Int32
	b := &batchTestBackend{
		free: func(n int, _ string) ([]int, error) {
			if allocations.Add(1) == 1 {
				return []int{0, 1}[:n], nil
			}
			return []int{6, 7}[:n], nil
		},
		create: func(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
			i := *req.Index
			if i == 0 {
				committed <- struct{}{}
				<-ctx.Done() // final commit has already won, response has not returned yet
			}
			if i == 6 {
				separate <- struct{}{}
				select {
				case <-releaseOther:
				case <-ctx.Done():
					canceledOther.Add(1)
					return nil, ctx.Err()
				}
			}
			return &emu.InstanceInfo{Index: i}, nil
		},
	}
	s := newBatchTestServer(t, b)
	a, other := batchStart(t, s, 2), batchStart(t, s, 2)
	if a.BatchID == other.BatchID {
		t.Fatal("batch IDs reused")
	}
	batchWait(t, committed)
	batchWait(t, separate)
	batchJSON(t, s, "POST", batchURL(a.BatchID)+"/cancel", "{}", http.StatusOK, nil)
	if v := batchDone(t, s, a.Jobs[0].ID, stateDone); v.Result == nil || v.Error != nil {
		t.Fatalf("lost committed instance: %+v", v)
	}
	if v := batchDone(t, s, a.Jobs[1].ID, stateCanceled); v.BatchStage != batchNotStarted {
		t.Fatalf("successor should not start: %+v", v)
	}
	releaseOther <- struct{}{}
	batchDone(t, s, other.Jobs[0].ID, stateDone)
	batchDone(t, s, other.Jobs[1].ID, stateDone)
	var finished createBatchView
	batchJSON(t, s, "POST", batchURL(other.BatchID)+"/cancel", "{}", http.StatusOK, &finished)
	if finished.CancelRequested || canceledOther.Load() > 0 {
		t.Fatalf("late cancel changed another completed batch: %+v", finished)
	}
}

func TestBatchCancelInDiskCheckNeverBeginsCreate(t *testing.T) {
	preflight := make(chan struct{}, 1)
	resume := make(chan struct{}, 1)
	var creates atomic.Int32
	b := &batchTestBackend{
		space: func() error {
			preflight <- struct{}{}
			select {
			case <-resume:
			case <-t.Context().Done():
			}
			return nil
		},
		create: func(context.Context, emu.CreateRequest) (*emu.InstanceInfo, error) {
			creates.Add(1)
			return &emu.InstanceInfo{}, nil
		},
	}
	s := newBatchTestServer(t, b)
	a := batchStart(t, s, 2)
	batchWait(t, preflight)
	batchJSON(t, s, "POST", batchURL(a.BatchID)+"/cancel", "{}", http.StatusOK, nil)
	resume <- struct{}{}
	batchDone(t, s, a.Jobs[0].ID, stateCanceled)
	batchDone(t, s, a.Jobs[1].ID, stateCanceled)
	if creates.Load() != 0 {
		t.Fatal("create called after the canceled preflight")
	}
}

func TestBatchCreateAdmissionIsAllOrNone(t *testing.T) {
	b := &batchTestBackend{}
	s := newBatchTestServer(t, b)
	v, err := s.startJob(kindStart, 1, func(ctx context.Context, _ *job, _ backend) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	batchJSON(t, s, "POST", "/api/instances", `{"count":3}`, http.StatusConflict, nil)
	jobs := s.listJobs()
	if len(jobs) != 1 || jobs[0].ID != v.ID {
		t.Fatalf("busy member allowed part of a batch: %+v", jobs)
	}
}

func TestBatchRetainsFinishedMembersWhileActive(t *testing.T) {
	started := make(chan struct{}, 1)
	s := newBatchTestServer(t, &batchTestBackend{create: func(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
		if *req.Index == 1 {
			started <- struct{}{}
			<-ctx.Done()
		}
		return &emu.InstanceInfo{Index: *req.Index}, ctx.Err()
	}})
	v := batchStart(t, s, 2)
	batchWait(t, started)
	s.jobs.mu.Lock()
	for range maxJobs + 10 {
		j, _ := s.registerJobLocked(jobView{Kind: kindCollect, Index: rootJobIndex})
		j.view.State = stateDone
		j.cancel(nil)
		close(j.done)
	}
	s.jobs.prune()
	s.jobs.mu.Unlock()
	var list struct {
		Jobs []jobView `json:"jobs"`
	}
	batchJSON(t, s, "GET", "/api/jobs", "", http.StatusOK, &list)
	if len(list.Jobs) != maxJobs {
		t.Fatalf("incorrect pruning: %d jobs", len(list.Jobs))
	}
	if j := batchDone(t, s, v.Jobs[0].ID, stateDone); j.BatchID != v.BatchID {
		t.Fatalf("pruned active batch member: %+v", j)
	}
	var actual createBatchView
	batchJSON(t, s, "POST", batchURL(v.BatchID)+"/cancel", "{}", http.StatusOK, &actual)
	if len(actual.Jobs) != 2 || actual.Jobs[0].State != stateDone {
		t.Fatalf("no committed entry in reload summary: %+v", actual)
	}
}

// Block the runner just after the first job finishes, before it can admit the second.
func TestBatchCancelBetweenItems(t *testing.T) {
	firstFinished, continueWorker := make(chan struct{}, 1), make(chan struct{}, 1)
	var creates atomic.Int32
	s := newBatchTestServer(t, &batchTestBackend{create: func(_ context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
		creates.Add(1)
		return &emu.InstanceInfo{Index: *req.Index, Title: req.Title}, nil
	}})
	s.log = logx.New(func(level logx.Level, message string) {
		if level == logx.Info && strings.HasSuffix(message, "新建实例 0 完成") {
			firstFinished <- struct{}{}
			select {
			case <-continueWorker:
			case <-t.Context().Done():
			}
		}
	})
	a := batchStart(t, s, 3)
	batchWait(t, firstFinished)
	var v createBatchView
	// Refreshing from a fresh tab does not request cancellation.
	batchJSON(t, s, "GET", batchURL(a.BatchID), "", http.StatusOK, &v)
	if v.CancelRequested || v.Jobs[0].State != stateDone || v.Jobs[1].BatchStage != batchQueued {
		t.Fatalf("worker not at inter-item boundary: %+v", v)
	}
	batchJSON(t, s, "POST", batchURL(a.BatchID)+"/cancel", "{}", http.StatusOK, &v)
	continueWorker <- struct{}{}
	batchDone(t, s, a.Jobs[0].ID, stateDone)
	for _, j := range v.Jobs[1:] {
		if j.BatchStage != batchNotStarted || j.State != stateCanceled {
			t.Fatalf("unstarted member not skipped: %+v", j)
		}
	}
	if creates.Load() != 1 {
		t.Fatalf("created %d instances; expected just the first", creates.Load())
	}
}

// Exercise production creation metadata, locks and commit with only the guest effects replaced.
// The metadata state is read back independently before and after the actual HTTP cancellation.
func TestBatchCancelProvisioningBoundary(t *testing.T) {
	for _, scenario := range []string{"after-commit", "cleanup-incomplete"} {
		t.Run(scenario, func(t *testing.T) {
			r := &root.Root{Dir: t.TempDir()}
			if err := os.MkdirAll(r.AvdHome(), 0755); err != nil {
				t.Fatal(err)
			}
			a := provision.Attempt{
				Root: r, Held: func(int) bool { return true },
				LockStop: func(context.Context, int) (*host.FileLock, error) {
					lock, ok, err := host.TryLock(filepath.Join(r.Dir, "isolated-stop.lock"))
					if err == nil && !ok {
						err = fmt.Errorf("test shutdown lock already held")
					}
					return lock, err
				},
			}
			checkpoint, cleanup := make(chan struct{}, 1), make(chan error, 1)
			permitCleanup := make(chan struct{}, 1)
			var creates, stops atomic.Int32
			logger := logx.Nop()
			s := newBatchTestServer(t, &batchTestBackend{create: func(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
				creates.Add(1)
				i := *req.Index
				setup := provision.Setup{Attempt: a, Log: logger, Progress: provision.ProgressStore{
					Root: r, Log: logger, WriteAtomic: func(path string, data []byte, _ string) error {
						return os.WriteFile(path, data, 0600)
					},
				}}
				err := setup.Run(ctx, provision.SetupRequest{Index: i, Resume: true, Progress: req.Progress}, provision.SetupEffects{
					Plan:         func() provision.SetupPlan { return provision.SetupPlan{Engine: engine.Classic} },
					StopLeftover: func(context.Context) error { return nil },
					Boot: func(bootCtx context.Context, _ bool, _ time.Duration, _ func(emu.Progress)) (string, error) {
						if scenario == "cleanup-incomplete" {
							checkpoint <- struct{}{}
							<-bootCtx.Done()
							return "", bootCtx.Err()
						}
						return "", nil
					},
					Verify: func(context.Context, bool) error { return nil },
					Stop: func(stopCtx context.Context) error {
						stops.Add(1)
						if scenario != "cleanup-incomplete" {
							return nil
						}
						cleanup <- stopCtx.Err()
						select {
						case <-permitCleanup:
						case <-t.Context().Done():
						}
						return errs.New(errs.Timeout, "test guest shutdown not confirmed")
					},
					CurrentBootLog:     func() string { return "" },
					NewestLog:          func(time.Time) string { return "" },
					KeepRunningOnError: func(error) bool { return false },
					Complete: func(context.Context) error {
						checkpoint <- struct{}{}
						<-ctx.Done()
						return nil
					},
				})
				if err != nil {
					return nil, err
				}
				return &emu.InstanceInfo{Index: i}, nil
			}})
			v := batchStart(t, s, 2)
			batchWait(t, checkpoint)
			wantState, wantRecorded := stateDone, ""
			if scenario == "cleanup-incomplete" {
				wantState, wantRecorded = stateCanceled, provision.Creating
			}
			if got := a.Recorded(0); got != wantRecorded {
				t.Fatalf("wrong provisioning state at cancellation: %q; want %q", got, wantRecorded)
			}
			var after createBatchView
			batchJSON(t, s, "POST", batchURL(v.BatchID)+"/cancel", "{}", http.StatusOK, &after)
			if after.Jobs[1].BatchStage != batchNotStarted {
				t.Fatalf("successor not skipped: %+v", after.Jobs[1])
			}
			if scenario == "cleanup-incomplete" {
				if e := batchWait(t, cleanup); e != nil {
					t.Fatalf("shutdown inherited canceled task context: %v", e)
				}
				batchJSON(t, s, "GET", batchURL(v.BatchID), "", http.StatusOK, &after)
				if after.Jobs[0].State != stateRunning || !after.CancelRequested {
					t.Fatalf("cancellation reported before cleanup returned: %+v", after.Jobs[0])
				}
				permitCleanup <- struct{}{}
			}
			done := batchDone(t, s, v.Jobs[0].ID, wantState)
			if scenario == "cleanup-incomplete" {
				state, message, _ := a.State(0)
				if state != provision.Failed || !strings.Contains(message, "关机未确认") ||
					done.Error == nil || done.Error.Advice == "" || !strings.Contains(done.Error.Output, "test guest shutdown not confirmed") {
					t.Fatalf("did not preserve resumable failure and its truthful shutdown result: %s %q %+v", state, message, done.Error)
				}
			} else if a.Recorded(0) != "" || done.Result == nil {
				t.Fatalf("successful commit was lost on late cancel: %+v", done)
			}
			if creates.Load() != 1 || stops.Load() != 1 {
				t.Fatalf("unexpected work: creates %d, stops %d", creates.Load(), stops.Load())
			}
		})
	}
}
