//go:build linux

package guestctl

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/preinit"
)

const (
	adbKeyEnv = "MODAVD_ADB_KEY"
	adbKeys   = "/data/misc/adb/adb_keys"

	systemUID    = 1000
	adbKeysLabel = "u:object_r:adb_keys_file:s0"

	dataWait = 90 * time.Second
	bootWait = 15 * time.Minute // a first boot on a slow computer takes minutes
)

// Env is what the first program of the ramdisk hands to this one. That one reads the file: the ramdisk is emptied soon.
func Env(root string) []string {
	b, _ := os.ReadFile(filepath.Join(root, preinit.ADBKeyFile))
	if key := ADBKey(string(b)); key != "" {
		return []string{adbKeyEnv + "=" + key}
	}
	return nil
}

// keepADBKey has Android trust the computer's adb. It adds that one key and never touches another.
func keepADBKey(key string) {
	if key = ADBKey(key); key == "" || !wait(dataWait, 100*time.Millisecond, dataReady) ||
		getprop("ro.crypto.state") == "encrypted" {
		return
	}
	// The framework takes over the keys in the file when it starts. While it does, the file is its own.
	if systemServer() == 0 {
		addADBKey(key)
	}
	if !wait(bootWait, time.Second, booted) {
		return
	}
	// By default the framework drops a key that was not used for a week, also right after its start. The manager turns
	// that off as well, but through adb, which such a key no longer opens.
	_, _ = run(10*time.Second, androidEnv(), "/system/bin/settings", "put", "global", "adb_allowed_connection_time", "0")
	addADBKey(key)
}

// dataReady: init has mounted /data for good and the image has written the emulator's key, which it does only when
// there is no adb_keys yet. Before that, init may still unmount /data to check it, so nothing may touch it.
func dataReady() bool {
	mounts, _ := os.ReadFile("/proc/thread-self/mountinfo")
	return bytes.Contains(mounts, []byte(" /data ")) &&
		(getprop("init.svc.ranchu-adb-setup") == "stopped" || getprop("init.svc.zygote") == "running")
}

func booted() bool { return getprop("sys.boot_completed") == "1" }

func wait(limit, step time.Duration, done func() bool) bool {
	for end := time.Now().Add(limit); !done(); time.Sleep(step) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

func addADBKey(key string) {
	var added bool
	err := inInit(func() (err error) {
		added, err = addKeyTo(adbKeys, key, func(fd int) error { return own(fd, systemUID, shellUID, 0o640, adbKeysLabel) })
		return err
	})
	switch {
	case err != nil:
		kmsg("adb key not added: " + err.Error())
	case added:
		kmsg("adb key added")
	}
}

func addKeyTo(path, key string, own func(fd int) error) (added bool, err error) {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	content, added := withADBKey(old, key)
	if !added {
		return false, nil
	}
	return true, replaceFile(path, content, own)
}

// replaceFile puts a complete file in place of path, or leaves path as it is. own gives it its owner, mode and label.
func replaceFile(path string, content []byte, own func(fd int) error) error {
	tmp := path + ".modavd"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err = errors.Join(err, own(int(f.Fd())), f.Sync(), f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func own(fd, uid, gid int, mode uint32, label string) error {
	return errors.Join(unix.Fchown(fd, uid, gid), unix.Fchmod(fd, mode),
		unix.Fsetxattr(fd, "security.selinux", append([]byte(label), 0), 0))
}

// inInit calls do in init's mount namespace.
func inInit(do func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // for enterInit; the thread ends with this goroutine
		if err := enterInit(); err != nil {
			done <- err
			return
		}
		done <- do()
	}()
	return <-done
}

func kmsg(text string) { _ = os.WriteFile("/dev/kmsg", []byte("<6>modavd: "+text+"\n"), 0) }
