package cli

import (
	"strconv"

	"modavd/internal/errs"
	"modavd/internal/keymap"
)

var keymapCommand = &command{
	name:     "keymap",
	args:     "version | validate [--exchange] | preview-ldplayer-macro | capabilities <i> | get <i> | recordings <i> | save-recordings <i> --expect-revision N | save <i> --expect-revision N [--upgrade-v2] | import <i> --expect-revision N [--upgrade-v2] | replace <i> --expect-revision N --profile ID [--upgrade-v2] | undo-replace <i> --expect-revision N | restore-v1 <i> --expect-revision N [--disable-mapping] | macro-backups <i> | export <i> [--profile ID | (--macro ID | --macros) [--backup-revision N]] | sources [--vendor ID [--source-install ID [--source-index N]]] | preview-import [<i>] --vendor ID [--width W --height H] --rotation R [--keyboard-layout us-qwerty]",
	summary:  "管理实例的按键方案",
	details:  "get 读取实例文件。recordings 读取操作录制库，save-recordings 从标准输入保存完整录制库。save 从标准输入读入完整草稿，import 从标准输入读入原生交换文件并添加独立副本。replace 替换指定方案并保留一次撤销，undo-replace 恢复方案。export 导出方案或独立宏。macro-backups 列出回退前的 v2 备份版本号，export 配合 --macros 和 --backup-revision 可取回宏库。首次写入宏库加 --upgrade-v2 备份并升级，restore-v1 恢复升级前的方案。preview-ldplayer-macro 从标准输入检查单条雷电宏文本。validate 校验标准输入，--exchange 校验原生交换文件。命令输出 UTF-8 JSON。sources 逐级列出本机厂商安装、实例和方案。preview-import 从标准输入预览，或使用 --source-install、--source-index 和 --source-file 选择本机方案。import 复用预览选项，本机方案还需要 --source-hash，部分转换须加 --allow-partial。",
	posNames: []string{"操作", "实例编号"},
	minPos:   1,
	maxPos:   2,
	flags: []flagSpec{
		{"expect-revision", kindString, "N", "读取时的版本号"},
		{"profile", kindString, "ID", "要导出或替换的方案 ID"},
		{"macro", kindString, "ID", "要单独导出的宏 ID"},
		{"macros", kindBool, "", "单独导出全部宏"},
		{"backup-revision", kindString, "N", "从指定版本的 v2 备份中导出宏"},
		{"upgrade-v2", kindBool, "", "备份旧方案并允许首次写入 v2 宏库"},
		{"disable-mapping", kindBool, "", "仅用于 restore-v1，恢复方案但不启用或选中任何方案"},
		{"exchange", kindBool, "", "校验原生交换文件"},
		{"vendor", kindString, "mumu|ldplayer", "厂商方案来源"},
		{"source-install", kindString, "ID", "厂商安装 ID"},
		{"source-index", kindString, "N", "厂商实例编号"},
		{"source-file", kindString, "ID", "本机厂商方案 ID"},
		{"candidate-hash", kindString, "SHA256", "实例预览返回的候选校验值"},
		{"source-hash", kindString, "SHA256", "预览返回的源方案校验值"},
		{"width", kindString, "W", "源方案画面宽度"},
		{"height", kindString, "H", "源方案画面高度"},
		{"rotation", kindString, "R", "源方案画面旋转角度"},
		{"keyboard-layout", kindString, "us-qwerty", "确认源和目标使用美式 QWERTY 键盘布局"},
		{"allow-partial", kindBool, "", "确认只导入可转换的厂商操作"},
	},
	dataOutput: true,
	final:      true,
	run:        runKeymap,
	options: map[string]func(hostCaps) bool{"source-install": hasGameImport, "source-index": hasGameImport,
		"source-file": hasGameImport, "source-hash": hasGameImport},
}

func runKeymap(c *cmdCtx) (any, error) {
	inv := c.inv
	action := inv.pos[0]
	switch action {
	case "recordings", "save-recordings", "version", "validate", "get", "save", "import", "replace", "undo-replace", "restore-v1", "macro-backups", "export", "preview-import", "capabilities", "sources", "window-load", "preview-ldplayer-macro":
	default:
		return nil, errs.New(errs.Usage, "不认识的按键方案操作").WithAdvice(inv.cmd.usageAdvice())
	}
	needsInstance := action != "version" && action != "validate" && action != "preview-import" && action != "sources" && action != "preview-ldplayer-macro"
	needsInput := action == "save-recordings" || action == "validate" || action == "save" || action == "import" || action == "replace" ||
		action == "preview-import" || action == "window-load" || action == "preview-ldplayer-macro"
	writes := action == "save-recordings" || action == "save" || action == "import" || action == "replace" || action == "undo-replace" || action == "restore-v1"
	options := keymap.WriteOptions{Upgrade: inv.boolOpt("upgrade-v2")}
	macros := inv.isSet("macro") || inv.boolOpt("macros")
	profile := inv.strOpt("profile")
	vendor := inv.isSet("vendor")
	selection := keymap.VendorSelection{
		Install: inv.strOpt("source-install"), Index: inv.strOpt("source-index"),
		File: inv.strOpt("source-file"), Hash: inv.strOpt("source-hash"),
	}
	selected := inv.isSet("source-install") || inv.isSet("source-index") || inv.isSet("source-file") || inv.isSet("source-hash")
	reference := inv.isSet("width") || inv.isSet("height") || inv.isSet("rotation") || inv.isSet("keyboard-layout")
	if (action != "preview-import" && (len(inv.pos) == 2) != needsInstance) ||
		macros && (action != "export" || inv.isSet("profile")) ||
		inv.isSet("backup-revision") && !macros ||
		inv.isSet("macro") && (inv.strOpt("macro") == "" || inv.isSet("macros")) ||
		inv.isSet("upgrade-v2") && (vendor || action != "save" && action != "import" && action != "replace") ||
		inv.isSet("disable-mapping") && action != "restore-v1" ||
		inv.isSet("candidate-hash") && (!vendor || action != "import" || inv.strOpt("candidate-hash") == "") || inv.isSet("expect-revision") != writes ||
		inv.isSet("exchange") && action != "validate" || inv.isSet("profile") && action != "export" && action != "replace" ||
		(inv.isSet("profile") || action == "replace") && profile == "" ||
		vendor && action != "preview-import" && action != "import" && action != "sources" ||
		!vendor && (reference || action == "preview-import") ||
		selected && !vendor ||
		action == "sources" && (reference || inv.isSet("source-file") || inv.isSet("source-hash")) ||
		inv.isSet("source-install") && selection.Install == "" || inv.isSet("source-index") && selection.Index == "" ||
		inv.isSet("source-file") && selection.File == "" || inv.isSet("source-hash") && selection.Hash == "" ||
		inv.isSet("allow-partial") && (!vendor || action != "import") {
		return nil, errs.New(errs.Usage, "按键方案操作的参数不匹配").WithAdvice(inv.cmd.usageAdvice())
	}
	if needsInput && !selected && c.deps.stdinTerminal(c.stdin) {
		if action == "preview-ldplayer-macro" {
			return nil, errs.New(errs.Usage, "请从标准输入传入 UTF-8 雷电宏文本")
		}
		return nil, errs.New(errs.Usage, "请从标准输入传入 UTF-8 JSON 文件")
	}
	if action == "version" {
		return struct {
			SchemaVersion    int `json:"schemaVersion"`
			MaxSchemaVersion int `json:"maxSchemaVersion"`
			MaxBytes         int `json:"maxBytes"`
		}{keymap.SchemaVersion, keymap.MacroVersion, keymap.MaxBytes}, nil
	}
	if action == "sources" {
		return keymap.ListVendorSources(inv.strOpt("vendor"), selection.Install, selection.Index)
	}
	if action == "preview-ldplayer-macro" {
		return keymap.PreviewLDPlayerMacro(c.stdin)
	}
	var opts keymap.VendorOptions
	if vendor {
		var err error
		opts, err = keymap.ParseVendorOptions(inv.strOpt("vendor"), inv.strOpt("width"), inv.strOpt("height"), inv.strOpt("rotation"), inv.strOpt("keyboard-layout"))
		if err != nil {
			return nil, err
		}
		if action == "preview-import" && len(inv.pos) == 1 {
			return selection.Preview(c.stdin, opts, false)
		}
	}
	if action == "validate" {
		if inv.boolOpt("exchange") {
			return keymap.DecodeExchange(c.stdin)
		}
		return keymap.DecodeDocument(c.stdin)
	}

	i, err := parseIndex(inv.pos[1])
	if err != nil {
		return nil, err
	}
	var expected int64
	if writes {
		expected, err = strconv.ParseInt(inv.strOpt("expect-revision"), 10, 64)
		if err != nil || expected < 0 || expected > keymap.MaxRevision {
			return nil, errs.New(errs.InvalidArgument, "预期版本号超出范围")
		}
	}
	r, err := c.deps.resolveRoot(inv.root)
	if err != nil {
		return nil, err
	}
	switch action {
	case "capabilities":
		return keymap.CapabilitiesFor(r, i)
	case "recordings":
		return keymap.LoadRecordings(r, i)
	case "save-recordings":
		lib, err := keymap.DecodeRecordings(c.stdin)
		if err != nil {
			return nil, err
		}
		return keymap.SaveRecordings(c.ctx, r, i, expected, lib)
	case "window-load":
		return keymap.WindowSnapshot(c.ctx, r, i, c.stdin)
	case "preview-import":
		return selection.PreviewForInstance(c.stdin, opts, r, i, false, "")
	case "get":
		return keymap.Load(r, i)
	case "save":
		doc, err := keymap.DecodeDraft(c.stdin)
		if err != nil {
			return nil, err
		}
		return options.Save(c.ctx, r, i, expected, doc)
	case "import", "replace":
		var exchange keymap.Exchange
		if vendor {
			var preview keymap.VendorPreview
			if hash := inv.strOpt("candidate-hash"); hash != "" {
				preview, err = selection.PreviewForInstance(c.stdin, opts, r, i, true, hash)
			} else {
				preview, err = selection.Preview(c.stdin, opts, true)
			}
			if err != nil {
				return nil, err
			}
			exchange, err = preview.Importable(inv.boolOpt("allow-partial"))
			if err != nil {
				return nil, err
			}
			return keymap.Import(c.ctx, r, i, expected, exchange)
		}
		exchange, err := keymap.DecodeExchange(c.stdin)
		if err != nil {
			return nil, err
		}
		if action == "replace" {
			return options.Replace(c.ctx, r, i, expected, profile, exchange)
		}
		return options.Import(c.ctx, r, i, expected, exchange)
	case "undo-replace":
		return keymap.UndoReplacement(c.ctx, r, i, expected)
	case "restore-v1":
		if inv.boolOpt("disable-mapping") {
			return keymap.RestoreV1Disabled(c.ctx, r, i, expected)
		}
		return keymap.RestoreV1(c.ctx, r, i, expected)
	case "macro-backups":
		return keymap.MacroBackups(r, i)
	case "export":
		if inv.isSet("backup-revision") {
			return keymap.ExportBackupMacros(r, i, inv.strOpt("backup-revision"), inv.strOpt("macro"))
		}
		doc, err := keymap.Load(r, i)
		if err != nil {
			return nil, err
		}
		if macros {
			return keymap.ExportMacro(doc, inv.strOpt("macro"))
		}
		return keymap.Export(doc, profile)
	default:
		panic("keymap action was already validated")
	}
}
