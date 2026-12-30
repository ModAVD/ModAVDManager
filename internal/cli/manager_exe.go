package cli

import (
	"context"
	"io"
	"strings"

	"modavd/internal/bootcount"
	"modavd/internal/errs"
	"modavd/internal/i18n"
)

// IsCommandLine: args, given to ModAVD.exe, name a command of this package (`list`, `--root D:\r start 3`,
// `--json status 3`). The manager itself takes options only, so its own command lines never do. --json, --quiet and
// --verbose are options of this package alone and count too, so that a caller's typo in the command is still answered
// in the format it asked for. --help alone is the manager's.
func IsCommandLine(args []string) bool {
	for k := 0; k < len(args); k++ {
		if !isFlag(args[k]) {
			return findCommand(args[k]) != nil || removedError(args[k]) != nil
		}
		switch name, _, hasValue := splitFlag(args[k]); name {
		case "json", "quiet", "verbose":
			return true
		case "root":
			if !hasValue {
				k++
			}
		case "help", "h":
		default:
			return false
		}
	}
	return false
}

// ManagerMain is Main for ModAVD.exe: the same commands, output and exit codes, except those of managerRefusal. The
// caller has set up the process (hidden subcommands, spawn helper, bootcount) and cancels ctx at Ctrl+C.
func ManagerMain(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	i18n.Init()
	defer bootcount.Wait()
	d := defaultDeps()
	d.managerExe = true
	return run(ctx, args, stdin, stdout, stderr, d)
}

// managerRefusal is the error of a command that only tools\modavd.exe can run, nil for the others. An install or
// recovery replaces ModAVD.exe, which this process would keep in use; and an update stops the MCP servers of
// tools\modavd.exe only (internal/update/mcpstop.go), so one in ModAVD.exe would block it.
func managerRefusal(inv *invocation) error {
	name := inv.cmd.name
	switch name {
	case "mcp":
	case "update":
		if len(inv.pos) == 0 {
			return nil
		}
		action := strings.ToLower(inv.pos[0])
		if action != "install" && action != "recover" {
			return nil
		}
		name += " " + action
	default:
		return nil
	}
	return errs.Newf(errs.Unsupported, "ModAVD.exe 不能运行 %s", name).
		WithAdvice(`请改用 tools\modavd.exe ` + name + `，选项不变`)
}
