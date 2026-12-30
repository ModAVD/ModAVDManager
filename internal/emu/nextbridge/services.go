package nextbridge

import (
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	emuappproxy "modavd/internal/emu/appproxy"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/guesttune"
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
func KeepBackgroundApps(meta *jsonord.Obj) bool {
	return meta.Get(guesttune.AppKeepaliveKey) == nil || guesttune.KeepBackgroundApps(meta)
}

func ServicesAvailable(inst *avd.Instance) bool {
	if !inst.NextPlay() {
		return false
	}
	// Only the bundled launcher can apply the module at boot.
	if spec, supported := engine.For(inst.Engine); !supported || spec.Setup != engine.SetupModules {
		return false
	}
	settings, _ := instsettings.Load(inst.Dir, os.Getenv)
	return settings.NextKernelSU != "off"
}

// Never change root settings on behalf of a proxy, logging or cleanup request.
// Still allow removing a saved setting after the user has turned KernelSU off.
func RequireServices(inst *avd.Instance, enabling bool) error {
	if inst.Engine == engine.Next && enabling && !ServicesAvailable(inst) {
		return errs.New(errs.Unsupported, "新引擎的按应用代理、后台清理和诊断模式需要 Google Play 镜像和 KernelSU")
	}
	return nil
}

type Profile struct {
	Proxy []byte // JSON only, never interpolated into a shell script
	Clean bool
}

func ServicesOf(meta *jsonord.Obj) (Profile, error) {
	p := Profile{Clean: !KeepBackgroundApps(meta)}
	s, err := emuappproxy.SettingOf(meta)
	if err != nil {
		return p, err
	}
	if s.Active() {
		cfg := s.GuestConfig()
		p.Proxy = cfg.Marshal()
	}
	return p, nil
}

func (s Service) ReadServices(i int) (Profile, error) {
	meta, err := s.Root.ReadInstanceMeta(i)
	if err != nil {
		return Profile{}, err
	}
	if k, ok := engine.Of(meta); !ok || k != engine.Next {
		return Profile{}, errs.New(errs.NotReady, "实例引擎已变更，请重试")
	}
	p, err := ServicesOf(meta)
	if err != nil {
		// An invalid proxy field does not disable the other services or prevent
		// a boot. Do not copy untrusted configuration contents to the log.
		s.Log.Warnf("实例 %d 的按应用代理设置格式有误，本次启动按关闭处理", i)
	}
	return p, nil
}

// A setting may change while Android is off, or a stale pending module may
// already be queued. Authorize only this boot's profile; never put the actual
// server, DNS or app list in the launch command, log or shell. Even an old
// enabled hook cannot activate on a disabled cold boot (no argument).
func (p Profile) ID() string {
	if len(p.Proxy) == 0 && !p.Clean {
		return ""
	}
	return guestpatch.SHA256Hex([]byte(fmt.Sprintf("v2:%t:%s", p.Clean, p.Proxy)))
}

const (
	ProxyFile   = "proxy/" + guest.ProxyDaemonName
	ProxyConfig = "proxy/" + appproxy.ConfigName

	ServiceFiles = "boot-completed.sh " + ProxyFile + " " + ProxyConfig + " " + guest.AppKeepalive
)

// Classically the manager also sets persist.logd.*. Do not persist expanded
// buffers on Next: a boot without KernelSU must not inherit diagnostic sizing.
func BufferScript(enabled bool) string {
	s := `logcat -b all -G 16M`
	if enabled {
		s += ` && for b in main system kernel; do logcat -b "$b" -G 32M || exit 1; done`
	}
	return s
}

type ModuleFile struct {
	Name string
	Data []byte
}

type Payload struct {
	Files  []ModuleFile
	Sums   map[string]string
	ID     string
	Expect Expect
}

func EqualServices(a, b map[string]string) bool {
	return maps.Equal(a, b)
}

// Keep byte-identical to the root's nextBootCompleted (kernelsu_next.go), the
// common boot-completed prologue that the service tail extends.
const BootCompleted = `#!/system/bin/sh
echo 3 > /proc/sys/kernel/printk || echo "<3>modavd: could not quiet the kernel console" > /dev/kmsg
# Android came up with this permission state: keep it (kernelsu_next_state.sh).
[ ! -f /data/adb/modavd-state/access.next ] || mv -f /data/adb/modavd-state/access.next /data/adb/modavd-state/access.good
`

// boot-completed is the first module hook where package manager and
// activity events are usable. The early linker and library mounts never wait
// for Android. Do not start any guest daemon from adb, including on adoption.
func (p Profile) Payload(abi string, load func(string) ([]byte, error)) (Payload, error) {
	out := Payload{
		ID: p.ID(), Sums: make(map[string]string),
		Expect: p.Expect(),
	}
	add := func(name string, data []byte) {
		out.Files = append(out.Files, ModuleFile{name, data})
		out.Sums[name] = guestpatch.SHA256Hex(data)
	}
	script := BootCompleted
	if out.ID != "" {
		script += strings.ReplaceAll(ServiceStart, "@PROFILE@", out.ID)
	}
	if len(p.Proxy) > 0 {
		exe, err := load(abi)
		if err != nil {
			return Payload{}, errs.Wrap(errs.NotReady, err, err.Error())
		}
		add(ProxyFile, exe)
		add(ProxyConfig, p.Proxy)
		script += strings.NewReplacer("@DAEMON@", out.Sums[ProxyFile], "@CONFIG@", out.Sums[ProxyConfig]).Replace(ProxyStart)
	}
	if p.Clean {
		worker, err := guest.Script(guest.AppKeepalive)
		if err != nil {
			return Payload{}, err
		}
		add(guest.AppKeepalive, worker)
		script += strings.ReplaceAll(CleanupStart, "@WORKER@", out.Sums[guest.AppKeepalive])
	}
	add("boot-completed.sh", []byte(script))
	return out, nil
}

const ServiceStart = `
# Only a manager cold start can set a new ID. A reboot within an adopted qemu
# may see the newly staged module with the old ID. Do not reuse stale settings
# or start anything over adb; the next manager cold start applies the update.
case " $(cat /proc/cmdline) " in
  *" ` + contract.NextServiceBootArg + `@PROFILE@ "*) ;;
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
    *[Nn]ot\ [Ff]ound*|*[Nn]o\ [Ss]uch*|*[Uu]navailable*) log_kind=unavailable ;;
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

const ProxyStart = `
# The daemon reads its config and owns its state next to its executable.
if [ ! -L proxy ] && chmod 0700 proxy &&
    verified ` + ProxyFile + ` @DAEMON@ && verified ` + ProxyConfig + ` @CONFIG@ &&
    chmod 0600 ` + ProxyConfig + ` && chmod 0700 ` + ProxyFile + ` &&
    ./` + ProxyFile + ` start >/dev/null 2>&1; then
  record_service proxy ready
else
  record_service proxy failed
fi
`

// Match the classic worker's shell UID. Open the verified script as root and
// pass its contents on stdin; the child needs no access to /data/adb. Never
// use the classic /data/local/tmp lock as root. There is no root fallback.
const CleanupStart = `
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

type Expect emuboot.ServiceExpectation

func (p Profile) Expect() Expect {
	return Expect{Proxy: len(p.Proxy) > 0, Cleanup: p.Clean}
}

func ProxyBootError() *errs.Error {
	return errs.New(errs.NotReady, "新引擎的按应用代理尚未就绪，请重新启动实例后再试")
}

// cmdStart waits at most 3 seconds. After the rest of setup, allow another
// 2 seconds above that for boot-completed scheduling and the cleanup worker.
// The adb deadline also covers getting into the guest and reading its output.
const (
	ProxyStartWait = 3 * time.Second
	ServiceSlack   = 2 * time.Second
	ServicePoll    = 250 * time.Millisecond
	ServiceWait    = ProxyStartWait + ServiceSlack
)

func (e Expect) Verify(shell func(string, time.Duration) adb.Result, moduleDir string, warnCleanup func(), bootID ...string) error {
	if !e.Proxy && !e.Cleanup {
		return nil
	}
	bound := ""
	if len(bootID) > 0 {
		// If Start observed a particular kernel boot, the shell must still
		// be looking at that boot. A receipt from an intervening reboot
		// cannot confirm the original Start.
		if !contract.IsBootID(bootID[0]) {
			if e.Cleanup {
				warnCleanup()
			}
			if e.Proxy {
				return ProxyBootError()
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
	cmd := `su 0 sh -c 'cd ` + moduleDir + ` || exit 1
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
		"@POLLS@", strconv.FormatInt(int64(ServiceWait/ServicePoll), 10), "@BOUND@", bound).Replace(cmd)
	res := shell(cmd, ServiceWait+2*time.Second)
	proxyReady, cleanupReady := false, false
	if res.Code == 0 {
		for _, line := range contract.OutputLines(res.Out) {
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
		return ProxyBootError()
	}
	return nil
}
