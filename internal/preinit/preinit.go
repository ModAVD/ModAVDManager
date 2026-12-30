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

// ADBKeyFile holds the public key of the computer's adb in the root of the ramdisk (ModAVD/ModAVD#1079). The guest
// program (internal/guestctl) adds it to the keys Android trusts, before Android's framework starts.
const ADBKeyFile = "modavd_adb_key"

const (
	blocks = "sys/block"
	device = "dev/block/dm-0" // first-stage init creates "system" first
	byName = "dev/block/by-name"
	step   = 2 * time.Millisecond
	limit  = 30 * time.Second
)

// NameSystemPartition does the work below root ("/" in the guest) and returns when the root has been switched, or when
// that takes too long. Switching the root moves /sys and /dev away from this process, which keeps the old root.
func NameSystemPartition(root string) { nameSystemPartition(root, limit) }

func nameSystemPartition(root string, limit time.Duration) {
	there := func(name string) bool {
		_, err := os.Lstat(filepath.Join(root, name))
		return err == nil
	}
	end := time.Now().Add(limit)
	names := openNames(root)
	for mounted := false; names == nil; names = openNames(root) {
		now := there(blocks)
		if mounted && !now || time.Now().After(end) {
			return // an image without this partition
		}
		mounted = now
		time.Sleep(step)
	}
	defer names.Close()
	// A partition that really has this name stays what it is.
	if names.Symlink("/"+device, "system") != nil {
		return
	}
	for end := time.Now().Add(limit); there(device); time.Sleep(step) {
		if time.Now().After(end) {
			return // first-stage init may still need the name
		}
	}
	// The open directory has moved along with /dev.
	_ = names.Remove("system")
}

// openNames opens the directory of the partition names once the logical partition "system" exists.
func openNames(root string) *os.Root {
	name, err := os.ReadFile(filepath.Join(root, blocks, "dm-0/dm/name"))
	if err != nil || string(name) != "system\n" {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(root, device)); err != nil {
		return nil
	}
	dir, err := os.OpenRoot(filepath.Join(root, byName))
	if err != nil {
		return nil
	}
	return dir
}
