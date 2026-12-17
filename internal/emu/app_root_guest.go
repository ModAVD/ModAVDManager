package emu

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/kernelsu"
)

const (
	managerPackage   = "me.weishu.kernelsu"
	managerVersion   = "pm list packages --show-versioncode --user 0 " + managerPackage
	managerList      = "pm list packages --user 0 " + managerPackage
	managerHash      = `p=$(pm path --user 0 ` + managerPackage + `) && p=${p%%$'\n'*} && sha256sum "${p#package:}"`
	managerUninstall = "pm uninstall " + managerPackage
	clearAppGrants   = "su 0 rm -f /data/adb/ksu/.allowlist"
)

// Unlike pm path, an empty successful list means absent. Never treat a
// transport error as proof that the manager has been removed.
func managerPresent(g guestIO) (bool, error) {
	r := g.shell(managerList, statusAdbTimeout)
	if r.Code != 0 {
		return false, fmt.Errorf("查询 KernelSU 管理应用失败：%s", tail(r.Out, 200))
	}
	for _, line := range outputLines(r.Out) {
		line = strings.TrimSpace(line)
		if line == "package:"+managerPackage {
			return true, nil
		}
		if line != "" && !strings.HasPrefix(line, "package:") {
			return false, fmt.Errorf("查询 KernelSU 管理应用失败：%s", tail(r.Out, 200))
		}
	}
	return false, nil
}

// A different digest can mean an update installed by the user. Only a
// successful, exact package/version match can suppress our normal install.
func newerManagerInstalled(g guestIO) bool {
	r := g.shell(managerVersion, statusAdbTimeout)
	if r.Code != 0 {
		return false
	}
	for _, line := range outputLines(r.Out) {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"+managerPackage+" versionCode:")
		if ok {
			code, err := strconv.ParseUint(v, 10, 64)
			return err == nil && code > kernelsu.NextManagerVersionCode
		}
	}
	return false
}

func (m *Manager) installAppRoot(i int, g guestIO) error {
	present, err := managerPresent(g)
	if err != nil {
		return err
	}
	profile := kernelsu.WindowsX64API37Profile
	dir := profile.NextDir(m.Root.EngineEmulatorDir())
	for _, f := range profile.Files {
		if !f.IsManager {
			continue
		}
		if present {
			r := g.shell(managerHash, 0)
			fields := strings.Fields(r.Out)
			if r.Code != 0 || len(fields) == 0 || !isSHA256Hex(fields[0]) {
				return fmt.Errorf("查询 KernelSU 管理应用失败：%s", tail(r.Out, 200))
			}
			if fields[0] == f.SHA256 {
				m.Log.Infof("实例 %d 已安装同一份 KernelSU 管理应用，跳过安装", i)
				return nil
			}
			if newerManagerInstalled(g) {
				m.Log.Infof("实例 %d 已安装更新的 KernelSU 管理应用，保留当前版本", i)
				return nil
			}
		}
		data, err := profile.ReadVerified(dir, f.Name)
		if err != nil {
			return errs.Wrap(errs.NotReady, err, "KernelSU 文件校验失败：manager.apk").WithAdvice(nextPackageAdvice)
		}
		if err = installManagerAPK(g, data); err != nil {
			return err
		}
		m.Log.Infof("实例 %d 已安装随包的 KernelSU 管理应用", i)
		return nil
	}
	return errs.New(errs.NotReady, "KernelSU 清单缺少管理应用")
}

func installManagerAPK(g guestIO, data []byte) error {
	// Push exactly the verified bytes, even if the package is being updated.
	dir, err := os.MkdirTemp("", "modavd-manager-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	local := filepath.Join(dir, "manager.apk")
	if err = os.WriteFile(local, data, 0600); err != nil {
		return err
	}
	remote := "/data/local/tmp/" + filepath.Base(dir) + ".apk"
	defer g.shell("rm -f "+remote, 0)
	if r := g.adb(nextInstallTimeout, "push", local, remote); r.Code != 0 {
		return fmt.Errorf("推送 %s 失败：%s", "manager.apk", tail(r.Out, 200))
	}
	r := g.shell("pm install -r "+remote, nextInstallTimeout)
	if r.Code != 0 || installResultLine(r.Out) != "Success" {
		return fmt.Errorf("安装 KernelSU 管理应用失败：%s", tail(r.Out, 200))
	}
	return nil
}

func (m *Manager) removeAppRoot(i int, g guestIO) error {
	present, err := managerPresent(g)
	if err != nil {
		return err
	}
	if present {
		r := g.shell(managerUninstall, nextInstallTimeout)
		if r.Code != 0 || installResultLine(r.Out) != "Success" {
			return fmt.Errorf("卸载 KernelSU 管理应用失败：%s", tail(r.Out, 200))
		}
		m.Log.Infof("实例 %d 已卸载 KernelSU 管理应用", i)
	}
	if r := g.shell(clearAppGrants, 0); r.Code != 0 {
		return fmt.Errorf("清除 KernelSU 授权记录失败：%s", tail(r.Out, 200))
	}
	m.Log.Infof("实例 %d 已清除 KernelSU 授权记录，将重启以撤销应用 root", i)
	return nil
}
