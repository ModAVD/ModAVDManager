package ksu

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"maps"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/guesttune"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
)

const NextPackageAdvice = "请重新完整解压 ModAVD 发布包以恢复 KernelSU 组件"

func (s Service) NextKernelSU() (kernelsu.Profile, string, error) {
	release, _, err := kernelsu.ReadKernelRelease(filepath.Join(s.Root.RuntimeSDK(), root.NextSystemImageTarget(), "kernel-ranchu"))
	if err != nil {
		return kernelsu.Profile{}, "", err
	}
	p, err := kernelsu.NextProfile(release)
	if err != nil {
		return kernelsu.Profile{}, "", err
	}
	return p, p.NextDir(s.Root.NextGuestDir()), nil
}

// NextRamdisk returns the ramdisk of the new engine. adbKey is the public key Android is to trust, "" for none.
func (s Service) NextRamdisk(adbKey string) (string, error) {
	sdk := s.Root.RuntimeSDK()
	profile, dir, err := s.NextKernelSU()
	if err == nil {
		var first []byte
		if strings.HasSuffix(root.NextSystemImageTarget(), "x86_64") {
			first = guest.Preinit()
		}
		var path string
		path, err = kernelsu.NextRamdisk(s.Root.GuestPatchDir(), filepath.Join(sdk, root.NextSystemImageTarget(), "ramdisk.img"), dir, profile, first, adbKey)
		if err == nil {
			return path, nil
		}
	}
	advice := NextPackageAdvice
	if root.CurrentPlatform().Linux() {
		advice = "请检查 engine-next/kernelsu 下的 KernelSU 组件是否齐全"
	}
	e := errs.WrapCause(errs.NotReady, err, "未能准备新引擎的 KernelSU 启动文件：%s")
	if e.Advice == "" {
		e.Advice = advice
	}
	fallback := "或在 modavd.toml 里把 next_kernelsu 设为 off，再重新开机"
	e.Advice += "；" + fallback
	return "", e
}

const (
	NextModuleID = "modavd"
	// One schema revision for the plain and bridge layouts. A bridge is
	// distinguished by its pinned partial set and hook hashes, not versionCode.
	// 11 added the built-in device-profile selector hook; 12 the scoped
	// primary-touchscreen SELinux rule for minitouch; 13 leaves the Google table
	// patch unmounted on a Digitalis boot; 14 makes Wi-Fi from the second NIC;
	// 15 takes CPU and GPU names from the command line; 16 repairs unreadable
	// permission state.
	NextModuleVersion        = 16
	nextDeviceProfileVersion = 11
	NextModuleDir            = "/data/adb/modules/" + NextModuleID
	NextUpdateDir            = "/data/adb/modules_update/" + NextModuleID
	NextInstallTimeout       = 2 * time.Minute
)

// Each section returns independently. Check the underlying image as well as
// the copy: after an image change the host must see the new original.
const NextPostFS = "#!/system/bin/sh\n" + nextLinkerPostFS + NextCPUInfo

const nextLinkerPostFS = `MODDIR=${0%/*}

# linker64
bind_linker() {
  L=/apex/com.android.runtime/bin/linker64
  A=$MODDIR/linker64.alias
  if [ ! -f "$A" ] || [ "$(sha256sum "$A" | cut -d' ' -f1)" != "@ALIAS@" ]; then
    echo "<3>modavd: linker64 alias missing or corrupt, skipping" > /dev/kmsg
    return
  fi
  if [ ! -f "$L" ] || [ "$(sha256sum "$L" | cut -d' ' -f1)" != "@ORIG@" ]; then
    echo "<3>modavd: linker64 image changed, skipping" > /dev/kmsg
    return
  fi
  if chown 0:2000 "$A" && chmod 0755 "$A" && chcon u:object_r:system_linker_exec:s0 "$A" && mount -o bind "$A" "$L"; then
    echo "<6>modavd: linker64 bind ok" > /dev/kmsg
  else
    echo "<3>modavd: linker64 bind failed" > /dev/kmsg
  fi
}
bind_linker
`

// The API 37 Play image (r08) ships two identical records, numbered 0 and 1,
// at the path libndk_translation.so uses. Classic's template and path differ.
// Pin that exact layout: never reshape a new image or stack another module's
// mount. Use the guest's own count on each boot, even after a CPU change.
const NextCPUInfoSHA = "ddac571e5a0d97f757e7027921d52b562590a931698c293f7c09238070931458"

const NextCPUInfo = `
bind_cpuinfo() {
  src=/system/etc/berberis/cpuinfo.arm64.txt
  [ -f "$src" ] && [ ! -L "$src" ] || return 0
  n=$(grep -c '^processor[[:space:]]*:' /proc/cpuinfo) || return 0
  [ "$n" -ne 2 ] || return 0
  [ -r /proc/self/mountinfo ] || return 0
  grep -Fq " $src " /proc/self/mountinfo && return 0
  if [ "$(sha256sum "$src" | cut -d' ' -f1)" != "` + NextCPUInfoSHA + `" ]; then
    echo "<3>modavd: cpuinfo image changed, skipping" > /dev/kmsg
    return 0
  fi
  tmp=$(mktemp "$MODDIR/.cpuinfo.XXXXXX") || return 1
  if awk -v n="$n" '
    NR == 1 { next }
    NF == 0 { for (i = 0; i < n; i++) printf "%sprocessor\t: %d\n%s", i ? "\n" : "", i, fields; exit }
    { fields = fields $0 "\n" }
  ' "$src" > "$tmp" && [ "$(grep -c '^processor' "$tmp")" = "$n" ] &&
      chmod 0644 "$tmp" && chcon u:object_r:system_file:s0 "$tmp" && mount -o bind "$tmp" "$src"; then
    echo "<6>modavd: cpuinfo bind ok ($n)" > /dev/kmsg
  else
    echo "<3>modavd: cpuinfo bind failed" > /dev/kmsg
  fi
  # The bind holds its own reference to the file.
  rm -f "$tmp"
}
bind_cpuinfo || echo "<3>modavd: cpuinfo setup failed" > /dev/kmsg
`

const NextBalloon = `
# Older engines have no virtio balloon (device ID 5). A missing or
# incompatible GKI driver must not hold up the rest of the boot.
load_balloon() {
  for dev in /sys/bus/virtio/devices/virtio*; do
    [ -r "$dev/device" ] || continue
    read -r id < "$dev/device" || continue
    [ "$id" = "0x0005" ] || continue
    if [ ! -d /sys/module/virtio_balloon ]; then
      if ! insmod /system/lib/modules/virtio_balloon.ko; then
        echo "<4>modavd: virtio_balloon insmod failed" > /dev/kmsg
      fi
    fi
    if [ ! -d "/sys/bus/virtio/drivers/virtio_balloon/${dev##*/}" ]; then
      echo "<4>modavd: virtio_balloon not bound" > /dev/kmsg
      return 0
    fi
    # sysfs lists the negotiated features starting with bit 0. Bit 5
    # is VIRTIO_BALLOON_F_REPORTING.
    read -r features < "$dev/features" || features=
    case "$features" in
      ?????1*) ;;
      *) echo "<4>modavd: balloon reporting not negotiated" > /dev/kmsg; return 0 ;;
    esac
    order=/sys/module/page_reporting/parameters/page_reporting_order
    if [ -w "$order" ] && echo @ORDER@ > "$order"; then
      echo "<6>modavd: balloon reporting negotiated, order @ORDER@" > /dev/kmsg
    else
      echo "<4>modavd: balloon reporting negotiated, order unchanged" > /dev/kmsg
    fi
    return 0
  done
  return 0
}
load_balloon
`

// Keep the kernel console verbose until Android is up. A failure before adb
// may have no other trace; unlike a manager call, this hook also runs on a
// guest-only reboot. Never wait for the framework in post-fs-data.
const NextPrintkWrite = "echo 3 > /proc/sys/kernel/printk"

const NextBootCompleted = `#!/system/bin/sh
` + NextPrintkWrite + ` || echo "<3>modavd: could not quiet the kernel console" > /dev/kmsg
# Android came up with this permission state: keep it (kernelsu_next_state.sh).
[ ! -f /data/adb/modavd-state/access.next ] || mv -f /data/adb/modavd-state/access.next /data/adb/modavd-state/access.good
`

// Generate the metadata and post-fs hook from the same plan for both staging
// and verification. Without an explicit pair this is the unchanged module.
// boot-completed.sh is part of the service payload (see withBridge).
func NextModuleScripts(rec LinkerAliasRecord, libs []Library, bridge *NextBridgePair) (prop, script string) {
	prop = fmt.Sprintf("id=%s\nname=ModAVD\nversion=%d\nversionCode=%d\nauthor=ModAVD\ndescription=ModAVD boot setup\noriginal=%s\nalias=%s\n", NextModuleID, NextModuleVersion, NextModuleVersion, rec.OrigSHA256, rec.FixSHA256)
	script = strings.NewReplacer("@ORIG@", rec.OrigSHA256, "@ALIAS@", rec.FixSHA256).Replace(NextPostFS)
	if len(libs) != 0 {
		script += NextBindLibrary
	}
	for _, lib := range libs {
		script += lib.BindCommand()
	}
	script += strings.ReplaceAll(NextBalloon, "@ORDER@", fmt.Sprint(guesttune.BalloonReportingOrder))
	script += NextGuestState
	script += nextDeviceProfileScript()
	script += nextDeviceNamesScript
	script += NextPrimaryTouch
	script += NextWiFi
	if bridge != nil {
		script += bridge.PostFS()
	}
	return prop, script
}

// withBridge puts the bridge trial guard right after the common prologue,
// before any service section that may exit early.
func (p ServicePayload) WithBridge() (ServicePayload, error) {
	out := p
	out.Files = make([]ModuleFile, len(p.Files))
	copy(out.Files, p.Files)
	out.Sums = maps.Clone(p.Sums)
	for i, f := range out.Files {
		if f.Name != "boot-completed.sh" {
			continue
		}
		if !strings.HasPrefix(string(f.Data), NextBootCompleted) ||
			out.Sums[f.Name] != guestpatch.SHA256Hex(f.Data) {
			break
		}
		data := []byte(NextBootCompleted + NextBridgeBootCompleted + string(f.Data[len(NextBootCompleted):]))
		out.Files[i] = ModuleFile{f.Name, data}
		out.Sums[f.Name] = guestpatch.SHA256Hex(data)
		return out, nil
	}
	return ServicePayload{}, fmt.Errorf("invalid boot-completed service hook")
}

func NextModuleZip(rec LinkerAliasRecord, alias []byte, libs []Library, services ServicePayload, bridge *NextBridgePair) ([]byte, error) {
	if !contract.IsSHA256Hex(rec.OrigSHA256) || guestpatch.SHA256Hex(alias) != rec.FixSHA256 {
		return nil, fmt.Errorf("linker64 别名校验失败")
	}
	prop, script := NextModuleScripts(rec, libs, bridge)
	files := []ModuleFile{
		{"module.prop", []byte(prop)},
		{linkerAliasCacheName, alias},
		{NextSEPolicyFile, []byte(NextSEPolicyRule)},
	}
	files = append(files, services.Files...)
	for _, lib := range libs {
		if int64(len(lib.Data)) != lib.Source.Size || guestpatch.SHA256Hex(lib.Data) != lib.FixSHA256 {
			return nil, fmt.Errorf("%s: invalid module payload", lib.Source.Name)
		}
		files = append(files, ModuleFile{lib.Source.Name, lib.Data})
	}
	if bridge != nil {
		if !bridge.Valid() {
			return nil, fmt.Errorf("invalid Next bridge pair")
		}
		files = append(files, ModuleFile{NextShimPath, bridge.Shim}, ModuleFile{NextGatePath, bridge.Gate})
	}
	files = append(files, ModuleFile{"post-fs-data.sh", []byte(script)})
	return zipNextFiles(files)
}

func zipNextFiles(files []ModuleFile) ([]byte, error) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range files {
		out, err := w.Create(f.Name)
		if err != nil {
			return nil, err
		}
		if _, err = out.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func PlayAliasCache(cache, orig string) string {
	return filepath.Join(filepath.Dir(cache), "next-play", orig, linkerAliasCacheName)
}

func PlayAliasMounted(fx GuestIO, fix string) bool {
	res := fx.shell(`su 0 sh -c 'set -- $(pidof zygote64); [ -n "$1" ] && sha256sum /proc/$1/root`+linkerImagePath+`'`, 0)
	fields := strings.Fields(res.Out)
	return res.Code == 0 && len(fields) > 0 && fields[0] == fix
}

// The shell cannot stat /data/adb itself. Missing su is normal only before
// bootstrap. An adb failure must never be treated as a request to reinstall.
// Read the actual console level in this same round trip: a matching module
// version alone says nothing about whether its boot-completed hook ran.
const NextConsoleProbe = `if read -r level rest 2>/dev/null < /proc/sys/kernel/printk; then echo "printk=$level"; fi; `

// KernelSU stages a replacement in modules_update and can copy its
// module.prop into the live directory before reboot. Hash both payloads
// separately: the properties alone cannot distinguish their libraries.
// Keep probing libndk_translation.so to retire copies in existing modules.
const NextPendingMarker = "MODAVD_PENDING_MODULE"
const NextModuleProbe = `probe_module() (
  cd "$1" 2>/dev/null || exit 0
  cat module.prop 2>/dev/null
  echo
  sha256sum linker64.alias vulkan.ranchu.so libndk_translation.so ` + NextSEPolicyFile + ` ` + NextServiceFiles + ` 2>/dev/null || true
` + NextBridgeProbe + `
)
probe_module ` + NextModuleDir + `
if [ -d ` + NextModuleDir + ` ]; then
  test ! -f ` + NextModuleDir + `/disable || echo disabled
  test ! -f ` + NextModuleDir + `/remove || echo removed
fi
if [ -d ` + NextUpdateDir + ` ]; then
  echo ` + NextPendingMarker + `
  probe_module ` + NextUpdateDir + `
fi`

const NextProbe = `su 0 sh -c 'test -x /data/adb/ksud || { echo missing; exit; }; echo installed; ` + NextConsoleProbe + NextModuleProbe + `'`

func (s ModuleFiles) HasServices(p ServicePayload) bool {
	return maps.Equal(s.Services, p.Sums)
}

func ReadNextModule(g GuestIO) (ModuleState, error) {
	return readModule(g, NextProbe)
}

func readModule(g GuestIO, probe string) (ModuleState, error) {
	var s ModuleState
	res := g.shell(probe, 0)
	if res.Code == 127 || (res.Code == 0 && strings.TrimSpace(res.Out) == "missing") {
		return s, nil
	}
	files := &s.ModuleFiles
	for _, line := range contract.OutputLines(res.Out) {
		line = strings.TrimSpace(line)
		if line == NextPendingMarker {
			s.Pending = &ModuleFiles{}
			files = s.Pending
			continue
		}
		if line == NextBridgeMarker {
			files.BridgeFiles = make(map[string]string)
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "installed":
			if s.Pending == nil {
				s.Installed = true
			}
		case "disabled":
			if s.Pending == nil {
				s.Disabled = true
			}
		case "removed":
			if s.Pending == nil {
				s.Removed = true
			}
		case "printk":
			if s.Pending == nil {
				s.ConsoleQuiet = v == "3"
			}
		case "versionCode":
			files.Version = v
		case "original":
			files.Original = v
		case "alias":
			files.Alias = v
		default:
			if f := strings.Fields(line); len(f) == 2 {
				// sha256sum may mark a binary input with a leading '*'.
				name := strings.TrimPrefix(f[1], "*")
				if files.BridgeFiles != nil {
					files.BridgeFiles[name] = f[0]
				} else if name == "payload/SHA256SUMS" {
					files.PayloadDigest = f[0]
				} else if name == "linker64.alias" {
					files.Actual = f[0]
				} else if name == NextSEPolicyFile {
					files.SEPolicy = f[0]
				} else if strings.HasSuffix(name, ".so") {
					if files.Libraries == nil {
						files.Libraries = make(map[string]string)
					}
					files.Libraries[name] = f[0]
				} else if name == "boot-completed.sh" || name == nextProxyFile || name == nextProxyConfig || name == guest.AppKeepalive {
					if files.Services == nil {
						files.Services = make(map[string]string)
					}
					files.Services[name] = f[0]
				}
			}
		}
	}
	if res.Code != 0 || !s.Installed {
		return s, errs.New(errs.Internal, "无法确认 KernelSU 是否已安装").
			WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out))
	}
	return s, nil
}

func (s ModuleFiles) VerifiedLinker(r LinkerAliasRecord) bool {
	return s.Original == r.OrigSHA256 && s.Alias == r.FixSHA256 && s.Actual == s.Alias
}

func (s ModuleFiles) Matches(r LinkerAliasRecord) bool {
	return s.Version == strconv.Itoa(NextModuleVersion) && s.VerifiedLinker(r) && s.SEPolicy == NextSEPolicySHA256
}

func (s ModuleFiles) hasDeviceProfile() bool {
	v, err := strconv.Atoi(s.Version)
	return err == nil && v >= nextDeviceProfileVersion && s.Version == strconv.Itoa(v)
}

// A queued replacement, even a broken one, takes precedence at the next
// boot. Never use the live settings to decide that a pending change is OK.
func (s ModuleState) NextBootMatches(r LinkerAliasRecord, libs []Library, services ServicePayload, bridge *NextBridgePair, supportsBalloon func() bool, wantMinitouch bool) bool {
	if !s.Installed || !s.VerifiedLinker(r) {
		return false
	}
	target := &s.ModuleFiles
	if s.Pending != nil {
		target = s.Pending
	}
	if !target.HasLibraries(libs) || !target.HasServices(services) {
		return false
	}
	if bridge != nil {
		return target.MatchesBridge(r, libs, bridge, services)
	}
	if target.BridgeFiles != nil {
		return false
	}
	// Keep the pre-balloon plain-module compatibility for a verified live v8 only
	// when neither balloon nor a newer module feature (minitouch, Wi-Fi, device profile)
	// requires replacing it.
	if s.Pending == nil && s.Version == "8" {
		return !supportsBalloon() && !wantMinitouch
	}
	return target.Matches(r)
}

// nextBootMatches checks the queued module, not whether this particular
// cold boot is running the desired bridge. An adoption never owns a restart.
func (s ModuleState) PendingBridgeSwitch(mode SetupMode, rec LinkerAliasRecord, libs []Library, bridge *NextBridgePair, services ServicePayload) bool {
	if mode != SetupLaunched || s.Pending == nil {
		return false
	}
	if bridge == nil {
		return s.BridgeFiles != nil
	}
	return !s.HasLibraries(libs) || !s.MatchesBridge(rec, libs, bridge, services)
}

// A live module can keep serving this boot if staging a replacement failed.
// Never defer a queued change or a bridge switch.
func (s ModuleState) CanDeferUpgrade(r LinkerAliasRecord, libs []Library) bool {
	if !s.Installed || s.Pending != nil || s.BridgeFiles != nil || !s.VerifiedLinker(r) {
		return false
	}
	v, err := strconv.Atoi(s.Version)
	if err != nil || v <= 0 || v > NextModuleVersion || s.Version != strconv.Itoa(v) {
		return false
	}
	// Through v15 the same module version could also carry the Google
	// table patch. Only that exact extra file may differ during removal.
	const oldTable = "fb465e611d17b41f4335a51a1f624a77b9eba10f1f3da4f4c26447e24504cb35"
	if v <= 15 && s.Libraries["libndk_translation.so"] == oldTable {
		if v == NextModuleVersion && s.SEPolicy != NextSEPolicySHA256 {
			return false
		}
		s.Libraries = maps.Clone(s.Libraries)
		delete(s.Libraries, "libndk_translation.so")
		return s.HasLibraries(libs)
	}
	return v < NextModuleVersion && (len(s.Libraries) == 0 || s.HasLibraries(libs))
}

// The APEX path may already be the module's bind. Never patch that copy.
// In that case recover a lost host cache from the verified alias itself.
func (s Service) PlayAlias(i int, fx *LinkerIO, st ModuleState) (LinkerAliasRecord, []byte, error) {
	var rec LinkerAliasRecord
	stateScript := s.LinkerStateScript
	if stateScript == "" {
		stateScript = linkerStateScript
	}
	res := fx.shell(stateScript, 0)
	visible, _ := parseLinkerState(res.Out)
	if res.Code != 0 || !contract.IsSHA256Hex(visible) {
		return rec, nil, fmt.Errorf("读不出系统 linker64 的哈希")
	}
	mounted := visible == st.Alias && contract.IsSHA256Hex(st.Original)
	orig := visible
	if mounted {
		orig = st.Original
	}
	fx.Cache = PlayAliasCache(fx.Cache, orig)
	rec, ok := ReadLinkerAliasRecord(fx.Record)
	data, _ := os.ReadFile(fx.Cache)
	if ok && rec.OrigSHA256 == orig && len(data) > 0 && guestpatch.SHA256Hex(data) == rec.FixSHA256 {
		return rec, data, nil
	}
	rec = LinkerAliasRecord{OrigSHA256: orig}
	if mounted {
		rec.FixSHA256 = visible
		tmp, err := os.MkdirTemp("", "modavd-linker-")
		if err != nil {
			return rec, nil, err
		}
		defer os.RemoveAll(tmp)
		path := filepath.Join(tmp, linkerAliasCacheName)
		if r := fx.adb(linkerAliasTimeout, "pull", linkerImagePath, path); r.Code != 0 {
			return rec, nil, errs.Newf(errs.Internal, "无法读取实例 %d 正在使用的应用兼容性文件", i).
				WithOutput(fmt.Sprintf("%s: exit %d\n%s", linkerImagePath, r.Code, r.Out))
		}
		data, err = os.ReadFile(path)
		if err != nil || guestpatch.SHA256Hex(data) != visible {
			return rec, nil, fmt.Errorf("linker64 别名校验失败")
		}
		if err = os.MkdirAll(filepath.Dir(fx.Cache), 0o755); err != nil {
			return rec, nil, err
		}
		if err = contract.WriteFileReplace(fx.Cache, data, fmt.Sprintf("%d-%d", os.Getpid(), i)); err != nil {
			return rec, nil, err
		}
	} else {
		rec.FixSHA256, ok = s.BuildLinkerAlias(i, fx, orig)
		if !ok {
			return rec, nil, fmt.Errorf("无法为当前镜像生成 linker64 别名")
		}
		data, _ = os.ReadFile(fx.Cache)
		if guestpatch.SHA256Hex(data) != rec.FixSHA256 {
			return rec, nil, fmt.Errorf("linker64 别名校验失败")
		}
	}
	return rec, data, WriteLinkerAliasRecord(fx.Record, rec)
}

func (s Service) EnsureNextKernelSU(ctx context.Context, inst *avd.Instance, mode SetupMode, balloon, minitouch bool, prog ProgressSink) (NextModuleBoot, error) {
	var boot NextModuleBoot
	trace := s.traceOf(ctx)
	fx := s.linkerIO(ctx, inst)
	check := traceBegin(trace, "kernel-su-module-check")
	state, err := ReadNextModule(fx.GuestIO)
	check.Finish(err)
	if err != nil {
		return boot, err
	}
	if state.Removed || state.Disabled {
		restore := traceBegin(trace, "kernel-su-module-restore")
		err := s.restoreNextModule(inst.Index, fx.GuestIO, state)
		restore.Finish(err)
		if err != nil {
			return boot, err
		}
	} else if state.Installed && state.Version == "" {
		// ksud may already have pruned the module during early boot.
		s.Log.Warnf("实例 %d 的 modavd 模块缺失，将重新安装", inst.Index)
	}
	boot.ConsoleQuiet = state.ConsoleQuiet
	rec, alias, err := s.PlayAlias(inst.Index, fx, state)
	if err != nil {
		return boot, err
	}
	services, err := s.ReadServices(inst.Index, inst)
	if err != nil {
		return boot, err
	}
	var bridge *NextBridgePair
	if inst.NextBridge != "" && inst.NextBridge == s.NextBridgeID() && s.NextBridgeSupported(inst) {
		bridge, err = s.NextBridgePair()
		if err != nil || bridge == nil {
			return boot, errs.New(errs.NotReady, "新引擎执行桥文件缺失或校验失败，请检查整包")
		}
		services, err = services.WithBridge()
		if err != nil {
			return boot, err
		}
	}
	// A staged module is not active. Reuse the single bounded first-boot
	// cold restart for changed services, never for a running instance we
	// merely adopted or for unrelated library-only updates.
	changed := !state.HasServices(services) && (services.ID != "" || len(state.Services) > 1)
	_, selected := avd.LookupDeviceProfile(inst.DeviceProfile())
	profileUpgrade := selected && !state.hasDeviceProfile()

	finish := func(switching bool) (NextModuleBoot, error) {
		if mode == SetupLaunched {
			boot.Restart = !state.Installed || state.Version == "" || changed || profileUpgrade || switching
			switch {
			case !boot.Restart:
				boot.Services = services.Expect
			case !state.Installed || state.Version == "":
				boot.BootTraceReason = "kernel-su-module-missing"
			case profileUpgrade:
				boot.BootTraceReason = "next-device-profile-module"
			case changed:
				boot.BootTraceReason = "next-service-payload"
			case switching:
				boot.BootTraceReason = "next-bridge-module-switch"
			}
		}
		return boot, nil
	}
	// minitouch also stands for next_wifi, the other hook without a condition of its own.
	// When next_balloon, next_minitouch and next_wifi are "off" and no device profile
	// needs a newer hook, keep a healthy v8 module instead of replacing it.
	wantBalloon := func() bool { return balloon && s.Root.NextBalloonSupported() }
	wantUpgrade := minitouch || profileUpgrade
	plan := NextLibraryPlan()
	if state.NextBootMatches(rec, plan, services, bridge, wantBalloon, wantUpgrade) {
		return finish(state.PendingBridgeSwitch(mode, rec, plan, bridge, services))
	}
	libs := s.prepareNextLibraries(inst.Index, plan)
	// Unsupported originals may leave a subset ready. Retry preparation
	// next time, but never reinstall an identical subset on every boot.
	if state.NextBootMatches(rec, libs, services, bridge, wantBalloon, wantUpgrade) {
		return finish(state.PendingBridgeSwitch(mode, rec, libs, bridge, services))
	}
	if prog != nil {
		prog.NeedReady()
		prog.Emit("ksu-install", fmt.Sprintf("实例 %d：安装 KernelSU 和 ModAVD 模块", inst.Index), 620)
	}
	payload := traceBegin(trace, "kernel-su-module-package")
	module, err := NextModuleZip(rec, alias, libs, services, bridge)
	payload.Finish(err)
	if err != nil {
		return boot, err
	}
	var daemon []byte
	if !state.Installed {
		profile, dir, err := s.NextKernelSU()
		if err != nil {
			return boot, err
		}
		daemon, err = profile.ReadVerified(dir, "ksud")
		// A resumed start may have no launch-time check in this process.
		if err != nil {
			return boot, errs.New(errs.NotReady, "随包的 KernelSU 组件未通过校验").WithOutput("ksud").WithAdvice(NextPackageAdvice)
		}
	}
	started, err := InstallNextModule(fx.GuestIO, daemon, module, trace)
	if err != nil {
		if !changed && !profileUpgrade && !started && ctx.Err() == nil && bridge == nil && state.CanDeferUpgrade(rec, libs) {
			warning := errs.WrapCause(errs.CodeOf(err), err, "实例 %d：ModAVD 模块更新暂存失败，继续使用已核验的旧模块，下次启动重试：%s", inst.Index)
			s.Log.Warnf("%s", warning)
			s.Log.Infof("%s", errs.LogText(warning))
			return boot, nil
		}
		return boot, err
	}
	// A staged pair is not live yet. Use the existing bounded cold restart,
	// never an ad-hoc guest installer or a zygote restart.
	return finish(bridge != nil || state.BridgeFiles != nil)
}

func (s Service) restoreNextModule(i int, g GuestIO, st ModuleState) error {
	for _, step := range []struct {
		needed bool
		action string
	}{{st.Removed, "undo-uninstall"}, {st.Disabled, "enable"}} {
		if !step.needed {
			continue
		}
		r := g.shell("su 0 /data/adb/ksud module "+step.action+" "+NextModuleID, 0)
		if r.Code != 0 {
			return errs.Newf(errs.Internal, "实例 %d 未能恢复 ModAVD 模块", i).
				WithOutput(fmt.Sprintf("%s: exit %d\n%s", step.action, r.Code, r.Out))
		}
	}
	s.Log.Warnf("实例 %d 的 modavd 模块被禁用或标记为删除，已恢复", i)
	return nil
}

// bootstrapDaemon is the packaged ksud when the guest does not have it yet: the first boot of a new instance may not
// have KernelSU's own su.
func (s Service) bootstrapDaemon(rooted bool) ([]byte, error) {
	if rooted {
		return nil, nil
	}
	profile, dir, err := s.NextKernelSU()
	if err != nil {
		return nil, err
	}
	return profile.ReadVerified(dir, "ksud")
}

// InstallModule stages one of ModAVD's separate modules for the next cold boot. rooted: ksud answers in the guest.
func (s Service) InstallModule(ctx context.Context, g GuestIO, rooted bool, files []ModuleFile) error {
	daemon, err := s.bootstrapDaemon(rooted)
	if err != nil {
		return err
	}
	data, err := zipNextFiles(files)
	if err != nil {
		return err
	}
	_, err = InstallNextModule(g, daemon, data, s.traceOf(ctx))
	return err
}

// started is true once the install command has been sent: even on a lost
// reply, ksud may already have modified the module. Never mask that error.
func InstallNextModule(g GuestIO, daemon, module []byte, trace Trace) (started bool, err error) {
	staging := traceBegin(trace, "kernel-su-module-stage")
	defer func() { staging.Finish(err) }()
	dir, err := os.MkdirTemp("", "modavd-ksu-")
	if err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法在电脑上暂存 KernelSU 模块安装文件").WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	defer os.RemoveAll(dir)
	remote := "/data/local/tmp/" + filepath.Base(dir)
	if r := g.shell("mkdir -m 700 "+remote, 0); r.Code != 0 {
		return false, errs.New(errs.Internal, "无法创建安装 KernelSU 模块所需的临时文件夹").
			WithOutput(fmt.Sprintf("%s: exit %d\n%s", remote, r.Code, r.Out))
	}
	defer g.shell("rm -rf "+remote, 0)
	push := func(path, name string) error {
		if r := g.adb(NextInstallTimeout, "push", path, remote+"/"+name); r.Code != 0 {
			return errs.New(errs.Internal, "无法将 KernelSU 模块安装文件复制到实例中").
				WithOutput(fmt.Sprintf("%s: exit %d\n%s", name, r.Code, r.Out))
		}
		return nil
	}
	if len(daemon) != 0 {
		local := filepath.Join(dir, "ksud")
		if err = os.WriteFile(local, daemon, 0600); err != nil {
			return false, errs.Wrap(errs.Internal, err, "无法在电脑上暂存 KernelSU 模块安装文件").WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
		}
		if err = push(local, "ksud"); err != nil {
			return false, err
		}
	}
	path := filepath.Join(dir, "modavd.zip")
	if err = os.WriteFile(path, module, 0o600); err != nil {
		return false, errs.Wrap(errs.Internal, err, "无法在电脑上暂存 KernelSU 模块安装文件").WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	if err = push(path, "modavd.zip"); err != nil {
		return false, err
	}
	staging.End("ok")
	const done = "MODAVD_MODULE_INSTALLED"
	install := "/data/adb/ksud module install " + remote + "/modavd.zip && echo " + done
	cmd := "su 0 sh -c '" + install + "'"
	if len(daemon) != 0 {
		// Install from a different path: ksud copies itself to /data/adb/ksud.
		bootstrap := "mkdir -p /data/adb && cp " + remote + "/ksud /data/adb/ksud.new && " +
			"chmod 755 /data/adb/ksud.new && /data/adb/ksud.new install && " +
			"test -x /data/adb/ksud && rm -f /data/adb/ksud.new && " + install
		cmd = "chmod 755 " + remote + "/ksud && echo '" + bootstrap + "' | " + remote + "/ksud debug su"
	}
	installing := traceBegin(trace, "kernel-su-module-install")
	r := g.shell(cmd, NextInstallTimeout)
	if r.Code != 0 || !strings.HasSuffix(strings.TrimSpace(r.Out), done) {
		installing.End("error")
		return true, errs.New(errs.Internal, "无法确认 KernelSU 模块是否安装成功").
			WithOutput(fmt.Sprintf("exit %d\n%s", r.Code, r.Out))
	}
	installing.End("ok")
	return true, nil
}
