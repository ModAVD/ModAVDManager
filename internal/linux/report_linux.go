//go:build linux && amd64

package linux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/errs"
)

// KVMAccess is nil when this user may read and write /dev/kvm. It does not open the device.
func KVMAccess() error { return unix.Access("/dev/kvm", unix.R_OK|unix.W_OK) }

// VolumeType names the file system of a statfs result, or gives its number.
func VolumeType(magic int64) string {
	switch magic {
	case unix.EXT4_SUPER_MAGIC:
		return "ext4"
	case unix.BTRFS_SUPER_MAGIC:
		return "btrfs"
	case unix.XFS_SUPER_MAGIC:
		return "xfs"
	case unix.F2FS_SUPER_MAGIC:
		return "f2fs"
	case unix.TMPFS_MAGIC:
		return "tmpfs"
	case unix.NFS_SUPER_MAGIC:
		return "nfs"
	case unix.FUSE_SUPER_MAGIC:
		return "fuse"
	case unix.OVERLAYFS_SUPER_MAGIC:
		return "overlayfs"
	}
	return "0x" + strconv.FormatInt(magic, 16)
}

// DesktopDir is the user's desktop folder, whatever its language, or the home folder when there is none.
func DesktopDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir := filepath.Join(home, "Desktop")
	if out, err := exec.CommandContext(ctx, "xdg-user-dir", "DESKTOP").Output(); err == nil {
		dir = strings.TrimSpace(string(out))
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() || !filepath.IsAbs(dir) {
		return home, nil
	}
	return dir, nil
}

// CopyClipboard sends the text through stdin, never as an argument. Both programs stay in the background to serve
// the text to other programs.
func CopyClipboard(text string) error {
	name, args := "", []string(nil)
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		name, args = "wl-copy", []string{"--type", "text/plain"}
	}
	if _, err := exec.LookPath(name); err != nil && os.Getenv("DISPLAY") != "" {
		name, args = "xclip", []string{"-selection", "clipboard"}
	}
	if _, err := exec.LookPath(name); err != nil {
		return errs.New(errs.Unsupported, "复制到剪贴板需要桌面环境和 wl-copy 或 xclip")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(text)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return errs.Wrap(errs.Internal, err, "未能复制到剪贴板").WithOutput(err.Error())
	}
	return nil
}

// ShowInFolder opens the folder of a file: xdg-open cannot select it there.
func ShowInFolder(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	cmd := exec.Command("xdg-open", filepath.Dir(path))
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // some desktops keep it until the file manager closes
	return nil
}
