package emu

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
)

// There is no cleanup on previous Next installations. Do not start stopping
// background apps on upgrade. Only explicit false opts into the same watcher
// as classic. An invalid value also leaves the apps alone.
func nextKeepBackgroundApps(meta *jsonord.Obj) bool {
	return meta.Get(appKeepaliveKey) == nil || keepBackgroundApps(meta)
}

func nextServicesAvailable(inst *avd.Instance) bool {
	if !inst.NextPlay() {
		return false
	}
	settings, _ := instsettings.Load(inst.Dir, os.Getenv)
	return settings.NextKernelSU != "off"
}

// Never change root settings on behalf of a proxy, logging or cleanup request.
// Still allow removing a saved setting after the user has turned KernelSU off.
func requireNextServices(inst *avd.Instance, enabling bool) error {
	if inst.Engine == engine.Next && enabling && !nextServicesAvailable(inst) {
		return errs.New(errs.Unsupported, "新引擎的按应用代理、后台清理和诊断模式需要 Google Play 镜像和 KernelSU")
	}
	return nil
}

type nextServices struct {
	proxy              []byte // JSON only, never interpolated into a shell script
	clean, diagnostics bool
}

func nextServicesOf(meta *jsonord.Obj) (nextServices, error) {
	s, err := settingOf(meta)
	if err != nil {
		return nextServices{}, err
	}
	var p nextServices
	if s.Active() {
		cfg := s.GuestConfig()
		p.proxy = cfg.Marshal()
	}
	p.clean = !nextKeepBackgroundApps(meta)
	p.diagnostics, _ = meta.Get("diagnostics").BoolVal()
	return p, nil
}

func (m *Manager) readNextServices(i int) (nextServices, error) {
	meta, err := m.Root.ReadInstanceMeta(i)
	if err != nil {
		return nextServices{}, err
	}
	if k, ok := engine.Of(meta); !ok || k != engine.Next {
		return nextServices{}, errs.New(errs.NotReady, "实例引擎已变更，请重试")
	}
	return nextServicesOf(meta)
}

// A setting may change while Android is off, or a stale pending module may
// already be queued. Authorize only this boot's profile; never put the actual
// server, DNS or app list in the launch command, log or shell. Even an old
// enabled hook cannot activate on a disabled cold boot (no argument).
func (p nextServices) id() string {
	if len(p.proxy) == 0 && !p.clean && !p.diagnostics {
		return ""
	}
	return guestpatch.SHA256Hex([]byte(fmt.Sprintf("v1:%t:%t:%s", p.clean, p.diagnostics, p.proxy)))
}

const (
	nextProxyFile    = "proxy/" + guest.ProxyDaemonName
	nextProxyConfig  = "proxy/" + appproxy.ConfigName
	nextServiceArg   = "modavd.services="
	nextServiceFiles = "boot-completed.sh " + nextProxyFile + " " + nextProxyConfig + " " + guest.AppKeepalive
)

// Classically the manager also sets persist.logd.*. Do not persist expanded
// buffers on Next: a boot without KernelSU must not inherit diagnostic sizing.
func nextBufferScript(enabled bool) string {
	s := `logcat -b all -G 16M`
	if enabled {
		s += ` && for b in main system kernel; do logcat -b "$b" -G 32M || exit 1; done`
	}
	return s
}

type nextModuleFile struct {
	name string
	data []byte
}

type nextServicePayload struct {
	files []nextModuleFile
	sums  map[string]string
	id    string
}

// boot-completed is the first module hook where package manager, activity
// events and logd are usable. The early linker and library mounts never wait
// for Android. Do not start any guest daemon from adb, including on adoption.
func (p nextServices) payload(abi string, load func(string) ([]byte, error)) (nextServicePayload, error) {
	out := nextServicePayload{id: p.id(), sums: make(map[string]string)}
	add := func(name string, data []byte) {
		out.files = append(out.files, nextModuleFile{name, data})
		out.sums[name] = guestpatch.SHA256Hex(data)
	}
	script := nextBootCompleted
	if out.id != "" {
		script += strings.ReplaceAll(nextServiceStart, "@PROFILE@", out.id)
	}
	if len(p.proxy) > 0 {
		exe, err := load(abi)
		if err != nil {
			return nextServicePayload{}, errs.Wrap(errs.NotReady, err, err.Error())
		}
		add(nextProxyFile, exe)
		add(nextProxyConfig, p.proxy)
		script += strings.NewReplacer("@DAEMON@", out.sums[nextProxyFile], "@CONFIG@", out.sums[nextProxyConfig]).Replace(nextProxyStart)
	}
	if p.clean {
		worker, err := guest.Script(guest.AppKeepalive)
		if err != nil {
			return nextServicePayload{}, err
		}
		add(guest.AppKeepalive, worker)
		script += strings.ReplaceAll(nextCleanupStart, "@WORKER@", out.sums[guest.AppKeepalive])
	}
	if p.diagnostics {
		script += "if (" + nextBufferScript(true) + "); then note diagnostics-ready; else fail diagnostics-failed; fi\n"
	}
	if out.id != "" {
		script += nextServiceDone
	}
	add("boot-completed.sh", []byte(script))
	return out, nil
}

const nextServiceStart = `
# Avoid stale settings on the boot which installs a replacement module.
case " $(cat /proc/cmdline) " in
  *" ` + nextServiceArg + `@PROFILE@ "*) ;;
  *) exit 0 ;;
esac
MODDIR=${0%/*}
cd "$MODDIR" || exit 1
umask 077
note() { /system/bin/log -t ModAVD "$1"; }
failed=0
fail() { failed=1; note "$1"; }
verified() {
  [ -f "$1" ] && [ ! -L "$1" ] && [ "$(sha256sum "$1" | cut -d' ' -f1)" = "$2" ]
}
`

const nextProxyStart = `
# The daemon reads its config and owns its state next to its executable.
if [ ! -L proxy ] && chmod 0700 proxy &&
    verified ` + nextProxyFile + ` @DAEMON@ && verified ` + nextProxyConfig + ` @CONFIG@ &&
    chmod 0600 ` + nextProxyConfig + ` && chmod 0700 ` + nextProxyFile + ` &&
    ./` + nextProxyFile + ` start >/dev/null 2>&1; then
  note proxy-ready
else
  fail proxy-failed
fi
`

// Match the classic worker's shell UID. Open the verified script as root and
// pass its contents on stdin; the child needs no access to /data/adb. Never
// use the classic /data/local/tmp lock as root. There is no root fallback.
const nextCleanupStart = `
start_cleanup() {
  verified ` + guest.AppKeepalive + ` @WORKER@ || return 1
  exec 9>cleanup.lock || return 1
  flock -n 0 <&9 || return 0
  setsid su 2000 sh -c 'test "$(id -u)" = 2000 && exec /system/bin/sh -s watch modavd-app-keepalive' <` + guest.AppKeepalive + ` >/dev/null 2>&1 &
  worker=$!
  sleep 0.2
  kill -0 "$worker" 2>/dev/null
}
if start_cleanup; then note cleanup-ready; else fail cleanup-failed; fi
`

const nextServiceDone = `
[ "$failed" = 0 ] || exit 1
cat /proc/sys/kernel/random/boot_id > services.ready
`

// Wait only for an active profile on a boot the manager launched. A module
// with correct files is not evidence that the hook succeeded on this boot.
func (p nextServicePayload) verify(g guestIO) error {
	if p.id == "" {
		return nil
	}
	const cmd = `su 0 sh -c 'cd ` + nextModuleDir + ` || exit 1
boot=$(cat /proc/sys/kernel/random/boot_id)
[ -n "$boot" ] || exit 1
n=0
while [ "$n" -lt 40 ]; do
  [ "$(cat services.ready 2>/dev/null)" = "$boot" ] && exit 0
  n=$((n+1))
  sleep 0.25
done
exit 1'`
	if g.shell(cmd, 15*time.Second).Code != 0 {
		return errs.New(errs.NotReady, "新引擎的开机服务未就绪，请检查 ModAVD 模块日志；按应用代理可能未生效")
	}
	return nil
}

func (s nextModuleFiles) hasServices(p nextServicePayload) bool {
	return maps.Equal(s.services, p.sums)
}
