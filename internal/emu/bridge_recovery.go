package emu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// Only system overlays and the marker belong here. Never roll back userdata or instance settings.
// The pending record is published before the script can change the guest and removed only after
// a successful cold boot. Restore copies from it, so even an interrupted second restore is safe.
const (
	bridgeBackupDir      = "modavd-bridge-backup"
	bridgePendingFile    = "modavd-bridge-recovery.json"
	bridgeCheckedFile    = "modavd-bridge-checked"
	bridgeRecoveryReason = "bridge_update_recovery"
)

type bridgeSnapshot struct {
	Retry            bool              `json:"retry,omitempty"`         // the install script has not yet reported a result
	RetryBoot        bool              `json:"retry_boot,omitempty"`    // install succeeded; allow one boot without reinstalling
	PreviousQemu     uint64            `json:"previous_qemu,omitempty"` // creation time before the install
	MissingTransport bool              `json:"missing_transport,omitempty"`
	Previous         string            `json:"previous"`
	Payload          string            `json:"payload"`
	Files            map[string]string `json:"files"`
}

func (m *Manager) bridgePayloadID() string {
	hashes, ok := payloadHashes(m.bridgePayloadDir())
	if !ok {
		return ""
	}
	return bridgeHashesID(hashes)
}

func bridgeHashesID(hashes map[string]string) string {
	h := sha256.New()
	for _, f := range bridgePayload {
		io.WriteString(h, hashes[f.target])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (m *Manager) bridgeRecoveryPending(i int) bool {
	_, err := os.Lstat(filepath.Join(avd.Dir(m.Root, i), bridgePendingFile))
	return !errors.Is(err, fs.ErrNotExist)
}

func readBridgeSnapshot(dir string) *bridgeSnapshot {
	pending := filepath.Join(dir, bridgePendingFile)
	if fi, err := os.Lstat(pending); err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return nil
	}
	data, err := os.ReadFile(pending)
	var snap bridgeSnapshot
	if err != nil || json.Unmarshal(data, &snap) != nil || !isSHA256Hex(snap.Payload) || !isSHA256Hex(snap.Previous) || snap.Retry && snap.RetryBoot {
		return nil
	}
	return &snap
}

func (s *bridgeSnapshot) save(dir string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeOverlayRecord(filepath.Join(dir, bridgePendingFile), string(data))
}

func bridgeUpdateRecovery(i int, logFile string) string {
	s := fmt.Sprintf("若实例仍在运行，请先正常关机。然后在管理器中打开实例 %d 的「更多操作」，选择「恢复更新前的执行桥」，或运行 modavd bridge %d restore。", i, i)
	return bridgeLogAdvice(s, logFile)
}

func bridgeLogAdvice(s, logFile string) string {
	if logFile != "" {
		s += "\n"
		s += "执行桥脚本的日志：" + logFile
	}
	return s
}

// Never infer a host failure from message text, a generic timeout or a failed
// verification. WHPX denial can surface as a timeout with a specific reason.
func retryBridgeBoot(err error) bool {
	switch errs.DetailsOf(err)[errs.Reason] {
	case "stopped", "canceled", "port_in_use", "port_other_root", "window_mismatch", errs.HypervisorAccessDenied:
		return true
	}
	switch errs.CodeOf(err) {
	case errs.Canceled:
		return !errors.Is(err, context.DeadlineExceeded)
	case errs.PortConflict, errs.InsufficientMemory:
		return true
	}
	return false
}

func (s *bridgeSnapshot) bootFailure(ctx context.Context, dir string, i int, err error, logFile string) error {
	if errs.CodeOf(err) == errs.Canceled && errors.Is(context.Cause(ctx), errBootStopped) {
		err = errs.WithDetail(err, errs.Reason, "stopped")
	}
	if retryBridgeBoot(err) {
		s.RetryBoot = true
		if saveErr := s.save(dir); saveErr == nil {
			return bridgeRetryError(i, err, logFile)
		}
	}
	return bridgeRecoveryError(i, err, logFile)
}

func bridgeRetryError(i int, err error, logFile string) *errs.Error {
	hint := fmt.Sprintf("执行桥文件已更新。请再次开机或运行 modavd start %d 核对新版本。若仍无法开机，正常关机后可运行 modavd bridge %d restore。", i, i)
	return withBridgeAdvice(err, bridgeLogAdvice(hint, logFile))
}

// Add the recovery path without hiding the boot failure (e.g. port conflict or WHPX).
func bridgeRecoveryError(i int, err error, logFile string) *errs.Error {
	return withBridgeAdvice(err, bridgeUpdateRecovery(i, logFile))
}

func withBridgeAdvice(err error, hint string) *errs.Error {
	e := errs.WithDetail(err, errs.BridgeRecovery, "true")
	if errs.DetailsOf(err)[errs.Reason] == "" {
		e.Details[errs.Reason] = bridgeRecoveryReason
	}
	return e.WithAdvice(strings.TrimSpace(e.Advice + "\n" + hint))
}

func (m *Manager) bridgePendingError(i int) error {
	if !m.bridgeRecoveryPending(i) {
		return nil
	}
	err := errs.Newf(errs.NotReady, "实例 %d 的执行桥更新后尚未确认开机成功", i)
	if s := readBridgeSnapshot(avd.Dir(m.Root, i)); s != nil && s.RetryBoot {
		return bridgeRetryError(i, err, "")
	}
	return bridgeRecoveryError(i, err, "")
}

func (m *Manager) overlayPendingError(i int) error {
	if err := m.installerXPendingError(i); err != nil {
		return err
	}
	return m.bridgePendingError(i)
}

func bridgeFileHash(ctx context.Context, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fs.ErrInvalid
	}
	f, err := host.OpenStableRead(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, cancelReader{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func removeBackupFiles(dir string) {
	// On Windows a just-closed file can still prevent directory removal.
	// Retry only after a failed cleanup. Never recurse or remove unknown
	// files. A persistent failure is retried on the next normal boot.
	for _, delay := range [...]time.Duration{0, 10 * time.Millisecond, 30 * time.Millisecond, 80 * time.Millisecond} {
		if delay > 0 {
			time.Sleep(delay)
		}
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
			return
		}
		if err != nil {
			continue
		}
		os.Remove(filepath.Join(dir, "restore.tmp"))
		os.Remove(filepath.Join(dir, "parked-marker"))
		for _, name := range systemOverlayFiles {
			os.Remove(filepath.Join(dir, name))
		}
		os.Remove(dir)
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
}

// The start lock excludes launches. Keep the bridge lock from the offline copy through the
// update decision, so Play, GLES and the installer cannot change the system in between.
func (b *bridgeBoot) prepareBackup(ctx context.Context) *bridgeSnapshot {
	m, i := b.m, b.i
	dir := avd.Dir(m.Root, i)
	payload := m.bridgePayloadID()
	if payload == "" {
		return nil
	}
	checked, _ := os.ReadFile(filepath.Join(dir, bridgeCheckedFile))
	if string(checked) == payload || string(checked) == "hold "+payload {
		return nil
	}
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return nil
	}
	b.backupLock = lock
	if m.bridgeRecoveryPending(i) || m.installerXPending(i) {
		return nil
	}
	snap, err := backupBridgeFiles(ctx, dir, payload)
	if err != nil {
		removeBackupFiles(filepath.Join(dir, bridgeBackupDir))
		m.Log.Warnf("实例 %d 无法备份执行桥，暂缓自动更新：%v", i, err)
		return nil
	}
	return snap
}

func backupBridgeFiles(ctx context.Context, dir, payload string) (*bridgeSnapshot, error) {
	backup := filepath.Join(dir, bridgeBackupDir)
	removeBackupFiles(backup)
	if err := os.Mkdir(backup, 0700); err != nil {
		return nil, err
	}
	config, err := avd.ReadIni(filepath.Join(dir, "config.ini"))
	if err != nil {
		return nil, err
	}
	_, configured := config.Get("hw.gltransport")
	snap := &bridgeSnapshot{Payload: payload, Files: map[string]string{}, MissingTransport: !configured}
	// Leave room for the next cold boot and the largest temporary restore copy.
	var total, largest uint64
	for _, name := range systemOverlayFiles {
		src := filepath.Join(dir, name)
		fi, err := os.Lstat(src)
		if name == "vendor.img.qcow2" && errors.Is(err, fs.ErrNotExist) {
			snap.Files[name] = "absent"
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || fi.Size() == 0 && name != bridgeMarkerName {
			return nil, fs.ErrInvalid
		}
		total += uint64(fi.Size())
		largest = max(largest, uint64(fi.Size()))
		source, err := host.OpenStableRead(src)
		if err != nil {
			return nil, err
		}
		defer source.Close()
	}
	free, err := hostDiskFree(dir)
	if err != nil {
		return nil, err
	}
	if free < total+max(minFreeDiskGBToBoot<<30, largest)+compactSpaceSlack {
		return nil, errs.New(errs.PrecheckFailed, "磁盘空间不足以备份和恢复执行桥")
	}
	buf := make([]byte, 1024*1024)
	for _, name := range systemOverlayFiles {
		if snap.Files[name] == "absent" {
			continue
		}
		src, dst := filepath.Join(dir, name), filepath.Join(backup, name)
		if err := copyFileSync(ctx, src, dst, buf, func(int64) {}); err != nil {
			return nil, err
		}
		hash, err := bridgeFileHash(ctx, dst)
		if err != nil {
			return nil, err
		}
		snap.Files[name] = hash
	}
	return snap, nil
}

// Take over the preparation lock, or get one for an ordinary boot with no copy.
func (m *Manager) takeBridgeLock(i int, b *bridgeBoot) (*host.FileLock, bool, error) {
	if b != nil && b.backupLock != nil {
		l := b.backupLock
		b.backupLock = nil
		return l, true, nil
	}
	return host.TryLock(m.lockPath(i, "bridge"))
}

func (m *Manager) discardUnusedBridgeBackup(i int) {
	if !m.bridgeRecoveryPending(i) {
		removeBackupFiles(filepath.Join(avd.Dir(m.Root, i), bridgeBackupDir))
	}
}

func (m *Manager) finishBridgeUpdate(i int, checked string) error {
	dir := avd.Dir(m.Root, i)
	if err := writeOverlayRecord(filepath.Join(dir, bridgeCheckedFile), checked); err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, bridgePendingFile))
}

// The boot's own watcher has stopped by the time we verify the new files.
// Keep watching through both adb reads. Only a matching stop or close is
// proof of an intentional shutdown; a process exit alone is not.
func (m *Manager) probeUpdatedBridge(ctx context.Context, i int, q host.Process) (string, error) {
	defer retainBootCloseEvent(q)()
	probe, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	m.watchBootProcess(probe, i, q, cancel, false)
	id := bridgeGuestIDHook(m, probe, i, true)
	switch {
	case context.Cause(probe) == errBootStopped || m.bootStopped(i, q):
		return "", errBootStopped
	case context.Cause(probe) == errBootClosing || bootWindowClosing(q):
		return "", errBootClosing
	}
	return id, ctxErr(ctx)
}

// The bridge and task locks stay held across this boot. Never run install again
// here. A cancellation before shutdown may leave the old process alive with
// new files on disk but the old libraries in memory.
func (m *Manager) confirmBridgeBoot(ctx context.Context, i int, opt StartOptions, snap *bridgeSnapshot) (*StartResult, error) {
	dir := avd.Dir(m.Root, i)
	if !regularFile(bridgeMarker(m.Root, i)) || !regularFile(filepath.Join(dir, "system.img.qcow2")) {
		return nil, bridgeRecoveryError(i, errs.New(errs.NotReady, "执行桥开机标记或系统覆盖层缺失，请从实例备份恢复"), "")
	}
	retry := opt.bridgeBoot != nil
	if snap.Retry || snap.RetryBoot {
		snap.Retry, snap.RetryBoot = false, false
		if err := snap.save(dir); err != nil {
			return nil, bridgeRecoveryError(i, err, "")
		}
	}
	res, err := bridgeStart(m, ctx, i, StartOptions{Window: opt.Window, Headless: opt.Headless, Timeout: opt.Timeout,
		Progress: opt.Progress, bridgeBoot: opt.bridgeBoot, NoBridge: true, bridgeLocked: true, bridgeRecovery: true,
		prefetchPackage: opt.prefetchPackage})
	if err != nil {
		if retry {
			return nil, snap.bootFailure(ctx, dir, i, err, "")
		}
		return nil, bridgeRecoveryError(i, err, "")
	}
	if !res.Launched && (!retry || snap.PreviousQemu == 0 || res.qemu.Created <= snap.PreviousQemu) {
		err := errs.Newf(errs.Busy, "请先正常关闭实例 %d，再开机核对更新后的执行桥", i)
		if retry {
			snap.RetryBoot = true
			if e := snap.save(dir); e != nil {
				return nil, bridgeRecoveryError(i, e, "")
			}
			return nil, bridgeRetryError(i, err, "")
		}
		return nil, err
	}
	id, err := m.probeUpdatedBridge(ctx, i, res.qemu)
	if err != nil {
		if retry {
			return nil, snap.bootFailure(ctx, dir, i, err, "")
		}
		return nil, bridgeRecoveryError(i, err, "")
	}
	// Only an explicit keep-current may also accept the complete previous payload.
	if id != snap.Payload && (retry || id != snap.Previous) {
		return nil, bridgeRecoveryError(i, errs.Newf(errs.NotReady, "实例 %d 冷启动后未能确认执行桥文件与更新一致", i), "")
	}
	if err := m.finishBridgeUpdate(i, id); err != nil {
		return nil, bridgeRecoveryError(i, err, "")
	}
	m.discardUnusedBridgeBackup(i)
	res.Instance.BridgeRecovery, res.Instance.BridgeRetry, res.Instance.Busy = false, false, ""
	return res, nil
}

// RestoreBridge is an explicit manager action on a stopped instance. Never stop a running
// instance on the user's behalf, including one left running by a timed-out cold boot.
func (m *Manager) RestoreBridge(ctx context.Context, i int) (*StartResult, error) {
	if err := requireWindows(); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if in.Engine == engine.Next {
		_, sr, err := m.nextBridgeCommand(ctx, i, "restore")
		return sr, err
	}
	return m.recoverBridge(ctx, i, false)
}

func (m *Manager) recoverBridge(ctx context.Context, i int, keep bool) (*StartResult, error) {
	if err := requireWindows(); err != nil {
		return nil, err
	}
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	for _, kind := range []string{bridgeTaskLock, bridgeBootLock} {
		l, ok, err := m.tryOperationLock(i, kind)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 有操作正在进行，请等结束后重试", i), map[string]string{errs.Reason: "locked", errs.Lock: kind})
		}
		defer l.Unlock()
	}
	inst, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	if err := m.installerXPendingError(i); err != nil {
		return nil, err
	}
	if !m.bridgeWanted(i, inst.Config) || !m.bridgeRecoveryPending(i) {
		return nil, errs.Newf(errs.NotReady, "实例 %d 没有待恢复的执行桥更新", i)
	}
	if err := m.notCreated(i, "不能恢复执行桥"); err != nil {
		return nil, err
	}
	dir := avd.Dir(m.Root, i)
	if keep {
		if _, running, err := bridgeFindQemu(m, i); err != nil {
			return nil, err
		} else if running {
			return nil, errs.Newf(errs.Busy, "请先正常关闭实例 %d，再开机核对更新后的执行桥", i)
		}
		snap := readBridgeSnapshot(dir)
		if snap == nil {
			return nil, errs.New(errs.NotReady, "执行桥恢复记录损坏，请从实例备份恢复")
		}
		return m.confirmBridgeBoot(ctx, i, StartOptions{Window: true}, snap)
	}
	snap, err := m.restoreBridgeFiles(ctx, i, dir, false)
	if err != nil {
		return nil, err
	}
	res, err := bridgeStart(m, ctx, i, StartOptions{Window: true, NoBridge: true, bridgeLocked: true, bridgeRecovery: true})
	if err != nil {
		return nil, bridgeRecoveryError(i, err, "")
	}
	if res == nil || !res.Launched || bridgeGuestIDHook(m, ctx, i, false) != snap.Previous {
		return nil, bridgeRecoveryError(i, errs.Newf(errs.NotReady, "实例 %d 未能确认恢复后的执行桥已加载", i), "")
	}
	if err := m.finishBridgeUpdate(i, "hold "+snap.Payload); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "未能保存执行桥恢复结果").WithAdvice(bridgeUpdateRecovery(i, ""))
	}
	removeBackupFiles(filepath.Join(dir, bridgeBackupDir))
	res.Instance.BridgeRecovery = false
	res.Instance.Busy = ""
	return res, nil
}

// install may append this line and record ownership on the writable marker.
// Restore only that exact addition. Keep any other edits made since the backup.
func (m *Manager) restoreBridgeTransport(i int, dir string) error {
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	path := filepath.Join(dir, "config.ini")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	for k, line := range lines {
		if strings.TrimRight(line, "\r\n") == "hw.gltransport=asg" {
			lines[k] = ""
			return writeOverlayRecord(path, strings.Join(lines, ""))
		}
	}
	return nil
}

// A failed script may leave mixed files, so restore offline before retrying it.
// A completed script followed by a host failure only needs a verification boot.
func (b *bridgeBoot) resumeUpdate(ctx context.Context) (*bridgeSnapshot, error) {
	m, i := b.m, b.i
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return nil, err
	}
	b.backupLock = lock
	if err := m.installerXPendingError(i); err != nil {
		return nil, err
	}
	dir := avd.Dir(m.Root, i)
	if snap := readBridgeSnapshot(dir); snap != nil && !snap.Retry {
		if snap.RetryBoot {
			return snap, nil
		}
		// A slow boot can finish after a timeout. Do not try launching on
		// speculation: first prove a newer process is up with the exact target.
		if snap.PreviousQemu != 0 {
			q, running, err := bridgeFindQemu(m, i)
			if err != nil {
				return nil, err
			}
			if running && q.Created > snap.PreviousQemu {
				if up, _, _ := m.guestBoot(ctx, i, true); up && bridgeGuestIDHook(m, ctx, i, true) == snap.Payload {
					if m.bootStopped(i, q) || bootWindowClosing(q) {
						return nil, bridgeRecoveryError(i, errBootStopped, "")
					}
					b.confirmQemu = &q
					snap.RetryBoot = true
					return snap, nil
				}
			}
		}
		return nil, m.bridgePendingError(i)
	}
	return m.restoreBridgeFiles(ctx, i, dir, true)
}

func (m *Manager) restoreBridgeFiles(ctx context.Context, i int, dir string, automatic bool) (*bridgeSnapshot, error) {
	for _, kind := range []string{"start", "stop", "create", "guest"} {
		l, ok, err := m.tryOperationLock(i, kind)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 有操作正在进行，请等结束后重试", i), map[string]string{errs.Reason: "locked", errs.Lock: kind})
		}
		defer l.Unlock()
	}
	if _, running, err := bridgeFindQemu(m, i); err != nil {
		return nil, err
	} else if running {
		return nil, errs.Newf(errs.Busy, "请先正常关闭实例 %d，再恢复执行桥", i)
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	backup := filepath.Join(dir, bridgeBackupDir)
	invalid := errs.New(errs.NotReady, "执行桥备份缺失或校验失败，未能恢复").
		WithAdvice(fmt.Sprintf("请先备份实例。若要保留当前系统覆盖层，关机后运行 modavd bridge %d keep-current。会带窗口开机，核对执行桥成功后才清除恢复记录和临时备份。", i))
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, invalid
	}
	snap := readBridgeSnapshot(dir)
	if snap == nil {
		return nil, invalid
	}
	if automatic && !snap.Retry {
		return nil, m.bridgePendingError(i)
	}
	// A process scan can miss a direct emulator launch. Pin the active data
	// disk against writers before touching the marker, config or system files.
	disk, err := host.OpenStableRead(filepath.Join(dir, "userdata-qemu.img.qcow2"))
	if err == nil {
		defer disk.Close()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, errs.Wrap(errs.Busy, err, fmt.Sprintf("请先正常关闭实例 %d，再恢复执行桥", i))
	}
	if fi, err := os.Lstat(backup); err != nil || !fi.IsDir() {
		return nil, invalid
	}
	// Preflight every file before touching any active overlay. Only use fixed names.
	for _, name := range systemOverlayFiles {
		if name == "vendor.img.qcow2" && snap.Files[name] == "absent" {
			if fi, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) && (err != nil || !fi.Mode().IsRegular()) {
				return nil, invalid
			}
			continue
		}
		hash, err := bridgeFileHash(ctx, filepath.Join(backup, name))
		if err != nil || hash != snap.Files[name] {
			return nil, invalid
		}
	}
	// Direct emulator launches do not take Manager locks. A missing marker keeps
	// them off writable overlays until all files are restored, even after a crash.
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if snap.Retry || snap.RetryBoot || snap.PreviousQemu != 0 {
		snap.Retry, snap.RetryBoot, snap.PreviousQemu = false, false, 0
		if err := snap.save(dir); err != nil {
			return nil, err
		}
	}
	if err := host.MoveFileReplaceThrough(bridgeMarker(m.Root, i), filepath.Join(backup, "parked-marker")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if snap.MissingTransport {
		if err := m.restoreBridgeTransport(i, dir); err != nil {
			return nil, err
		}
	}
	buf := make([]byte, 1024*1024)
	tmp := filepath.Join(backup, "restore.tmp")
	defer os.Remove(tmp)
	for _, name := range []string{"system.img.qcow2", "vendor.img.qcow2", bridgeMarkerName} {
		if name == "vendor.img.qcow2" && snap.Files[name] == "absent" {
			// A writable boot can create a vendor overlay that did not exist on
			// this old instance. Park it even on a retry after a failed restore boot.
			if err := host.MoveFileReplaceThrough(filepath.Join(dir, name), filepath.Join(backup, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			continue
		}
		os.Remove(tmp)
		if err := copyFileSync(ctx, filepath.Join(backup, name), tmp, buf, func(int64) {}); err != nil {
			return nil, err
		}
		if hash, err := bridgeFileHash(ctx, tmp); err != nil || hash != snap.Files[name] {
			return nil, invalid
		}
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		if err := host.MoveFileReplaceThrough(tmp, filepath.Join(dir, name)); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法还原执行桥的系统覆盖层").WithAdvice(bridgeUpdateRecovery(i, ""))
		}
	}
	return snap, nil
}
