package root

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"modavd/internal/errs"
	"modavd/internal/host"
)

// LaunchIDEnv ties the launcher's inherited environment to a pre-spawn
// reservation. The identifier is public, never a credential or proof by itself.
const LaunchIDEnv = "MODAVD_NEXT_LAUNCH_ID"

type NextProcess struct {
	PID     uint32
	Created uint64
}

type NextTarget struct {
	Instance                             int
	Console                              int
	AVD, Program, SDK                    string
	Runtime                              RuntimeConfig
	WorkspaceID, CoreID                  string
	AVDKey, SDKKey, ProgramKey, ToolsKey string
}

// NextLease describes one isolated Mac headless boot. Keep it outside the
// AVD so an interrupted creation cannot discard an active program reference.
type NextLease struct {
	NextTarget
	LaunchID, Phase string
	Launcher, QEMU  NextProcess
	BootID          string
}

// Bind both native program selection and filesystem identity. Replacing
// a directory at the same pathname must not transfer a live reservation.
func (r *Root) nextTarget(i int) (NextTarget, error) {
	if !ValidIndex(i) {
		return NextTarget{}, errs.New(errs.NotReady, "无法确认新引擎的启动阶段")
	}
	snapshot, err := r.SnapshotRuntime()
	if err != nil {
		return NextTarget{}, err
	}
	config, err := snapshot.RuntimeConfig()
	if err != nil {
		return NextTarget{}, err
	}
	target := NextTarget{
		Instance: i, Console: snapshot.Ports().Console(i), Runtime: config,
		AVD:     filepath.Join(snapshot.AvdHome(), AvdName(i)+".avd"),
		Program: snapshot.EngineEmulatorDir(), SDK: snapshot.RuntimeSDK(),
		WorkspaceID: snapshot.WorkspaceID(), CoreID: snapshot.CoreID(),
	}
	for _, dir := range []struct {
		path string
		key  *string
	}{
		{target.AVD, &target.AVDKey}, {target.SDK, &target.SDKKey},
		{target.Program, &target.ProgramKey}, {snapshot.CoreDir(), &target.ToolsKey},
	} {
		info, err := os.Lstat(dir.path)
		if err != nil || !info.IsDir() {
			return NextTarget{}, errs.New(errs.NotReady, "无法确认新引擎的启动阶段")
		}
		*dir.key = host.ManagerRootKey(dir.path)
	}
	return target, nil
}

func (r *Root) NewNextLease(i int) (NextLease, error) {
	target, err := r.nextTarget(i)
	if err != nil {
		return NextLease{}, err
	}
	return NextLease{NextTarget: target, LaunchID: rand.Text(), Phase: "intent"}, nil
}

func (r *Root) NextLeasePath(i int) string {
	return filepath.Join(filepath.Dir(r.NextHome()), AvdName(i)+".lease.json")
}

func (r *Root) ReadNextLease(i int) (NextLease, error) {
	var l NextLease
	path := r.NextLeasePath(i)
	bad := errs.Newf(errs.Busy, "实例 %d 的启动租约不完整或与当前工作区不符，已保留占用", i)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, os.ErrNotExist
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16384 || st.Mode().Perm()&0077 != 0 {
		return l, bad
	}
	f, err := os.Open(path)
	if err != nil {
		return l, bad
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(st, current) {
		return l, bad
	}
	b, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(b) > 16384 || json.Unmarshal(b, &l) != nil || l.LaunchID == "" {
		return NextLease{}, bad
	}
	target, err := r.nextTarget(i)
	if err != nil || l.NextTarget != target || !l.validPhase() {
		return NextLease{}, bad
	}
	return l, nil
}

func (l NextLease) validPhase() bool {
	launcher := l.Launcher.PID != 0 && l.Launcher.Created != 0
	qemu := l.QEMU.PID != 0 && l.QEMU.Created >= l.Launcher.Created && l.QEMU.PID != l.Launcher.PID
	switch l.Phase {
	case "intent":
		return l.Launcher == (NextProcess{}) && l.QEMU == (NextProcess{}) && l.BootID == ""
	case "launching":
		return launcher && l.QEMU == (NextProcess{}) && l.BootID == ""
	case "bound":
		return launcher && qemu && l.BootID == ""
	case "ready", "draining":
		return launcher && qemu && l.BootID != ""
	}
	return false
}

// The caller holds the per-instance lease lock. Commit the data and the
// directory entry before the next phase is allowed to start, including spawn.
func (r *Root) WriteNextLease(l NextLease) error {
	if target, err := r.nextTarget(l.Instance); err != nil || target != l.NextTarget || !l.validPhase() || l.LaunchID == "" {
		return errs.New(errs.NotReady, "无法确认新引擎的启动阶段")
	}
	path := r.NextLeasePath(l.Instance)
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".lease-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncLeaseDir(path)
}

func (r *Root) ReleaseNextLease(i int) error {
	path := r.NextLeasePath(i)
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncLeaseDir(path)
}

func syncLeaseDir(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
