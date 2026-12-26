package errs

import (
	"errors"
	"fmt"
	"testing"
)

func TestWrapKeepsUnsupported(t *testing.T) {
	u := New(Unsupported, "x")
	if got := Wrap(Internal, u, "wrapped").Code; got != Unsupported {
		t.Fatalf("got %s", got)
	}
	if got := Wrap(Internal, Wrap(Internal, u, "inner"), "outer").Code; got != Unsupported {
		t.Fatalf("nested got %s", got)
	}
	if got := Wrap(Internal, errors.New("plain"), "wrapped").Code; got != Internal {
		t.Fatalf("plain got %s", got)
	}
}

// TestDetails: WithDetail copies (the original keeps its details), DetailsOf finds the details of wrapped errors
// through Wrap and fmt's %w, the outer value winning, and is nil without any.
func TestDetails(t *testing.T) {
	base := New(Timeout, "启动超时").WithAdvice("再试一次")
	withDir := WithDetail(base, BootDiagDir, `D:\r\logs\mas_6-x-bootfail`)
	if base.Details != nil || withDir == base || withDir.Code != Timeout || withDir.Advice != "再试一次" {
		t.Fatalf("WithDetail changed the original or lost fields: %+v / %+v", base, withDir)
	}
	again := WithDetail(withDir, "other", "1")
	if len(withDir.Details) != 1 || len(again.Details) != 2 {
		t.Fatalf("WithDetail shares the map: %v / %v", withDir.Details, again.Details)
	}

	wrapped := Wrap(Timeout, fmt.Errorf("start: %w", withDir), "实例 6 新建后的初始化 20 分钟没做完")
	if got := DetailsOf(wrapped)[BootDiagDir]; got != `D:\r\logs\mas_6-x-bootfail` {
		t.Errorf("through Wrap and %%w: %q", got)
	}
	outer := WithDetail(wrapped, BootDiagDir, "outer")
	if got := DetailsOf(outer)[BootDiagDir]; got != "outer" {
		t.Errorf("outer value: %q", got)
	}
	if DetailsOf(Wrap(Internal, errors.New("plain"), "x")) != nil || DetailsOf(nil) != nil {
		t.Error("details without any")
	}
	if got := WithDetail(errors.New("plain"), "k", "v"); got.Code != Internal || got.Details["k"] != "v" {
		t.Errorf("WithDetail of a plain error: %+v", got)
	}
}

func TestWithDetailsCopiesAndPreservesCause(t *testing.T) {
	inner := WithDetail(New(Timeout, "inner"), BootDiagDir, "saved")
	base := Wrap(Timeout, inner, "outer").WithAdvice("advice")
	details := map[string]string{InstanceStatus: "create_failed", QemuRunning: "false"}
	got := WithDetails(base, details)
	details[QemuRunning] = "true"
	if got.Code != base.Code || got.Message != base.Message || got.Advice != base.Advice || !errors.Is(got, inner) || base.Details != nil || DetailsOf(got)[BootDiagDir] != "saved" || DetailsOf(got)[QemuRunning] != "false" {
		t.Fatalf("base %+v, got %+v, details %v", base, got, DetailsOf(got))
	}
}

func TestJoinedStartDetails(t *testing.T) {
	if err := BeforeStart(nil); err != nil || DidNotStart(err) {
		t.Fatal("success got a failure marker")
	}
	one := WithDetails(New(LaunchFailed, "one"), map[string]string{"first": "one", "both": "left", "outer": "inner"})
	two := WithDetails(New(Busy, "two"), map[string]string{"second": "two", "both": "right"})
	err := WithDetail(Wrap(LaunchFailed, errors.Join(BeforeStart(one), fmt.Errorf("rollback: %w", two)), "start"), "outer", "outer")
	got := DetailsOf(err)
	if !DidNotStart(err) || len(got) != 4 || got["first"] != "one" || got["second"] != "two" || got["both"] != "left" || got["outer"] != "outer" {
		t.Fatalf("lost error information: %v", got)
	}
}

func TestBootResult(t *testing.T) {
	base := New(LaunchFailed, "exited").WithAdvice("retry")
	tagged := WithBootResult(base, BootResultEmulatorExitedBeforeBoot)
	if base == tagged || BootResultOf(base) != "" || BootResultOf(tagged) != BootResultEmulatorExitedBeforeBoot {
		t.Fatalf("WithBootResult mutated original or lost tag: base=%q tagged=%q", BootResultOf(base), BootResultOf(tagged))
	}
	if tagged.Code != LaunchFailed || tagged.Advice != "retry" || DetailsOf(tagged) != nil {
		t.Fatalf("public fields changed: %+v details=%v", tagged, DetailsOf(tagged))
	}

	// Preserved across WithDetail / WithDetails and Wrap with the same Code.
	withDetails := WithDetails(tagged, map[string]string{InstanceStatus: "offline"})
	if BootResultOf(withDetails) != BootResultEmulatorExitedBeforeBoot || DetailsOf(withDetails)[InstanceStatus] != "offline" {
		t.Fatalf("lost through WithDetails: %q %v", BootResultOf(withDetails), DetailsOf(withDetails))
	}
	wrappedSame := Wrap(LaunchFailed, fmt.Errorf("ctx: %w", withDetails), "outer")
	if BootResultOf(wrappedSame) != BootResultEmulatorExitedBeforeBoot {
		t.Fatalf("lost through same-code Wrap: %q", BootResultOf(wrappedSame))
	}

	// Outer tag overrides inner tag for the same Code.
	overridden := WithBootResult(wrappedSame, BootResultKernelSUSetupFailed)
	if BootResultOf(overridden) != BootResultKernelSUSetupFailed {
		t.Fatalf("outer tag did not win: %q", BootResultOf(overridden))
	}

	// Changing Code in an outer Wrap must not inherit an inner sub-code of a different Code.
	wrappedOther := Wrap(Internal, WithBootResult(New(PrecheckFailed, "disk"), BootResultPrecheckDisk), "internal")
	if BootResultOf(wrappedOther) != "" {
		t.Fatalf("leaked across Code change: %q", BootResultOf(wrappedOther))
	}

	if WithBootResult(nil, BootResultPrecheckDisk) != nil || BootResultOf(nil) != "" || BootResultOf(errors.New("plain")) != "" {
		t.Fatal("nil or plain error should have no boot result")
	}
}

func TestOutputOf(t *testing.T) {
	inner := New(Internal, "inner").WithOutput("one")
	err := Wrap(Internal, errors.Join(fmt.Errorf("wrapped: %w", inner), New(Internal, "other").WithOutput("two")), "message").WithAdvice("advice").WithOutput("outer")
	if err.Error() != "message。advice" || OutputOf(WithDetail(err, Reason, "test")) != "outer\none\ntwo" ||
		LogText(err) != "message。advice\nouter\none\ntwo" || OutputOf(nil) != "" {
		t.Fatal(LogText(err))
	}
}

func TestWrapCause(t *testing.T) {
	known := WrapCause(Timeout, New(InsufficientMemory, "电脑内存不足").WithAdvice("关闭其他程序").WithOutput("raw"), "实例 %d 未能重新开机：%s", 3)
	if known.Code != Timeout || known.Message != "实例 3 未能重新开机：电脑内存不足" || known.Advice != "关闭其他程序" || OutputOf(known) != "raw" {
		t.Errorf("known cause: %+v, output %q", known, OutputOf(known))
	}
	raw := WrapCause(Internal, errors.New("open C:\\x: denied"), "实例 %d 未能重新开机：%s", 3)
	if raw.Message != "实例 3 未能重新开机：没能识别原因" || OutputOf(raw) != "open C:\\x: denied" {
		t.Errorf("raw cause: %+v, output %q", raw, OutputOf(raw))
	}
}
