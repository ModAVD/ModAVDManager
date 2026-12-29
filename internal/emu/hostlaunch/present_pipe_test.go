package hostlaunch

import (
	"reflect"
	"testing"
)

func TestStripPresentPipeEnv(t *testing.T) {
	in := []string{"PATH=keep", "MODAVD_PRESENT_PIPE_READ=42", "modavd_present_pipe_write=43",
		"MODAVD_PRESENT_PIPE_FDS=3,4", "OTHER=keep"}
	want := []string{"PATH=keep", "OTHER=keep"}
	if got := StripPresentPipeEnv(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("reserved values survived: %v", got)
	}
	if len(in) != 5 {
		t.Fatal("mutated original")
	}
}
