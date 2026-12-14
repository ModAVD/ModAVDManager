package emu

// The new engine's after-boot setup (B5). Its first version does only what was
// verified on a real boot; every classic step is decided in the table of
// ENGINE-DESIGN §3.3b. The uncertain ones are left out on purpose.

import (
	"context"
	"fmt"

	"modavd/internal/avd"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// afterBootNext is afterBoot for the new engine: on the first boot it disables
// Bluetooth (its stack otherwise keeps a core busy) and records the instance as
// initialized. Later boots have nothing to do. It never runs the classic steps:
// no guest library patches, execution bridge, Play Store, KernelSU, disk work,
// launcher, input method or tuning.
func (m *Manager) afterBootNext(ctx context.Context, inst *avd.Instance, logPath string, prog *progressor) (afterBootResult, error) {
	var r afterBootResult
	i := inst.Index
	p, _, err := afterBootFindQemu(m, i)
	if err != nil {
		return r, err
	}
	if m.bootStopped(i, p) {
		return r, errBootStopped
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	// Every boot mounts the linker64 symbol-name alias again: the mount does not
	// survive a reboot, so this is not part of the first-boot setup below.
	// EnsureLinkerAlias logs a failure and the boot goes on without it. An
	// unconfirmed mount is not proof that the alias is in effect: the result
	// carries it to the start's own interception, which does not report the
	// instance as ready (start.go).
	linkerUnknown := m.EnsureLinkerAlias(ctx, inst) == linkerAliasUnknown
	r.LinkerAliasUnknown = linkerUnknown
	if linkerUnknown {
		m.Log.Warnf("ModAVD 实例 %d linker64 符号名补丁挂没挂上不确定，这次开机按未确认处理；再运行一次 start 会重新核对", i)
	}
	if m.initialized(i) {
		return r, nil
	}
	prog.needReady()
	prog.emit("first_boot", fmt.Sprintf("实例 %d：新引擎首次开机，关蓝牙", i), progressFirstBoot)
	m.Log.Infof("ModAVD 实例 %d 首次开机，正在初始化（新引擎）", i)
	var failures []string
	if linkerUnknown {
		// Not written as a finished setup: the next start checks the mount again.
		failures = append(failures, "linker64 符号名补丁挂没挂上不确定（再运行一次 start 核对）")
	}
	if res := m.shell(ctx, i, "svc bluetooth disable", 0); res.Code != 0 {
		failures = append(failures, "关闭蓝牙: "+res.Out)
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	// The user may have closed the window meanwhile: that is a normal shutdown, not a
	// failed initial setup to record.
	if m.bootWindowClosingFor(i, p) {
		return r, errBootClosing
	}
	if err := m.writeNextInitMeta(i, failures); err != nil {
		m.Log.Warnf("ModAVD 实例 %d 初始化结果没写进 mas-avd.json，下次开机重做: %v", i, err)
	}
	r.FirstBoot = true
	prog.readyStep(readyStepTune)
	if len(failures) > 0 {
		m.Log.Warnf("ModAVD 实例 %d 初始化有失败项，下次开机重试: %s", i, pyList(failures))
	} else {
		m.Log.Infof("ModAVD 实例 %d 初始化完成（新引擎，日志 %s）", i, logPath)
	}
	return r, nil
}

// writeNextInitMeta is the new engine's first-boot record: initialized (only when
// no step failed), its time and the failures. It writes nothing the classic setup
// records (launcher, renderer): the new engine has neither in this version.
func (m *Manager) writeNextInitMeta(i int, failures []string) error {
	return m.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		list := make([]*jsonord.Value, len(failures))
		for k, f := range failures {
			list[k] = jsonord.NewString(f)
		}
		meta.Set("initialized", jsonord.NewBool(len(failures) == 0))
		meta.Set("initializedAt", jsonord.NewString(root.NowISO()))
		meta.Set("initErrors", jsonord.NewArray(list...))
		return nil
	})
}
