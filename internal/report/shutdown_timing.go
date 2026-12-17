package report

import (
	"io/fs"
	"path/filepath"
	"regexp"

	"modavd/internal/root"
)

var shutdownTimingName = regexp.MustCompile(`^(mas_[0-9]+)-shutdown-timing\.log(?:\.1)?$`)

func (c *collector) shutdownTimingLogs(dir string, files []fs.FileInfo) {
	const max = 256 << 10
	for _, f := range files {
		m := shutdownTimingName.FindStringSubmatch(f.Name())
		if m == nil || !c.opt.includesName(m[1]) || !f.Mode().IsRegular() || f.Size() > max {
			continue
		}
		if _, _, err := c.copyBounded(filepath.Join(dir, f.Name()), filepath.Join(c.stage, root.LogsDir, f.Name()), f.Size()); err != nil {
			c.L("Shutdown timing: " + errText(err))
		}
	}
}
