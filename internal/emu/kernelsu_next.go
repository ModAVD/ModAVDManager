package emu

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"maps"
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

const nextPackageAdvice = "请重新完整解压 ModAVD 发布包，恢复 sdk\\emulator\\engine-next\\kernelsu 里的文件"

func (m *Manager) nextKernelSU() (kernelsu.Profile, string, error) {
	release, _, err := kernelsu.ReadKernelRelease(filepath.Join(m.Root.RuntimeSDK(), root.NextSystemImageTarget(), "kernel-ranchu"))
	if err != nil {
		return kernelsu.Profile{}, "", err
	}
	p, err := kernelsu.NextProfile(release)
	if err != nil {
		return kernelsu.Profile{}, "", err
	}
	return p, p.NextDir(m.Root.EngineEmulatorDir()), nil
}

func (m *Manager) nextRamdisk() (string, error) {
	sdk := m.Root.RuntimeSDK()
	profile, dir, err := m.nextKernelSU()
	if err == nil {
		var path string
		path, err = kernelsu.NextRamdisk(m.Root.GuestPatchDir(), filepath.Join(sdk, root.NextSystemImageTarget(), "ramdisk.img"), dir, profile)
		if err == nil {
			return path, nil
		}
	}
	return "", errs.Wrap(errs.NotReady, err, "准备新引擎 KernelSU 启动镜像失败："+err.Error()).WithAdvice(nextPackageAdvice)
}

const (
	nextModuleID = "modavd"
	// One schema revision for the plain and bridge layouts. A bridge is
	// distinguished by its pinned partial set and hook hashes, not versionCode.
	// 10 supersedes both previous v9 layouts (main/plain and B6/bridge).
	nextModuleVersion  = 10
	nextModuleDir      = "/data/adb/modules/" + nextModuleID
	nextUpdateDir      = "/data/adb/modules_update/" + nextModuleID
	nextInstallTimeout = 2 * time.Minute
)

// Each section returns independently. Check the underlying image as well as
// the copy: after an image change the host must see the new original.
const nextPostFS = `#!/system/bin/sh
MODDIR=${0%/*}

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
` + nextCPUInfo

// The API 37 Play image (r08) ships two identical records, numbered 0 and 1,
// at the path libndk_translation.so uses. Classic's template and path differ.
// Pin that exact layout: never reshape a new image or stack another module's
// mount. Use the guest's own count on each boot, even after a CPU change.
const nextCPUInfoSHA = "ddac571e5a0d97f757e7027921d52b562590a931698c293f7c09238070931458"

const nextCPUInfo = `
bind_cpuinfo() {
  src=/system/etc/berberis/cpuinfo.arm64.txt
  [ -f "$src" ] && [ ! -L "$src" ] || return 0
  n=$(grep -c '^processor[[:space:]]*:' /proc/cpuinfo) || return 0
  [ "$n" -ne 2 ] || return 0
  [ -r /proc/self/mountinfo ] || return 0
  grep -Fq " $src " /proc/self/mountinfo && return 0
  if [ "$(sha256sum "$src" | cut -d' ' -f1)" != "` + nextCPUInfoSHA + `" ]; then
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

const nextBalloon = `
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
const nextPrintkWrite = "echo 3 > /proc/sys/kernel/printk"

const nextBootCompleted = `#!/system/bin/sh
` + nextPrintkWrite + ` || echo "<3>modavd: could not quiet the kernel console" > /dev/kmsg
`

// Generate the metadata and post-fs hook from the same plan for both staging
// and verification. Without an explicit pair this is the unchanged module.
// boot-completed.sh is part of the service payload (see withBridge).
func nextModuleScripts(rec linkerAliasRecord, libs []nextLibrary, bridge *nextBridgePair) (prop, script string) {
	prop = fmt.Sprintf("id=%s\nname=ModAVD\nversion=%d\nversionCode=%d\nauthor=ModAVD\ndescription=ModAVD boot setup\noriginal=%s\nalias=%s\n", nextModuleID, nextModuleVersion, nextModuleVersion, rec.OrigSHA256, rec.FixSHA256)
	script = strings.NewReplacer("@ORIG@", rec.OrigSHA256, "@ALIAS@", rec.FixSHA256).Replace(nextPostFS)
	if len(libs) != 0 {
		script += nextBindLibrary
	}
	for _, lib := range libs {
		script += lib.bindCommand()
	}
	script += strings.ReplaceAll(nextBalloon, "@ORDER@", fmt.Sprint(balloonReportingOrder))
	if bridge != nil {
		script += bridge.postFS()
	}
	return prop, script
}

// withBridge puts the bridge trial guard right after the common prologue,
// before any service section that may exit early.
func (p nextServicePayload) withBridge() (nextServicePayload, error) {
	out := p
	out.files = make([]nextModuleFile, len(p.files))
	copy(out.files, p.files)
	out.sums = maps.Clone(p.sums)
	for i, f := range out.files {
		if f.name != "boot-completed.sh" {
			continue
		}
		if !strings.HasPrefix(string(f.data), nextBootCompleted) ||
			out.sums[f.name] != guestpatch.SHA256Hex(f.data) {
			break
		}
		data := []byte(nextBootCompleted + nextBridgeBootCompleted + string(f.data[len(nextBootCompleted):]))
		out.files[i] = nextModuleFile{f.name, data}
		out.sums[f.name] = guestpatch.SHA256Hex(data)
		return out, nil
	}
	return nextServicePayload{}, fmt.Errorf("invalid boot-completed service hook")
}

func nextModuleZip(rec linkerAliasRecord, alias []byte, libs []nextLibrary, services nextServicePayload, bridge *nextBridgePair) ([]byte, error) {
	if !isSHA256Hex(rec.OrigSHA256) || guestpatch.SHA256Hex(alias) != rec.FixSHA256 {
		return nil, fmt.Errorf("linker64 别名校验失败")
	}
	prop, script := nextModuleScripts(rec, libs, bridge)
	files := []nextModuleFile{
		{"module.prop", []byte(prop)}, {linkerAliasCacheName, alias},
	}
	files = append(files, services.files...)
	for _, lib := range libs {
		if int64(len(lib.data)) != lib.Source.Size || guestpatch.SHA256Hex(lib.data) != lib.FixSHA256 {
			return nil, fmt.Errorf("%s: invalid module payload", lib.Source.Name)
		}
		files = append(files, nextModuleFile{lib.Source.Name, lib.data})
	}
	if bridge != nil {
		if !bridge.valid() {
			return nil, fmt.Errorf("invalid Next bridge pair")
		}
		files = append(files, nextModuleFile{nextShimPath, bridge.shim}, nextModuleFile{nextGatePath, bridge.gate})
	}
	files = append(files, nextModuleFile{"post-fs-data.sh", []byte(script)})
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range files {
		out, err := w.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err = out.Write(f.data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func playAliasCache(cache, orig string) string {
	return filepath.Join(filepath.Dir(cache), "next-play", orig, linkerAliasCacheName)
}

func playAliasMounted(fx linkerAliasIO, fix string) bool {
	res := fx.shell(`su 0 sh -c 'set -- $(pidof zygote64); [ -n "$1" ] && sha256sum /proc/$1/root`+linkerImagePath+`'`, 0)
	fields := strings.Fields(res.Out)
	return res.Code == 0 && len(fields) > 0 && fields[0] == fix
}

// The shell cannot stat /data/adb itself. Missing su is normal only before
// bootstrap. An adb failure must never be treated as a request to reinstall.
// Read the actual console level in this same round trip: a matching module
// version alone says nothing about whether its boot-completed hook ran.
const nextConsoleProbe = `if read -r level rest 2>/dev/null < /proc/sys/kernel/printk; then echo "printk=$level"; fi; `

// KernelSU stages a replacement in modules_update and can copy its
// module.prop into the live directory before reboot. Hash both payloads
// separately: the properties alone cannot distinguish their libraries.
const nextPendingMarker = "MODAVD_PENDING_MODULE"
const nextModuleProbe = `probe_module() (
  cd "$1" 2>/dev/null || exit 0
  cat module.prop 2>/dev/null
  echo
  sha256sum linker64.alias vulkan.ranchu.so libndk_translation.so ` + nextServiceFiles + ` 2>/dev/null || true
` + nextBridgeProbe + `
)
probe_module ` + nextModuleDir + `
if [ -d ` + nextModuleDir + ` ]; then
  test ! -f ` + nextModuleDir + `/disable || echo disabled
  test ! -f ` + nextModuleDir + `/remove || echo removed
fi
if [ -d ` + nextUpdateDir + ` ]; then
  echo ` + nextPendingMarker + `
  probe_module ` + nextUpdateDir + `
fi`

const nextProbe = `su 0 sh -c 'test -x /data/adb/ksud || { echo missing; exit; }; echo installed; ` + nextConsoleProbe + nextModuleProbe + `'`

type nextModuleState struct {
	installed, disabled, removed, consoleQuiet bool
	nextModuleFiles                            // current boot
	pending                                    *nextModuleFiles
}

type nextModuleFiles struct {
	version, original, alias, actual string
	libraries, services              map[string]string
	bridgeFiles                      map[string]string
}

func readNextModule(g guestIO) (nextModuleState, error) {
	var s nextModuleState
	res := g.shell(nextProbe, 0)
	if res.Code == 127 || (res.Code == 0 && strings.TrimSpace(res.Out) == "missing") {
		return s, nil
	}
	files := &s.nextModuleFiles
	for _, line := range outputLines(res.Out) {
		line = strings.TrimSpace(line)
		if line == nextPendingMarker {
			s.pending = &nextModuleFiles{}
			files = s.pending
			continue
		}
		if line == nextBridgeMarker {
			files.bridgeFiles = make(map[string]string)
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "installed":
			if s.pending == nil {
				s.installed = true
			}
		case "disabled":
			if s.pending == nil {
				s.disabled = true
			}
		case "removed":
			if s.pending == nil {
				s.removed = true
			}
		case "printk":
			if s.pending == nil {
				s.consoleQuiet = v == "3"
			}
		case "versionCode":
			files.version = v
		case "original":
			files.original = v
		case "alias":
			files.alias = v
		default:
			if f := strings.Fields(line); len(f) == 2 {
				// sha256sum may mark a binary input with a leading '*'.
				name := strings.TrimPrefix(f[1], "*")
				if files.bridgeFiles != nil {
					files.bridgeFiles[name] = f[0]
				} else if name == "linker64.alias" {
					files.actual = f[0]
				} else if strings.HasSuffix(name, ".so") {
					if files.libraries == nil {
						files.libraries = make(map[string]string)
					}
					files.libraries[name] = f[0]
				} else if name == "boot-completed.sh" || name == nextProxyFile || name == nextProxyConfig || name == guest.AppKeepalive {
					if files.services == nil {
						files.services = make(map[string]string)
					}
					files.services[name] = f[0]
				}
			}
		}
	}
	if res.Code != 0 || !s.installed {
		return s, fmt.Errorf("无法确认 KernelSU 安装状态：%s", tail(res.Out, 200))
	}
	return s, nil
}

func (s nextModuleFiles) verifiedLinker(r linkerAliasRecord) bool {
	return s.original == r.OrigSHA256 && s.alias == r.FixSHA256 && s.actual == s.alias
}

func (s nextModuleFiles) matches(r linkerAliasRecord) bool {
	return s.version == strconv.Itoa(nextModuleVersion) && s.verifiedLinker(r)
}

// A queued replacement, even a broken one, takes precedence at the next
// boot. Never use the live settings to decide that a pending change is OK.
func (s nextModuleState) nextBootMatches(r linkerAliasRecord, libs []nextLibrary, services nextServicePayload, bridge *nextBridgePair, supportsBalloon func() bool) bool {
	if !s.installed || !s.verifiedLinker(r) {
		return false
	}
	target := &s.nextModuleFiles
	if s.pending != nil {
		target = s.pending
	}
	if !target.hasLibraries(libs) || !target.hasServices(services) {
		return false
	}
	if bridge != nil {
		return target.matchesBridge(r, libs, bridge, services)
	}
	if target.bridgeFiles != nil {
		return false
	}
	// Keep the pre-balloon plain-module compatibility for a verified live v8 only.
	if s.pending == nil && s.version == "8" {
		return !supportsBalloon()
	}
	return target.matches(r)
}

// nextBootMatches checks the queued module, not whether this particular
// cold boot is running the desired bridge. An adoption never owns a restart.
func (s nextModuleState) pendingBridgeSwitch(mode bootSetup, rec linkerAliasRecord, libs []nextLibrary, bridge *nextBridgePair, services nextServicePayload) bool {
	if mode != setupLaunched || s.pending == nil {
		return false
	}
	if bridge == nil {
		return s.bridgeFiles != nil
	}
	return !s.hasLibraries(libs) || !s.matchesBridge(rec, libs, bridge, services)
}

// Only an older, intact module can keep serving this boot if staging fails.
// Missing or malformed versions are not evidence of a working installation.
func (s nextModuleState) canDeferUpgrade(r linkerAliasRecord, libs []nextLibrary) bool {
	// A stale queued replacement still has to be superseded; do not
	// report success for a setting the next boot would silently ignore.
	if !s.installed || s.pending != nil || s.bridgeFiles != nil || (len(s.libraries) > 0 && !s.hasLibraries(libs)) {
		return false
	}
	v, err := strconv.Atoi(s.version)
	return err == nil && v > 0 && v < nextModuleVersion && s.version == strconv.Itoa(v) && s.verifiedLinker(r)
}

// The APEX path may already be the module's bind. Never patch that copy.
// In that case recover a lost host cache from the verified alias itself.
func (m *Manager) playAlias(i int, fx linkerAliasIO, s nextModuleState) (linkerAliasRecord, []byte, error) {
	var rec linkerAliasRecord
	res := fx.shell(linkerStateScript, 0)
	visible, _ := parseLinkerState(res.Out)
	if res.Code != 0 || !isSHA256Hex(visible) {
		return rec, nil, fmt.Errorf("读不出系统 linker64 的哈希")
	}
	mounted := visible == s.alias && isSHA256Hex(s.original)
	orig := visible
	if mounted {
		orig = s.original
	}
	fx.cache = playAliasCache(fx.cache, orig)
	rec, ok := readLinkerAliasRecord(fx.record)
	data, _ := os.ReadFile(fx.cache)
	if ok && rec.OrigSHA256 == orig && len(data) > 0 && guestpatch.SHA256Hex(data) == rec.FixSHA256 {
		return rec, data, nil
	}
	rec = linkerAliasRecord{OrigSHA256: orig}
	if mounted {
		rec.FixSHA256 = visible
		tmp, err := os.MkdirTemp("", "modavd-linker-")
		if err != nil {
			return rec, nil, err
		}
		defer os.RemoveAll(tmp)
		path := filepath.Join(tmp, linkerAliasCacheName)
		if r := fx.adb(linkerAliasTimeout, "pull", linkerImagePath, path); r.Code != 0 {
			return rec, nil, fmt.Errorf("读取已挂载的 linker64 别名失败：%s", tail(r.Out, 200))
		}
		data, err = os.ReadFile(path)
		if err != nil || guestpatch.SHA256Hex(data) != visible {
			return rec, nil, fmt.Errorf("linker64 别名校验失败")
		}
		if err = os.MkdirAll(filepath.Dir(fx.cache), 0o755); err != nil {
			return rec, nil, err
		}
		if err = writeFileReplace(fx.cache, data, fmt.Sprintf("%d-%d", os.Getpid(), i)); err != nil {
			return rec, nil, err
		}
	} else {
		rec.FixSHA256, ok = m.buildLinkerAlias(i, fx, orig)
		if !ok {
			return rec, nil, fmt.Errorf("无法为当前镜像生成 linker64 别名")
		}
		data, _ = os.ReadFile(fx.cache)
		if guestpatch.SHA256Hex(data) != rec.FixSHA256 {
			return rec, nil, fmt.Errorf("linker64 别名校验失败")
		}
	}
	return rec, data, writeLinkerAliasRecord(fx.record, rec)
}

type nextModuleBoot struct {
	restart, consoleQuiet bool
	bootTraceReason       string
	services              nextServiceExpect
}

// The released build carries the ELF; tests substitute inert bytes.
var nextDaemonBytes = guest.ProxyDaemonForABI

func (m *Manager) ensureNextKernelSU(ctx context.Context, inst *avd.Instance, mode bootSetup, prog *progressor, opts guestpatch.Options, balloon bool) (nextModuleBoot, error) {
	var boot nextModuleBoot
	trace := bootTiming(ctx)
	fx := m.linkerIO(ctx, inst)
	check := trace.begin("kernel-su-module-check")
	state, err := readNextModule(fx.guestIO)
	check.finish(err)
	if err != nil {
		return boot, err
	}
	if state.removed || state.disabled {
		restore := trace.begin("kernel-su-module-restore")
		err := m.restoreNextModule(inst.Index, fx.guestIO, state)
		restore.finish(err)
		if err != nil {
			return boot, err
		}
	} else if state.installed && state.version == "" {
		// ksud may already have pruned the module during early boot.
		m.Log.Warnf("实例 %d 的 modavd 模块缺失，将重新安装", inst.Index)
	}
	boot.consoleQuiet = state.consoleQuiet
	rec, alias, err := m.playAlias(inst.Index, fx, state)
	if err != nil {
		return boot, err
	}
	profile, err := m.readNextServices(inst.Index)
	if err != nil {
		return boot, err
	}
	services, err := profile.payload(proxyABI(inst), nextDaemonBytes)
	if err != nil {
		return boot, err
	}
	var bridge *nextBridgePair
	if inst.NextBridge == nextBridgeID() && nextBridgeSupported(inst) && !opts.NDKTable {
		bridge, err = m.nextBridgePair()
		if err != nil || bridge == nil {
			return boot, errs.New(errs.NotReady, "新引擎执行桥文件缺失或校验失败，请检查整包")
		}
		services, err = services.withBridge()
		if err != nil {
			return boot, err
		}
	}
	// A staged module is not active. Reuse the single bounded first-boot
	// cold restart for changed services, never for a running instance we
	// merely adopted or for unrelated library-only updates.
	changed := !state.hasServices(services) && (services.id != "" || len(state.services) > 1)
	finish := func(switching bool) (nextModuleBoot, error) {
		if mode == setupLaunched {
			boot.restart = !state.installed || state.version == "" || changed || switching
			switch {
			case !boot.restart:
				boot.services = services.expect
			case !state.installed || state.version == "":
				boot.bootTraceReason = "kernel-su-module-missing"
			case changed:
				boot.bootTraceReason = "next-service-payload"
			case switching:
				boot.bootTraceReason = "next-bridge-module-switch"
			}
		}
		return boot, nil
	}
	// next_balloon = "off" means this boot carries no balloon device, so a
	// healthy v8 module must not be replaced just to load its driver.
	wantBalloon := func() bool { return balloon && m.Root.NextBalloonSupported() }
	plan := nextLibraryPlan(opts)
	if state.nextBootMatches(rec, plan, services, bridge, wantBalloon) {
		return finish(state.pendingBridgeSwitch(mode, rec, plan, bridge, services))
	}
	libs := m.prepareNextLibraries(inst.Index, plan)
	// Unsupported originals may leave a subset ready. Retry preparation
	// next time, but never reinstall an identical subset on every boot.
	if state.nextBootMatches(rec, libs, services, bridge, wantBalloon) {
		return finish(state.pendingBridgeSwitch(mode, rec, libs, bridge, services))
	}
	prog.needReady()
	prog.emit("ksu-install", fmt.Sprintf("实例 %d：安装 KernelSU 和 ModAVD 模块", inst.Index), progressTune)
	payload := trace.begin("kernel-su-module-package")
	module, err := nextModuleZip(rec, alias, libs, services, bridge)
	payload.finish(err)
	if err != nil {
		return boot, err
	}
	var daemon []byte
	if !state.installed {
		profile, dir, err := m.nextKernelSU()
		if err != nil {
			return boot, err
		}
		daemon, err = profile.ReadVerified(dir, "ksud")
		// A resumed start may have no launch-time check in this process.
		if err != nil {
			return boot, errs.New(errs.NotReady, "KernelSU 文件校验失败：ksud").WithAdvice(nextPackageAdvice)
		}
	}
	started, err := installNextModule(fx.guestIO, daemon, module, trace)
	if err != nil {
		if !changed && !started && ctx.Err() == nil && bridge == nil && state.canDeferUpgrade(rec, libs) {
			m.Log.Warnf("实例 %d：ModAVD 模块更新暂存失败，继续使用已核验的旧模块，下次启动重试：%v", inst.Index, err)
			return boot, nil
		}
		return boot, err
	}
	// A staged pair is not live yet. Use the existing bounded cold restart,
	// never an ad-hoc guest installer or a zygote restart.
	return finish(bridge != nil || state.bridgeFiles != nil)
}

func (m *Manager) restoreNextModule(i int, g guestIO, s nextModuleState) error {
	for _, step := range []struct {
		needed bool
		action string
	}{{s.removed, "undo-uninstall"}, {s.disabled, "enable"}} {
		if !step.needed {
			continue
		}
		r := g.shell("su 0 /data/adb/ksud module "+step.action+" "+nextModuleID, 0)
		if r.Code != 0 {
			return fmt.Errorf("恢复 modavd 模块失败：%s", tail(r.Out, 200))
		}
	}
	m.Log.Warnf("实例 %d 的 modavd 模块被禁用或标记为删除，已恢复", i)
	return nil
}

// started is true once the install command has been sent: even on a lost
// reply, ksud may already have modified the module. Never mask that error.
func installNextModule(g guestIO, daemon, module []byte, trace *bootTrace) (started bool, err error) {
	staging := trace.begin("kernel-su-module-stage")
	defer func() { staging.finish(err) }()
	dir, err := os.MkdirTemp("", "modavd-ksu-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	remote := "/data/local/tmp/" + filepath.Base(dir)
	if r := g.shell("mkdir -m 700 "+remote, 0); r.Code != 0 {
		return false, fmt.Errorf("创建 KernelSU 临时目录失败：%s", tail(r.Out, 200))
	}
	defer g.shell("rm -rf "+remote, 0)
	push := func(path, name string) error {
		if r := g.adb(nextInstallTimeout, "push", path, remote+"/"+name); r.Code != 0 {
			return fmt.Errorf("推送 %s 失败：%s", name, tail(r.Out, 200))
		}
		return nil
	}
	if len(daemon) != 0 {
		local := filepath.Join(dir, "ksud")
		if err = os.WriteFile(local, daemon, 0600); err != nil {
			return false, err
		}
		if err = push(local, "ksud"); err != nil {
			return false, err
		}
	}
	path := filepath.Join(dir, "modavd.zip")
	if err = os.WriteFile(path, module, 0o600); err != nil {
		return false, err
	}
	if err = push(path, "modavd.zip"); err != nil {
		return false, err
	}
	staging.end("ok")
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
	installing := trace.begin("kernel-su-module-install")
	r := g.shell(cmd, nextInstallTimeout)
	if r.Code != 0 || !strings.HasSuffix(strings.TrimSpace(r.Out), done) {
		installing.end("error")
		return true, fmt.Errorf("安装 KernelSU 模块失败：%s", tail(r.Out, 300))
	}
	installing.end("ok")
	return true, nil
}
