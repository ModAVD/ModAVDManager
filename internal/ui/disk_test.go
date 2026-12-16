//go:build windows

package ui

import (
	"net/http"
	"slices"
	"strconv"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

// diskJob runs POST /api/instances/{i}/{kind} to the end and returns the finished job with its result decoded into out.
func diskJob(t *testing.T, h *harness, i int, kind string, out any) jobView {
	t.Helper()
	var j jobView
	expect(t, h.do("POST", "/api/instances/"+strconv.Itoa(i)+"/"+kind, `{}`), http.StatusAccepted, &j)
	if j.Kind != kind || j.Index != i || j.State != stateRunning {
		t.Fatalf("%s job %+v", kind, j)
	}
	h.waitJob(j.ID, func(v jobView) bool { return v.State != stateRunning })
	done := struct {
		jobView
		Result any `json:"result"`
	}{Result: out}
	expect(t, h.do("GET", "/api/jobs/"+j.ID, nil), http.StatusOK, &done)
	return done.jobView
}

func TestDiskInfoEndpoint(t *testing.T) {
	h := newHarness(t, nil)
	var info emu.DiskDetailsResult
	expect(t, h.do("GET", "/api/instances/3/disk", nil), http.StatusOK, &info)
	if info.Index != 3 || info.LogicalBytes != 64<<30 || info.OnDiskBytes == nil || *info.OnDiskBytes != 2<<30 ||
		info.Sparse == nil || !*info.Sparse || info.Backing == nil || info.Backing.OnDiskBytes == nil || !*info.Backing.Sparse {
		t.Fatalf("disk info %+v", info)
	}
	h.f.mu.Lock()
	calls := slices.Clone(h.f.disk)
	h.f.mu.Unlock()
	if !slices.Equal(calls, []string{"details 3"}) {
		t.Fatalf("backend calls %v", calls)
	}
	expectError(t, h.do("GET", "/api/instances/5/disk", nil), 400, errs.InvalidArgument)
}

func TestDiskInfoEndpointError(t *testing.T) {
	h := newHarness(t, nil)
	h.f.diskErr = errs.New(errs.Busy, "实例没有关机")
	expectError(t, h.do("GET", "/api/instances/3/disk", nil), http.StatusConflict, errs.Busy)
}

func TestDiskCompactJob(t *testing.T) {
	h := newHarness(t, nil)
	var compact emu.DiskCompactResult
	v := diskJob(t, h, 3, kindDiskCompact, &compact)
	if v.State != stateDone || compact.FreedBytes != 2<<30 || compact.BeforeOnDiskBytes != 12<<30 || compact.AfterOnDiskBytes != 10<<30 {
		t.Fatalf("compact job %+v (%+v)", v, compact)
	}
	if v.Progress == nil || v.Progress.Message != "实例 3 已整理磁盘，释放 2.0 GB" {
		t.Fatalf("compact progress %+v", v.Progress)
	}

	h.f.mu.Lock()
	calls := slices.Clone(h.f.disk)
	h.f.mu.Unlock()
	if !slices.Equal(calls, []string{"compact 3"}) {
		t.Fatalf("backend calls %v", calls)
	}
}

// emu refuses a compact of an instance that runs; the job fails with its error.
func TestDiskCompactJobError(t *testing.T) {
	h := newHarness(t, nil)
	h.f.diskErr = errs.New(errs.Busy, "实例没有关机").WithAdvice("先关机")

	v := diskJob(t, h, 3, kindDiskCompact, nil)
	if v.State != stateFailed || v.Error == nil || v.Error.Code != errs.Busy || v.Error.Message != "实例没有关机" ||
		v.Error.Advice != "先关机" {
		t.Fatalf("failed compact job %+v (error %+v)", v, v.Error)
	}
}

func TestDiskReclaimJob(t *testing.T) {
	h := newHarness(t, nil)
	var reclaim emu.DiskReclaimResult
	v := diskJob(t, h, 3, kindDiskReclaim, &reclaim)
	if v.State != stateDone || !reclaim.TrimConfirmed || reclaim.Compact == nil || !reclaim.Stopped || reclaim.Restarted {
		t.Fatalf("reclaim job %+v (%+v)", v, reclaim)
	}
	if v.Progress == nil || v.Progress.Message != "实例 3 回收并整理完成，释放 2.0 GB" {
		t.Fatalf("reclaim progress %+v", v.Progress)
	}
	h.f.mu.Lock()
	calls := slices.Clone(h.f.disk)
	h.f.mu.Unlock()
	if !slices.Equal(calls, []string{"reclaim 3"}) {
		t.Fatalf("backend calls %v", calls)
	}

	// yes (confirmed in the page) reaches the backend and the instance comes back
	h = newHarness(t, nil)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/disk-reclaim", `{"yes":true}`), http.StatusAccepted, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	var done struct {
		Result emu.DiskReclaimResult `json:"result"`
	}
	expect(t, h.do("GET", "/api/jobs/"+j.ID, nil), http.StatusOK, &done)
	if !done.Result.Restarted || done.Result.Stopped {
		t.Fatalf("reclaim with yes: %+v", done.Result)
	}
}

// A boot without root is not reclaimed: the job's message says only the compact ran.
func TestDiskReclaimJobNoRoot(t *testing.T) {
	h := newHarness(t, nil)
	h.f.reclaim = &emu.DiskReclaimResult{Index: 3, Stopped: true,
		ReclaimSkipped: true, ReclaimMessage: "这台实例关了 KernelSU，开机也没有 root",
		Compact: &emu.DiskCompactResult{Index: 3, Overlay: "x", BeforeOnDiskBytes: 12 << 30, AfterOnDiskBytes: 10 << 30, FreedBytes: 2 << 30}}
	var reclaim emu.DiskReclaimResult
	v := diskJob(t, h, 3, kindDiskReclaim, &reclaim)
	if v.State != stateDone || !reclaim.ReclaimSkipped || reclaim.ReclaimMessage == "" {
		t.Fatalf("reclaim job %+v (%+v)", v, reclaim)
	}
	if v.Progress == nil || v.Progress.Message != "实例 3 没回收，只整理了磁盘，释放 2.0 GB" {
		t.Fatalf("reclaim progress %+v", v.Progress)
	}
}

func TestDiskCompactBusy(t *testing.T) {
	h := newHarness(t, nil)
	gate := make(chan struct{})
	h.f.diskGate = gate

	var j jobView
	expect(t, h.do("POST", "/api/instances/3/disk-compact", `{}`), http.StatusAccepted, &j)
	expectError(t, h.do("POST", "/api/instances/3/disk-compact", `{}`), http.StatusConflict, errs.Busy)
	expectError(t, h.do("POST", "/api/instances/3/start", `{}`), http.StatusConflict, errs.Busy)
	expectError(t, h.do("DELETE", "/api/instances/3?confirm=1", nil), http.StatusConflict, errs.Busy)
	// another instance is not affected
	var other jobView
	expect(t, h.do("POST", "/api/instances/4/disk-compact", `{}`), http.StatusAccepted, &other)
	close(gate)
	h.waitJob(j.ID, stateIs(stateDone))
	h.waitJob(other.ID, stateIs(stateDone))
}

func TestDiskBadRequests(t *testing.T) {
	h := newHarness(t, nil)
	expectError(t, h.do("POST", "/api/instances/3/disk-compact", `{"force":true}`), 400, errs.Usage)
	expectError(t, h.do("POST", "/api/instances/5/disk-compact", `{}`), 400, errs.InvalidArgument)
	h.f.mu.Lock()
	n := len(h.f.disk)
	h.f.mu.Unlock()
	if n != 0 {
		t.Fatalf("refused requests still called the backend %d times", n)
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[int64]string{0: "0 B", 1023: "1023 B", 2048: "2 KB", 5 << 20: "5 MB", 3 << 30: "3.0 GB", 3<<30 + 512<<20: "3.5 GB"}
	for in, want := range cases {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestReclaimBarJob(t *testing.T) {
	h := newHarness(t, nil)
	gate := make(chan struct{})
	h.f.diskGate = gate
	defer close(gate)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/disk-reclaim", `{}`), http.StatusAccepted, &j)
	v := h.waitJob(j.ID, func(v jobView) bool { return v.Progress != nil && v.Progress.Step == "reclaim_compact" })
	if p := v.Progress; p.Done != 715 || p.Total != 1000 || p.Message != "实例 3 第 5/5 步：正在整理磁盘" || v.State != stateRunning {
		t.Fatalf("reclaim progress: %+v", p)
	}
}
