//go:build darwin && cgo

package adb

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

func validKey(path string, private bool) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || (private && st.Mode().Perm() != 0600) {
		return false
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	return ok && raw.Nlink == 1 && int(raw.Uid) == os.Geteuid()
}

// Serialize key creation across the two services. Never regenerate over an
// incomplete pair and never read, copy or repair keys from the user's HOME.
func preparePlatformHome(r *root.Root) error {
	if err := r.PrepareNextHome(); err != nil {
		return err
	}
	tools := root.DarwinPlatformTools()
	if !tools.Complete(tools.Dir(r.RuntimeSDK())) {
		return errs.New(errs.NotReady, "请先补齐通过校验的 macOS ARM64 平台工具")
	}
	lock, locked, err := host.Lock(filepath.Join(r.NextHome(), "keys.lock"), 10*time.Second)
	if err != nil {
		return err
	}
	if !locked {
		return errs.New(errs.Busy, "当前根目录正在准备私有 adb 密钥")
	}
	defer lock.Unlock()
	path := filepath.Join(r.NextHome(), ".android", "adbkey")
	_, a := os.Lstat(path)
	_, b := os.Lstat(path + ".pub")
	if errors.Is(a, os.ErrNotExist) && errors.Is(b, os.ErrNotExist) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		port := r.ScriptAdbServerPort()
		c := &Client{Root: r}
		args := []string{"keygen", path}
		cmdArgs := append([]string{"-P", strconv.Itoa(port)}, args...)
		if !c.execAdb(ctx, true, nil, 10*time.Second, 10*time.Second, args, cmdArgs).OK() {
			return errs.New(errs.NotReady, "当前根目录的私有 adb 密钥生成失败")
		}
	}
	if !validKey(path, true) || !validKey(path+".pub", false) {
		return errs.New(errs.NotReady, "当前根目录的私有 adb 密钥不完整或权限不安全")
	}
	return nil
}

func matchesPlatformServer(r *root.Root, port int, env map[string]string) bool {
	return (port == r.AdbServerPort() || port == r.ScriptAdbServerPort()) && port != 5037 &&
		env["ANDROID_ADB_SERVER_PORT"] == strconv.Itoa(port) &&
		samePath(env["HOME"], r.NextHome()) && samePath(env["ANDROID_USER_HOME"], filepath.Join(r.NextHome(), ".android")) &&
		env["ADB_USB"] == "0" && env["ADB_MDNS"] == "0" && env["ADB_MDNS_AUTO_CONNECT"] == "0" &&
		env["ADB_VENDOR_KEYS"] == "" && env["ADB_SERVER_SOCKET"] == "" && env["ANDROID_ADB_SERVER_ADDRESS"] == ""
}

// Only check variables observed in the real QEMU child. The launcher, which
// retains the SDK, AVD and scan settings, is checked separately.
func matchesNextEnvironment(r *root.Root, env map[string]string, launcher bool) bool {
	if !samePath(env["HOME"], r.NextHome()) || !samePath(env["TMPDIR"], r.NextTemp()) ||
		env["ANDROID_ADB_SERVER_PORT"] != strconv.Itoa(r.AdbServerPort()) ||
		env["ANDROID_EMU_ENABLE_CRASH_REPORTING"] != "0" {
		return false
	}
	if !launcher {
		return true
	}
	return matchesPlatformServer(r, r.AdbServerPort(), env) &&
		samePath(env["ANDROID_AVD_HOME"], r.AvdHome()) && samePath(env["ANDROID_SDK_ROOT"], r.RuntimeSDK()) &&
		env["ADB_LOCAL_TRANSPORT_MAX_PORT"] == root.NoLocalScanEnv["ADB_LOCAL_TRANSPORT_MAX_PORT"]
}

// Keep the bearer value out of strings and non-secret runtime metadata.
func registrationMetadata(data []byte) ([]byte, bool) {
	seen := map[string]bool{}
	var fields []byte
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		raw, _, _ := bytes.Cut(line, []byte("="))
		key := strings.ToLower(string(bytes.TrimSpace(raw)))
		switch key {
		case "avd.dir", "avd.id", "avd.name", "port.serial", "port.adb", "grpc.port", "grpc.token", "emulator.build":
			if seen[key] {
				return nil, false
			}
			seen[key] = true
			if key != "grpc.token" && key != "emulator.build" {
				fields = append(fields, line...)
				fields = append(fields, '\n')
			}
		}
	}
	return fields, true
}

// Reject duplicate identity fields. Never log, retain or return the other
// fields of a discovery record (including credentials).
func macRegistration(data []byte, r *root.Root, i int) (RuntimeFile, bool) {
	metadata, valid := registrationMetadata(data)
	if !valid {
		return RuntimeFile{}, false
	}
	rt, ok := parseRuntimeFile(metadata)
	return rt, ok && matchesRegistration(rt, r, i)
}

func matchesRegistration(rt RuntimeFile, r *root.Root, i int) bool {
	port := r.Ports().Console(i)
	// N11 puts the user-editable display title in avd.name. avd.id is
	// the stable instance identity even when the user renames the guest.
	return rt.AvdID == root.AvdName(i) && samePath(rt.AvdDir, instanceDir(r, i)) &&
		rt.Console == port && rt.Adb == port+1 && rt.Grpc == port+2
}

// NextRegistrationClear also covers a lost lease. Never reuse an AVD with
// a registration still claiming its identity or its instance ports.
func NextRegistrationClear(r *root.Root, i int) bool {
	return noOtherRegistration(r, i, "")
}

func noOtherRegistration(r *root.Root, i int, except string) bool {
	dir := NextDiscoveryDir(r)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return except == ""
	}
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == except || !strings.HasPrefix(name, "pid_") || !strings.HasSuffix(name, ".ini") {
			continue
		}
		data, _, err := readIdentityFile(filepath.Join(dir, name), 1<<20)
		if err != nil {
			return false
		}
		metadata, valid := registrationMetadata(data)
		clear(data)
		if !valid {
			return false
		}
		rt, ok := parseRuntimeFile(metadata)
		other, planned := r.Ports().IndexOfConsole(rt.Console)
		if !ok || !planned || !root.ValidIndex(other) || other == i {
			return false
		}
		// An incomplete or conflicting record cannot prove that it names
		// another instance. Wait for the publisher to finish.
		if !matchesRegistration(rt, r, other) {
			return false
		}
	}
	return true
}

func macNextRuntime(r *root.Root, process host.Process, i int, platform root.Platform) (RuntimeFile, bool) {
	if r == nil || !root.ValidIndex(i) || process.PID == 0 || process.Created == 0 || platform.MirrorArch != "arm64" {
		return RuntimeFile{}, false
	}
	lease, err := r.ReadNextLease(i)
	if err != nil || !r.StockPreviewReady() || lease.QEMU.PID != 0 && lease.QEMU != (root.NextProcess{PID: process.PID, Created: process.Created}) {
		return RuntimeFile{}, false
	}
	q, ok := identityProcess(process.PID)
	if !ok || q.Created != process.Created || q.PPID == 0 {
		return RuntimeFile{}, false
	}
	dir := r.EngineEmulatorDir()
	exe, err := q.ImagePath()
	if err != nil || !samePath(exe, filepath.Join(dir, "bin", platform.QEMU)) {
		return RuntimeFile{}, false
	}
	p, ok := identityProcess(q.PPID)
	if !ok || p.Created == 0 || p.Created > q.Created || !runLockHeldBy(instanceDir(r, i), p) {
		return RuntimeFile{}, false
	}
	if lease.Launcher.PID != 0 && lease.Launcher != (root.NextProcess{PID: p.PID, Created: p.Created}) {
		return RuntimeFile{}, false
	}
	launcher, err := p.ImagePath()
	if err != nil || !samePath(launcher, filepath.Join(dir, platform.Emulator)) {
		return RuntimeFile{}, false
	}
	for _, candidate := range []host.Process{p, q} {
		env, ok := processEnvironment(candidate)
		if !ok || !matchesNextEnvironment(r, env, candidate.PID == p.PID) || candidate.PID == p.PID && env[root.LaunchIDEnv] != lease.LaunchID {
			return RuntimeFile{}, false
		}
	}
	path := runtimeFilePath(NextDiscoveryDir(r), q)
	data, before, err := readIdentityFile(path, 1<<20)
	defer clear(data)
	if err != nil || before.ModTime().Before(q.StartedAt()) {
		return RuntimeFile{}, false
	}
	rt, ok := macRegistration(data, r, i)
	if !ok || !noOtherRegistration(r, i, filepath.Base(path)) || !qemuListenerUnchanged(p, rt.Console) || !qemuListenerUnchanged(q, rt.Adb) || !qemuListenerUnchanged(q, rt.Grpc) {
		return RuntimeFile{}, false
	}
	after, err := os.Lstat(path)
	current, ok := identityProcess(q.PID)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) ||
		!ok || current.Created != q.Created || current.PPID != p.PID || !processUnchanged(p) || !runLockHeldBy(instanceDir(r, i), p) {
		return RuntimeFile{}, false
	}
	return rt, true
}
