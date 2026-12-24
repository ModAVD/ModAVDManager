package report

import (
	"io/fs"
	"path/filepath"
	"regexp"

	"modavd/internal/root"
)

var shutdownTimingName = regexp.MustCompile(`^(mas_[0-9]+)-shutdown-timing\.log(?:\.1)?$`)

var bootTimingName = regexp.MustCompile(`^(mas_[0-9]+)-boot-timing\.log(?:\.1)?$`)

func (c *collector) shutdownTimingLogs(dir string, files []fs.FileInfo) {
	c.sidecarLogs(dir, files, shutdownTimingName, "Shutdown timing", 256<<10)
}

func (c *collector) bootTimingLogs(dir string, files []fs.FileInfo) {
	c.sidecarLogs(dir, files, bootTimingName, "Boot timing", 256<<10)
}

// sidecarLogs copies the logs an instance has one of (mask, whose first group is the instance), up to max bytes each.
func (c *collector) sidecarLogs(dir string, files []fs.FileInfo, mask *regexp.Regexp, label string, max int64) {
	for _, f := range files {
		m := mask.FindStringSubmatch(f.Name())
		if m == nil || !c.opt.includesName(m[1]) || !f.Mode().IsRegular() || f.Size() > max {
			continue
		}
		if _, _, err := c.copyBounded(filepath.Join(dir, f.Name()), filepath.Join(c.stage, root.LogsDir, f.Name()), f.Size()); err != nil {
			c.L(label + ": " + errText(err))
		}
	}
}
