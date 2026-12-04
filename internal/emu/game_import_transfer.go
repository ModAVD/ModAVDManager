// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/errs"
)

type importProgress struct {
	pkg         string
	done, total int64
	last        time.Time
	report      func(Progress)
	// links and special files the tar copy left out since the last reset, and the first of them
	skipped        int
	skippedExample string
}

func (p *importProgress) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if time.Since(p.last) >= time.Second {
		p.update()
	}
	return len(b), nil
}

func (p *importProgress) update() {
	if p.report != nil {
		p.report(Progress{Step: "copy", Message: fmt.Sprintf("正在导入 %s（%d / %d MiB）", p.pkg, p.done>>20, p.total>>20), Done: int(1000 * p.done / max(1, p.total)), Total: 1000})
	}
	p.last = time.Now()
}

// Use shell v2 without a PTY so binary data and each guest command's exit status arrive separately.
func importStream(ctx context.Context, src, dst importDevice, read, write string, copyData func(io.Writer, io.Reader) error) error {
	from, err := adb.OpenBinaryShell(ctx, src.m.Root.ScriptAdbServerPort(), src.serial, src.script(read))
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := adb.OpenBinaryShell(ctx, dst.m.Root.ScriptAdbServerPort(), dst.serial, dst.script(write))
	if err != nil {
		return err
	}
	defer to.Close()
	// Drain diagnostics while writing. A full stderr pipe must not stall a large failed extraction.
	result := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, to)
		to.Close()
		result <- err
	}()
	err = copyData(to, from)
	if err == nil {
		err = to.CloseInput()
	}
	if err != nil {
		to.Close()
	}
	remoteErr := <-result
	if remoteErr != nil && err == nil {
		return remoteErr
	}
	if err != nil {
		return fmt.Errorf("%w (ModAVD: %v)", err, remoteErr)
	}
	return nil
}

// Forward only ordinary entries below the selected name. Discard ownership and extended metadata. Symbolic links and
// special files (devices, pipes) are left out, as importSize leaves them out of the size, and counted in p.skipped;
// any other kind of entry is an error.
func copyImportTar(w io.Writer, r io.Reader, name string, p *importProgress) error {
	in := tar.NewReader(r)
	out := tar.NewWriter(w)
	seen := false
	for {
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/")
		if !resourcePath(rel) || (rel != name && !strings.HasPrefix(rel, name+"/")) {
			return fmt.Errorf("tar: %q", h.Name)
		}
		mode := int64(0660)
		switch h.Typeflag {
		case tar.TypeDir:
			mode = 0770
		case tar.TypeReg:
		case tar.TypeSymlink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			if p.skipped++; p.skipped == 1 {
				p.skippedExample = rel
			}
			continue
		default:
			return fmt.Errorf("tar: %q (type %d)", rel, h.Typeflag)
		}
		if err := out.WriteHeader(&tar.Header{Name: rel, Size: h.Size, Mode: mode, Typeflag: h.Typeflag}); err != nil {
			return err
		}
		if _, err = io.Copy(io.MultiWriter(out, p), in); err != nil {
			return err
		}
		seen = true
	}
	if !seen {
		return io.ErrUnexpectedEOF
	}
	// Some tar implementations pad the last block. Drain it before waiting for adb.
	if _, err := io.Copy(io.Discard, r); err != nil {
		return err
	}
	return out.Close()
}

// Android and the download-disk watcher can create a new package directory before
// its final ownership and access mode are visible through shared storage. Retry
// only the mkdir/mktemp step, before any file has been transferred.
func (d importDevice) prepareImportDir(ctx context.Context, cmd string) (string, error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err := d.shell(ctx, cmd)
		var exit *exec.ExitError
		if err == nil || d.identity == "" || !errors.As(err, &exit) || !strings.Contains(err.Error(), "Permission denied") || time.Now().After(deadline) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return "", ctxErr(ctx)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (d importDevice) stage(ctx context.Context, parent string) (string, func(), error) {
	out, err := d.prepareImportDir(ctx, "mkdir -p "+importQuote(parent)+" && mktemp -d "+importQuote(parent+"/.modavd-import.XXXXXXXX"))
	dir := strings.TrimSpace(out)
	if err != nil {
		return "", nil, err
	}
	if path.Dir(dir) != parent || !strings.HasPrefix(path.Base(dir), ".modavd-import.") || !resourcePath(path.Base(dir)) {
		return "", nil, fmt.Errorf("mktemp: %q", dir)
	}
	return dir, func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := d.shell(cleanup, importUnstage+"\nunstage "+importQuote(dir)+" "+importQuote(parent)); err != nil {
			d.m.Log.Warnf("清理导入临时目录失败：%v", err)
		}
	}, nil
}

// importMounts is the file in a staging directory (see stage) where publishResources writes down, before it makes
// one, each directory it makes a staging directory of its own in: one on another mount, deeper in the resource.
const importMounts = ".modavd-mounts"

// importUnstage defines unstage <staging directory> <its parent>: it removes the staging directories that
// publishResources made on other mounts and wrote down in the staging directory's importMounts (only those below
// the parent and named like stage names them), and then the staging directory itself. A staging directory whose
// other ones could not all be removed is kept, with its list, for the next cleanup.
const importUnstage = `unstage() {
 ok=0 last=
 if [ -f "$1/` + importMounts + `" ]; then
  while IFS= read -r p; do
   [ "$p" != "$last" ] || continue
   last=$p
   case $p in "$2"/*) ;; *) continue ;; esac
   for t in "$p"/.modavd-import.????????; do
    if [ -d "$t" ] && [ ! -L "$t" ]; then rm -rf "$t" || ok=1; fi
   done
  done < "$1/` + importMounts + `"
 fi
 [ "$ok" = 0 ] && rm -rf "$1"
}`

// importLive starts each guest command that can go on writing an import's staging directories after the adb client
// that started it is gone (the manager was ended or canceled the import). checkNoLiveImport looks for it.
const importLive = ": modavd-import-live; "

// checkNoLiveImport refuses to start an import while a command of an earlier one (see importLive) still runs on the
// target: its staging directories are in use, and the cleanup of the new import would remove them. It looks at the
// command lines of all processes, which the shell user may read; the search term is put together at run time, so
// the command does not find itself.
func checkNoLiveImport(ctx context.Context, dst importDevice) error {
	out, err := dst.shell(ctx, `command -v grep >/dev/null || exit 127; m=modavd-import; grep -lsF -e "$m-live" /proc/[0-9]*/cmdline; true`)
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "" {
		return errs.New(errs.PrecheckFailed, "上一次导入还在目标实例里进行，请过几分钟再试；一直这样请重启目标实例")
	}
	return nil
}

// as returns the device running its commands as the given su identity.
func (d importDevice) as(identity string) importDevice {
	d.identity = identity
	return d
}

// resourceParents lists, without repeats, the directories the staging directories of resources are made in.
func resourceParents(resources []string) []string {
	var parents []string
	for _, f := range resources {
		if dir := path.Dir(f); !slices.Contains(parents, dir) {
			parents = append(parents, dir)
		}
	}
	return parents
}

// removeStaleImportDirs deletes the staging directories (see stage) an interrupted import left in parents, with the
// ones on other mounts they list (see importUnstage). It runs under the instance lock, and checkNoLiveImport has
// found no command of an earlier import still running, so no other import can own one. Only directories directly in
// a parent whose name is exactly .modavd-import. and eight more characters are removed. Failing to remove them only
// wastes space, so it is logged and the import goes on.
func removeStaleImportDirs(ctx context.Context, d importDevice, parents []string) error {
	for _, parent := range parents {
		p := importQuote(parent)
		_, err := d.shell(ctx, importUnstage+"\nst=0\nif [ -d "+p+" ] && [ ! -L "+p+" ]; then\n for s in "+p+"/.modavd-import.????????; do\n  if [ -d \"$s\" ] && [ ! -L \"$s\" ]; then unstage \"$s\" "+p+" || st=1; fi\n done\nfi\nexit $st")
		if e := ctxErr(ctx); e != nil {
			return e
		}
		if err != nil {
			d.m.Log.Warnf("清理上次导入留下的临时目录失败：%v", err)
		}
	}
	return nil
}

// Merge directories without removing target-only files. Replace differing regular files only on request,
// using a rename after staging on the destination filesystem.
const publishResources = `publish() {
 [ ! -L "$2" ] || return 1
 if [ -d "$1" ] && [ -d "$2" ]; then
   for child in "$1"/* "$1"/.[!.]* "$1"/..?*; do
     [ -e "$child" ] || continue
     publish "$child" "$2/${child##*/}" || return $?
   done
   return 0
 fi
 mode=-nT
 if [ -e "$2" ]; then
   if [ -f "$1" ] && [ -f "$2" ]; then
     cmp -s "$1" "$2" && return 0
     [ $? = 1 ] || return 1
     if [ "$overwrite" = true ]; then mode=-fT; fi
   fi
   if [ "$mode" = -nT ]; then echo "$2" >&2; return 73; fi
 fi
 # A game download folder may be a separate mount. mv would fall back to a
 # non-atomic copy directly into the final name; stage inside that mount instead.
 srcdev=$(stat -c %d "$1") && dstdev=$(stat -c %d "${2%/*}") || return 1
 if [ "$srcdev" != "$dstdev" ]; then
   need=$(du -sk "$1") && avail=$(df -Pk "${2%/*}") || return 1
   avail=$(echo "$avail" | tail -1 | awk '{print $4}')
   [ "${need%%[[:space:]]*}" -le "$avail" ] || { echo "$2" >&2; return 74; }
   # Write down where the staging directory goes before making it: cut short, it is deeper than the cleanup looks.
   printf '%s\n' "${2%/*}" >> "$mounts" || return 1
   (tmp=$(mktemp -d "${2%/*}/.modavd-import.XXXXXXXX") || exit 1
    trap 'rm -rf "$tmp"' EXIT
    cp -R "$1" "$tmp/item" && publish "$tmp/item" "$2")
   return $?
 fi
 mv "$mode" "$1" "$2" || return 1
 [ -e "$1" ] || return 0
 # Android's download-disk watcher may have created the directory before mv.
 if [ -d "$1" ] && [ -d "$2" ]; then
   publish "$1" "$2"
   return $?
 fi
 echo "$2" >&2
 return 73
}`

// publishCommand publishes the item name of the staging directory dir as full, writing the staging directories it
// makes on other mounts down in dir (see importUnstage).
func publishCommand(dir, name, full string, overwrite bool) string {
	staged, final := importQuote(path.Join(dir, name)), importQuote(full)
	return importLive + publishResources + "\nmounts=" + importQuote(path.Join(dir, importMounts)) + "\noverwrite=" + strconv.FormatBool(overwrite) + "\npublish " + staged + " " + final
}

// importStreamFunc is replaced in tests.
var importStreamFunc = importStream

// copyResource transfers one selected resource into a staging directory next to its destination and publishes it.
// want is the size counted before the transfer: an item whose transferred bytes differ is not published.
// unreadable is the number of files in it the source shell cannot read (example is one of them), already left out of want.
func copyResource(ctx context.Context, src, dst importDevice, full string, want int64, unreadable int, example string, overwrite bool, p *importProgress) error {
	parent, name := path.Split(full)
	parent = strings.TrimSuffix(parent, "/")
	if name == importMounts {
		return errs.Newf(errs.InvalidArgument, "不能导入名为 %s 的资源", importMounts)
	}
	// pkgRoot is exactly /sdcard/Android/{data,obb}/<validated package>.
	parts := strings.SplitN(strings.TrimPrefix(full, "/sdcard/Android/"), "/", 3)
	pkgRoot := "/sdcard/Android/" + parts[0] + "/" + parts[1]
	// The installer may not have created the package directory. Give mkdir the
	// shared-storage group for that parent only. Extraction runs as the app UID.
	mkdir := dst
	if parts[0] == "obb" {
		mkdir.identity += ",1079"
	} else {
		mkdir.identity += ",1078"
	}
	base := importQuote(pkgRoot)
	if _, err := mkdir.prepareImportDir(ctx, "[ ! -L "+base+" ] && mkdir -p "+base); err != nil {
		return err
	}
	// Refuse links in an existing target's ancestors before creating the next level.
	for prefix := parent; prefix != pkgRoot; prefix = path.Dir(prefix) {
		if _, err := dst.shell(ctx, "[ ! -L "+importQuote(prefix)+" ]"); err != nil {
			return err
		}
	}
	dir, cleanup, err := dst.stage(ctx, parent)
	if err != nil {
		return err
	}
	defer cleanup()
	read := importPublicCD(parent) + " && tar -cf - " + importQuote("./"+name)
	if unreadable > 0 {
		// tar skips a file it cannot open and exits 1 at the end. Only that status is let through; the size check below
		// still proves everything else arrived.
		read = importPublicCD(parent) + " && { tar -cf - " + importQuote("./"+name) + " || [ $? = 1 ]; }"
	}
	write := "tar -xomf - -C " + importQuote(dir)
	before := p.done
	p.skipped, p.skippedExample = 0, ""
	if err := importStreamFunc(ctx, src, dst, read, write, func(w io.Writer, r io.Reader) error { return copyImportTar(w, r, name, p) }); err != nil {
		return err
	}
	if unreadable > 0 {
		dst.m.Log.Warnf("导入 %s 时跳过了 %d 个读不了的文件（例如 %s）", full, unreadable, example)
	}
	if p.skipped > 0 {
		dst.m.Log.Warnf("导入 %s 时跳过了 %d 个符号链接或特殊文件（例如 %s）", full, p.skipped, p.skippedExample)
	}
	// Publish only after the transferred size matches. Cleanup removes this item's staging directory.
	if got := p.done - before; got != want {
		return errs.New(errs.Internal, "源文件大小在导入期间发生变化，请退出游戏后重试")
	}
	// A game may have started during the transfer. Check as shell, before publishing as the app UID.
	if err := checkGamesStopped(ctx, src, dst.as(""), []ImportGame{{Package: parts[1]}}); err != nil {
		return err
	}
	// Stage and destination share a filesystem, so each newly published file arrives whole.
	_, err = dst.shell(ctx, publishCommand(dir, name, full, overwrite))
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 73:
			return errs.Newf(errs.AlreadyExists, "目标已有不同内容，请另选实例或资源：%v", err)
		case 74:
			return errs.Newf(errs.PrecheckFailed, "目标资源目录空间不足：%v", err)
		}
	}
	return err
}
