package approot

import (
	"fmt"
	"modavd/internal/emu/contract"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/kernelsu"
)

const (
	ManagerPackage   = "me.weishu.kernelsu"
	ManagerVersion   = "pm list packages --show-versioncode --user 0 " + ManagerPackage
	ManagerList      = "pm list packages --user 0 " + ManagerPackage
	ManagerHash      = `p=$(pm path --user 0 ` + ManagerPackage + `) && p=${p%%$'\n'*} && sha256sum "${p#package:}"`
	ManagerUninstall = "pm uninstall " + ManagerPackage
	ClearAppGrants   = "su 0 rm -f /data/adb/ksu/.allowlist"
)

// Unlike pm path, an empty successful list means absent. Never treat a
// transport error as proof that the manager has been removed.
func managerPresent(g GuestIO) (bool, error) {
	r := g.Shell(ManagerList, statusAdbTimeout)
	if r.Code != 0 {
		return false, errs.New(errs.Internal, "无法确认是否已安装 KernelSU 管理应用，没能识别原因").
			WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	for _, line := range contract.OutputLines(r.Out) {
		line = strings.TrimSpace(line)
		if line == "package:"+ManagerPackage {
			return true, nil
		}
		if line != "" && !strings.HasPrefix(line, "package:") {
			return false, errs.New(errs.Internal, "无法确认是否已安装 KernelSU 管理应用，没能识别原因").
				WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
		}
	}
	return false, nil
}

// A different digest can mean an update installed by the user. Only a
// successful, exact package/version match can suppress our normal install.
func newerManagerInstalled(g GuestIO) bool {
	r := g.Shell(ManagerVersion, statusAdbTimeout)
	if r.Code != 0 {
		return false
	}
	for _, line := range contract.OutputLines(r.Out) {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"+ManagerPackage+" versionCode:")
		if ok {
			code, err := strconv.ParseUint(v, 10, 64)
			return err == nil && code > kernelsu.NextManagerVersionCode
		}
	}
	return false
}

func (s *Service) installAppRoot(i int, g GuestIO) error {
	present, err := managerPresent(g)
	if err != nil {
		return err
	}
	profile := kernelsu.WindowsX64API37Profile
	dir := profile.NextDir(s.Root.EngineEmulatorDir())
	for _, f := range profile.Files {
		if !f.IsManager {
			continue
		}
		if present {
			r := g.Shell(ManagerHash, 0)
			fields := strings.Fields(r.Out)
			if r.Code != 0 || len(fields) == 0 || !contract.IsSHA256Hex(fields[0]) {
				return errs.Newf(errs.Internal, "实例 %d 无法核对已安装的 KernelSU 管理应用，没能识别原因", i).
					WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
			}
			if fields[0] == f.SHA256 {
				s.log().Infof("实例 %d 已安装同一份 KernelSU 管理应用，跳过安装", i)
				return nil
			}
			if newerManagerInstalled(g) {
				s.log().Infof("实例 %d 已安装更新的 KernelSU 管理应用，保留当前版本", i)
				return nil
			}
		}
		data, err := profile.ReadVerified(dir, f.Name)
		if err != nil {
			return errs.Wrap(errs.NotReady, err, "随附的 KernelSU 管理应用未通过校验").
				WithOutput("manager.apk: " + err.Error()).WithAdvice("重新完整解压 ModAVD 安装包")
		}
		if err = installManagerAPK(g, data); err != nil {
			return err
		}
		s.log().Infof("实例 %d 已安装随包的 KernelSU 管理应用", i)
		return nil
	}
	return errs.New(errs.NotReady, "KernelSU 清单缺少管理应用")
}

func installManagerAPK(g GuestIO, data []byte) error {
	// Push exactly the verified bytes, even if the package is being updated.
	dir, err := os.MkdirTemp("", "modavd-manager-")
	if err != nil {
		return errs.Wrap(errs.Internal, err, "无法在电脑上暂存 KernelSU 管理应用").
			WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	defer os.RemoveAll(dir)
	local := filepath.Join(dir, "manager.apk")
	if err = os.WriteFile(local, data, 0600); err != nil {
		return errs.Wrap(errs.Internal, err, "无法在电脑上暂存 KernelSU 管理应用").
			WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	remote := "/data/local/tmp/" + filepath.Base(dir) + ".apk"
	defer g.Shell("rm -f "+remote, 0)
	if r := g.ADB(nextInstallTimeout, "push", local, remote); r.Code != 0 {
		return errs.New(errs.Internal, "无法将 KernelSU 管理应用复制到实例，没能识别原因").
			WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	r := g.Shell("pm install -r "+remote, nextInstallTimeout)
	if r.Code != 0 || installResultLine(r.Out) != "Success" {
		return errs.New(errs.Internal, "KernelSU 管理应用安装失败，没能识别原因").
			WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	return nil
}

func (s *Service) removeAppRoot(i int, g GuestIO) error {
	present, err := managerPresent(g)
	if err != nil {
		return err
	}
	if present {
		r := g.Shell(ManagerUninstall, nextInstallTimeout)
		if r.Code != 0 || installResultLine(r.Out) != "Success" {
			return errs.Newf(errs.Internal, "实例 %d 未能卸载 KernelSU 管理应用，没能识别原因", i).
				WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
		}
		s.log().Infof("实例 %d 已卸载 KernelSU 管理应用", i)
	}
	if r := g.Shell(ClearAppGrants, 0); r.Code != 0 {
		return errs.Newf(errs.Internal, "实例 %d 未能清除应用的超级用户授权记录，没能识别原因", i).
			WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	s.log().Infof("实例 %d 已清除 KernelSU 授权记录，将重启以撤销应用 root", i)
	return nil
}

func installResultLine(s string) string {
	lines := strings.Split(s, "\n")
	for k := len(lines) - 1; k >= 0; k-- {
		if t := strings.TrimSpace(lines[k]); t != "" {
			return t
		}
	}
	return ""
}
