package cli

import (
	"strconv"

	"modavd/internal/errs"
	"modavd/internal/keymap"
)

var keymapCommand = &command{
	name:     "keymap",
	args:     "version | validate [--exchange] | get <i> | save <i> --expect-revision N | import <i> --expect-revision N | replace <i> --expect-revision N --profile ID | undo-replace <i> --expect-revision N | export <i> [--profile ID]",
	summary:  "管理实例的按键方案",
	details:  "get 读取实例文件。save 从标准输入读入完整草稿，import 从标准输入读入原生交换文件并添加独立副本。replace 替换指定方案并保留一次撤销，undo-replace 恢复方案。export 导出方案。validate 校验标准输入，--exchange 校验原生交换文件。命令输出 UTF-8 JSON。",
	posNames: []string{"操作", "实例编号"},
	minPos:   1,
	maxPos:   2,
	flags: []flagSpec{
		{"expect-revision", kindString, "N", "读取时的版本号"},
		{"profile", kindString, "ID", "要导出或替换的方案 ID"},
		{"exchange", kindBool, "", "校验原生交换文件"},
	},
	dataOutput: true,
	final:      true,
	run:        runKeymap,
}

func runKeymap(c *cmdCtx) (any, error) {
	inv := c.inv
	action := inv.pos[0]
	switch action {
	case "version", "validate", "get", "save", "import", "replace", "undo-replace", "export":
	default:
		return nil, errs.New(errs.Usage, "不认识的按键方案操作").WithAdvice(inv.cmd.usageAdvice())
	}
	needsInstance := action != "version" && action != "validate"
	needsInput := action == "validate" || action == "save" || action == "import" || action == "replace"
	writes := action == "save" || action == "import" || action == "replace" || action == "undo-replace"
	profile := inv.strOpt("profile")
	if (len(inv.pos) == 2) != needsInstance || inv.isSet("expect-revision") != writes ||
		inv.isSet("exchange") && action != "validate" || inv.isSet("profile") && action != "export" && action != "replace" ||
		(inv.isSet("profile") || action == "replace") && profile == "" {
		return nil, errs.New(errs.Usage, "按键方案操作的参数不匹配").WithAdvice(inv.cmd.usageAdvice())
	}
	if needsInput && c.deps.stdinTerminal(c.stdin) {
		return nil, errs.New(errs.Usage, "请从标准输入传入 UTF-8 JSON 文件")
	}
	if action == "version" {
		return struct {
			SchemaVersion int `json:"schemaVersion"`
			MaxBytes      int `json:"maxBytes"`
		}{keymap.SchemaVersion, keymap.MaxBytes}, nil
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
	case "get":
		return keymap.Load(r, i)
	case "save":
		doc, err := keymap.DecodeDraft(c.stdin)
		if err != nil {
			return nil, err
		}
		return keymap.Save(c.ctx, r, i, expected, doc)
	case "import", "replace":
		exchange, err := keymap.DecodeExchange(c.stdin)
		if err != nil {
			return nil, err
		}
		if action == "replace" {
			return keymap.Replace(c.ctx, r, i, expected, profile, exchange)
		}
		return keymap.Import(c.ctx, r, i, expected, exchange)
	case "undo-replace":
		return keymap.UndoReplacement(c.ctx, r, i, expected)
	case "export":
		doc, err := keymap.Load(r, i)
		if err != nil {
			return nil, err
		}
		return keymap.Export(doc, profile)
	default:
		panic("keymap action was already validated")
	}
}
