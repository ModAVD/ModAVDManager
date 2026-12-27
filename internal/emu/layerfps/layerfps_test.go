package layerfps

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

const testLayer = "2ab SurfaceView[org.example.demo/org.example.demo.Play$Inner](BLAST)#98"
const testIdentity = "42\nBackground for " + testLayer + "\nRequestedLayerState{" + testLayer + " parentId=99}"

func top(panel int) string {
	return fmt.Sprintf("topResumedActivity=ActivityRecord{fe10 u0 org.example.demo/.Play$Inner t31}\nmActiveSfDisplayMode={peakRefreshRate=%d, vsyncRate=%d}\nmActiveRenderFrameRate=%d", panel, panel, panel)
}

// Simulate a rotating SF ring. Timestamps for desired and ready are
// deliberately unrelated to actual presentation, and the head repeats.
func stream(panel, hz, activeCS int) string {
	step := 30
	if panel > 240 {
		step = 15
	}
	var b strings.Builder
	for cs := 0; cs <= 300; cs += step {
		fmt.Fprintf(&b, "@%.2f\n%d\n", 100+float64(cs)/100, int(math.Round(1e9/float64(panel))))
		k := hz * min(cs, activeCS) / 100
		for i := k; i >= k-122; i-- {
			fmt.Fprintf(&b, "123\t%d\t7\n", int64(100e9)+int64(math.Round(float64(i)*1e9/float64(hz))))
		}
		fmt.Fprintf(&b, "0 0 0\n0 -1 0\n0 9223372036854775807 0\n0 %d 0\n!%.2f\n", int64(100e9)+int64(math.Round(float64(k)*1e9/float64(hz))), 100+float64(cs)/100)
	}
	return b.String()
}

func replay(t *testing.T, panel int, values ...string) (Result, error) {
	t.Helper()
	calls := 0
	return Measure(t.Context(), func(ctx context.Context, cmd string, timeout time.Duration) (string, error) {
		if calls >= len(values) {
			t.Fatal("extra call")
		}
		if calls == 2 {
			duration := "0.300"
			if panel > 240 {
				duration = "0.150"
			}
			if !strings.Contains(cmd, "--latency '"+testLayer+"'") || !strings.Contains(cmd, "sleep "+duration) {
				t.Fatalf("unexpected sampling command %q", cmd)
			}
		}
		calls++
		return values[calls-1], nil
	})
}

func TestSteadyAndTailStall(t *testing.T) {
	for _, tc := range []struct{ panel, hz, activeCS, want int }{{60, 60, 300, 60}, {144, 60, 300, 60}, {144, 144, 300, 144}, {240, 120, 300, 120}, {500, 500, 300, 500}, {144, 144, 50, 24}} {
		f := top(tc.panel)
		raw := strings.ReplaceAll(stream(tc.panel, tc.hz, tc.activeCS), "\n", "\r\n")
		r, err := replay(t, tc.panel, f, testIdentity, raw, f, testIdentity)
		if err != nil || r.Presented != tc.want*3 || r.DisplayHz != float64(tc.panel) || r.PresentFPS != float64(tc.want) || r.FPSLow >= r.PresentFPS || r.FPSHigh <= r.PresentFPS || r.Intervals != r.Presented-1 || math.Abs(r.P95MS-1000/float64(tc.hz)) > .000002 {
			t.Fatalf("case %#v: %#v %v", tc, r, err)
		}
	}
}

func TestRejectSessionChange(t *testing.T) {
	f := top(144)
	for name, changed := range map[string][2]string{
		"another activity": {strings.Replace(f, "Play", "Menu", 1), testIdentity},
		"another token":    {strings.Replace(f, "fe10", "fe11", 1), testIdentity},
		"another user":     {f + "\ntopResumedActivity=ActivityRecord{bb11 u10 org.example.demo/.Play t44}", testIdentity},
		"panel":            {top(120), testIdentity},
		"no layer":         {f, "42"},
		"two layers":       {f, testIdentity + "\n" + testLayer},
		"another layer":    {f, strings.ReplaceAll(testIdentity, "#98", "#111")},
		"another process":  {f, strings.Replace(testIdentity, "42", "43", 1)},
		"multiple pids":    {f, "43 " + testIdentity},
		"invalid package":  {strings.Replace(f, "demo/", "demo'/", 1), testIdentity},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := replay(t, 144, f, testIdentity, stream(144, 60, 300), changed[0], changed[1])
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestRejectBrokenStream(t *testing.T) {
	f := top(144)
	raw := stream(144, 60, 300)
	before, after, _ := strings.Cut(raw, "@100.30")
	missing := before + "@100.30" + strings.Replace(after, "100000000000", "0", 1)
	for name, s := range map[string]string{
		"no output":       "",
		"truncated":       raw[:len(raw)-6],
		"mode":            strings.Replace(raw, "6944444", "8333333", 1),
		"clock":           strings.Replace(raw, "@100.30", "@100.01", 1),
		"gap":             missing,
		"stale":           stream(144, 60, 0),
		"malformed":       strings.Replace(raw, "123\t", "x ", 1),
		"impossible rate": stream(144, 240, 300),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := replay(t, 144, f, testIdentity, s, f, testIdentity)
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestShellFailure(t *testing.T) {
	_, err := Measure(t.Context(), func(context.Context, string, time.Duration) (string, error) { return "", context.DeadlineExceeded })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestLateFenceIsCountedOnce(t *testing.T) {
	// A pending marker in poll 2 becomes a valid older timestamp in poll 3.
	// Several subsequent rings repeat that timestamp.
	raw := strings.Replace(stream(144, 60, 300), "123\t100283333333\t7", "123\t9223372036854775807\t7", 1)
	r, err := parse(raw, 11, target{display: 144})
	if err != nil || r.Presented != 180 || r.PresentFPS != 60 || r.Intervals != 179 {
		t.Fatalf("late fence: %#v, %v", r, err)
	}
}

func TestRejectPresentsOutsideSample(t *testing.T) {
	// A corrupted row brings in a timestamp far beyond the observed time
	// window. The count alone is still below the panel limit.
	raw := strings.Replace(stream(144, 60, 300), "123\t103000000000\t7", "123\t109000000000\t7", 1)
	if r, err := parse(raw, 11, target{display: 144}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("out-of-window present: %#v, %v", r, err)
	}
}

func TestRejectAnotherResumedWindow(t *testing.T) {
	f := top(144)
	for _, sep := range []string{": ", "="} {
		multi := f + "\nmResumedActivity" + sep + "ActivityRecord{fe11 u0 org.example.other/.Play t32}"
		if r, err := replay(t, 144, multi, testIdentity, stream(144, 60, 300), multi, testIdentity); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("multiple resumed windows: %#v, %v", r, err)
		}
	}
	same := f + "\nmResumedActivity: ActivityRecord{fe10 u0 org.example.demo/.Play$Inner t31}"
	if _, err := replay(t, 144, same, testIdentity, stream(144, 60, 300), same, testIdentity); err != nil {
		t.Fatal(err)
	}
}

func TestGuestClockBounds(t *testing.T) {
	raw := stream(144, 60, 300)
	raw = strings.Replace(raw, "@100.00", "@99.96", 1)
	raw = strings.Replace(raw, "!103.00", "!103.08", 1)
	r, err := parse(raw, 11, target{display: 144})
	if err != nil || math.Abs(r.Seconds-3.06) > 1e-6 || math.Abs(r.FPSLow-180/3.13) > 1e-6 || math.Abs(r.FPSHigh-180/2.99) > 1e-6 {
		t.Fatalf("guest timing bounds: %#v, %v", r, err)
	}
}
