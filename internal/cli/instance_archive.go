// SPDX-License-Identifier: AGPL-3.0-or-later

package cli

import (
	"fmt"
	"io"

	"modavd/internal/emu"
)

func instanceExportCommand() *command {
	return &command{
		name: "export", args: "<i> <file.modavd>", summary: "把已关机的新引擎实例导出为 .modavd 文件",
		details:  "仅支持 Windows 打包版的新引擎。先正常关机，指定尚不存在的文件；不会覆盖已有文件。备份包含游戏和客体数据，可能含登录状态，请勿公开分享。",
		posNames: []string{"实例编号", "备份路径"}, minPos: 2, maxPos: 2,
		final: true, run: runInstanceExport, human: humanOf(formatInstanceExport), available: hasArchive,
	}
}

func instanceImportCommand() *command {
	return &command{
		name: "import", args: "<file.modavd> [--title T]", summary: "用 .modavd 备份导入一台新引擎实例",
		details: "仅支持 Windows 打包版的新引擎，目标根目录需要相同的原版系统镜像。用空闲编号导入，保持关机，不会覆盖现有实例。只导入可信来源的备份。",
		flags:   []flagSpec{optTitle}, posNames: []string{"备份路径"}, minPos: 1, maxPos: 1,
		final: true, run: runInstanceImport, human: humanOf(formatInstanceImport), available: hasArchive,
	}
}

func runInstanceExport(c *cmdCtx) (any, error) {
	i, m, err := c.indexAndManager()
	if err != nil {
		return nil, err
	}
	return m.ExportInstance(c.ctx, i, c.inv.pos[1], instanceArchiveProgress(c))
}

func runInstanceImport(c *cmdCtx) (any, error) {
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	return m.ImportInstance(c.ctx, c.inv.pos[0], c.inv.strOpt("title"), instanceArchiveProgress(c))
}

func instanceArchiveProgress(c *cmdCtx) func(emu.Progress) {
	step, bucket := "", -1
	return func(p emu.Progress) {
		if p.Total <= 0 {
			if p.Step != step {
				c.log.Infof("%s", p.Line())
			}
			step, bucket = p.Step, -1
			return
		}
		pct := p.Percent()
		if p.Step != step || pct/5 != bucket {
			c.log.Infof("%d%% %s", pct, p.Line())
		}
		step, bucket = p.Step, pct/5
	}
}

func formatInstanceExport(w io.Writer, r *emu.InstanceArchiveResult) {
	fmt.Fprintf(w, "已导出%s：%s\n", instLabel(r.Instance.Index, r.Instance.Name, r.Instance.Title), r.Path)
}

func formatInstanceImport(w io.Writer, r *emu.InstanceArchiveResult) {
	in := r.Instance
	fmt.Fprintf(w, "已导入为%s\n", instLabel(in.Index, in.Name, in.Title))
	fmt.Fprintf(w, "adb 地址：%s\n", in.AdbAddress)
}
