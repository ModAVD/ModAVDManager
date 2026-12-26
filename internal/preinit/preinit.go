// Package preinit saves the first-stage init of Android 17 two waits of one second.
//
// The vbmeta of the emulator's image chains to the partition "system". That is a logical partition inside "super", but
// libfs_avb first looks for /dev/block/by-name/system, waits a second for it, and only then takes the logical one. It
// does so twice in every boot. NameSystemPartition gives the logical partition that name as soon as it exists and takes
// the name away again after the root has been switched. libfs_avb reads and verifies the same bytes as before.
package preinit

import (
	"os"
	"path/filepath"
	"time"
)

// Next names what runs after modavd-preinit in the root of the ramdisk: ksuinit, which starts the stock init. The
// second one is for a ramdisk that has lost ksuinit.
var Next = []string{"init.ksu", "init.real"}

const (
	device = "dev/block/dm-0" // first-stage init creates "system" first
	byName = "dev/block/by-name"
	step   = 2 * time.Millisecond
	limit  = 30 * time.Second
)

// NameSystemPartition does the work below root ("/" in the guest) and returns when the name is gone again, or when the
// partition has not turned up in time.
func NameSystemPartition(root string) { nameSystemPartition(root, limit) }

func nameSystemPartition(root string, limit time.Duration) {
	path := func(name string) string { return filepath.Join(root, name) }
	wait := func(done func() bool) bool {
		for end := time.Now().Add(limit); !done(); time.Sleep(step) {
			if time.Now().After(end) {
				return false
			}
		}
		return true
	}
	var dir *os.Root
	if !wait(func() bool {
		name, err := os.ReadFile(path("sys/block/dm-0/dm/name"))
		if err != nil || string(name) != "system\n" {
			return false
		}
		if _, err := os.Lstat(path(device)); err != nil {
			return false
		}
		dir, err = os.OpenRoot(path(byName))
		return err == nil
	}) {
		return
	}
	defer dir.Close()
	// A partition that really has this name stays what it is.
	if dir.Symlink("/"+device, "system") != nil {
		return
	}
	// Switching the root moves /dev away from this process, which keeps the old root. The open directory still leads to it.
	wait(func() bool { _, err := os.Lstat(path(device)); return err != nil })
	_ = dir.Remove("system")
}
