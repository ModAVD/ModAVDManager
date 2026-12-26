// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"errors"
	"fmt"
	"modavd/internal/errs"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Only a find/open permission failure on the real device triggers the probe.
// A partial command result, a transport failure, timeouts and cancellation are
// not a reason to discard data.
func resourcePermissionDenied(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1 && strings.Contains(errs.LogText(err), "Permission denied")
}

// All names here are relative to the selected resource's parent. Both planning
// and transfer use this exact pruning expression, not an unrestricted tar that
// might silently leave a second, newly inaccessible directory behind.
func importResourceFind(name string, exclude []string) string {
	f := "find " + importQuote("./"+name)
	if len(exclude) == 0 {
		return f
	}
	var tests []string
	glob := strings.NewReplacer("*", "\\*", "?", "\\?", "[", "\\[")
	for _, p := range exclude {
		tests = append(tests, "-path "+importQuote(glob.Replace(p)))
	}
	return f + " \\( " + strings.Join(tests, " -o ") + " \\) -prune -o"
}

// Feed an explicit NUL-separated list to tar; --no-recursion leaves traversal
// to find. A new read error must never be treated as another reported skip.
func importResourceArchive(parent, name string, exclude []string) string {
	return "set -o pipefail; " + importPublicCD(parent) + " && " + importResourceFind(name, exclude) +
		" -print0 | tar -cf - --no-recursion --null -T -"
}

func importResourceNamedPath(name, p string) bool {
	return strings.HasPrefix(p, "./") && resourcePath(strings.TrimPrefix(p, "./")) &&
		(p == "./"+name || strings.HasPrefix(p, "./"+name+"/"))
}

func deniedImportDirs(ctx context.Context, d importDevice, full string) ([]string, error) {
	parent, name := path.Dir(full), path.Base(full)
	out, err := d.shell(ctx, importPublicCD(parent)+" && "+importResourceFind(name, nil)+
		" -type d ! \\( -readable -executable \\) -print0 -prune")
	if err != nil {
		return nil, err
	}
	var dirs []string
	if out == "" {
		return dirs, nil
	}
	if !strings.HasSuffix(out, "\x00") {
		return nil, errs.New(errs.Internal, "无法识别源游戏的资源目录清单").WithOutput("import resource directory scan: missing delimiter")
	}
	for p := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		if !importResourceNamedPath(name, p) || slices.Contains(dirs, p) {
			return nil, errs.New(errs.Internal, "源游戏的资源目录清单中有无效位置").WithOutput(fmt.Sprintf("import resource directory scan: invalid path %q", p))
		}
		dirs = append(dirs, p)
	}
	return dirs, nil
}

func skippedImportDirs(full string, dirs []string) []string {
	base := strings.TrimPrefix(path.Dir(full), "/sdcard/Android/")
	out := make([]string, 0, len(dirs))
	for _, p := range dirs {
		out = append(out, path.Join(base, strings.TrimPrefix(p, "./")))
	}
	return out
}

// This is the fallback after a normal scan of this entry failed. Confirm
// individual denied directories, then replan only the remainder. No source
// settings, modes, groups or data are changed.
func planRestrictedResource(ctx context.Context, d importDevice, full string) (res instanceResource, dirs []string, err error) {
	dirs, err = deniedImportDirs(ctx, d, full)
	if err != nil || len(dirs) == 0 {
		return res, dirs, err
	}
	name := path.Base(full)
	if slices.Contains(dirs, "./"+name) {
		return res, dirs, nil
	}
	cd := importPublicCD(path.Dir(full))
	find := importResourceFind(name, dirs)
	set := "set -o pipefail; " + cd + " && "
	size, err := d.shell(ctx, set+find+" -type f -printf '%s\\n' | awk '{s+=$1} END {printf \"%.0f\",s}'")
	if err != nil {
		return res, nil, err
	}
	total, err := strconv.ParseInt(strings.TrimSpace(size), 10, 64)
	if err != nil || total < 0 {
		return res, nil, errs.New(errs.Internal, "无法确认要导入的文件大小").WithOutput(fmt.Sprintf("invalid import resource size: %q", size))
	}
	out, err := d.shell(ctx, set+find+` -type f ! -readable -printf '%s\t%p\0'`)
	if err != nil {
		return res, nil, err
	}
	res = instanceResource{Path: full, Size: total, Excluded: slices.Clone(dirs)}
	if out != "" {
		if !strings.HasSuffix(out, "\x00") {
			return instanceResource{}, nil, errs.New(errs.Internal, "无法统计源设备上未能读取的文件").WithOutput("import unreadable file scan: missing delimiter")
		}
		for record := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
			n, p, ok := strings.Cut(record, "\t")
			z, e := strconv.ParseInt(n, 10, 64)
			if !ok || !importResourceNamedPath(name, p) || e != nil || z < 0 || z > res.Size {
				return instanceResource{}, nil, errs.New(errs.Internal, "无法统计源设备上未能读取的文件").WithOutput("invalid unreadable import file record")
			}
			res.Excluded = append(res.Excluded, p)
			res.Unreadable++
			res.UnreadableBytes += z
			res.Size -= z
			if res.Example == "" {
				res.Example = path.Join(path.Dir(full), p)
			}
		}
	}
	return res, dirs, nil
}
