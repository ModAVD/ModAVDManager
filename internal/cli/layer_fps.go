package cli

import (
	"fmt"
	"io"

	"modavd/internal/emu"
)

func runLayerFPS(c *cmdCtx) (any, error) {
	i, m, err := c.indexAndManager()
	if err != nil {
		return nil, err
	}
	return emu.MeasureLayerFPS(c.ctx, i, m.Shell)
}

func formatLayerFPS(w io.Writer, r *emu.LayerFPSResult) {
	fmt.Fprintf(w, "前台图层呈现 %.2f FPS（%.2f 秒内 %d 帧），帧间隔 P95 为 %.2f ms\n", r.PresentFPS, r.Seconds, r.Presented, r.P95MS)
	fmt.Fprintf(w, "虚拟屏 %.2f Hz，系统渲染 %.2f Hz\n", r.DisplayHz, r.RenderHz)
}
