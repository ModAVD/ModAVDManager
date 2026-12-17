package emu

import (
	"fmt"
	"maps"
	"os"
	"strconv"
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
	proxy []byte // JSON only, never interpolated into a shell script
	clean bool
}

func nextServicesOf(meta *jsonord.Obj) (nextServices, error) {
	p := nextServices{clean: !nextKeepBackgroundApps(meta)}
	s, err := settingOf(meta)
	if err != nil {
		return p, err
	}
	if s.Active() {
		cfg := s.GuestConfig()
		p.proxy = cfg.Marshal()
	}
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
	p, err := nextServicesOf(meta)
	if err != nil {
		// An invalid proxy field does not disable the other services or prevent
		// a boot. Do not copy untrusted configuration contents to the log.
		m.Log.Warnf("实例 %d 的按应用代理设置格式有误，本次启动按关闭处理", i)
	}
	return p, nil
}

// A setting may change while Android is off, or a stale pending module may
// already be queued. Authorize only this boot's profile; never put the actual
// server, DNS or app list in the launch command, log or shell. Even an old
// enabled hook cannot activate on a disabled cold boot (no argument).
func (p nextServices) id() string {
	if len(p.proxy) == 0 && !p.clean {
		return ""
	}
	return guestpatch.SHA256Hex([]byte(fmt.Sprintf("v2:%t:%s", p.clean, p.proxy)))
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
	files  []nextModuleFile
	sums   map[string]string
	id     string
	expect nextServiceExpect
}

// boot-completed is the first module hook where package manager and
// activity events are usable. The early linker and library mounts never wait
// for Android. Do not start any guest daemon from adb, including on adoption.
func (p nextServices) payload(abi string, load func(string) ([]byte, error)) (nextServicePayload, error) {
	out := nextServicePayload{
		id: p.id(), sums: make(map[string]string),
		expect: p.expect(),
	}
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
	add("boot-completed.sh", []byte(script))
	return out, nil
}

const nextServiceStart = `
# Only a manager cold start can set a new ID. A reboot within an adopted qemu
# may see the newly staged module with the old ID. Do not reuse stale settings
# or start anything over adb; the next manager cold start applies the update.
case " $(cat /proc/cmdline) " in
  *" ` + nextServiceArg + `@PROFILE@ "*) ;;
  *) exit 0 ;;
esac
MODDIR=${0%/*}
cd "$MODDIR" || exit 1
umask 077
boot=$(cat /proc/sys/kernel/random/boot_id)
[ -n "$boot" ] || exit 1
record_service() {
  printf '%s:%s\n' "$boot" "$2" > "service-$1.ready" || return 1
  # Toybox can exit successfully even without a retained logd message.
  # Record the command outcome, never stderr text.
  local log_err log_rc log_kind result
  log_err=$(/system/bin/log -t ModAVD "$1-$2" 2>&1)
  log_rc=$?
  case "$log_err" in
    '') log_kind=none ;;
    *[Pp]ermission*|*[Dd]enied*) log_kind=permission ;;
    *[Nn]ot[[:space:]]found*|*[Nn]o[[:space:]]such*|*[Uu]navailable*) log_kind=unavailable ;;
    *) log_kind=other ;;
  esac
  result="service-$1.log-result"
  if [ ! -L "$result" ] && { [ ! -e "$result" ] || [ -f "$result" ]; }; then
    printf '%s:%s:%s\n' "$boot" "$log_rc" "$log_kind" > "$result" || :
  fi
  return "$log_rc"
}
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
  record_service proxy ready
else
  record_service proxy failed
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
if start_cleanup; then record_service cleanup ready; else record_service cleanup failed; fi
`

type nextServiceExpect struct {
	Proxy   bool `json:"proxy,omitempty"`
	Cleanup bool `json:"cleanup,omitempty"`
}

func (p nextServices) expect() nextServiceExpect {
	return nextServiceExpect{Proxy: len(p.proxy) > 0, Cleanup: p.clean}
}

func nextProxyBootError() *errs.Error {
	return errs.New(errs.NotReady, "新引擎按应用代理未就绪，请检查 ModAVD 模块日志")
}

// cmdStart waits at most 3 seconds. After the rest of setup, allow another
// 2 seconds above that for boot-completed scheduling and the cleanup worker.
// The adb deadline also covers getting into the guest and reading its output.
const (
	nextProxyStartWait = 3 * time.Second
	nextServiceSlack   = 2 * time.Second
	nextServicePoll    = 250 * time.Millisecond
	nextServiceWait    = nextProxyStartWait + nextServiceSlack
)

func (e nextServiceExpect) verify(g guestIO, warnCleanup func(), bootID ...string) error {
	if !e.Proxy && !e.Cleanup {
		return nil
	}
	bound := ""
	if len(bootID) > 0 {
		// If Start observed a particular kernel boot, the shell must still
		// be looking at that boot. A receipt from an intervening reboot
		// cannot confirm the original Start.
		if !isUUID(bootID[0]) {
			if e.Cleanup {
				warnCleanup()
			}
			if e.Proxy {
				return nextProxyBootError()
			}
			return nil
		}
		bound = "[ \"$boot\" = \"" + bootID[0] + "\" ] || exit 1"
	}
	want := func(on bool) string {
		if on {
			return "1"
		}
		return "0"
	}
	cmd := `su 0 sh -c 'cd ` + nextModuleDir + ` || exit 1
boot=$(cat /proc/sys/kernel/random/boot_id)
[ -n "$boot" ] || exit 1
@BOUND@
check() {
  saved=$(cat "service-$1.ready" 2>/dev/null)
  case "$saved" in
    "$boot:ready") echo ready ;;
    "$boot:failed") echo failed ;;
    *) echo missing ;;
  esac
}
n=0
while :; do
  p=$(check proxy)
  c=$(check cleanup)
  { [ "$p" != missing ] || [ @PROXY@ = 0 ]; } &&
    { [ "$c" != missing ] || [ @CLEANUP@ = 0 ]; } && break
  [ "$n" -lt @POLLS@ ] || break
  n=$((n+1))
  sleep 0.25
done
printf "proxy=%s\ncleanup=%s\n" "$p" "$c"'`
	cmd = strings.NewReplacer("@PROXY@", want(e.Proxy), "@CLEANUP@", want(e.Cleanup),
		"@POLLS@", strconv.FormatInt(int64(nextServiceWait/nextServicePoll), 10), "@BOUND@", bound).Replace(cmd)
	res := g.shell(cmd, nextServiceWait+2*time.Second)
	proxyReady, cleanupReady := false, false
	if res.Code == 0 {
		for _, line := range outputLines(res.Out) {
			switch strings.TrimSpace(line) {
			case "proxy=ready":
				proxyReady = true
			case "cleanup=ready":
				cleanupReady = true
			}
		}
	}
	if e.Cleanup && !cleanupReady {
		warnCleanup()
	}
	if e.Proxy && !proxyReady {
		return nextProxyBootError()
	}
	return nil
}

func (s nextModuleFiles) hasServices(p nextServicePayload) bool {
	return maps.Equal(s.services, p.sums)
}
