//go:build windows

package disk

import "testing"

func TestParseDataSize(t *testing.T) {
	out := "dev: /dev/block/dm-40\r\ndevice: 103079215104\r\nBlock count:              16777216\r\nBlock size:               4096\r\n"
	got, ok := ParseDataSize(out)
	if !ok || got != (DataSize{Dev: "/dev/block/dm-40", Device: 103079215104, FSSize: 68719476736}) {
		t.Fatalf("got %+v %v", got, ok)
	}
	if got.Device-got.FSSize < DataGrowMin {
		t.Fatal("32 GB of slack not seen as growable")
	}
	same, _ := ParseDataSize("dev: /dev/block/dm-40\ndevice: 68719476736\nBlock count: 16777216\nBlock size: 4096\n")
	if same.Device-same.FSSize >= DataGrowMin {
		t.Fatal("no slack seen as growable")
	}
	for _, bad := range []string{
		"",
		"dev: \ndevice: \n",
		"dev: /dev/block/dm-40\ndevice: 1\n",
		"dev: /dev/block/dm-40; reboot\ndevice: 103079215104\nBlock count: 1\nBlock size: 4096\n",
		"dev: /dev/block/dm-40\ndevice: x\nBlock count: 1\nBlock size: 4096\n",
	} {
		if _, ok := ParseDataSize(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestDataOldLayout(t *testing.T) {
	line := "[   35.992040] EXT4-fs warning (device dm-40): reserve_backup_gdb:1052: reserved block 1024 not at offset 1023"
	if !DataOldLayout(line) {
		t.Fatal("kernel line not recognised")
	}
	if DataOldLayout("") || DataOldLayout("EXT4-fs (dm-40): resized filesystem to 25165824") {
		t.Fatal("false positive")
	}
}
