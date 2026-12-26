package mcp

// The standalone server maps Manager results, errors and progress to
// MCP messages here. The stdio transport has no Manager dependencies.

import (
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/mcp/stdio"
)

func (s *server) invoke(c stdio.Call, t *toolDef, a args) (stdio.ToolResult, func()) {
	started := time.Now()
	s.log.Infof("调用工具 %s（请求 %s）", t.Name, c.ID)
	data, b, err := s.execTool(c, t, a)
	res := stdio.ToolResult{}
	if err != nil {
		e := errs.As(err)
		if c.Context.Err() != nil {
			s.log.Infof("工具 %s 已取消（请求 %s）", t.Name, c.ID)
		} else {
			s.log.Warnf("工具 %s 未能完成：%s", t.Name, e.Message)
			s.log.Infof("%s: %s", e.Code, errs.LogText(err))
		}
		res.Content = []stdio.TextContent{{Type: "text", Text: errorText(err)}}
		res.IsError = true
	} else {
		s.log.Infof("工具 %s 完成，用时 %.1f 秒", t.Name, time.Since(started).Seconds())
		res.Content = []stdio.TextContent{{Type: "text", Text: string(data)}}
		res.StructuredContent = data
	}
	if b != nil {
		return res, func() { b.Wait(s.hookWait) }
	}
	return res, nil
}

// execTool runs t; the backend it built (nil when none) comes back too, for its background work.
func (s *server) execTool(c stdio.Call, t *toolDef, a args) (json.RawMessage, backend, error) {
	if err := t.CheckArgs(a); err != nil {
		return nil, nil, err
	}
	prefix := fmt.Sprintf("[%s %s] ", t.Name, c.ID)
	callLog := logx.New(func(level logx.Level, msg string) { s.log.Log(level, prefix+msg) })
	b, err := s.newBackend(callLog)
	if err != nil {
		return nil, nil, err
	}
	var progress func(emu.Progress)
	if c.Progress != nil {
		progress = s.progressFunc(c)
	}
	v, err := t.run(c.Context, b, a, progress)
	if err != nil {
		return nil, b, err
	}
	data, err := stdio.EncodeJSON(v)
	if err == nil {
		data, err = diagnosticToolResult(t.Name, data)
	}
	if err != nil {
		return nil, b, errs.Wrap(errs.Internal, err, "无法生成工具的操作结果").WithOutput(err.Error())
	}
	if !stdio.IsObject(data) {
		return nil, b, errs.New(errs.Internal, "工具没有返回结果")
	}
	return data, b, nil
}

// errorText is the text of an isError result: the Chinese message and advice, then the machine-readable code,
// the diagnostic directory and error.details as one JSON object of string values.
func errorText(err error) string {
	e := errs.As(err)
	text := e.Error() + "\n错误码: " + e.Code
	details := errs.DetailsOf(e)
	if dir := details[errs.BootDiagDir]; dir != "" {
		text += "\n开机失败时的客体现场: " + dir
	}
	if len(details) > 0 {
		data, _ := json.Marshal(details) // map[string]string always encodes
		text += "\nerror.details: " + string(data)
	}
	if out := errs.OutputOf(err); out != "" {
		text += "\n\n详细信息：\n" + out
	}
	return text
}

// progressFunc forwards emu.Progress as notifications/progress. Values must strictly increase: a new step jumps
// to its Done count, repeats within a step creep towards the next integer. Repeats are throttled to one per
// progressEvery; step changes always go out.
func (s *server) progressFunc(c stdio.Call) func(emu.Progress) {
	var (
		mu       sync.Mutex
		sent     bool
		last     float64
		lastDone = -1
		lastAt   time.Time
	)
	return func(p emu.Progress) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if sent && p.Done <= lastDone && now.Sub(lastAt) < s.progressEvery {
			return
		}
		v := nextProgress(last, sent, p.Done)
		var total float64
		if p.Total > 0 {
			total = float64(p.Total)
		}
		if c.Progress(v, total, p.Message) {
			sent, last, lastAt = true, v, now
			lastDone = max(lastDone, p.Done)
		}
	}
}

// nextProgress: the first value is done; afterwards done when it is past last, else 1/40 of the way from last to
// done+1, so a boot wait polled once a second (at most 300 s by default) stays below the next step. Rounded to 6
// decimals and always above last (a much longer wait may creep past done+1, which only looks odd).
func nextProgress(last float64, sent bool, done int) float64 {
	const scale = 1e6
	base := float64(done)
	if !sent {
		return base
	}
	v := base
	if base <= last {
		v = last + (base+1-last)/40
	}
	v = math.Round(v*scale) / scale
	if v <= last {
		v = math.Round((last+1/scale)*scale) / scale
	}
	return v
}
