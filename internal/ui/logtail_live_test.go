package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"modavd/internal/adb"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

const (
	liveSerial  = "emulator-31200"
	adbSecret   = "private diagnostic details"
	readAll     = "logcat -d -v threadtime -b main,system,crash,events -t "
	readCrash   = "logcat -d -v threadtime -b crash -t "
	readUnity   = "logcat -d -v threadtime -b main -s CRASH:E"
	unityFailed = "--------- logcat -b main -s CRASH:E failed\n"
)

// logBackend is one instance whose logcat commands answer with output, in order.
type logBackend struct {
	backend
	t        *testing.T
	fileOnly bool // a host that keeps logcat files: live_logcat_supported is false
	info     emu.InstanceInfo
	infoErr  error
	output   []string
	failAt   int  // the command that fails, counted from 1
	hang     bool // the failing command runs into its deadline
	calls    []string
}

func (b *logBackend) RootInfo() emu.RootInfo { return emu.RootInfo{LiveLogcatSupported: !b.fileOnly} }

func (b *logBackend) Info(context.Context, int) (*emu.InstanceInfo, error) {
	if b.infoErr != nil {
		return nil, b.infoErr
	}
	return &b.info, nil
}

func (b *logBackend) AdbRun(ctx context.Context, opt adb.RunOptions, args ...string) adb.Result {
	b.t.Helper()
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > liveReadTimeout || opt.Timeout != liveReadTimeout || opt.Serial != liveSerial {
		b.t.Errorf("logcat needs a deadline and the instance's own serial: %+v", opt)
	}
	b.calls = append(b.calls, strings.Join(args, " "))
	if len(b.calls) == b.failAt {
		if b.hang {
			<-ctx.Done()
		}
		return adb.Result{Code: 1, Out: adbSecret}
	}
	if len(b.calls) > len(b.output) {
		b.t.Fatalf("unexpected command %q", b.calls)
	}
	io.WriteString(opt.Stdout, b.output[len(b.calls)-1])
	return adb.Result{}
}

func booted() emu.InstanceInfo {
	return emu.InstanceInfo{Index: 0, Running: true, Booted: true, Serial: liveSerial}
}

func TestLiveLog(t *testing.T) {
	off := emu.InstanceInfo{Serial: liveSerial}
	booting := booted()
	booting.Booted = false
	gone := errs.New(errs.NotFound, "missing")
	for _, tc := range []struct {
		name, query string
		b           logBackend
		saved       bool // a saved logcat of the instance
		status      int
		want        string // the text, or the error code
		calls       []string
	}{
		{name: "logcat", query: "kind=logcat&lines=2", b: logBackend{info: booted(), output: []string{"older\nline1\nline2\n"}},
			status: 200, want: "line1\nline2\n", calls: []string{readAll + "2"}},
		{name: "running, not the saved one", query: "kind=logcat", saved: true, b: logBackend{info: booted(), output: []string{"now\n"}},
			status: 200, want: "now\n", calls: []string{readAll + "300"}},
		{name: "running and failed, not the saved one", query: "kind=logcat", saved: true, b: logBackend{info: booted(), failAt: 1},
			status: 500, want: errs.Internal, calls: []string{readAll + "300"}},
		{name: "booting", query: "kind=logcat", b: logBackend{info: booting, output: []string{"early\n"}},
			status: 200, want: "early\n", calls: []string{readAll + "300"}},
		{name: "booting, no adb yet", query: "kind=logcat", b: logBackend{info: booting, failAt: 1},
			status: 422, want: errs.NotReady, calls: []string{readAll + "300"}},
		{name: "off", query: "kind=logcat", b: logBackend{info: off}, status: 422, want: errs.NotReady},
		{name: "off, saved", query: "kind=logcat", saved: true, b: logBackend{info: off}, status: 200, want: "saved\n"},
		{name: "deleted", query: "kind=logcat", b: logBackend{infoErr: gone}, status: 404, want: errs.NotFound},
		{name: "deleted, saved", query: "kind=logcat", saved: true, b: logBackend{infoErr: gone}, status: 200, want: "saved\n"},
		{name: "unknown state", query: "kind=logcat", saved: true, b: logBackend{infoErr: errs.New(errs.Internal, "x")}, status: 500, want: errs.Internal},

		{name: "crash", query: "kind=crash&lines=4", b: logBackend{info: booted(), output: []string{"old\nnative\nstack\n", "old\nUnity\nSIGSEGV\n"}},
			status: 200, want: "native\nstack\nUnity\nSIGSEGV\n", calls: []string{readCrash + "4", readUnity}},
		{name: "crash, one line", query: "kind=crash&lines=1", b: logBackend{info: booted(), output: []string{"native\n", "Unity\n"}},
			status: 200, want: "native\n", calls: []string{readCrash + "1", readUnity}},
		{name: "crash, nothing recorded", query: "kind=crash", b: logBackend{info: booted(), output: []string{"", "--------- beginning of main\n"}},
			status: 200, want: "", calls: []string{readCrash + "300", readUnity}},
		{name: "crash, Unity only", query: "kind=crash", b: logBackend{info: booted(), output: []string{"", "--------- beginning of main\nSIGSEGV\n"}},
			status: 200, want: "--------- beginning of main\nSIGSEGV\n", calls: []string{readCrash + "300", readUnity}},
		{name: "crash, main failed", query: "kind=crash", b: logBackend{info: booted(), output: []string{"native\n"}, failAt: 2},
			status: 200, want: "native\n" + unityFailed, calls: []string{readCrash + "300", readUnity}},
		{name: "crash, main failed and nothing else", query: "kind=crash", b: logBackend{info: booted(), output: []string{""}, failAt: 2},
			status: 500, want: errs.Internal, calls: []string{readCrash + "300", readUnity}},
		{name: "crash, failed", query: "kind=crash", b: logBackend{info: booted(), failAt: 1}, status: 500, want: errs.Internal, calls: []string{readCrash + "300"}},
		{name: "crash, off", query: "kind=crash", saved: true, b: logBackend{info: off}, status: 422, want: errs.NotReady},
		{name: "crash, deleted", query: "kind=crash", saved: true, b: logBackend{infoErr: gone}, status: 404, want: errs.NotFound},

		{name: "emulator asks no instance", query: "kind=emulator", b: logBackend{infoErr: errs.New(errs.Internal, "x")}, status: 200, want: "emulator\n"},
		{name: "other kind", query: "kind=crash%20-c", b: logBackend{info: booted()}, status: 400, want: errs.InvalidArgument},
		{name: "no lines", query: "kind=logcat&lines=0", b: logBackend{info: booted()}, status: 400, want: errs.InvalidArgument},
		{name: "too many lines", query: "kind=crash&lines=10001", b: logBackend{info: booted()}, status: 400, want: errs.InvalidArgument},

		// Windows and macOS
		{name: "files only, crash", query: "kind=crash", saved: true, b: logBackend{fileOnly: true, info: booted()}, status: 400, want: errs.InvalidArgument},
		{name: "files only, logcat", query: "kind=logcat", saved: true, b: logBackend{fileOnly: true, info: booted()}, status: 200, want: "saved\n"},
		{name: "files only, no file", query: "kind=logcat", b: logBackend{fileOnly: true, info: off}, status: 404, want: errs.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &root.Root{Dir: testutil.TempDir(t)}
			if err := os.MkdirAll(r.LogsDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{"mas_0-20261201-010000.log": "emulator\n"}
			if tc.saved {
				files["logcat-mas_0-20261201-010000.txt"] = "saved\n"
			}
			for name, text := range files {
				if err := os.WriteFile(filepath.Join(r.LogsDir(), name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			tc.b.t = t
			req := httptest.NewRequest("GET", "/api/instances/0/log?"+tc.query, nil)
			req.SetPathValue("i", "0")
			w := httptest.NewRecorder()
			(&server{root: r, mgr: &tc.b}).handleLog(w, req)

			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if w.Code == 200 {
				if got := w.Body.String(); got != tc.want || w.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("got %q, want %q (headers %v)", got, tc.want, w.Header())
				}
			} else {
				var body struct {
					Error struct{ Code, Message, Advice, Output string }
				}
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Code != tc.want {
					t.Fatalf("got %s (%v), want %s", w.Body, err, tc.want)
				}
				if strings.Contains(body.Error.Message+body.Error.Advice, adbSecret) {
					t.Errorf("adb output in the message: %+v", body.Error)
				}
				if tc.b.failAt > 0 && !strings.Contains(body.Error.Output, adbSecret) {
					t.Errorf("adb output is missing from the details: %+v", body.Error)
				}
			}
			if !slices.Equal(tc.b.calls, tc.calls) {
				t.Errorf("ran %q, want %q", tc.b.calls, tc.calls)
			}
			if left, err := os.ReadDir(r.LogsDir()); err != nil || len(left) != len(files) {
				t.Errorf("the read left files behind: %v %v", left, err)
			}
		})
	}
}

func TestLiveLogTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	in := booted()
	s := server{mgr: &logBackend{t: t, info: in, failAt: 1, hang: true}}
	if _, err := s.liveLog(ctx, &in, "logcat", 10); errs.CodeOf(err) != errs.Timeout {
		t.Fatalf("got %v", err)
	}
}

// TestLiveLogByteLimit: at most maxLogTail bytes are kept and returned, cut between two lines, however adb splits them.
func TestLiveLogByteLimit(t *testing.T) {
	tail := func(chunks ...string) string {
		var out tailWriter
		for _, p := range chunks {
			if n, err := io.WriteString(&out, p); n != len(p) || err != nil || out.buf.Len() > maxLogTail+1 {
				t.Fatal(n, err, out.buf.Len())
			}
		}
		return tailText(root.DecodeUTF8Replace(out.buf.Bytes()), maxLogLines, maxLogTail)
	}
	full := strings.Repeat("a", maxLogTail-5) + "\nend\n" // exactly the limit
	for name, tc := range map[string]struct {
		chunks []string
		want   string
	}{
		"fits":                      {[]string{full}, full},
		"whole lines, two writes":   {[]string{"discarded\n", full}, full},
		"whole lines, one write":    {[]string{"discarded\n" + full}, full},
		"inside a line":             {[]string{"first\n", strings.Repeat("x", maxLogTail) + "\n", "tail\xff\n中文\n"}, "tail\uFFFD\n中文\n"},
		"a line longer than it":     {[]string{strings.Repeat("x", maxLogTail+7) + "\n"}, ""},
		"replacements take 3 for 1": {[]string{strings.Repeat("\xff\n", maxLogTail/2)}, strings.Repeat("\uFFFD\n", min(maxLogLines, maxLogTail/4))},
	} {
		got := tail(tc.chunks...)
		if got != tc.want || !utf8.ValidString(got) {
			t.Errorf("%s: kept %d bytes %.40q, want %d", name, len(got), got, len(tc.want))
		}
	}
}

// TestCrashLogSharesBudget: neither source can push the other out, and what one leaves the other gets.
func TestCrashLogSharesBudget(t *testing.T) {
	const kb = 1 << 10
	rows := func(c string, n int) string { return strings.Repeat(strings.Repeat(c, kb-1)+"\n", n) }
	for _, tc := range []struct {
		name          string
		crash, unity  int // KiB read, one line each
		lines         int
		crashN, unitN int // KiB returned
	}{
		{"both too large", 900, 900, 10000, 512, 512},
		{"small main", 1024, 24, 10000, 1000, 24},
		{"small crash", 24, 1024, 10000, 24, 1000},
		{"lines, both", 100, 100, 11, 6, 5},
		{"lines, small main", 100, 2, 10, 8, 2},
		{"lines, small crash", 2, 100, 10, 2, 8},
	} {
		in := booted()
		s := server{mgr: &logBackend{t: t, info: in, output: []string{rows("n", tc.crash), rows("u", tc.unity)}}}
		got, err := s.liveLog(t.Context(), &in, "crash", tc.lines)
		if want := rows("n", tc.crashN) + rows("u", tc.unitN); err != nil || got != want {
			t.Errorf("%s: %d bytes, %d of main, %v; want %d", tc.name, len(got), strings.Count(got, "\nu"), err, len(want))
		}
	}
}
