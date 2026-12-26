package emu

import (
	"context"
	"fmt"
	"io"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/guesttune"
	emuwindow "modavd/internal/emu/window"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

const SaveUserOrientationArg = "__save-user-orientation"

// RunSaveUserOrientation handles the emulator's notification after a successful
// title-bar rotation. The same executable which launched it owns the protocol.
func RunSaveUserOrientation(args []string, stderr io.Writer) int {
	if len(args) != 3 || !filepath.IsAbs(args[0]) {
		return 2
	}
	i, err := strconv.Atoi(args[1])
	if err != nil || !root.ValidIndex(i) {
		return 2
	}
	r, err := root.New(args[0])
	if err == nil {
		m := New(r, nil)
		qemu, _ := host.FindProcess(uint32(os.Getppid()))
		err = m.saveUserOrientation(i, qemu, args[2])
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return errs.ExitCode(err)
	}
	return 0
}

// Keep the user's confirmed quarter-turn when boot setup and a click overlap.
// Both writers hold the instance config lock only for the orientation update.
func (m *Manager) saveUserOrientation(i int, qemu host.Process, orientation string) error {
	angle := os.Getenv("MODAVD_USER_ROTATION")
	if angle != "" && (len(angle) != 1 || angle[0] < '0' || angle[0] > '3') {
		return errs.New(errs.InvalidArgument, "标题栏旋转角度无效")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	marker, pending := m.readSetupMarker(i)
	_, recorded := m.readBootRecord(i)
	// Which caller the callback may have is the engine's decision: an unreadable or
	// unknown engine is refused before anything is written.
	kind, err := readInstanceEngine(m, i, "没有保存方向")
	if err != nil {
		return err
	}
	if kind == engine.Next {
		return m.saveNextUserOrientationLocked(ctx, i, qemu, orientation, angle, marker, pending)
	}
	if angle == "" && !pending && !recorded && !emuboot.IsQemu(qemu.Name) {
		// Older callers only asked to persist the setting.
		return avd.SaveUserOrientationLocked(m.Root, i, orientation)
	}
	current, running, err := startFindQemu(m, i)
	if err != nil {
		return err
	}
	if !running || qemu.Created == 0 || qemu.PID != current.PID || qemu.Created != current.Created {
		return errs.New(errs.NotReady, "发出旋转请求的模拟器已退出")
	}
	return m.finishUserOrientationLocked(ctx, i, current, orientation, angle, marker, pending)
}

// saveNextUserOrientationLocked is the new engine's rotation callback: the caller must be
// this instance's window program, verified by its record, and that record must belong to
// the running engine's boot. An unavailable parent never reaches the older-caller save.
func (m *Manager) saveNextUserOrientationLocked(ctx context.Context, i int, parent host.Process, orientation, angle string,
	marker setupMarker, pending bool) error {
	if parent.PID == 0 || !emuwindow.IsProgramName(parent.Name) {
		return errs.New(errs.NotReady, "发出旋转请求的进程不是这个实例的窗口程序")
	}
	current, running, err := startFindQemu(m, i)
	if err != nil {
		return err
	}
	if !running {
		return errs.New(errs.NotReady, "发出旋转请求的模拟器已退出")
	}
	p, rec, err := m.windowProgramCheck(i, &current)
	if err != nil {
		return err
	}
	if p.PID != parent.PID || p.Created != parent.Created {
		return errs.New(errs.NotReady, "旋转请求不是由当前实例窗口发出的").WithOutput(fmt.Sprintf("window pid %d, requester pid %d", p.PID, parent.PID))
	}
	if !emuwindow.NamesBoot(rec, current) {
		return errs.New(errs.NotReady, "窗口程序的记录不属于这次开机")
	}
	// A record that names only the launcher: the launcher's PID must still be that
	// process, not a later one that reused it.
	if rec.QemuPID == 0 && rec.EmulatorPID != 0 {
		launcher, ok := windowProgramFind(rec.EmulatorPID)
		if !ok || rec.EmulatorCreated == 0 || launcher.Created != rec.EmulatorCreated {
			return errs.New(errs.NotReady, "窗口记录与当前启动程序不符，未应用旋转请求").WithOutput(fmt.Sprintf("launcher pid %d: creation time mismatch", rec.EmulatorPID))
		}
	}
	return m.finishUserOrientationLocked(ctx, i, current, orientation, angle, marker, pending)
}

// finishUserOrientationLocked saves the direction of the verified engine process q and
// carries a click into the setup marker and the guest.
func (m *Manager) finishUserOrientationLocked(ctx context.Context, i int, q host.Process, orientation, angle string,
	marker setupMarker, pending bool) error {
	inst, err := avd.Get(m.Root, i)
	if err != nil {
		return err
	}
	rot := guesttune.BootUserRotation(inst, orientation)
	if angle != "" {
		actual := int(angle[0] - '0')
		if rot%2 != actual%2 {
			return errs.New(errs.InvalidArgument, "标题栏旋转角度无效")
		}
		rot = actual
	}
	if err := avd.SaveUserOrientationLocked(m.Root, i, orientation); err != nil {
		return err
	}
	pending = pending && marker.Matches(q)
	if angle == "" && !pending {
		return nil
	}
	if pending {
		marker.Orientation, marker.ClickedRotation = orientation, &rot
		if err := m.writeSetupMarkerLocked(i, marker); err != nil {
			return err
		}
	}
	// A click may have reached Android before boot setup, but its callback
	// acquired the config lock afterwards. Restore the exact turn in that case.
	_, err = m.guestTune().ApplyUserRotation(ctx, i, orientation, rot, 3*time.Second)
	return err
}
