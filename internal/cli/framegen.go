package cli

import (
	"fmt"
	"io"
	"os"
	"time"

	"modavd/internal/components"
	"modavd/internal/errs"
)

func runFetchFrameGen(c *cmdCtx) (any, error) {
	for _, option := range fetchFlags {
		if option.name != optFetchFrameGen.name && option.name != optAcceptLicense.name && c.inv.isSet(option.name) {
			return nil, errs.New(errs.Usage, "--frame-generation 单独下载，除 --accept-license 外不能与其他 fetch 选项一起使用")
		}
	}
	r, err := c.deps.resolveRoot(c.inv.root)
	if err != nil {
		return nil, err
	}
	input := c.stdin
	if input == nil {
		input = os.Stdin
	}
	var last time.Time
	return components.FetchFrameGen(c.ctx, r, c.inv.strOpt(optFetchFrameGen.name), components.Options{Log: c.log, Input: input, JSON: c.inv.json,
		AcceptLicense: c.inv.boolOpt(optAcceptLicense.name), Notice: c.showLicense, Progress: func(p components.Progress) {
			if !p.Final && !last.IsZero() && time.Since(last) < 2*time.Second {
				return
			}
			last = time.Now()
			c.log.Infof("%s", p.Message)
		}})
}

// formatFrameGen lists the runtimes where the window program can use them.
func formatFrameGen(w io.Writer, s *components.FrameGenStatus) {
	if s == nil {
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
