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
	c.timingLogs(dir, files, shutdownTimingName, "Shutdown timing")
}

func (c *collector) bootTimingLogs(dir string, files []fs.FileInfo) {
	c.timingLogs(dir, files, bootTimingName, "Boot timing")
}

func (c *collector) timingLogs(dir string, files []fs.FileInfo, mask *regexp.Regexp, label string) {
	const max = 256 << 10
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
