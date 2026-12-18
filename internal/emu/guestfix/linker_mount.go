package guestfix

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
	"modavd/internal/lnkfix"
)

// Mount runs the step: probe zygote64/root/nsenter, reuse the copy when the record still matches, otherwise
// pull the image's linker, patch it, push the copy and label it, bind-mount it in zygote64's namespace and verify the
// mounted hash. The state says what the check established: mounted, not mounted, or unknown (the mount was sent but
// the guest could not be checked, so it may be in effect).
func (s LinkerService) Mount(ctx context.Context, i int, fx AliasIO) LinkerState {
	if err := ctx.Err(); err != nil {
		return NotMounted
	}
	probe := fx.Shell(LinkerProbeScript, 0)
	p := ParseProbe(probe.Out)
	switch {
	case !p.OK:
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 读不出客体现状: %s", i, contract.OrText(contract.Tail(probe.Out, 200), "无输出"))
		return NotMounted
	case p.Zygote == "":
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 客体里找不到 zygote64 进程", i)
		return NotMounted
	case !p.Root:
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 取不到 root（su 0 不可用）", i)
		return NotMounted
	case p.Nsenter == "":
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 客体里没有 nsenter", i)
		return NotMounted
	}

	state := fx.Shell(LinkerStateScript, 0)
	orig, alias := ParseState(state.Out)
	if !contract.IsSHA256Hex(orig) {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 读不出 %s 的哈希: %s", i, ImagePath,
			contract.OrText(contract.Tail(state.Out, 200), "无输出"))
		return NotMounted
	}
	fix := ""
	if rec, ok := ReadRecord(fx.Record); ok && rec.OrigSHA256 == orig && rec.FixSHA256 == alias {
		fix = rec.FixSHA256
		s.Log.Infof("实例 %d linker64 符号名补丁: %s 里的副本还在（sha256 %s），直接挂", i, AliasPath, fix)
	}
	if fix == "" {
		var ok bool
		if fix, ok = s.Make(i, fx, orig); !ok {
			return NotMounted
		}
	}

	mount := fx.Shell("su 0 sh -c 'nsenter -t "+p.Zygote+" -m -- mount -o bind "+AliasPath+" "+ImagePath+"'",
		Timeout)
	verify := fx.Shell("su 0 sh -c 'nsenter -t "+p.Zygote+" -m -- sha256sum "+ImagePath+"'", 0)
	got := ""
	if f := strings.Fields(verify.Out); len(f) > 0 {
		got = f[0]
	}
	if got == fix {
		if mount.Code != 0 {
			s.Log.Infof("实例 %d linker64 符号名补丁本次开机之前已挂上（sha256 %s，zygote64 PID %s）", i, fix, p.Zygote)
		} else {
			s.Log.Infof("实例 %d linker64 符号名补丁已挂上（sha256 %s，zygote64 PID %s）", i, fix, p.Zygote)
		}
		return Mounted
	}
	if got == orig {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 挂载后核对还是原文件（%s）: %s", i, orig,
			contract.OrText(contract.Tail(mount.Out, 200), "挂载命令没有输出"))
		return NotMounted
	}
	s.Log.Warnf("实例 %d linker64 符号名补丁挂没挂上不确定: 挂载命令已发出，核对没通过（%s，要 %s）：可能已经挂上，再运行一次 start 核对，或重启实例: %s",
		i, contract.OrText(got, "无输出"), fix, contract.OrText(contract.Tail(mount.Out, 200), "挂载命令没有输出"))
	return Unknown
}

// Make pulls the image's linker, patches it (lnkfix.Patch), pushes the copy and labels it like the
// original, and records the hashes. fix is the copy's hash; ok=false: logged, and there is nothing to mount.
func (s LinkerService) Make(i int, fx AliasIO, orig string) (fix string, ok bool) {
	if fx.Play != nil {
		// The shell can see the module bind even if zygote does not. Reuse
		// the host copy instead of patching an already modified ELF again.
		orig, fix = fx.Play.OrigSHA256, fx.Play.FixSHA256
		if fileSHA256(fx.Cache) != fix {
			s.Log.Warnf("linker64 别名校验失败")
			return "", false
		}
	} else {
		fix, ok = s.Build(i, fx, orig)
		if !ok {
			return "", false
		}
	}
	push := fx.ADB(Timeout, "push", fx.Cache, AliasPath)
	if push.Code != 0 {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 推送副本失败: %s", i, contract.Tail(push.Out, 200))
		return "", false
	}
	if label := fx.Shell(LinkerLabelCommand, 0); label.Code != 0 {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 设置副本的属主、权限或 SELinux 标签失败: %s", i, contract.Tail(label.Out, 200))
		return "", false
	}
	if err := WriteRecord(fx.Record, LinkerRecord{OrigSHA256: orig, FixSHA256: fix}); err != nil {
		s.Log.Warnf("实例 %d linker64 符号名补丁: 记下副本哈希失败（下次会重新生成）: %v", i, err)
	}
	s.Log.Infof("实例 %d 已生成 linker64 符号名副本（sha256 %s），推到 %s", i, fix, AliasPath)
	return fix, true
}

// Build is also used before the first Play boot has a working su.
func (s LinkerService) Build(i int, fx AliasIO, orig string) (fix string, ok bool) {
	if err := os.MkdirAll(filepath.Dir(fx.Cache), 0o755); err != nil {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 本机建目录失败: %v", i, err)
		return "", false
	}
	local := filepath.Join(filepath.Dir(fx.Cache), fmt.Sprintf("%s-%d-%d.orig", CacheName, os.Getpid(), i))
	defer os.Remove(local)
	res := fx.ADB(Timeout, "pull", ImagePath, local)
	if res.Code != 0 || !contract.RegularFile(local) {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 从客体拉 %s 失败: %s", i, ImagePath, contract.Tail(res.Out, 200))
		return "", false
	}
	data, err := os.ReadFile(local)
	if err != nil {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 读拉下来的 linker64 失败: %v", i, err)
		return "", false
	}
	if got := guestpatch.SHA256Hex(data); got != orig {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 拉下来的 linker64 哈希不对（%s，客体说是 %s）", i, got, orig)
		return "", false
	}
	out, result, err := lnkfix.Patch(data)
	if err != nil {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 生成副本失败: %v", i, err)
		return "", false
	}
	switch result.Status {
	case lnkfix.Unchanged:
		s.Log.Infof("实例 %d linker64 符号名补丁不需要: %s", i, contract.OrText(result.Reason, "老名字已经在"))
		return "", false
	case lnkfix.Changed:
	default:
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: %s（%s）", i, result.Status, result.Reason)
		return "", false
	}
	fix = guestpatch.SHA256Hex(out)
	if err := contract.WriteFileReplace(fx.Cache, out, fmt.Sprintf("%d-%d", os.Getpid(), i)); err != nil {
		s.Log.Warnf("实例 %d linker64 符号名补丁没挂: 本机写副本失败: %v", i, err)
		return "", false
	}
	return fix, true
}
