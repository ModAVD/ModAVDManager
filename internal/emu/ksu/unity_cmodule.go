package ksu

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

const (
	unityCModuleNativeSHA = "0f0c0bacc8ab585ac84e25d2d8acfe28a32ada336ab6736ee6c2596f613a3272"
	unityFridaServerSHA   = "b1b2eadc628290ceec15b16b9baf02d18a907a0ca90f17351a05486a55111ec4"
	unityFridaServerSize  = 174471208
	unityNativeSize       = 8648
	unityGuestPort        = "27042"
)

var unityLoaderPins = map[string]string{
	"loader.py":              "dc192fce4765c1d651e9a5244a55dd048fbe112a226a78fc663112ea8bac0c73",
	"loader-cmodule.py":      "919cc865b77f233ec56625377ffdf0dfa4c406033fda9de8dfbdc8bfa39684bf",
	"loader-cmodule.js":      "8768b0ab602530079deaab527f6ebee67fdcb7b06d4408d672a295176f23c43c",
	"payload.SHA256SUMS.txt": "ca1493a0ce7ae514856c3b0245df6cb60967a9135eed7b56c1a2a02951064597",
}
var unityPackagePattern = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z][A-Za-z0-9_]*)+$")
var unityModulePattern = regexp.MustCompile("^lib[A-Za-z0-9_.-]{1,100}\\.so$")
var unitySymbolPattern = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")
var unityActivityPattern = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z_$][A-Za-z0-9_$]*)+$")
var unityBootPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var unityAPKPathPattern = regexp.MustCompile("^package:/data/app/[A-Za-z0-9_~./=-]+/base\\.apk$")
var unityPIDPattern = regexp.MustCompile("\\bpid=([0-9]+)\\b")

// UnitySessionOptions is explicit and ephemeral; it is never saved as an app
// setting. The operator supplies the pinned engine files and official debugger.
type UnitySessionOptions struct {
	Python, LoaderDir, NativeLibrary, FridaServer             string
	Package, APKSHA, Activity, BoundaryModule, BoundarySymbol string
	FPS, Seconds                                              int
	ExperimentalAsync, AuthorizedApp                          bool
}
type UnitySessionRates struct {
	Code     int  `json:"code"`
	Before   int  `json:"before"`
	After    int  `json:"after"`
	Disposed bool `json:"disposed,omitempty"`
}
type UnitySessionResult struct {
	Index    int                `json:"index"`
	PID      string             `json:"pid,omitempty"`
	Applied  *UnitySessionRates `json:"applied,omitempty"`
	Restored *UnitySessionRates `json:"restored,omitempty"`
	Cleaned  bool               `json:"cleaned"`
}

func (o UnitySessionOptions) validate() error {
	if !o.AuthorizedApp || len(o.Package) > 127 || !unityPackagePattern.MatchString(o.Package) ||
		!contract.IsSHA256Hex(o.APKSHA) || strings.ToLower(o.APKSHA) != o.APKSHA ||
		o.FPS <= 60 || o.FPS > 500 || o.Seconds < 1 || o.Seconds > 60 {
		return errs.New(errs.InvalidArgument, "Explicitly authorized application, APK digest, target and bounded duration required")
	}
	if o.Activity != "" && !unityActivityPattern.MatchString(o.Activity) {
		return errs.New(errs.InvalidArgument, "Invalid foreground activity")
	}
	if o.ExperimentalAsync {
		if o.Seconds > 30 || o.Activity == "" || o.BoundaryModule != "" || o.BoundarySymbol != "" {
			return errs.New(errs.InvalidArgument, "Experimental async requires exact activity and at most 30 seconds; no boundary options")
		}
	} else if !unityModulePattern.MatchString(o.BoundaryModule) || !unitySymbolPattern.MatchString(o.BoundarySymbol) {
		return errs.New(errs.InvalidArgument, "Owned app frame boundary is required")
	}
	for _, name := range []string{o.Python, o.LoaderDir, o.NativeLibrary, o.FridaServer} {
		if !filepath.IsAbs(name) {
			return errs.New(errs.InvalidArgument, "Absolute developer dependency paths required")
		}
	}
	fi, err := os.Stat(o.Python)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("Python interpreter not found")
	}
	return nil
}
func copyUnityPinned(src, dst, pin string, min, max int64) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < min || fi.Size() > max {
		return fmt.Errorf("Unexpected developer dependency file")
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, max+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil || n < min || n > max || hex.EncodeToString(h.Sum(nil)) != pin {
		return fmt.Errorf("Developer dependency digest mismatch")
	}
	return nil
}
func stageUnityDependencies(dir string, o UnitySessionOptions) error {
	for name, pin := range unityLoaderPins {
		if err := copyUnityPinned(filepath.Join(o.LoaderDir, name), filepath.Join(dir, name), pin, 1, 64<<10); err != nil {
			return err
		}
	}
	if err := copyUnityPinned(o.NativeLibrary, filepath.Join(dir, "unity.so"), unityCModuleNativeSHA, unityNativeSize, unityNativeSize); err != nil {
		return err
	}
	return copyUnityPinned(o.FridaServer, filepath.Join(dir, "frida-server"), unityFridaServerSHA, unityFridaServerSize, unityFridaServerSize)
}

type limitedUnityOutput struct {
	buf  bytes.Buffer
	lost bool
}

func (o *limitedUnityOutput) Write(p []byte) (int, error) {
	n := len(p)
	max := 64<<10 - o.buf.Len()
	if len(p) > max {
		o.lost = true
		p = p[:max]
	}
	_, err := o.buf.Write(p)
	return n, err
}
func parseUnityRate(raw json.RawMessage, restore bool) (*UnitySessionRates, error) {
	var wire struct {
		Code     *int
		Before   *int
		After    *int
		Disposed *bool
	}
	if json.Unmarshal(raw, &wire) != nil || wire.Code == nil || wire.Before == nil || wire.After == nil ||
		*wire.Before < -1 || *wire.Before > 500 || *wire.After < -1 || *wire.After > 500 ||
		(restore && (wire.Disposed == nil || !*wire.Disposed)) {
		return nil, fmt.Errorf("Incomplete native rate receipt")
	}
	return &UnitySessionRates{Code: *wire.Code, Before: *wire.Before, After: *wire.After, Disposed: wire.Disposed != nil && *wire.Disposed}, nil
}
func parseUnitySession(raw string, index, target int) (UnitySessionResult, error) {
	r := UnitySessionResult{Index: index}
	probed := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var part map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &part) != nil || len(part) != 2 || part["pid"] == nil {
			return r, fmt.Errorf("Malformed native session receipt")
		}
		var pidText string
		if json.Unmarshal(part["pid"], &pidText) != nil {
			return r, fmt.Errorf("Invalid application identity receipt")
		}
		pid, e := strconv.Atoi(pidText)
		if e != nil || pid <= 1 || strconv.Itoa(pid) != pidText || (r.PID != "" && r.PID != pidText) {
			return r, fmt.Errorf("Inconsistent application identity receipt")
		}
		r.PID = pidText
		switch {
		case part["probe"] != nil:
			var probe struct{ Mapped, Disposed bool }
			if probed || json.Unmarshal(part["probe"], &probe) != nil || !probe.Mapped || !probe.Disposed {
				return r, fmt.Errorf("Mapping/disposal not confirmed")
			}
			probed = true
		case part["applied"] != nil:
			if !probed || r.Applied != nil || r.Restored != nil {
				return r, fmt.Errorf("Unexpected application receipt")
			}
			r.Applied, e = parseUnityRate(part["applied"], false)
			if e != nil {
				return r, e
			}
		case part["restored"] != nil:
			if r.Applied == nil || r.Restored != nil {
				return r, fmt.Errorf("Unexpected restoration receipt")
			}
			r.Restored, e = parseUnityRate(part["restored"], true)
			if e != nil {
				return r, e
			}
		case part["rollback"] != nil:
			return r, fmt.Errorf("Developer session failed; restoration must be confirmed")
		default:
			return r, fmt.Errorf("Unexpected native session receipt")
		}
	}
	if !probed || r.Applied == nil || r.Restored == nil || r.Applied.After < target || !r.Restored.Disposed {
		return r, fmt.Errorf("Native session/restoration/disposal not confirmed")
	}
	if r.Applied.Code == 0 {
		if r.Applied.Before >= target || r.Applied.After != target || !((r.Restored.Code == 0 && r.Restored.Before == target && r.Restored.After == r.Applied.Before) ||
			(r.Restored.Code == 2 && r.Restored.After == r.Restored.Before && r.Restored.After != r.Applied.After)) {
			return r, fmt.Errorf("Native restoration/disposal not confirmed")
		}
	} else if r.Applied.Code != 1 || r.Applied.Before != r.Applied.After || r.Restored.Code != 1 {
		return r, fmt.Errorf("Unchanged native session not confirmed")
	}
	return r, nil
}

type unityDevice struct {
	serial, avd, boot, remote string
	run                       func(context.Context, time.Duration, ...string) adb.Result
	shell                     func(context.Context, string, time.Duration) adb.Result
}

func (d unityDevice) checkedBoot(ctx context.Context) bool {
	res := d.run(ctx, 10*time.Second, "emu", "avd", "name")
	if res.Code != 0 || strings.Split(strings.TrimSpace(res.Out), "\n")[0] != d.avd {
		return false
	}
	res = d.shell(ctx, "cat /proc/sys/kernel/random/boot_id", 10*time.Second)
	return res.Code == 0 && strings.TrimSpace(res.Out) == d.boot
}
func (d unityDevice) rootShell(ctx context.Context, script string, seconds int) adb.Result {
	return d.shell(ctx, "su 0 sh -c '"+script+"'", time.Duration(seconds)*time.Second)
}
func (d unityDevice) listener(ctx context.Context) (string, error) {
	r := d.rootShell(ctx, "ss -lntp", 10)
	if r.Code != 0 {
		return "", fmt.Errorf("Cannot verify guest debugger listener")
	}
	pid := ""
	for _, line := range strings.Split(r.Out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.HasSuffix(fields[3], ":"+unityGuestPort) {
			continue
		}
		m := unityPIDPattern.FindAllStringSubmatch(line, -1)
		if fields[3] != "127.0.0.1:"+unityGuestPort || len(m) != 1 || pid != "" {
			return "", fmt.Errorf("Unexpected guest debugger listener")
		}
		pid = m[0][1]
	}
	return pid, nil
}

// Match exact owned executable path and its pinned bytes before signalling a
// process. Never kill by name, port alone, or a stale PID file.
func (d unityDevice) ownedPID(ctx context.Context, pid string) bool {
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 1 || strconv.Itoa(n) != pid {
		return false
	}
	r := d.rootShell(ctx, "readlink /proc/"+pid+"/exe && sha256sum /proc/"+pid+"/exe", 15)
	fields := strings.Fields(r.Out)
	return r.Code == 0 && len(fields) == 3 && fields[0] == d.remote+"/frida-server" && fields[1] == unityFridaServerSHA && fields[2] == "/proc/"+pid+"/exe"
}
func (d unityDevice) forwardMatches(ctx context.Context, port int) (bool, error) {
	r := d.run(ctx, 10*time.Second, "forward", "--list")
	if r.Code != 0 {
		return false, fmt.Errorf("Unable to inspect debugger forwards")
	}
	local := "tcp:" + strconv.Itoa(port)
	found := false
	for _, line := range strings.Split(r.Out, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[1] != local {
			continue
		}
		if found || f[0] != d.serial || f[2] != "tcp:"+unityGuestPort {
			return false, fmt.Errorf("Debugger forward ownership changed")
		}
		found = true
	}
	return found, nil
}

func randomUnityHex(n int) (string, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}
func (s Service) ApplyUnityRefresh(ctx context.Context, i int, o UnitySessionOptions) (result UnitySessionResult, err error) {
	result.Index = i
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return result, errs.New(errs.Unsupported, "Unity developer transport requires Windows x64")
	}
	if err = o.validate(); err != nil {
		return
	}
	unlock, err := s.lockBridgeOperation(i)
	if err != nil {
		return result, err
	}
	defer unlock()
	in, err := s.Instance(i)
	if err != nil {
		return result, err
	}
	if !in.NextPlay() {
		return result, errs.New(errs.Unsupported, "Unity developer session requires Next Play")
	}
	if err = s.RequireCreationReady(i, "Unity refresh"); err != nil {
		return
	}
	if err = s.OverlayPendingError(i); err != nil {
		return
	}
	if _, running, e := s.FindQemu(i); e != nil || !running {
		if e != nil {
			return result, e
		}
		return result, errs.New(errs.NotReady, "Selected developer instance is not running")
	}
	if e := s.Root.CheckAdbPorts(); e != nil {
		return result, e
	}
	if !strings.EqualFold(filepath.Clean(s.Root.RuntimeSDK()), filepath.Join(s.Root.Dir, "sdk")) {
		return result, errs.New(errs.Unsupported, "Custom SDK paths not supported by this loader")
	}
	temp, err := os.MkdirTemp("", "modavd-unity-session-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(temp)
	if err = stageUnityDependencies(temp, o); err != nil {
		return
	}
	suffix, err := randomUnityHex(16)
	if err != nil {
		return result, err
	}
	token, err := randomUnityHex(32)
	if err != nil {
		return result, err
	}
	d := unityDevice{serial: s.Root.Ports().Serial(i), avd: root.AvdName(i), remote: "/data/local/tmp/modavd-unity-" + suffix}
	d.run = func(c context.Context, t time.Duration, args ...string) adb.Result {
		return s.ADB.Run(c, adb.RunOptions{Serial: d.serial, Timeout: t, TotalTimeout: true}, args...)
	}
	d.shell = func(c context.Context, command string, t time.Duration) adb.Result {
		return d.run(c, t, "shell", command)
	}
	boot := d.shell(ctx, "cat /proc/sys/kernel/random/boot_id", 10*time.Second)
	d.boot = strings.TrimSpace(boot.Out)
	if boot.Code != 0 || !unityBootPattern.MatchString(d.boot) || !d.checkedBoot(ctx) {
		return result, fmt.Errorf("Cannot verify instance boot identity")
	}
	pre := d.rootShell(ctx, "[ \"$(getenforce)\" = Enforcing ] && [ \"$(getprop ro.product.cpu.abi)\" = x86_64 ] && [ \"$(getprop ro.build.version.sdk)\" = 37 ] && [ \"$(id -u)\" = 0 ] && [ -x /data/adb/ksud ] && command -v timeout >/dev/null && command -v nohup >/dev/null && echo ready", 15)
	if pre.Code != 0 || strings.TrimSpace(pre.Out) != "ready" {
		return result, fmt.Errorf("Supported existing Next KernelSU developer root required; no root settings changed")
	}
	// Confirm the selected installed single APK and process before starting a debugger.
	apk := d.run(ctx, 10*time.Second, "shell", "pm", "path", o.Package)
	if apk.Code != 0 || !unityAPKPathPattern.MatchString(apk.Out) || strings.Contains(apk.Out, "/../") {
		return result, fmt.Errorf("Selected single APK not found")
	}
	digest := d.run(ctx, 15*time.Second, "shell", "sha256sum", strings.TrimPrefix(apk.Out, "package:"))
	f := strings.Fields(digest.Out)
	if digest.Code != 0 || len(f) != 2 || f[0] != o.APKSHA {
		return result, fmt.Errorf("Selected APK digest mismatch")
	}
	p := d.run(ctx, 10*time.Second, "shell", "pidof", o.Package)
	pid, e := strconv.Atoi(p.Out)
	if p.Code != 0 || e != nil || pid <= 1 {
		return result, fmt.Errorf("Selected application must already be running")
	}
	mapProbe := d.rootShell(ctx, "cat /proc/"+strconv.Itoa(pid)+"/maps", 10)
	if mapProbe.Code != 0 || !strings.Contains(mapProbe.Out, "libunity.so") || !strings.Contains(mapProbe.Out, "libil2cpp.so") ||
		regexp.MustCompile("(?i)anogs|tersafe|anticheat|anti-cheat|tss_sdk").MatchString(mapProbe.Out) {
		return result, fmt.Errorf("Unsupported runtime or known protection present; stop")
	}
	hostPID, ok, hostErr := host.ListenerPID(s.Root.AdbServerPort())
	if hostErr != nil || !ok || !unityHostLoopback(s.Root.AdbServerPort(), hostPID) {
		return result, fmt.Errorf("Private ADB server listener is not verified loopback-only")
	}
	if previous, e := d.listener(ctx); e != nil || previous != "" {
		return result, fmt.Errorf("Guest debugger port already in use or unverifiable")
	}
	// Staging directory is allocated once and contains only the copied pinned
	// executable, launcher and short lived token; no APK, app-data or system configuration changes.
	if r := d.shell(ctx, "mkdir -m 700 "+d.remote, 10*time.Second); r.Code != 0 {
		return result, fmt.Errorf("Cannot allocate developer transport")
	}
	forwardPort := 0
	launchAttempted := false
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cleanupErr := func() error {
			if !d.checkedBoot(cleanCtx) {
				return fmt.Errorf("Guest boot changed; cleanup not confirmed")
			}
			var problems error
			if forwardPort != 0 {
				present, e := d.forwardMatches(cleanCtx, forwardPort)
				switch {
				case e != nil:
					problems = errors.Join(problems, e)
				case present:
					if r := d.run(cleanCtx, 10*time.Second, "forward", "--remove", "tcp:"+strconv.Itoa(forwardPort)); r.Code != 0 {
						problems = errors.Join(problems, fmt.Errorf("Debugger forward removal not confirmed"))
					}
					if exists, e := d.forwardMatches(cleanCtx, forwardPort); e != nil || exists {
						problems = errors.Join(problems, fmt.Errorf("Debugger forward cleanup not verified"))
					}
				}
			}
			if launchAttempted {
				// The guest child writes its PID before exec. If launch timing
				// is uncertain, only stop the same verified executable.
				p := d.rootShell(cleanCtx, "if [ -f "+d.remote+"/pid ]; then cat "+d.remote+"/pid; fi", 10)
				if p.Code != 0 {
					return errors.Join(problems, fmt.Errorf("Cannot verify debugger process cleanup"))
				}
				v := strings.TrimSpace(p.Out)
				if v != "" && d.ownedPID(cleanCtx, v) {
					check := "test \"$(readlink /proc/" + v + "/exe)\" = " + d.remote + "/frida-server && test \"$(sha256sum /proc/" + v + "/exe | cut -d \" \" -f 1)\" = " + unityFridaServerSHA + " && kill -TERM " + v
					if r := d.rootShell(cleanCtx, check, 20); r.Code != 0 {
						return errors.Join(problems, fmt.Errorf("Debugger stop failed; guest watchdog will expire"))
					}
					for k := 0; k < 10 && d.ownedPID(cleanCtx, v); k++ {
						time.Sleep(200 * time.Millisecond)
					}
					if d.ownedPID(cleanCtx, v) {
						return errors.Join(problems, fmt.Errorf("Debugger stop not confirmed; guest watchdog will expire"))
					}
				}
				if listener, e := d.listener(cleanCtx); e != nil || listener != "" {
					return errors.Join(problems, fmt.Errorf("Debugger listener cleanup not confirmed"))
				}
			}
			// The guest watchdog also cleans the exact private directory on
			// timeout/normal exit. Missing directory is a successful cleanup.
			r := d.rootShell(cleanCtx, "if [ -d "+d.remote+" ]; then rm -f "+d.remote+"/frida-server "+d.remote+"/token "+d.remote+"/pid "+d.remote+"/run.sh && rmdir "+d.remote+"; fi; test ! -e "+d.remote, 10)
			if r.Code != 0 {
				problems = errors.Join(problems, fmt.Errorf("Developer transport file cleanup not confirmed"))
			}
			return problems
		}()
		result.Cleaned = cleanupErr == nil
		if cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()

	tokenPath := filepath.Join(temp, "token")
	if err = os.WriteFile(tokenPath, []byte(token), 0600); err != nil {
		return
	}
	// The fixed root-owned launcher never modifies Android configuration.
	// Its timeout cleans the exact staged files even if Manager disconnects.
	launcher := "#!/system/bin/sh\n" +
		"dir=\"$1\"\n" +
		"cleanup() { rm -f \"$dir/frida-server\" \"$dir/token\" \"$dir/pid\" \"$dir/run.sh\"; rmdir \"$dir\"; }\n" +
		"trap cleanup EXIT\n" +
		"timeout -k 5 \"$2\" sh -c 'echo \"$$\" > \"$1/pid\"; exec \"$1/frida-server\" --listen 127.0.0.1:27042 --token \"$(cat \"$1/token\")\"' sh \"$dir\"\n"
	if err = os.WriteFile(filepath.Join(temp, "run.sh"), []byte(launcher), 0600); err != nil {
		return
	}
	launchHash := fmt.Sprintf("%x", sha256.Sum256([]byte(launcher)))
	for _, n := range []string{"frida-server", "token", "run.sh"} {
		if r := d.run(ctx, 120*time.Second, "push", filepath.Join(temp, n), d.remote+"/"+n); r.Code != 0 {
			return result, fmt.Errorf("Cannot stage authorized debugger dependency")
		}
	}
	r := d.rootShell(ctx, "test \"$(sha256sum "+d.remote+"/frida-server | cut -d \" \" -f 1)\" = "+unityFridaServerSHA+" && test \"$(sha256sum "+d.remote+"/run.sh | cut -d \" \" -f 1)\" = "+launchHash+" && chown 0:0 "+d.remote+" "+d.remote+"/frida-server "+d.remote+"/token "+d.remote+"/run.sh && chmod 700 "+d.remote+" "+d.remote+"/frida-server "+d.remote+"/run.sh && chmod 600 "+d.remote+"/token", 30)
	if r.Code != 0 {
		return result, fmt.Errorf("Guest debugger digest/ownership validation failed")
	}
	if !d.checkedBoot(ctx) {
		return result, fmt.Errorf("Guest boot changed")
	}
	ttl := strconv.Itoa(o.Seconds + 600)
	launchAttempted = true
	r = d.rootShell(ctx, "nohup sh "+d.remote+"/run.sh "+d.remote+" "+ttl+" >/dev/null 2>&1 </dev/null &", 10)
	if r.Code != 0 {
		return result, fmt.Errorf("Could not start bounded official debugger")
	}

	serverPID := ""
	for k := 0; k < 20; k++ {
		serverPID, err = d.listener(ctx)
		if err != nil {
			return
		}
		if serverPID != "" {
			break
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if serverPID == "" || !d.ownedPID(ctx, serverPID) {
		return result, fmt.Errorf("Official debugger listener identity not verified")
	}
	r = d.run(ctx, 15*time.Second, "forward", "--no-rebind", "tcp:0", "tcp:"+unityGuestPort)
	port, e := strconv.Atoi(strings.TrimSpace(r.Out))
	if r.Code != 0 || e != nil || port < 1024 || port > 65535 || port == 5037 {
		return result, fmt.Errorf("Unable to allocate private debugger forward")
	}
	forwardPort = port
	if ok, e := d.forwardMatches(ctx, port); e != nil || !ok {
		return result, fmt.Errorf("Private debugger forward could not be verified")
	}
	if s.Root.Ports().InstancePorts()[port] || port == s.Root.AdbServerPort() || port == s.Root.ScriptAdbServerPort() {
		return result, fmt.Errorf("Allocated debugger forward collides with ModAVD port plan")
	}
	if !unityHostLoopback(port, hostPID) {
		return result, fmt.Errorf("Debugger host forward is not verified loopback-only")
	}
	if !d.checkedBoot(ctx) {
		return result, fmt.Errorf("Guest boot changed")
	}
	if err = ctx.Err(); err != nil {
		return
	}
	// A hard timeout is never reported as restoration. Give the verified
	// loader its finally block even if the caller cancels during mutation.
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(o.Seconds)*time.Second+8*time.Minute)
	defer cancel()
	// Python isolated mode excludes the script directory, so add only the
	// reviewed staged source directory to import the pinned companion module.
	runner := "import runpy,sys; from pathlib import Path; p=Path(sys.argv.pop(1)); sys.path.insert(0,str(p)); runpy.run_path(str(p/'loader-cmodule.py'),run_name='__main__')"
	argv := []string{"-I", "-B", "-c", runner, temp, "--root", s.Root.Dir, "--instance", strconv.Itoa(i), "--package", o.Package, "--apk-sha256", o.APKSHA, "--native-library", filepath.Join(temp, "unity.so"), "--frida-port", strconv.Itoa(port), "--fps", strconv.Itoa(o.FPS), "--seconds", strconv.Itoa(o.Seconds), "--authorized-app", "--apply"}
	if o.ExperimentalAsync {
		argv = append(argv, "--experimental-async-unity-main")
	} else {
		argv = append(argv, "--owned-boundary-module", o.BoundaryModule, "--owned-boundary-symbol", o.BoundarySymbol)
	}
	if o.Activity != "" {
		argv = append(argv, "--activity", o.Activity)
	}
	cmd := exec.CommandContext(bounded, o.Python, argv...)
	cmd.Dir = temp
	cancelPath := filepath.Join(temp, "cancel")
	cmd.Env = append(cmd.Environ(), "MODAVD_FRIDA_TOKEN="+token, "MODAVD_FRIDA_CANCEL="+cancelPath)
	cancelDone := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = os.WriteFile(cancelPath, []byte("cancel"), 0600)
		case <-cancelDone:
		}
	}()
	defer func() { close(cancelDone); <-watchDone }()
	if err = ctx.Err(); err != nil {
		return
	}
	host.HideConsoleCmd(cmd)
	out := &limitedUnityOutput{}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	runErr := cmd.Run()
	result, err = parseUnitySession(out.buf.String(), i, o.FPS)
	if runErr != nil || out.lost || err != nil {
		return result, fmt.Errorf("Developer loader declined or failed; do not retry protected apps; verify restoration or restart selected app normally")
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}
