package report

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/instsettings"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// The selected instance's modavd.toml goes into the report as it is (ModAVD/ModAVD#491); an instance that is not
// selected, or has none, adds nothing, and the file alone does not make an instance count as complete.
func TestCollectInstanceSettingsFile(t *testing.T) {
	r := clockRoot(t, nil)
	avdDir := filepath.Join(r, root.AvdDir)
	text := "[guest]\ndownload_disk = false\n"
	for _, name := range []string{"mas_1", "mas_2"} {
		if err := os.WriteFile(filepath.Join(avdDir, name+".avd", instsettings.FileName), []byte(name+text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := &collector{root: r, stage: testutil.TempDir(t), opt: CollectOptions{Instances: []int{1}}}
	if err := c.instanceFiles(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.stage, root.AvdDir, "mas_1.avd", instsettings.FileName))
	if err != nil || string(b) != "mas_1"+text {
		t.Fatalf("mas_1's file in the report: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(c.stage, root.AvdDir, "mas_2.avd", instsettings.FileName)); err == nil {
		t.Fatal("the file of an instance that was not selected is in the report")
	}
	// it passes the archive's filter
	if forbiddenEntry("avd/mas_1.avd/" + instsettings.FileName) {
		t.Fatal("left out of the archive")
	}

	// no file: nothing, no error line
	os.Remove(filepath.Join(avdDir, "mas_1.avd", instsettings.FileName))
	c = &collector{root: r, stage: testutil.TempDir(t), opt: CollectOptions{Instances: []int{1}}}
	if err := c.instanceFiles(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(c.stage, root.AvdDir, "mas_1.avd", instsettings.FileName)); err == nil {
		t.Fatal("a file that is not there was collected")
	}

	// only the settings file: still broken
	dir := filepath.Join(avdDir, "mas_2.avd")
	os.Remove(filepath.Join(dir, "config.ini"))
	c = &collector{root: r, stage: testutil.TempDir(t), opt: CollectOptions{Instances: []int{2}}}
	if err := c.instanceFiles(); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range c.lines {
		if l == "mas_2：残缺——mas_2.avd 里 config.ini、hardware-qemu.ini、emulator-user.ini 一个都没有（多半是删实例删到一半）" {
			found = true
		}
	}
	if !found {
		t.Errorf("an instance with only modavd.toml is not called broken: %q", c.lines)
	}
}
