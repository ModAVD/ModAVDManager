//go:build linux

package guestctl

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// retryDigitalis takes the marker of an unfinished boot away before KernelSU runs the module's hook, which starts well
// after /data is there. When this comes too late, the boot is on the Google translator, as without this program.
func retryDigitalis(cmdline string) {
	id := digitalisTry(cmdline)
	if id == "" || !wait(dataWait, 10*time.Millisecond, dataMounted) {
		return
	}
	var cleared bool
	err := inInit(func() (err error) { cleared, err = clearDigitalisStarting(DigitalisModule, id); return err })
	switch {
	case err != nil:
		kmsg("digitalis marker not cleared: " + err.Error())
	case cleared:
		kmsg("digitalis marker cleared")
	}
}

// dataMounted: init has mounted /data for good. Before that it mounts and unmounts it once to check it; it sets the
// property after both.
func dataMounted() bool {
	mounts, _ := os.ReadFile("/proc/thread-self/mountinfo")
	return bytes.Contains(mounts, []byte(" /data ")) && getprop("ro.crypto.state") != ""
}

// clearDigitalisStarting removes the marker once for each launch. When Digitalis brings Android down and the guest
// starts again by itself, the command line is still the same: that marker has to stay.
func clearDigitalisStarting(module, id string) (cleared bool, err error) {
	if _, err := os.Stat(module); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	tried := filepath.Join(module, digitalisTried)
	if last, _ := os.ReadFile(tried); string(last) == id {
		return false, nil
	}
	if err := replaceFile(tried, []byte(id), func(int) error { return nil }); err != nil {
		return false, err
	}
	err = os.Remove(filepath.Join(module, DigitalisStarting))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
