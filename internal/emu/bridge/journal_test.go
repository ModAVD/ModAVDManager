package bridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
)

func TestSnapshotPhasesAndPending(t *testing.T) {
	dir := t.TempDir()
	if Pending(dir) || Read(dir) != nil {
		t.Fatal("new directory has a record")
	}
	s := Snapshot{Previous: strings.Repeat("1", 64), Payload: strings.Repeat("2", 64), Retry: true}
	if err := writeSnapshotFixture(dir, s); err != nil {
		t.Fatal(err)
	}
	if got := Read(dir); got == nil || !got.Retry || got.Payload != s.Payload || !Pending(dir) {
		t.Fatalf("round trip: %+v", got)
	}
	s.RetryBoot = true
	if err := writeSnapshotFixture(dir, s); err != nil {
		t.Fatal(err)
	}
	if Read(dir) != nil || !Pending(dir) {
		t.Fatal("invalid phases must still pend, without producing a valid record")
	}
	if err := os.WriteFile(filepath.Join(dir, PendingFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if Read(dir) != nil || !Pending(dir) {
		t.Fatal("broken record became an absent record")
	}
}

// Advice must work with the Play Store and GLES 3.2 enabled.
func TestBridgeUpdateRecovery(t *testing.T) {
	s := UpdateAdvice(3, "")
	if strings.Contains(s, "uninstall") {
		t.Fatal(s)
	}
	for _, want := range []string{"正常关机", "实例 3", "恢复更新前的执行桥"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q not in %q", want, s)
		}
	}
	if strings.Contains(s, "日志") {
		t.Errorf("no log file, yet: %q", s)
	}
	if s := UpdateAdvice(3, `C:\ModAVD\logs\b.log`); !strings.HasSuffix(s, `C:\ModAVD\logs\b.log`) {
		t.Errorf("log file not named: %q", s)
	}
}

func writeSnapshotFixture(dir string, s Snapshot) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, PendingFile), b, 0o644)
}

func TestRetryRequiresStructuredCause(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{errs.New(errs.Timeout, "port_in_use"), false},
		{errs.WithDetail(errs.New(errs.Timeout, "test"), errs.Reason, "port_in_use"), true},
		{errs.Wrap(errs.Canceled, context.DeadlineExceeded, "deadline"), false},
		{errs.New(errs.PortConflict, "test"), true},
	} {
		if got := RetryableBootFailure(tt.err); got != tt.want {
			t.Fatalf("retry=%v want %v for %v", got, tt.want, tt.err)
		}
	}
}
