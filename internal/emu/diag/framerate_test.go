package diag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/framerate"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

const frameRateDump = "statsStart = 100\nstatsEnd = 160\nlayerName = SurfaceView[com.example.game/.Main](BLAST)#7\n" +
	"totalFrames = 1800\npresent2present histogram is as below:\n33ms=1790 120ms=2\n"

// frameRateRun feeds RecordFrameRate one tick per answer and returns the commands it sent and the lines it wrote. The
// channel is unbuffered, and a tick that was taken is dealt with before RecordFrameRate looks at ctx again.
func frameRateRun(t *testing.T, s *Service, answers []func() (string, error)) (commands []string, lines []framerate.Sample) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks, done := make(chan time.Time), make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		s.RecordFrameRate(ctx, 3, host.Process{PID: 42}, func(_ context.Context, command string) (string, error) {
			commands = append(commands, command)
			if command == framerate.StartCommand {
				return "", nil
			}
			answer := answers[0]
			answers = answers[1:]
			return answer()
		}, ticks)
	}()
	for k := range len(answers) {
		ticks <- start.Add(time.Duration(k+1) * time.Minute)
	}
	cancel()
	<-done
	b, err := os.ReadFile(filepath.Join(s.Root.LogsDir(), "mas_3-fps.log"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		var x framerate.Sample
		if err := json.Unmarshal([]byte(line), &x); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		lines = append(lines, x)
	}
	return commands, lines
}

func TestRecordFrameRate(t *testing.T) {
	s := &Service{Root: &root.Root{Dir: testutil.TempDir(t)}}
	dump := func() (string, error) { return frameRateDump, nil }
	commands, lines := frameRateRun(t, s, []func() (string, error){
		dump,
		func() (string, error) { return "", errors.New("device offline") },
		func() (string, error) { return "Can't find service: SurfaceFlinger\n", nil },
		dump,
	})
	want := []string{framerate.StartCommand, framerate.RecordCommand, framerate.RecordCommand, framerate.RecordCommand, framerate.RecordCommand}
	if strings.Join(commands, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands %q", commands)
	}
	if len(lines) != 2 {
		t.Fatalf("%d lines, want one for each answered tick: %+v", len(lines), lines)
	}
	if l := lines[1]; l.QemuPID != 42 || l.WindowS != 60 || len(l.Apps) != 1 ||
		l.Apps[0] != (framerate.App{App: "com.example.game", Frames: 1800, FPS: 30, P50MS: 33, P95MS: 33, Slow: 2, MaxMS: 120}) {
		t.Errorf("line %+v", l)
	}
}

// The problem report must see the recording before its first line, a minute after the boot, and while the guest does not
// answer; and neither side clears the statistics while the other one uses them.
func TestRecordFrameRateSharesTimestats(t *testing.T) {
	s := &Service{Root: &root.Root{Dir: testutil.TempDir(t)}}
	dir := s.Root.LogsDir()
	path := filepath.Join(dir, "mas_3-fps.log")
	recording := func() bool {
		st, err := os.Stat(path)
		return err == nil && framerate.Recording(st.ModTime(), time.Now())
	}
	// record runs a recording of a guest that never answers for the given ticks; beforeLast, if any, is called before the
	// last one, when every command until then has run.
	record := func(ticks int, beforeLast func()) (commands int) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ch, ran, done := make(chan time.Time), make(chan struct{}, ticks+1), make(chan struct{})
		go func() {
			defer close(done)
			s.RecordFrameRate(ctx, 3, host.Process{PID: 42}, func(_ context.Context, command string) (string, error) {
				defer func() { ran <- struct{}{} }()
				commands++
				if !recording() {
					t.Errorf("%q ran while the log did not say that a recording runs", command)
				}
				return "", errors.New("device offline")
			}, ch)
		}()
		for k := range ticks {
			if k == ticks-1 && beforeLast != nil {
				for range ticks { // the start and the ticks so far
					<-ran
				}
				beforeLast()
			}
			ch <- time.Now()
		}
		cancel()
		<-done
		return commands
	}

	if n := record(3, func() {
		old := time.Now().Add(-time.Hour) // as if the guest had been silent for long
		if err := os.Chtimes(path, old, old); err != nil {
			t.Error(err)
		}
	}); n != 4 || !recording() {
		t.Errorf("%d commands, want the start and three ticks; recording=%t", n, recording())
	}

	lock, free, err := host.TryLock(framerate.LockPath(dir, "mas_3"))
	if err != nil || !free {
		t.Fatalf("lock: free=%t err=%v", free, err)
	}
	defer lock.Unlock()
	if n := record(2, nil); n != 0 {
		t.Errorf("%d commands while the problem report held the statistics", n)
	}
}
func TestFrameRateLogRotates(t *testing.T) {
	path := filepath.Join(testutil.TempDir(t), "mas_3-fps.log")
	if err := os.WriteFile(path, make([]byte, FrameRateLogMax), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := appendFrameRate(path, framerate.Sample{QemuPID: 1}); err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(path + ".1")
	if err != nil || old.Size() != FrameRateLogMax {
		t.Fatalf("the full log was not kept as .1: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"time":"","qemu_pid":1,"window_s":0}`+"\n" {
		t.Errorf("new log %q", b)
	}
}
