package provision

import (
	"os"
	"strconv"

	"modavd/internal/avd"
	"modavd/internal/emu/instancearchive"
	"modavd/internal/root"
)

// FilesOnDisk are the files of index i that exist (its .ini and its directory), whether or not they make a
// complete instance.
func FilesOnDisk(r *root.Root, i int) []string {
	var left []string
	for _, p := range []string{avd.IniPath(r, i), avd.Dir(r, i), r.StorageRecord(i)} {
		if fileOrDirExists(p) {
			left = append(left, p)
		}
	}
	if stage := instancearchive.InterruptedStage(r.DefaultInstanceDir(i)); stage != "" {
		left = append(left, stage)
	}
	return left
}

// Leftovers is what of index i exists when it is not a complete instance (for messages): its .ini, its
// directory (noting a missing config.ini) and instances.<i> in mas-avd.json.
func Leftovers(r *root.Root, i int) []string {
	var left []string
	if p := avd.IniPath(r, i); fileOrDirExists(p) {
		left = append(left, p)
	}
	if d := avd.Dir(r, i); fileOrDirExists(d) {
		if !fileOrDirExists(avd.ConfigPath(r, i)) {
			d += "（里面没有 config.ini）"
		}
		left = append(left, d)
	}
	if p := r.StorageRecord(i); fileOrDirExists(p) {
		left = append(left, p)
	}
	if r.HasInstanceMeta(i) {
		left = append(left, root.MetadataFile+" 里的 instances."+strconv.Itoa(i))
	}
	if stage := instancearchive.InterruptedStage(r.DefaultInstanceDir(i)); stage != "" {
		left = append(left, stage)
	}
	return left
}

// fileOrDirExists: something is at path. Lstat: a link whose target is gone still occupies the name (and
// avd.Delete refuses to follow it).
func fileOrDirExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	return err == nil
}
