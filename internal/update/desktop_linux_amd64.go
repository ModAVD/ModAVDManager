//go:build linux && amd64

package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"modavd/internal/errs"
)

func LinuxPythonReady() bool { return linuxPythonReady() }

var linuxPythonReady = sync.OnceValue(func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/python3", "-I", "-B", "-c",
		"import sys; sys.exit(sys.version_info < (3,11))").Run() == nil
})

func (u *Updater) LinuxDesktopStatus(st *Status, exe string) {
	st.Source, st.CDKSet, st.GitHubTokenSet = SourceGitHub, false, false
	st.PreparedVersion = ""
	st.NotUpdatableReason = "请先安装带更新程序的 Linux x64 整包，再从整包目录启动管理器"
	st.Updatable = false
	if st.CurrentVersion == "" || exe != filepath.Join(u.Root.Dir, "modavd-gui") {
		return
	}
	var m struct {
		Format   string `json:"format"`
		Platform string `json:"platform"`
		Version  string `json:"version"`
		Files    map[string]struct {
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	info, err := os.Lstat(u.Root.ManifestPath())
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return
	}
	content, err := os.ReadFile(u.Root.ManifestPath())
	if err != nil || len(content) > 2<<20 || json.Unmarshal(content, &m) != nil ||
		m.Format != "modavd-linux-desktop-v1" || m.Platform != "linux-x64" || "v"+m.Version != st.CurrentVersion {
		return
	}
	helper := filepath.Join(u.Root.Dir, "update.py")
	fi, err := os.Lstat(helper)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return
	}
	data, err := os.ReadFile(helper)
	sum := sha256.Sum256(data)
	if err != nil || len(data) == 0 || hex.EncodeToString(sum[:]) != m.Files["update.py"].SHA256 {
		return
	}
	dir, err := os.Stat(u.Root.Dir)
	if err != nil || os.Geteuid() == 0 || dir.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		st.NotUpdatableReason = "请用拥有安装目录的普通用户更新"
		return
	}
	if !linuxPythonReady() {
		st.NotUpdatableReason = "请先安装 Python 3.11 或更高版本再更新"
		return
	}
	st.NotUpdatableReason, st.Updatable = "", true
}

func (u *Updater) PrepareLinuxDesktop(ctx context.Context, checked *Status, exe string, reopen []string) (io.WriteCloser, error) {
	file, err := os.CreateTemp(u.Root.Dir, ".modavd-download-*")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// Never reopen this download by name. The child inherits it as descriptor 3.
	if err := os.Remove(file.Name()); err != nil {
		return nil, err
	}
	digest, err := u.DownloadLinuxDesktop(ctx, checked, file)
	if err != nil {
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	current := u.Status()
	u.LinuxDesktopStatus(current, exe)
	if !current.Updatable || current.CurrentVersion != checked.CurrentVersion {
		return nil, errs.New(errs.NotReady, "请重新检查 Linux 更新并确认要安装的版本")
	}
	version := strings.TrimPrefix(checked.LatestVersion, "v")
	u.step("verifying", "正在核对 Linux 桌面包")
	return u.prepareLinuxInstall(ctx, file, digest, version, reopen)
}

// The installed helper verifies and unpacks the already checked archive before
// the user-approved shutdown. Only a commit lets it swap after our exit.
func (u *Updater) prepareLinuxInstall(ctx context.Context, file *os.File, digest, version string, reopen []string) (io.WriteCloser, error) {
	args := []string{"-I", "-B", filepath.Join(u.Root.Dir, "update.py"), "--handoff", version, digest}
	cmd := exec.Command("/usr/bin/python3", append(args, reopen...)...)
	cmd.Dir = u.Root.Dir
	cmd.ExtraFiles = []*os.File{file}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	ready := make(chan bool, 1)
	go func() {
		line, err := bufio.NewReader(io.LimitReader(output, 32)).ReadString('\n')
		ready <- err == nil && line == "ready\n"
		_ = cmd.Wait()
	}()
	select {
	case ok := <-ready:
		if ok {
			return input, nil
		}
	case <-ctx.Done():
		input.Close()
		return nil, ctx.Err()
	case <-time.After(2 * time.Minute):
	}
	input.Close()
	return nil, errs.New(errs.NotReady, "Linux 桌面包校验失败，请检查本机程序、下载包和可用空间")
}
