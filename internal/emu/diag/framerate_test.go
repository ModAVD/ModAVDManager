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

// frameRateRun feeds RecordFrameRate one tick per answer and returns the commands it sent and the lines it wrote.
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
	// The channel is unbuffered: one more accepted tick means that the last answer has been dealt with.
	lock, free, err := host.TryLock(framerate.LockPath(s.Root.LogsDir(), root.AvdName(3)))
	for deadline := time.Now().Add(5 * time.Second); err == nil && !free && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
		lock, free, err = host.TryLock(framerate.LockPath(s.Root.LogsDir(), root.AvdName(3)))
	}
	if err != nil || !free {
		t.Fatalf("lock: free=%t err=%v", free, err)
	}
	ticks <- start.Add(time.Hour)
	cancel()
	<-done
	lock.Unlock()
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
	// Four ticks; the fifth (frameRateRun's own) finds the lock taken and does not touch the guest's statistics.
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
