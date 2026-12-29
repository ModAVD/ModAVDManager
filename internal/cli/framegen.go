package cli

import (
	"fmt"
	"io"
	"time"

	"modavd/internal/components"
	"modavd/internal/errs"
)

func runFetchFrameGen(c *cmdCtx) (any, error) {
	for _, option := range fetchFlags {
		if option.name != optFetchFrameGen.name && c.inv.isSet(option.name) {
			return nil, errs.New(errs.Usage, "--frame-generation 单独下载，不能与其他 fetch 选项一起使用")
		}
	}
	r, err := c.deps.resolveRoot(c.inv.root)
	if err != nil {
		return nil, err
	}
	var last time.Time
	return components.FetchFrameGen(c.ctx, r, c.inv.strOpt(optFetchFrameGen.name), components.Options{Log: c.log, Progress: func(p components.Progress) {
		if !p.Final && !last.IsZero() && time.Since(last) < 2*time.Second {
			return
		}
		last = time.Now()
		c.log.Infof("%s", p.Message)
	}})
}

// formatFrameGen lists the runtimes where the window program can use them.
func formatFrameGen(w io.Writer, s components.FrameGenStatus) {
	if !s.Supported {
		return
	}
	for _, r := range s.Runtimes {
		if r.Ready {
			fmt.Fprintf(w, "✓ %s %s（补帧，测试，可选）\n", r.Name, r.Version)
		} else {
			fmt.Fprintf(w, "✗ %s 未下载（补帧，测试，可选；用 components fetch --frame-generation %s 下载）\n", r.Name, r.ID)
		}
	}
}
