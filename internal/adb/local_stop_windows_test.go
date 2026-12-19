package adb

import (
	"reflect"
	"testing"

	"modavd/internal/host"
)

func TestStopOwnedServersPinsHostAndRejectsAmbiguousOwner(t *testing.T) {
	t.Setenv("ANDROID_ADB_SERVER_ADDRESS", "other.invalid")
	t.Setenv("ADB_SERVER_SOCKET", "tcp:other.invalid:20050")
	want := []string{"-H", "127.0.0.1", "-P", "20050", "kill-server"}
	if got := rootMoveStopArgs(20050); !reflect.DeepEqual(got, want) {
		t.Fatalf("remote environment could steer the stop: %q", got)
	}
	if _, _, err := uniqueRootMoveListener([]host.Listener{{Port: 20050, PID: 40}, {Port: 20050, PID: 41}}, 20050); err == nil {
		t.Fatal("accepted distinct listener owners on the same port")
	}
	if pid, ok, err := uniqueRootMoveListener([]host.Listener{{Port: 20050, PID: 40}, {Port: 20050, PID: 40}}, 20050); err != nil || !ok || pid != 40 {
		t.Fatalf("same-owner dual stack: %d %t %v", pid, ok, err)
	}
}
