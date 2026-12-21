//go:build windows

package win

import (
	"errors"
	"testing"
)

// TestWithoutErrorDialogsSetsAndRestores: fn runs with the hard-error boxes off and the previous
// process error mode is back afterwards, also when fn fails.
func TestWithoutErrorDialogsSetsAndRestores(t *testing.T) {
	want := uint32(SemFailCriticalErrors | SemNoGPFaultErrorBox | SemNoOpenFileErrorBox)
	before := GetErrorMode()
	var during uint32
	if err := WithoutErrorDialogs(func() error {
		during = GetErrorMode()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if during&want != want {
		t.Errorf("error mode during fn = %#x, want the flags %#x set", during, want)
	}
	if after := GetErrorMode(); after != before {
		t.Errorf("error mode after fn = %#x, want the previous %#x", after, before)
	}

	boom := errors.New("boom")
	if err := WithoutErrorDialogs(func() error { return boom }); !errors.Is(err, boom) {
		t.Errorf("fn's error = %v, want %v", err, boom)
	}
	if after := GetErrorMode(); after != before {
		t.Errorf("error mode after a failed fn = %#x, want the previous %#x", after, before)
	}
}
