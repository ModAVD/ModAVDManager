//go:build linux && amd64

package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"syscall"

	"modavd/internal/ui"
)

const browserFile = true

// Both the state and the browser hand-off contain this process's login token.
// Never fall back to a shared temporary directory if the user has no cache.
func prepareBrowserDir() error {
	if _, err := os.UserCacheDir(); err != nil {
		return err
	}
	dir := ui.AppDataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 || int(fi.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return fmt.Errorf("管理器状态目录必须是当前用户的私有目录（权限 0700）：%s", dir)
	}
	return nil
}

// Pass a private local file to xdg-open, not the login URL in process arguments.
// Only the server can construct the target. It still exchanges the token for its
// usual HttpOnly cookie; the original page and all API checks stay in place.
func writeBrowserFile(path, baseURL, token string, port int) error {
	if port < 1 || port > 65535 || baseURL != fmt.Sprintf("http://127.0.0.1:%d/", port) || token == "" {
		return fmt.Errorf("管理器地址不对")
	}
	page := `<!doctype html><meta name="referrer" content="no-referrer"><meta http-equiv="refresh" content="0;url=` +
		baseURL + "?t=" + url.QueryEscape(token) + `">`
	return writePrivate(path, []byte(page))
}

func showBrowserFile(path string, noWindow bool) {
	file := (&url.URL{Scheme: "file", Path: path}).String()
	notice(fmt.Sprintf("请用本机浏览器打开 %s（登录文件请勿分享）", file))
	if noWindow || ui.HeadlessHost() {
		return
	}
	cmd := exec.Command("xdg-open", file)
	if err := cmd.Start(); err == nil {
		go cmd.Wait()
	}
}
