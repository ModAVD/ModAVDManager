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

	"modavd/internal/avd"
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
	Previous string            `json:"previous"`
	Payload  string            `json:"payload"`
	Files    map[string]string `json:"files"`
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

func bridgeUpdateRecovery(i int, logFile string) string {
	s := fmt.Sprintf("若实例仍在运行，请先正常关机。然后在管理器中打开实例 %d 的「更多操作」，选择「恢复更新前的执行桥」。", i)
	if logFile != "" {
		s += "执行桥脚本的日志：" + logFile
	}
	return s
}

func (m *Manager) bridgePendingError(i int) error {
	if !m.bridgeRecoveryPending(i) {
		return nil
	}
	return errs.WithDetail(errs.Newf(errs.NotReady, "实例 %d 的执行桥更新后尚未确认开机成功", i).WithAdvice(bridgeUpdateRecovery(i, "")), errs.Reason, bridgeRecoveryReason)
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
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return
	}
	os.Remove(filepath.Join(dir, "restore.tmp"))
	for _, name := range systemOverlayFiles {
		os.Remove(filepath.Join(dir, name))
	}
	os.Remove(dir)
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
	snap := &bridgeSnapshot{Payload: payload, Files: map[string]string{}}
	buf := make([]byte, 1024*1024)
	for _, name := range systemOverlayFiles {
		src, dst := filepath.Join(dir, name), filepath.Join(backup, name)
		fi, err := os.Lstat(src)
		if name == "vendor.img.qcow2" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || fi.Size() == 0 && name != bridgeMarkerName {
			return nil, fs.ErrInvalid
		}
		free, err := host.DiskFree(dir)
		if err != nil {
			return nil, err
		}
		if free < uint64(fi.Size())*2+compactSpaceSlack {
			return nil, errs.New(errs.PrecheckFailed, "磁盘空间不足以备份和恢复执行桥")
		}
		source, err := host.OpenStableRead(src)
		if err != nil {
			return nil, err
		}
		defer source.Close()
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

// RestoreBridge is an explicit manager action on a stopped instance. Never stop a running
// instance on the user's behalf, including one left running by a timed-out cold boot.
func (m *Manager) RestoreBridge(ctx context.Context, i int) (*StartResult, error) {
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
	snap, err := m.restoreBridgeFiles(ctx, i, dir)
	if err != nil {
		return nil, err
	}
	res, err := bridgeStart(m, ctx, i, StartOptions{Window: true, NoBridge: true, bridgeLocked: true, bridgeRecovery: true})
	if err != nil {
		return nil, errs.WithDetail(err, errs.Reason, bridgeRecoveryReason).WithAdvice(bridgeUpdateRecovery(i, ""))
	}
	if res == nil || !res.Launched || bridgeGuestIDHook(m, ctx, i) != snap.Previous {
		return nil, errs.Newf(errs.NotReady, "实例 %d 未能确认恢复后的执行桥已加载", i).WithAdvice(bridgeUpdateRecovery(i, ""))
	}
	if err := m.finishBridgeUpdate(i, "hold "+snap.Payload); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "未能保存执行桥恢复结果").WithAdvice(bridgeUpdateRecovery(i, ""))
	}
	removeBackupFiles(filepath.Join(dir, bridgeBackupDir))
	res.Instance.BridgeRecovery = false
	res.Instance.Busy = ""
	return res, nil
}

func (m *Manager) restoreBridgeFiles(ctx context.Context, i int, dir string) (*bridgeSnapshot, error) {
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
	invalid := errs.New(errs.NotReady, "执行桥备份缺失或校验失败，未能恢复")
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, invalid
	}
	pending := filepath.Join(dir, bridgePendingFile)
	if fi, err := os.Lstat(pending); err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return nil, invalid
	}
	data, err := os.ReadFile(pending)
	var snap bridgeSnapshot
	if err != nil || json.Unmarshal(data, &snap) != nil || !isSHA256Hex(snap.Payload) || !isSHA256Hex(snap.Previous) {
		return nil, invalid
	}
	if fi, err := os.Lstat(backup); err != nil || !fi.IsDir() {
		return nil, invalid
	}
	// Preflight every file before touching any active overlay. Only use fixed names.
	for _, name := range systemOverlayFiles {
		if name == "vendor.img.qcow2" && snap.Files[name] == "" {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
				return nil, invalid
			}
			continue
		}
		hash, err := bridgeFileHash(ctx, filepath.Join(backup, name))
		if err != nil || hash != snap.Files[name] {
			return nil, invalid
		}
	}
	buf := make([]byte, 1024*1024)
	defer os.Remove(filepath.Join(backup, "restore.tmp"))
	for _, name := range systemOverlayFiles {
		if snap.Files[name] == "" {
			continue
		}
		tmp := filepath.Join(backup, "restore.tmp")
		os.Remove(tmp)
		if err := copyFileSync(ctx, filepath.Join(backup, name), tmp, buf, func(int64) {}); err != nil {
			return nil, err
		}
		if hash, err := bridgeFileHash(ctx, tmp); err != nil || hash != snap.Files[name] {
			return nil, invalid
		}
		if err := host.MoveFileReplaceThrough(tmp, filepath.Join(dir, name)); err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法还原执行桥的系统覆盖层").WithAdvice(bridgeUpdateRecovery(i, ""))
		}
	}
	return &snap, nil
}
