package ksu

import (
	"context"
	"fmt"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
)

const linkerSuffix = "_linker"
const linkerVersion = "1"

// KernelSU persists modules on /data. Require a fresh host request even if a
// later boot still uses KernelSU for a device profile or Digitalis.
const linkerBootGuard = `case " $(cat /proc/cmdline) " in
  *" ` + contract.NextLinkerBootArg + ` "*) ;;
  *) exit 0 ;;
esac
`

func linkerZip(rec LinkerAliasRecord, alias []byte) ([]byte, error) {
	if !contract.IsSHA256Hex(rec.OrigSHA256) || len(alias) == 0 || guestpatch.SHA256Hex(alias) != rec.FixSHA256 || rec.OrigSHA256 == rec.FixSHA256 {
		return nil, fmt.Errorf("linker64 别名校验失败")
	}
	prop := "id=" + NextModuleID + linkerSuffix + "\nname=ModAVD linker64 alias\n" +
		"version=" + linkerVersion + "\nversionCode=" + linkerVersion + "\n" +
		"author=ModAVD\ndescription=Optional Android 17 linker64 symbol aliases\n" +
		"original=" + rec.OrigSHA256 + "\nalias=" + rec.FixSHA256 + "\n"
	script := "#!/system/bin/sh\n" + linkerBootGuard +
		strings.NewReplacer("@ORIG@", rec.OrigSHA256, "@ALIAS@", rec.FixSHA256).Replace(nextLinkerPostFS)
	return zipNextFiles([]ModuleFile{
		{"module.prop", []byte(prop)},
		{"linker64.alias", alias},
		{"post-fs-data.sh", []byte(script)},
	})
}

const stockLinkerProbe = `su 0 sh -c '
live=` + NextModuleDir + linkerSuffix + `
pending=` + NextUpdateDir + linkerSuffix + `
if ! test -x /data/adb/ksud; then
  test ! -e "$live" && test ! -e "$pending" || exit 1
  echo missing
  exit 0
fi
echo installed
for dir in "$live" "$pending"; do
  test -e "$dir" || continue
  cd "$dir" || exit 1
  test ! -e disable && test ! -e remove || exit 1
  test "$dir" != "$pending" || echo ` + NextPendingMarker + `
  grep -E "^versionCode=[0-9]+$" module.prop || exit 1
  grep -E "^original=[a-f0-9]{64}$" module.prop || exit 1
  grep -E "^alias=[a-f0-9]{64}$" module.prop || exit 1
  sha256sum linker64.alias || exit 1
done'`

// EnsureStockLinker shares the Play alias generator and early mount with
// Next. Do not install the rest of the Windows service or library bundle.
func (s Service) EnsureStockLinker(ctx context.Context, inst *avd.Instance) (bool, error) {
	fx := s.linkerIO(ctx, inst)
	st, err := readModule(fx.GuestIO, stockLinkerProbe)
	if err != nil {
		return false, err
	}
	if st.Disabled || st.Removed || (st.Version != "" && st.Version != linkerVersion) {
		return false, fmt.Errorf("linker64 模块版本不支持或已停用")
	}
	rec, alias, err := s.PlayAlias(inst.Index, fx, st)
	if err != nil {
		return false, err
	}
	if st.Pending != nil {
		if st.Pending.Version != linkerVersion || !st.Pending.VerifiedLinker(rec) {
			return false, fmt.Errorf("待生效的 linker64 模块与当前镜像不匹配")
		}
		return true, nil
	}
	if st.Version == linkerVersion && st.VerifiedLinker(rec) {
		if !PlayAliasMounted(fx.GuestIO, rec.FixSHA256) {
			return false, fmt.Errorf("zygote64 未加载预期的 linker64 符号别名")
		}
		return false, nil
	}
	var daemon []byte
	if !st.Installed {
		p, dir, err := s.NextKernelSU()
		if err != nil {
			return false, err
		}
		daemon, err = p.ReadVerified(dir, "ksud")
		if err != nil {
			return false, err
		}
	}
	data, err := linkerZip(rec, alias)
	if err != nil {
		return false, err
	}
	_, err = InstallNextModule(fx.GuestIO, daemon, data, s.traceOf(ctx))
	return err == nil, err
}
