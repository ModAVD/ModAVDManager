package emu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const unityRefreshSetting = "unityHighRefresh"

// Engine owns compatibility, profiles, app identity, native behavior and
// transport. Manager keeps a per-instance preference and invokes only the
// reviewed engine entrypoint from the installed component.
var unityEngineSource = map[string]string{
	"loader.py":              "bf56bcbf3e78e4269b2936681cd16d399a32ad2a9efc929757f12ce0f94b8efd",
	"loader-cmodule.py":      "a43097cbd76a87d3e1bbcb216f1f20034172f58c5619e984b95288214e2d9c63",
	"loader-cmodule.js":      "898a18ec3408366a5228a4ac080e9614af7ca4cfcd036963077cefac3cfe5b03",
	"payload.SHA256SUMS.txt": "a226a2b0517f95a8d24276ca736115a06ecfef31774af13b64165e84f1be22f7",
	"profiles.json":          "37517e5f3dc66819f61f5a7bb8ace1921282415f10551d2defa5c3eb0985b570",
	"bootstrap-runtime.ps1":  "1c815334d5d73d8e269a933bfea9c73506e7b605c081de8ddf0192cf22ebce12",
	"build_runtime.py":       "0753b25361ccaa85307dc27bd42b8383f70ff1076f07fa5b0c622f759200a23a",
	"runtime.SHA256SUMS.txt": "6dbedf6241b1f6f08febe035e1c6df168d8d747dfd003f1b1cb7093c24719efd",
}

type UnityRefreshInfo struct {
	Available       bool   `json:"available"`
	Installable     bool   `json:"installable"`
	ProfileSaved    *bool  `json:"profile_saved,omitempty"`
	Cleaned         *bool  `json:"cleaned,omitempty"`
	Enabled         bool   `json:"enabled"`
	Index           int    `json:"index"`
	Target          int    `json:"target"`
	RequestedTarget *int   `json:"requested_target,omitempty"`
	State           string `json:"state"`
	Message         string `json:"message,omitempty"`
	Observed        *int   `json:"observed,omitempty"`
	Modified        *int   `json:"modified,omitempty"`
}

func unityEnabled(meta *jsonord.Obj) bool {
	v := meta.Get(unityRefreshSetting)
	if v == nil {
		return true
	}
	enabled, valid := v.BoolVal()
	return valid && enabled
}
func (m *Manager) unityComponent() string {
	return filepath.Join(m.Root.RuntimeSDK(), "emulator", "engine-next", "unity-refresh")
}
func unitySourceBytes(path, pin string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < 1 || fi.Size() > 128<<10 {
		return nil, fmt.Errorf("Invalid engine component")
	}
	data, err := io.ReadAll(io.LimitReader(f, 128<<10+1))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != pin {
		return nil, fmt.Errorf("Engine component integrity check failed")
	}
	return data, nil
}
func unityHostSupported() bool { return runtime.GOOS == "windows" && runtime.GOARCH == "amd64" }
func unityComponentReady(dir string) bool {
	if !unityHostSupported() {
		return false
	}
	for name, pin := range unityEngineSource {
		if _, err := unitySourceBytes(filepath.Join(dir, name), pin); err != nil {
			return false
		}
	}
	fi, err := os.Stat(filepath.Join(dir, "x86_64", "libmodavd_unity_refresh.modavdunity.so"))
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}
func (m *Manager) unityRuntime() string {
	return filepath.Join(m.Root.Dir, "cache", "unity-refresh", "py3.14.11-frida17.32.1", "runtime")
}
func (m *Manager) unityStage() (string, error) {
	temp, err := os.MkdirTemp("", "modavd-unity-command-")
	if err != nil {
		return "", err
	}
	for name, pin := range unityEngineSource {
		data, err := unitySourceBytes(filepath.Join(m.unityComponent(), name), pin)
		if err == nil {
			err = os.WriteFile(filepath.Join(temp, name), data, 0600)
		}
		if err != nil {
			os.RemoveAll(temp)
			return "", err
		}
	}
	return temp, nil
}

// The checked engine bootstrap is the sole authority for dependency download,
// integrity validation and cache ownership. Manager never fetches assets.
func (m *Manager) unityBootstrap(ctx context.Context, temp string, verify bool) error {
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	args := []string{"-NoProfile", "-NonInteractive", "-File", filepath.Join(temp, "bootstrap-runtime.ps1"), "-RuntimeDir", m.unityRuntime()}
	if verify {
		args = append(args, "-VerifyOnly")
		// Verify-only is read-only; ordinary request cancellation may end it.
		_, err := runUnityRead(ctx, ps, args, temp)
		return err
	}
	cancelPath := filepath.Join(temp, "cancel")
	args = append(args, "-CancelFile", cancelPath)
	_, err := runUnityCommand(ctx, ps, args, temp, cancelPath)
	return err
}

// Cheap presence only; the engine verifies the exact runtime cache before
// every execution. Do not hash the full runtime during an instance poll.
func (m *Manager) unityRuntimePresent() bool {
	for _, name := range []string{"python.exe", "frida-server"} {
		fi, err := os.Stat(filepath.Join(m.unityRuntime(), name))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return false
		}
	}
	return true
}
func (m *Manager) PrepareUnityRefresh(ctx context.Context, i int, confirmed bool) (UnityRefreshInfo, error) {
	if !confirmed {
		return UnityRefreshInfo{}, errs.New(errs.InvalidArgument, "Explicit component download confirmation required")
	}
	in, err := m.instance(i)
	if err != nil {
		return UnityRefreshInfo{}, err
	}
	if !in.NextPlay() || !unityComponentReady(m.unityComponent()) {
		return UnityRefreshInfo{}, errs.New(errs.NotReady, "Unity refresh component unavailable")
	}
	temp, err := m.unityStage()
	if err != nil {
		return UnityRefreshInfo{}, err
	}
	defer os.RemoveAll(temp)
	if err = m.unityBootstrap(ctx, temp, false); err != nil {
		return UnityRefreshInfo{}, fmt.Errorf("Engine compatibility component preparation did not finish")
	}
	return m.UnityRefreshStatus(ctx, i, "")
}
func (m *Manager) UnityRefreshStatus(ctx context.Context, i int, pkg string) (UnityRefreshInfo, error) {
	in, err := m.instance(i)
	if err != nil {
		return UnityRefreshInfo{}, err
	}
	meta, err := m.Root.ReadInstanceMeta(i)
	if err != nil {
		return UnityRefreshInfo{}, err
	}
	result := UnityRefreshInfo{Index: i, Target: in.FPS(), Enabled: unityEnabled(meta), State: "unavailable"}
	result.Installable = in.NextPlay() && unityComponentReady(m.unityComponent())
	result.Available = result.Installable && m.unityRuntimePresent()
	result.Installable = result.Installable && !result.Available
	if !result.Available {
		return result, nil
	}
	result.State = "ready"
	if !result.Enabled || result.Target <= 60 {
		result.State = "skipped"
		return result, nil
	}
	if pkg == "" {
		return result, nil
	}
	return m.runUnityEngine(ctx, result, pkg, "status", "")
}
func (m *Manager) SetUnityRefresh(ctx context.Context, i int, enabled bool) (UnityRefreshInfo, error) {
	in, err := m.instance(i)
	if err != nil {
		return UnityRefreshInfo{}, err
	}
	if !in.NextPlay() {
		return UnityRefreshInfo{}, errs.New(errs.Unsupported, "Unity refresh requires Next Play")
	}
	if err = m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		kind, _ := meta.Get("engine").Str()
		if kind != "next" {
			return errs.New(errs.NotReady, "Instance settings changed")
		}
		meta.Set(unityRefreshSetting, jsonord.NewBool(enabled))
		return nil
	}); err != nil {
		return UnityRefreshInfo{}, err
	}
	return m.UnityRefreshStatus(ctx, i, "")
}
func (m *Manager) TestUnityRefresh(ctx context.Context, i int, pkg string, confirmed bool) (UnityRefreshInfo, error) {
	if !confirmed || pkg == "" {
		return UnityRefreshInfo{}, errs.New(errs.InvalidArgument, "Explicit application test confirmation required")
	}
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return UnityRefreshInfo{}, err
	}
	defer lock.Unlock()
	result, err := m.UnityRefreshStatus(ctx, i, "")
	if err != nil || result.State != "ready" {
		return result, err
	}
	if err = m.creationAttempt().RequireReady(i, "Unity refresh"); err != nil {
		return result, err
	}
	if err = m.overlayPendingError(i); err != nil {
		return result, err
	}
	if _, running, e := m.qemuOf(i); e != nil || !running {
		if e != nil {
			return result, e
		}
		return result, errs.New(errs.NotReady, "Selected instance is not running")
	}
	return m.runUnityEngine(ctx, result, pkg, "self-test", "")
}

func decodeUnityResult(result UnityRefreshInfo, data []byte, statusOnly bool) (UnityRefreshInfo, error) {
	var info struct {
		Index           *int   `json:"index"`
		OK              *bool  `json:"ok"`
		Cleaned         *bool  `json:"cleaned"`
		ProfileSaved    *bool  `json:"profile_saved"`
		State           string `json:"state"`
		Message         string `json:"message"`
		Observed        *int   `json:"observed"`
		Modified        *int   `json:"modified"`
		Target          *int   `json:"target"`
		RequestedTarget *int   `json:"requested_target"`
	}
	if len(data) > 64<<10 || json.Unmarshal(data, &info) != nil || (info.Index == nil || *info.Index != result.Index) || info.State == "" || info.OK == nil {
		return result, fmt.Errorf("Engine compatibility result was not verified")
	}
	switch info.State {
	case "skipped", "unsupported", "error", "observed":
	default:
		return result, fmt.Errorf("Unknown engine compatibility state")
	}
	if (info.Observed == nil) != (info.Modified == nil) || (info.Observed != nil && (*info.Observed < 0 || *info.Modified < 0 || *info.Modified > *info.Observed)) {
		return result, fmt.Errorf("Inconsistent engine compatibility observation")
	}
	if info.State == "observed" && (!*info.OK || info.Cleaned == nil || !*info.Cleaned || (!statusOnly && (info.Observed == nil || *info.Modified <= 0))) {
		return result, fmt.Errorf("Engine compatibility observation was not verified")
	}
	if (info.RequestedTarget != nil && *info.RequestedTarget != result.Target) || (info.Target != nil && (info.RequestedTarget == nil || *info.Target < 0 || *info.Target > result.Target || *info.Target > 500 || (info.State == "observed" && *info.Target <= 60))) || (info.RequestedTarget != nil && info.Target == nil && info.State != "error") {
		return result, fmt.Errorf("Invalid engine effective target")
	}
	if info.Target != nil {
		result.Target, result.RequestedTarget = *info.Target, info.RequestedTarget
	}
	result.State, result.Message, result.Observed, result.Modified, result.Cleaned, result.ProfileSaved = info.State, info.Message, info.Observed, info.Modified, info.Cleaned, info.ProfileSaved
	return result, nil
}

func (m *Manager) runUnityEngine(ctx context.Context, result UnityRefreshInfo, pkg, mode, bootID string) (UnityRefreshInfo, error) {
	dir := m.unityComponent()
	temp, err := m.unityStage()
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(temp)
	if err = m.unityBootstrap(ctx, temp, true); err != nil {
		return result, fmt.Errorf("Engine compatibility dependency verification failed")
	}
	// Only engine source staged above is importable from this working directory.
	runner := "import runpy,sys; from pathlib import Path; p=Path(sys.argv.pop(1)); sys.path.insert(0,str(p)); runpy.run_path(str(p/'loader-cmodule.py'),run_name='__main__')"
	args := []string{"-I", "-B", "-c", runner, temp, "--root", m.Root.Dir, "--instance", strconv.Itoa(result.Index), "--package", pkg, "--fps", strconv.Itoa(result.Target), "--native-library", filepath.Join(dir, "x86_64", "libmodavd_unity_refresh.modavdunity.so"), "--frida-server", filepath.Join(m.unityRuntime(), "frida-server")}
	switch mode {
	case "self-test":
		args = append(args, "--self-test")
	case "on-launch":
		args = append(args, "--on-launch", "--expected-boot-id", bootID)
	default:
		args = append(args, "--status")
	}
	if !result.Enabled {
		args = append(args, "--disabled")
	}
	var out []byte
	var runErr error
	if mode != "status" {
		out, runErr = runUnityCommand(ctx, filepath.Join(m.unityRuntime(), "python.exe"), args, temp, filepath.Join(temp, "cancel"))
	} else {
		out, runErr = runUnityRead(ctx, filepath.Join(m.unityRuntime(), "python.exe"), args, temp)
	}
	result, err = decodeUnityResult(result, out, mode == "status")
	if err != nil {
		return result, fmt.Errorf("Engine compatibility test did not return a verified result")
	}
	if runErr != nil && result.State != "unsupported" && result.State != "error" && result.State != "skipped" {
		return result, fmt.Errorf("Engine compatibility test did not finish")
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}

// Let the engine complete its own cleanup after cooperative cancellation.
// Manager imposes only a hard process deadline, not a mutation/restore bound.
func runUnityCommand(ctx context.Context, exe string, args []string, temp, cancelPath string) ([]byte, error) {
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(bounded, exe, args...)
	cmd.Dir = temp
	cmd.Env = append(cmd.Environ(), "MODAVD_FRIDA_CANCEL="+cancelPath)
	host.HideConsoleCmd(cmd)
	done, watchDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = os.WriteFile(cancelPath, []byte("cancel"), 0600)
		case <-done:
		}
	}()
	defer func() { close(done); <-watchDone }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := &unityOutput{}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if out.truncated {
		return nil, fmt.Errorf("Engine compatibility response too large")
	}
	return out.buf.Bytes(), err
}

type unityOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (o *unityOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remain := 64<<10 - o.buf.Len(); len(p) > remain {
		o.truncated = true
		p = p[:remain]
	}
	_, err := o.buf.Write(p)
	return n, err
}

func runUnityRead(ctx context.Context, exe string, args []string, temp string) ([]byte, error) {
	bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(bounded, exe, args...)
	cmd.Dir = temp
	cmd.Env = append(cmd.Environ(), "MODAVD_FRIDA_CANCEL="+filepath.Join(temp, "cancel"))
	host.HideConsoleCmd(cmd)
	out := &unityOutput{}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if out.truncated {
		return nil, fmt.Errorf("Engine compatibility response too large")
	}
	return out.buf.Bytes(), err
}

// UnityRefreshLaunchArg is a one-shot internal child of an ordinary Manager app
// launch. The engine, not Manager, decides whether a verified profile applies.
const UnityRefreshLaunchArg = "__unity_refresh_launch"

func (m *Manager) scheduleUnityRefresh(ctx context.Context, i int, pkg string) {
	if !unityHostSupported() || ctx.Err() != nil {
		return
	}
	in, err := m.instance(i)
	if err != nil || !in.NextPlay() || in.FPS() <= 60 {
		return
	}
	// Without a locally observed profile there is no normal compatibility
	// session. Engine validates its exact selected-package profile again.
	if fi, err := os.Stat(filepath.Join(in.Dir, "unity-refresh-profiles.json")); err != nil || !fi.Mode().IsRegular() {
		return
	}
	meta, err := m.Root.ReadInstanceMeta(i)
	if err != nil || !unityEnabled(meta) || !unityComponentReady(m.unityComponent()) || !m.unityRuntimePresent() {
		return
	}
	bootID := m.guestBootIDOf(ctx, i)()
	if bootID == "" {
		return
	}
	exe := filepath.Join(m.Root.Dir, "tools", root.CurrentPlatform().CLI())
	_, _ = host.StartOrphan(exe, []string{UnityRefreshLaunchArg, m.Root.Dir, strconv.Itoa(i), pkg, bootID}, host.StartOptions{})
}
func RunUnityRefreshLaunch(args []string) int {
	if len(args) != 4 || !unityHostSupported() {
		return 2
	}
	i, err := strconv.Atoi(args[1])
	if err != nil || !root.ValidIndex(i) || args[2] == "" || args[3] == "" {
		return 2
	}
	r, err := root.New(args[0])
	if err != nil {
		return 1
	}
	m := New(r, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return 0
	}
	defer lock.Unlock()
	result, err := m.UnityRefreshStatus(ctx, i, "")
	if err != nil || result.State != "ready" || m.guestBootIDOf(ctx, i)() != args[3] {
		return 0
	}
	_, err = m.runUnityEngine(ctx, result, args[2], "on-launch", args[3])
	if err != nil {
		return 1
	}
	return 0
}
