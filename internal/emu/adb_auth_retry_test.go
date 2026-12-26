package emu

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// These tests use only context values and callbacks. They start no emulator, adb
// or helper process and call no Manager method that reaches one.

func TestADBAuthRetryBudgetIsPerTopLevelStart(t *testing.T) {
	parent := context.Background()
	if adbAuthRetryBudgetFrom(parent) != nil {
		t.Fatal("the caller's context must not be given a budget")
	}
	first := withADBAuthRetryBudget(parent)
	second := withADBAuthRetryBudget(parent)
	if first == second || adbAuthRetryBudgetFrom(first) == adbAuthRetryBudgetFrom(second) {
		t.Fatal("two independent Start calls shared a budget")
	}
	if withADBAuthRetryBudget(first) != first {
		t.Fatal("a nested Start must keep the enclosing Start's budget")
	}
	if !adbAuthRetryBudgetFrom(first).tryUse() || !adbAuthRetryWasUsed(first) {
		t.Fatal("the first use did not consume the budget")
	}
	if adbAuthRetryBudgetFrom(first).tryUse() {
		t.Fatal("the budget was used twice")
	}
	if adbAuthRetryWasUsed(second) || !adbAuthRetryBudgetFrom(second).tryUse() {
		t.Fatal("using the first Start's budget affected the second Start")
	}
}

func adbAuthRetryFacts(t *testing.T) (*StartResult, emuboot.Attempt, error) {
	t.Helper()
	process := host.Process{PID: 77, PPID: 1, Name: "qemu-test", Created: 88}
	// as a refused wait leaves them: the observed qemu is in the result, attempt.Process is empty
	return &StartResult{Launched: true, qemu: process},
		emuboot.Attempt{Waited: true},
		errs.Wrap(errs.Timeout, errADBAuthExpired, "adb still unauthorized after its server restart")
}

func TestADBAuthRetryCandidateRequiresThisLaunchAndAUsableBudget(t *testing.T) {
	cases := []struct {
		name string
		want bool
		make func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error)
	}{
		{"this launch waited for this identity", true, nil},
		{"ordinary non-auth error", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, _ := adbAuthRetryFacts(t)
			return withADBAuthRetryBudget(t.Context()), res, attempt, errors.New("ordinary boot failure")
		}},
		{"error timeout without the auth cause", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, _ := adbAuthRetryFacts(t)
			return withADBAuthRetryBudget(t.Context()), res, attempt, errs.New(errs.Timeout, "generic timeout")
		}},
		{"already running instance", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, err := adbAuthRetryFacts(t)
			res.Launched = false
			return withADBAuthRetryBudget(t.Context()), res, attempt, err
		}},
		{"no boot wait happened", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, err := adbAuthRetryFacts(t)
			attempt.Waited = false
			return withADBAuthRetryBudget(t.Context()), res, attempt, err
		}},
		{"missing process identity", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, err := adbAuthRetryFacts(t)
			res.qemu.Created = 0
			return withADBAuthRetryBudget(t.Context()), res, attempt, err
		}},
		{"missing process pid", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, err := adbAuthRetryFacts(t)
			res.qemu.PID = 0
			return withADBAuthRetryBudget(t.Context()), res, attempt, err
		}},
		{"no budget", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, err := adbAuthRetryFacts(t)
			return t.Context(), res, attempt, err
		}},
		{"budget already spent", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, err := adbAuthRetryFacts(t)
			ctx := withADBAuthRetryBudget(t.Context())
			adbAuthRetryBudgetFrom(ctx).tryUse()
			return ctx, res, attempt, err
		}},
		{"canceled context", false, func(t *testing.T) (context.Context, *StartResult, emuboot.Attempt, error) {
			res, attempt, err := adbAuthRetryFacts(t)
			parent, cancel := context.WithCancel(t.Context())
			cancel()
			return withADBAuthRetryBudget(parent), res, attempt, err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ctx context.Context
			var res *StartResult
			var attempt emuboot.Attempt
			var err error
			if tc.make == nil {
				ctx = withADBAuthRetryBudget(t.Context())
				res, attempt, err = adbAuthRetryFacts(t)
			} else {
				ctx, res, attempt, err = tc.make(t)
			}
			got := newADBAuthRetryCandidate(ctx, err, res, attempt)
			if (got != nil) != tc.want {
				t.Fatalf("candidate = %v, want eligible=%v (err %v)", got, tc.want, err)
			}
			if got != nil && got.process != res.qemu {
				t.Fatalf("candidate process = %+v, want observed %+v", got.process, res.qemu)
			}
		})
	}
}

// The real boot wait ends a refused boot with an empty process; the qemu it saw before that must be enough.
func TestADBAuthRetryCandidateFromARefusedWait(t *testing.T) {
	ctx := withADBAuthRetryBudget(t.Context())
	q := host.Process{PID: 77, PPID: 1, Name: "qemu-test", Created: 88}
	res := &StartResult{Launched: true}
	attempt, err := emuboot.WaitPinned(ctx, emuboot.WaitEffects{
		Observe: func(q host.Process, _ bool) error { res.qemu = q; return nil },
		Watch:   func(context.Context, host.Process, context.CancelCauseFunc) {},
		Wait: func(_ context.Context, observe func(host.Process), _ *bool) (host.Process, error) {
			observe(q)
			return host.Process{}, errs.Wrap(errs.Timeout, errADBAuthExpired, "unauthorized")
		},
		AfterBoot: func(context.Context, host.Process) error { return nil },
		Closing:   func(host.Process) bool { return false },
		Stopped:   func() bool { return false },
		Release:   func() {},
	})
	if got := newADBAuthRetryCandidate(ctx, err, res, attempt); got == nil || got.process != q {
		t.Fatalf("candidate = %+v after %v, want the observed qemu %+v", got, err, q)
	}
}

func TestADBAuthRetryUsesItsBudgetOnceAndReturnsTheNewResult(t *testing.T) {
	ctx := withADBAuthRetryBudget(t.Context())
	res, attempt, err := adbAuthRetryFacts(t)
	candidate := newADBAuthRetryCandidate(ctx, err, res, attempt)
	finished := &StartResult{Launched: true, BootSeconds: 17}
	trustedProcess := host.Process{}
	restarts, announcements := 0, 0
	handled, got, gotErr := tryADBAuthRetry(ctx, candidate, func() { announcements++ }, func() (*StartResult, error) {
		restarts++
		trustedProcess = candidate.process
		return finished, nil
	})
	if !handled || got != finished || gotErr != nil {
		t.Fatalf("retry = %v, %p, %v; want handled and the second result", handled, got, gotErr)
	}
	if restarts != 1 || announcements != 1 || trustedProcess != res.qemu {
		t.Fatalf("restarts=%d announcements=%d process=%+v, want one and %+v", restarts, announcements, trustedProcess, res.qemu)
	}
	if !adbAuthRetryWasUsed(ctx) {
		t.Fatal("the successful retry did not consume the budget")
	}
	if handled, got, gotErr = tryADBAuthRetry(ctx, candidate, func() { announcements++ }, func() (*StartResult, error) {
		restarts++
		return finished, nil
	}); handled || got != nil || gotErr != nil || restarts != 1 || announcements != 1 {
		t.Fatalf("second retry = %v, %v, %v, calls %d, want none; budget cannot be used again", handled, got, gotErr, restarts)
	}
}

func TestADBAuthRetryFailureAndCancellationDoNotRefundOrTrigger(t *testing.T) {
	t.Run("shutdown error keeps the budget spent", func(t *testing.T) {
		ctx := withADBAuthRetryBudget(t.Context())
		res, attempt, err := adbAuthRetryFacts(t)
		candidate := newADBAuthRetryCandidate(ctx, err, res, attempt)
		stopErr := errors.New("console stop failed")
		calls := 0
		handled, got, gotErr := tryADBAuthRetry(ctx, candidate, nil, func() (*StartResult, error) {
			calls++
			return nil, stopErr
		})
		if !handled || got != nil || gotErr != stopErr || calls != 1 || !adbAuthRetryWasUsed(ctx) {
			t.Fatalf("failed retry = %v, %v, %v, calls %d; want the Stop error once", handled, got, gotErr, calls)
		}
		if handled, _, _ = tryADBAuthRetry(ctx, candidate, nil, func() (*StartResult, error) { calls++; return res, nil }); handled || calls != 1 {
			f := "attempted a second restart after a shutdown error"
			t.Fatal(f)
		}
		if got := adbAuthErrorAfterRetry(ctx, 7, stopErr, "test-logs"); got != stopErr {
			t.Fatalf("an ordinary stop error was rewritten: %v", got)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		ctx := withADBAuthRetryBudget(parent)
		res, attempt, err := adbAuthRetryFacts(t)
		candidate := newADBAuthRetryCandidate(ctx, err, res, attempt)
		cancel()
		calls := 0
		handled, got, gotErr := tryADBAuthRetry(ctx, candidate, nil, func() (*StartResult, error) { calls++; return res, nil })
		if handled || got != nil || gotErr != nil || calls != 0 || adbAuthRetryWasUsed(ctx) {
			t.Fatalf("canceled retry = %v, %v, %v, calls %d; want no trigger and no consumed budget", handled, got, gotErr, calls)
		}
	})
}

func TestADBAuthUnauthorizedAgainAfterOneRetryGetsFinalMessage(t *testing.T) {
	ctx := withADBAuthRetryBudget(t.Context())
	res, attempt, err := adbAuthRetryFacts(t)
	candidate := newADBAuthRetryCandidate(ctx, err, res, attempt)
	const index = 7
	const logsDir = "test-logs"
	restarts := 0
	handled, got, gotErr := tryADBAuthRetry(ctx, candidate, nil, func() (*StartResult, error) {
		restarts++
		second := &StartResult{Launched: true}
		// This is the inner Start's error path: it sees the shared, spent budget.
		return launchedResult(second), adbAuthErrorAfterRetry(ctx, index, errADBAuthExpired, logsDir)
	})
	if !handled || got == nil || !got.Launched || gotErr == nil || restarts != 1 {
		t.Fatalf("second boot = handled %v, result %+v, err %v, restarts %d", handled, got, gotErr, restarts)
	}
	if errs.CodeOf(gotErr) != errs.Timeout || !errors.Is(gotErr, errADBAuthExpiredAfterRetry) {
		t.Fatalf("final error lost its Timeout code or retry cause: %v", gotErr)
	}
	for _, want := range []string{"已自动重启一次", "正常关闭该实例", "拒绝管理器连接"} {
		if !strings.Contains(gotErr.Error(), want) {
			t.Errorf("final error lacks %q: %v", want, gotErr)
		}
	}
	if strings.Contains(gotErr.Error(), logsDir) || !strings.Contains(errs.OutputOf(gotErr), logsDir) || !strings.Contains(errs.OutputOf(gotErr), "adb: unauthorized") {
		t.Errorf("missing or misplaced adb/log details: %v / %q", gotErr, errs.OutputOf(gotErr))
	}
	if strings.Contains(gotErr.Error(), "。。") || strings.Contains(gotErr.Error(), "。；") {
		t.Errorf("final error has doubled or mixed punctuation at its join: %v", gotErr)
	}
	if strings.Contains(gotErr.Error(), "多半是环境变量") {
		t.Errorf("final error still asserts the old adbkey diagnosis: %v", gotErr)
	}
	if again := adbAuthErrorAfterRetry(ctx, index, gotErr, logsDir); again != gotErr {
		t.Errorf("the final error was wrapped a second time: %v", again)
	}
	if handled, _, _ = tryADBAuthRetry(ctx, candidate, nil, func() (*StartResult, error) { restarts++; return got, nil }); handled || restarts != 1 {
		t.Fatalf("a second retry was attempted after the second unauthorized; restarts %d", restarts)
	}
}

func TestADBAuthErrorWithoutRetryKeepsFirstError(t *testing.T) {
	ctx := withADBAuthRetryBudget(t.Context())
	_, _, err := adbAuthRetryFacts(t)
	if got := adbAuthErrorAfterRetry(ctx, 7, err, "test-logs"); got != err {
		t.Fatalf("the first error was rewritten before a retry: %v", got)
	}
	if !errors.Is(err, errADBAuthExpired) || errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("the initial error must keep its Timeout code and auth cause: %v", err)
	}
}

func TestADBAuthRetryProgressIsStrictlyIncreasing(t *testing.T) {
	var events []Progress
	opt := StartOptions{Progress: func(p Progress) { events = append(events, p) }}
	opt, announce := withADBAuthRetryProgress(opt, 7)
	if announce == nil {
		t.Fatal("no retry announcement for a caller with a progress callback")
	}
	announce()
	for _, done := range []int{0, 50, 600, 100} {
		opt.Progress(Progress{Step: "boot", Done: done, Total: progressTotal})
	}
	opt.Progress(Progress{Step: "done", Done: progressTotal, Total: progressTotal})
	if len(events) != 4 {
		t.Fatalf("got %d events, want the announcement and three advancing nested events: %+v", len(events), events)
	}
	first := events[0]
	if first.Step != "adb_auth_restart" || first.Done != progressBooted || first.Total != progressTotal ||
		first.Message != fmt.Sprintf(adbAuthRetryWarning, 7) {
		t.Fatalf("first event = %+v", first)
	}
	if events[1].Done <= progressBooted || events[len(events)-1].Done != progressTotal {
		t.Fatalf("nested progress was not moved onto the remaining bar: %+v", events)
	}
	for i := 1; i < len(events); i++ {
		if events[i].Done <= events[i-1].Done || events[i].Total != progressTotal {
			t.Fatalf("progress went backwards or lost its total at %d: %+v", i, events)
		}
	}
	if opt, announce = withADBAuthRetryProgress(StartOptions{}, 7); opt.Progress != nil || announce != nil {
		t.Fatal("a nil progress callback must stay nil")
	}
}
