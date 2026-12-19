//go:build windows

package adb

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/host"
)

// StopOwnedServers is used only after the root's instances are stopped and its lifecycle
// locks are held. In contrast with ordinary ADB use, a protocol response is not proof of ownership.
func (c *Client) StopOwnedServers(ctx context.Context) error {
	if err := c.Root.CheckAdbPorts(); err != nil {
		return err
	}
	want, err := filepath.EvalSymlinks(c.Root.AdbExe())
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(c.Root.Dir, want)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) ||
		!strings.EqualFold(want, filepath.Clean(c.Root.AdbExe())) {
		return errs.New(errs.PrecheckFailed, "准备移动只使用这个整包内的 adb 程序")
	}
	for _, port := range []int{c.Root.AdbServerPort(), c.Root.ScriptAdbServerPort()} {
		pid, up, err := rootMoveListenerPID(port)
		if err != nil {
			return err
		}
		if !up {
			continue
		}
		p, ok := host.FindProcess(pid)
		if !ok {
			return errs.Newf(errs.Busy, "无法确认端口 %d 上的 adb 属于这个整包，请先结束该整包的 adb", port)
		}
		path, err := p.ImagePath()
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		if err != nil || !strings.EqualFold(path, want) {
			return errs.Newf(errs.Busy, "无法确认端口 %d 上的 adb 属于这个整包，请先结束该整包的 adb", port)
		}
		if pid2, up2, err := rootMoveListenerPID(port); err != nil || !up2 || pid2 != pid {
			return errs.Newf(errs.Busy, "端口 %d 的 adb 已变化，请稍后重试", port)
		}
		res := c.execAdb(ctx, false, nil, killServerTimeout, killServerTimeout, []string{"kill-server"},
			rootMoveStopArgs(port))
		if !c.waitServerGone(ctx, port, serverStopWait) {
			if ctx.Err() != nil {
				return canceled(ctx)
			}
			return errs.Newf(errs.Busy, "无法关闭本整包的 adb（端口 %d）：%s", port, res.Out)
		}
		c.forgetServer(port)
	}
	return nil
}

func rootMoveStopArgs(port int) []string {
	// Override ANDROID_ADB_SERVER_ADDRESS / ADB_SERVER_SOCKET inherited from
	// the caller. The owner above was verified on this machine only.
	return []string{"-H", "127.0.0.1", "-P", strconv.Itoa(port), "kill-server"}
}

func rootMoveListenerPID(port int) (uint32, bool, error) {
	open, err := host.Listeners()
	if err != nil {
		return 0, false, err
	}
	return uniqueRootMoveListener(open, port)
}

func uniqueRootMoveListener(open []host.Listener, port int) (uint32, bool, error) {
	var pid uint32
	for _, row := range open {
		if row.Port != port {
			continue
		}
		if row.PID == 0 || (pid != 0 && pid != row.PID) {
			return 0, false, errs.Newf(errs.Busy, "无法确认端口 %d 上的 adb 属于这个整包，请先结束该整包的 adb", port)
		}
		pid = row.PID
	}
	return pid, pid != 0, nil
}
