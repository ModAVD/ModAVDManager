// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/logx"
)

func runGameImport(c *cmdCtx) (_ any, failure error) {
	if c.inv.cmd.name == "game-sources" {
		// The external emulators need no root; this root's own instances are
		// added when one is available. An explicitly given root that does not
		// work is still an error.
		target, err := importTargetOpt(c.inv)
		if err != nil {
			return nil, err
		}
		m, err := c.mgr()
		if err == nil {
			return m.SourcePlayers(c.ctx, target)
		}
		if c.inv.root != "" {
			return nil, err
		}
		return gamesource.List(c.ctx)
	}
	args := c.inv.pos
	index, id, qualified := strings.Cut(args[1], "@")
	n, err := strconv.Atoi(index)
	source := gamesource.Source{Kind: args[0], Index: n, Install: id}
	if err != nil || !source.Valid() || (qualified && id == "") {
		return nil, errs.New(errs.Usage, "请输入源模拟器类型（mumu、ldplayer 或 modavd）和编号")
	}
	// Only a local ModAVD source looks at --target (the import must be able to go into it); the vendor
	// emulators ignore it.
	browseTarget := -1
	if c.inv.cmd.name == "game-apps" || c.inv.cmd.name == "game-files" || c.inv.cmd.name == "game-estimate" {
		if browseTarget, err = importTargetOpt(c.inv); err != nil {
			return nil, err
		}
	}
	var estGames []emu.ImportEstimateGame
	var importTarget int
	var importGames []emu.ImportGame
	switch c.inv.cmd.name {
	case "game-estimate":
		if !c.inv.isSet("games-json") {
			return nil, errs.New(errs.Usage, "game-estimate 需要 --games-json").WithAdvice(findCommand("game-estimate").usageAdvice())
		}
		if err := json.Unmarshal([]byte(c.inv.strOpt("games-json")), &estGames); err != nil {
			return nil, errs.Wrap(errs.InvalidArgument, err, "--games-json 格式不对")
		}
	case "import-game":
		importTarget, err = parseIndex(args[2])
		if err != nil {
			return nil, err
		}
		if c.inv.isSet("games-json") {
			if len(args) == 4 || c.inv.isSet("data") || c.inv.isSet("overwrite") {
				return nil, errs.New(errs.Usage, "--games-json 不能和包名、--data 或 --overwrite 一起用").
					WithAdvice(findCommand("import-game").usageAdvice())
			}
			if err := json.Unmarshal([]byte(c.inv.strOpt("games-json")), &importGames); err != nil {
				return nil, errs.Wrap(errs.InvalidArgument, err, "--games-json 格式不对")
			}
			if len(importGames) == 0 {
				return nil, errs.New(errs.InvalidArgument, "--games-json 不能为空")
			}
		} else {
			if len(args) != 4 {
				return nil, errs.New(errs.Usage, "缺少应用包名（或用 --games-json 指定）").
					WithAdvice(findCommand("import-game").usageAdvice())
			}
			importGames = []emu.ImportGame{{Package: args[3], Data: c.inv.strsOpt("data"), Overwrite: c.inv.boolOpt("overwrite")}}
		}
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	// Listing apps or files can start the source instance for browsing. The page ends that boot when its
	// dialog closes, but this process exits right after the command, taking the idle timer with it: end it
	// here, by this round's ownership (an instance that was already running has none and is left alone),
	// unless --keep-browse is given.
	if source.Kind == "modavd" && (c.inv.cmd.name == "game-apps" || c.inv.cmd.name == "game-files") && !c.inv.boolOpt("keep-browse") {
		defer func() {
			// The operation itself cleans up its own failed start. Ending by
			// index on error could stop a different browser's temporary boot.
			if failure == nil {
				cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				m.EndSourceBrowse(cleanup, source)
			}
		}()
	}
	switch c.inv.cmd.name {
	case "game-apps":
		if c.inv.boolOpt("names") {
			return m.BrowseSourceApps(c.ctx, source, browseTarget)
		}
		if source.Kind == "modavd" {
			return m.SourceApps(c.ctx, source, browseTarget)
		}
		return m.SourcePackages(c.ctx, source)
	case "game-files":
		rel := ""
		if len(args) == 4 {
			rel = args[3]
		}
		return m.SourceFiles(c.ctx, source, args[2], rel, browseTarget)
	case "game-browse-end":
		m.EndSourceBrowse(c.ctx, source)
		return struct{}{}, nil
	case "game-estimate":
		return m.EstimateImportGames(c.ctx, browseTarget, source, estGames)
	}
	// A local instance source refuses --data in ImportGames (CheckLocalImportData): it moves whole directories.
	r, err := m.ImportGames(c.ctx, importTarget, source, importGames, func(p emu.Progress) { c.log.LogFields(logx.Info, p.Line(), importProgressFields(p)) })
	if err != nil && len(r) == 0 {
		return nil, err
	}
	return r, err
}

// importProgressFields is the same event for `--json`: one more key on the log line, "progress": {"stage", "step",
// "message", "done", "total", and as far as they are known "done_bytes", "total_bytes" (the current app), "speed"
// (bytes per second), "remaining_seconds" (the whole import) and "estimate_seconds" (the estimate step before it starts)}.
func importProgressFields(p emu.Progress) logx.Fields {
	f := map[string]any{
		"stage":   p.Step,
		"step":    p.Step,
		"message": p.Message,
		"done":    p.Done,
		"total":   p.Total,
	}
	if p.TotalBytes > 0 {
		f["done_bytes"], f["total_bytes"] = p.DoneBytes, p.TotalBytes
	}
	if p.Speed > 0 {
		f["speed"] = int64(p.Speed)
	}
	if p.Remaining > 0 {
		f["remaining_seconds"] = int(math.Ceil(p.Remaining))
	}
	if p.Estimate > 0 {
		f["estimate_seconds"] = p.Estimate
	}
	return logx.Fields{"progress": f}
}

// importTargetOpt reads --target: the instance an import would go into, -1 when it is not given.
func importTargetOpt(inv *invocation) (int, error) {
	s := inv.strOpt("target")
	if s == "" {
		return -1, nil
	}
	return parseIndex(s)
}

func humanGameImport(w io.Writer, data any) {
	switch r := data.(type) {
	case []gamesource.Player:
		for _, p := range r {
			index := strconv.Itoa(p.Index)
			name := p.Name
			if p.Install != "" {
				index += "@" + p.Install
				name = p.Edition + " · " + name
			}
			if p.Message != "" {
				if p.Edition != "" {
					fmt.Fprintf(w, "%s\t-\t%s · %s\n", p.Kind, p.Edition, p.Message)
					continue
				}
				fmt.Fprintf(w, "%s\t-\t%s\n", p.Kind, p.Message)
				continue
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", p.Kind, index, name)
		}
	case []string:
		for _, p := range r {
			fmt.Fprintln(w, p)
		}
	case []emu.ResourceEntry:
		for _, e := range r {
			s := e.Name
			if e.Directory {
				s += "/"
			}
			fmt.Fprintln(w, s)
		}
	case []emu.ImportApp:
		for _, a := range r {
			name := a.Name
			if name == "" {
				name = a.Package
			}
			fmt.Fprintf(w, "%s\t%s\tAPK %d B\t资源 %d B", a.Package, name, a.APKBytes, a.ResourceBytes)
			if a.EstimateSeconds > 0 {
				fmt.Fprintf(w, "\t%s", emu.ImportEstimateText(float64(a.EstimateSeconds)))
			}
			if a.SkippedFiles > 0 {
				fmt.Fprintf(w, "\t%d 个文件普通权限读不了，导入时改用游戏自己的身份再读，仍读不了的才跳过（例如 %s）", a.SkippedFiles, a.SkippedExample)
			}
			if len(a.SkippedDirs) > 0 {
				fmt.Fprintf(w, "\t普通权限读不了，导入时改用游戏自己的身份再读，仍读不了的才跳过：%s", strings.Join(a.SkippedDirs, "、"))
			}
			fmt.Fprintln(w)
		}
	case []emu.GameImportResult:
		for _, g := range r {
			fmt.Fprintf(w, "%s  APK %d B  资源 %d B\n", g.Package, g.APKBytes, g.ResourceBytes)
			if len(g.SkippedDirs) > 0 {
				fmt.Fprintf(w, "  源端无权读取，已跳过目录：%s\n", strings.Join(g.SkippedDirs, "、"))
			}
			if len(g.ResourcesDone) > 0 {
				fmt.Fprintf(w, "  已写入资源：%s\n", strings.Join(g.ResourcesDone, "、"))
			}
			if len(g.ResourcesLeft) > 0 {
				fmt.Fprintf(w, "  未完成的资源：%s\n", strings.Join(g.ResourcesLeft, "、"))
			}
			if g.Error != "" {
				fmt.Fprintf(w, "  %s\n", g.Error)
			}
			switch g.Retry {
			case "safe":
				fmt.Fprintln(w, "  可以直接重试：已装的安装包和源相同会留用")
			case "overwrite":
				fmt.Fprintln(w, "  重试请勾选「覆盖导入」：目标里已有不同的安装包，不会卸载它")
			}
			if g.Notice != "" {
				fmt.Fprintln(w, g.Notice)
			}
		}
	case emu.ImportEstimate:
		fmt.Fprintf(w, "%s（%d B）\n", emu.ImportEstimateText(float64(r.Seconds)), r.Bytes)
	case struct{}:
		fmt.Fprintln(w, "已结束浏览")
	}
}
