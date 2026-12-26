package installerx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/guest"
)

// Install pushes InstallerX-Revived and its privapp allowlist XML into the instance's writable system overlay and
// removes the stock PackageInstaller. Returns changed=true when files were written and a cold boot is needed to load
// them. Does nothing (changed=false, nil) when components/installerx-revived.apk is not present.
func (s Service) Install(ctx context.Context, i int) (_ bool, retErr error) {
	if s.Pending(i) {
		return false, ErrUnsafe
	}
	if s.KeepsStock(i) {
		return false, nil
	}
	want, ok := s.Payload()
	if !ok {
		return false, nil
	}
	serial := s.Root.Ports().Serial(i)
	if res := s.Shell(ctx, i, "su 0 rm -rf "+GuestDir+" && mkdir -p "+GuestDir, 0); res.Code != 0 {
		return false, errs.Newf(errs.Internal, "实例 %d 无法创建应用安装器所需的文件夹", i).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", GuestDir, res.Code, contract.Tail(res.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	defer func() {
		// A disconnected shell can still be using the staged files. Recovery uses a separate script path.
		if !errors.Is(retErr, ErrUnsafe) {
			s.Shell(ctx, i, "su 0 rm -rf "+GuestDir, 0)
		}
	}()

	tmpDir, err := os.MkdirTemp("", "modavd-installerx-*")
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法在电脑上准备应用安装器所需的文件").
			WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	defer os.RemoveAll(tmpDir)
	operation := filepath.Base(tmpDir)

	scriptPath, err := guest.LocalFile(filepath.Join(tmpDir, "script"), guest.InstallerX)
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法在电脑上准备应用安装器所需的文件").
			WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	xmlPath := filepath.Join(tmpDir, "privapp-permissions.xml")
	if err := os.WriteFile(xmlPath, []byte(PermissionsXML), 0o644); err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法在电脑上准备应用安装器所需的文件").
			WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	wantPath := filepath.Join(tmpDir, "want.txt")
	if err := os.WriteFile(wantPath, []byte(want.APKSHA+" "+want.XMLSHA+" "+operation+"\n"), 0o644); err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法在电脑上准备应用安装器所需的文件").
			WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}

	pushes := []struct{ local, remote string }{
		{scriptPath, GuestDir + "/installerx.sh"},
		{wantPath, GuestDir + "/want.txt"},
		{xmlPath, GuestDir + "/privapp-permissions.xml"},
		{want.APKPath, GuestDir + "/InstallerXRevived.apk"},
	}
	for _, p := range pushes {
		res := s.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: PushTimeout, Reregister: true},
			"push", p.local, p.remote)
		if res.Code != 0 {
			return false, errs.Newf(errs.Internal, "应用安装器的文件未能全部复制到实例 %d，没能识别原因", i).
				WithOutput(fmt.Sprintf("%s (exit %d): %s", filepath.Base(p.remote), res.Code, contract.Tail(res.Out, 200))).WithAdvice("重新启动实例后再试")
		}
	}

	_, bootID, _ := s.GuestBoot(ctx, i)
	if !contract.IsBootID(bootID) {
		return false, errors.New("无法确认实例本次开机状态，未安装应用安装器")
	}
	if err := s.Begin(i, bootID); err != nil {
		return false, err
	}
	script := "sh " + GuestDir + "/installerx.sh"
	res := s.Su(ctx, i, script+" install "+GuestDir+" "+bootID+" "+operation, ScriptTimeout)
	return s.FinishAttempt(i, res, func() adb.Result {
		return s.Su(ctx, i, script+" check "+GuestDir+" "+bootID+" "+want.APKSHA+" "+want.XMLSHA, guestHashTimeout)
	})
}

func (s Service) FinishAttempt(i int, res adb.Result, check func() adb.Result) (bool, error) {
	got := ParseResult(res.Out)
	installed := res.Code == 0 && got == "installed"
	safe := res.Code == 0 && (got == "installed" || got == "unchanged") ||
		res.Code == 1 && (got == "failed" || got == "bad-file") || res.Code == 3 && got == "not-writable"
	if !safe && got != "unsafe" && got != "busy" {
		probe := check()
		checked := ParseResult(probe.Out)
		installed = probe.Code == 0 && checked == "installed"
		safe = installed || probe.Code == 0 && checked == "safe"
	}
	if !safe {
		return false, errs.Wrap(errs.CodeOf(ErrUnsafe), ErrUnsafe, "应用安装器状态未通过核验，需先恢复").WithOutput(resultDetail(res))
	}
	if err := s.Finish(i, true); err != nil {
		return false, err
	}
	switch {
	case installed:
		return true, nil
	case res.Code == 0 && got == "unchanged":
		return false, nil
	default:
		return false, errs.New(errs.Internal, "应用安装器未能完成安装，没能识别原因").WithOutput(resultDetail(res))
	}
}

// Setup runs installerx.sh postboot on bridged instances: on every boot it applies a fabricated Settings overlay so
// the system "Disable" button cannot disable the sole system installer (preventing a cold-boot crash), and once per
// instance it grants POST_NOTIFICATIONS while leaving launcher icon visibility to the user. Best effort: never fails
// boot.
func (s Service) Setup(ctx context.Context, i int) {
	if !contract.RegularFile(s.bridgeMarker(i)) {
		return
	}
	remote, ok := s.PushGuestScript(ctx, i, guest.InstallerX)
	if !ok {
		return
	}
	res := s.Su(ctx, i, "sh "+remote+" postboot", 0)
	for _, line := range contract.OutputLines(res.Out) {
		if strings.TrimSpace(line) == "PROTECTION failed" {
			s.Log.Warnf("实例 %d 未能保护应用安装器免于被停用: %s", i, resultDetail(res))
			break
		}
	}
	if res.Code != 0 {
		s.Log.Debugf("实例 %d 应用安装器开机收尾未完成: %s", i, contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		return
	}
	if ParseResult(res.Out) == "ok" {
		s.Log.Debugf("实例 %d 应用安装器: %s 通知权限已就位", i, Package)
	}
}
