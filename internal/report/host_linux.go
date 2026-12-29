//go:build linux && amd64

package report

import (
	"context"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"modavd/internal/linux"
	"modavd/internal/posix"
	"modavd/internal/root"
)

type linuxHost struct {
	posixHost
	linuxFacts
}

func newHost() (Host, error) { return linuxHost{linuxFacts: linuxFacts{os.DirFS("/")}}, nil }

func (h linuxHost) report() nativeReport {
	return linuxReport(h.linuxFacts, linux.KVMAccess(), linuxIdentity(), posix.OpenDiagnostic)
}

// linuxIdentity adds the account's own name and home, which a service or su can leave out of the environment.
func linuxIdentity() nativeIdentity {
	id := localIdentity()
	if u, err := user.Current(); err == nil {
		id.homes, id.users = append(id.homes, u.HomeDir), append(id.users, u.Username)
	}
	return id
}

func (h linuxHost) configuration(ctx context.Context, r *root.Root) *ConfigResult {
	n := h.report()
	return n.config(ctx, r, h, n.instances(r), CollectOptions{})
}

func (h linuxHost) collect(ctx context.Context, r *root.Root, opt CollectOptions) (*CollectResult, error) {
	return h.report().collect(ctx, r, h, opt)
}

func (linuxHost) Drive(path string) (Drive, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return Drive{}, err
	}
	size := uint64(stat.Bsize)
	return Drive{Name: "实例所在卷", Free: stat.Bavail * size, Total: stat.Blocks * size, Format: linux.VolumeType(int64(stat.Type))}, nil
}

func desktopDir() (string, error)     { return linux.DesktopDir() }
func copyClipboard(text string) error { return linux.CopyClipboard(text) }
func openExplorer(path string) error  { return linux.ShowInFolder(path) }
func isHidden(info fs.FileInfo) bool  { return strings.HasPrefix(info.Name(), ".") }
func longPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}
