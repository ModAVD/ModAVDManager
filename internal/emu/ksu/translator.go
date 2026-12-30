package ksu

// The ARM64 translator of a Windows Next Google Play instance: Digitalis by
// default, Google's own whenever Digitalis cannot be used.
//
// The host decides before each launch (PlanTranslator) and asks for Digitalis
// with a kernel argument naming the component. The guest module does nothing
// without it, so going back needs no change in the guest. After the boot,
// SetupTranslator checks what zygote really runs, stages the module when it is
// not there yet and records why a boot fell back.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

const (
	translatorGoogle    = "google"
	translatorDigitalis = "digitalis"
	translatorBridge    = "execution_bridge"
	translatorUnknown   = "unknown"
)

// Reasons in TranslatorStatus.Reason and in the failure record.
const (
	whyMissing     = "component_missing" // this package has no Digitalis at all
	whyInvalid     = "component_invalid"
	whyKernelSUOff = "kernelsu_off"
	whySetting     = "setting_invalid"
	whyBridge      = "execution_bridge"
	whyPending     = "next_boot" // staged, takes effect on the next cold boot
	whyInstall     = "install_failed"
	whyInterrupted = "boot_unfinished"
	whyMount       = "mount_failed"
	whyImage       = "image_unsupported"
	whyVerify      = "verify_failed"
	whyConflict    = "conflict"
	whyDisabled    = "module_disabled"
	whyUnconfirmed = "unconfirmed"
)

func translatorReasonText(reason string) string {
	switch reason {
	case whyMissing:
		return "整包没有带 Digitalis 组件"
	case whyInvalid:
		return "Digitalis 组件缺文件或校验不对"
	case whyKernelSUOff:
		return "KernelSU 已关闭"
	case whySetting:
		return "无法读取实例的转译设置"
	case whyBridge:
		return "实例装了执行桥"
	case whyPending:
		return "下次冷启动换成 Digitalis"
	case whyInstall:
		return "Digitalis 模块没装上"
	case whyInterrupted:
		return "上次用 Digitalis 没有开完机"
	case whyMount:
		return "Digitalis 转译组件未能加载"
	case whyImage:
		return "Digitalis 不支持当前系统镜像"
	case whyVerify:
		return "开机后没核对到 Digitalis"
	case whyConflict:
		return "Digitalis 和其它模块冲突"
	case whyDisabled:
		return "Digitalis 模块被停用"
	case whyUnconfirmed:
		return "没能核对转译层"
	}
	return "原因未知"
}

// TranslatorStatus is what the last cold boot ran ARM64 code with.
type TranslatorStatus struct {
	Actual   string `json:"actual"` // google, digitalis, execution_bridge or unknown
	Version  string `json:"version,omitempty"`
	Fallback bool   `json:"fallback"`         // Digitalis was wanted and Google ran
	Reason   string `json:"reason,omitempty"` // why it is not (or not yet) Digitalis
	Detail   string `json:"detail,omitempty"` // the guest hook's own words for the step that failed
}

// Text is the status in one line for people.
func (s TranslatorStatus) Text() string {
	name := map[string]string{translatorGoogle: "Google", translatorDigitalis: "Digitalis", translatorBridge: "执行桥"}[s.Actual]
	if name == "" {
		name = "未知"
	}
	if s.Version != "" {
		name += " " + s.Version
	}
	switch {
	case s.Reason == "" || s.Actual == translatorBridge:
		return name
	case s.Fallback:
		return fmt.Sprintf("%s（已退回：%s）", name, s.why())
	}
	return fmt.Sprintf("%s（%s）", name, s.why())
}

func (s TranslatorStatus) why() string {
	text := translatorReasonText(s.Reason)
	if s.Reason == whyPending && s.Actual == translatorDigitalis {
		text = "下次冷启动换成新版 Digitalis"
	}
	if s.Detail != "" {
		text += " [" + s.Detail + "]"
	}
	return text
}

// translatorFailure keeps one component from being tried again on every boot.
// Another component, or setting the translator again, ends it.
type translatorFailure struct {
	Component string `json:"component"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail,omitempty"`
	At        string `json:"at,omitempty"`
}

// verifiedDigitalis is the last component whose library and runner the
// manager verified in zygote. It survives an interrupted start and is never
// a substitute for the status of the current boot.
type verifiedDigitalis struct {
	Digest  string `json:"digest"`
	Version string `json:"version"`
	Library string `json:"library"`
	Runner  string `json:"runner"`
}

// ModAVD 0.57.0–0.58.1 recorded just the version. These are the corresponding
// SHA256SUMS digests and entries from the two shipped Windows components.
func legacyDigitalis(version string) *verifiedDigitalis {
	const runner = "f9d47b73c516b6d671132a8c6f37c8c2c83b012aedb9ea149295ea6baa4b1ac2"
	switch version {
	case "1.0.2":
		return &verifiedDigitalis{Version: version, Runner: runner,
			Digest:  "e2cea45087198144b8b0d3bdd60a2c29dbb7dc4f7729ac72a2c35320daa72fc4",
			Library: "fe54536b5401654f4abb2ad779c67774794be45d8b222b6a461d9920a543c001"}
	case "1.1.0":
		return &verifiedDigitalis{Version: version, Runner: runner,
			Digest:  "454f27b7eb42aac7f044e9f9f42a80c00867497ec7a5d0fc8d6f191626427523",
			Library: "8e057e2f7babe22cc95b258b5b72075b796334406117e323d7a4946af648207c"}
	}
	return nil
}

// translatorState is kept beside the data disk: a clone carries the guest
// module and this record together.
type translatorState struct {
	TranslatorStatus
	Verified *verifiedDigitalis `json:"verified,omitempty"`
	Failed   *translatorFailure `json:"failed,omitempty"`
	// CutShort counts the boots with one component that never finished, since the last one that checked out.
	CutShort *translatorCutShort `json:"cut_short,omitempty"`
	// Module and Stages count the cold boots that staged the same module without it ever becoming active.
	Module string `json:"module,omitempty"`
	Stages int    `json:"stages,omitempty"`
}

type translatorCutShort struct {
	Component string `json:"component"`
	Boots     int    `json:"boots"`
}

const (
	translatorStateName = "modavd-translator.json"
	translatorMaxStages = 3
	// The guest's marker of an unfinished boot looks the same whether Digitalis hung it, the user stopped the
	// instance or the power went. So one is no failure yet; this many in a row are.
	translatorMaxCutShort = 3
)

var errTranslatorStages = errors.New("the Digitalis module was staged repeatedly without becoming active")

// SupportsTranslatorSetting gates the shared preference. Windows alone
// uses TranslatorPlan and persists the outcome of a cold boot.
func SupportsTranslatorSetting(in *avd.Instance) bool {
	return WindowsTranslator(in) || in.Engine.Runtime().Process == engine.LinuxNextProcess && in.NextPlay()
}

func WindowsTranslator(in *avd.Instance) bool {
	rt := in.Engine.Runtime()
	return rt.Process == engine.WindowsNextProcess && rt.Setup == engine.SetupModules && in.NextPlay()
}

func readTranslatorState(dir string) translatorState {
	none := translatorState{TranslatorStatus: TranslatorStatus{Actual: translatorUnknown}}
	f, err := os.Open(filepath.Join(dir, translatorStateName))
	if err != nil {
		return none
	}
	defer f.Close()
	var s translatorState
	data, err := io.ReadAll(io.LimitReader(f, 8<<10))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return none
	}
	switch s.Actual {
	case translatorGoogle, translatorDigitalis, translatorBridge:
	default:
		s.Actual = translatorUnknown
	}
	if v := s.Verified; v != nil {
		if !contract.IsSHA256Hex(v.Digest) || !contract.IsSHA256Hex(v.Library) ||
			!contract.IsSHA256Hex(v.Runner) || translatorWord(v.Version) == "" {
			s.Verified = nil
		}
	} else if s.Actual == translatorDigitalis && s.Reason == "" && !s.Fallback {
		s.Verified = legacyDigitalis(s.Version)
	}
	// Up to manager 1.11.0 a single unfinished boot, a canceled one included, ruled the component out for good.
	if s.Failed != nil && s.Failed.Reason == whyInterrupted && s.CutShort == nil {
		s.CutShort, s.Failed = &translatorCutShort{Component: s.Failed.Component, Boots: 1}, nil
	}
	// These go into problem reports: nothing but our own short words.
	s.Version, s.Reason, s.Detail = translatorWord(s.Version), translatorWord(s.Reason), translatorWord(s.Detail)
	return s
}

func translatorWord(s string) string {
	if len(s) > 80 || strings.ContainsFunc(s, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(" ._-/", c))
	}) {
		return ""
	}
	return s
}

// LastTranslatorStatus is the status recorded in instance directory dir.
func LastTranslatorStatus(dir string) *TranslatorStatus {
	s := readTranslatorState(dir).TranslatorStatus
	return &s
}

func (m Service) editTranslatorState(in *avd.Instance, edit func(*translatorState)) error {
	s := readTranslatorState(in.Dir)
	edit(&s)
	data, err := json.Marshal(s)
	if err == nil {
		err = contract.WriteFileReplace(filepath.Join(in.Dir, translatorStateName), append(data, '\n'), fmt.Sprint(os.Getpid()))
	}
	if err != nil {
		m.Log.Warnf("实例 %d 的转译层记录写不进去：%v", in.Index, err)
	}
	return err
}

func (m Service) saveTranslatorStatus(in *avd.Instance, status TranslatorStatus) {
	_ = m.editTranslatorState(in, func(s *translatorState) { s.TranslatorStatus = status })
}

// TranslatorSetting is the choice written in modavd.toml.
func TranslatorSetting(s instsettings.Settings) string {
	if s.Source(instsettings.KeyNextTranslator) == instsettings.Auto {
		return instsettings.AutoValue
	}
	return s.NextTranslator
}

// SetNextTranslator requires the start lock. It edits modavd.toml in place. Choosing again, auto included,
// also gives a component that failed on this instance another try.
func (m Service) SetNextTranslator(in *avd.Instance, value string) error {
	path := instsettings.Path(in.Dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = instsettings.Template(in.Engine)
	} else if err != nil {
		return err
	}
	updated, err := instsettings.WithNextTranslator(data, value)
	if err != nil {
		return errs.Wrap(errs.InvalidArgument, err, err.Error())
	}
	if err := contract.WriteFileReplace(path, updated, fmt.Sprint(os.Getpid())); err != nil {
		return err
	}
	if !WindowsTranslator(in) {
		return nil
	}
	if s := readTranslatorState(in.Dir); s.Failed != nil || s.CutShort != nil || s.Stages != 0 {
		return m.editTranslatorState(in, func(s *translatorState) { s.Failed, s.CutShort, s.Module, s.Stages = nil, nil, "", 0 })
	}
	return nil
}

// TranslatorPlan is this start's choice, made before the launch.
type TranslatorPlan struct {
	component *PlayDigitalis     // non-nil: this boot asks for Digitalis
	previous  *verifiedDigitalis // allow this installed component while staging its replacement
	explicit  bool               // next_translator = "digitalis" is written out
	status    TranslatorStatus   // without a component: why it is Google
	warning   string             // said once the instance is up
	Err       error              // an explicit choice that cannot be met; stops a launch, never an adoption
	Restarted bool               // this start has already restarted the instance once and cannot do it again
}

// Digest is the boot argument for Digitalis, empty when the guest should keep its current translator.
func (t *TranslatorPlan) Digest() string {
	if t == nil || t.component == nil {
		return ""
	}
	return t.component.Digest
}

// PreviousDigest lets an installed module recognize its own boot argument.
func (t *TranslatorPlan) PreviousDigest() string {
	if t == nil || t.previous == nil {
		return ""
	}
	return t.previous.Digest
}

const translatorAdvice = "把转译层改成 google 后冷启动，或重新完整解压 ModAVD 发布包"

// PlanTranslator chooses for this start; nil when the instance has no choice.
// bridged: the execution bridge is installed, being changed or waiting for
// recovery, which all keep the instance as it is. google: a restart away from
// a Digitalis boot that did not check out.
func (m Service) PlanTranslator(in *avd.Instance, s *instsettings.Settings, bridged, google bool) *TranslatorPlan {
	if !WindowsTranslator(in) {
		return nil
	}
	return m.planPlayTranslator(in, s, bridged, google)
}

func (m Service) planPlayTranslator(in *avd.Instance, s *instsettings.Settings, bridged, google bool) *TranslatorPlan {
	i := in.Index
	t := &TranslatorPlan{status: TranslatorStatus{Actual: translatorGoogle}}
	pinned := s.Source(instsettings.KeyNextTranslator) != instsettings.Auto
	if pinned && s.NextTranslator == translatorGoogle {
		return t
	}
	t.explicit = pinned && s.NextTranslator == translatorDigitalis
	back := func(reason, detail string, fallback bool) *TranslatorPlan {
		t.status.Reason, t.status.Detail, t.status.Fallback = reason, detail, fallback
		return t
	}
	switch {
	case bridged:
		if t.explicit {
			t.warning = fmt.Sprintf("实例 %d 装了执行桥，继续用执行桥；卸载执行桥后才会用 Digitalis", i)
		}
		return back(whyBridge, "", false)
	case s.Unreadable() || s.Invalid(instsettings.KeyNextTranslator):
		// Perhaps a mistyped "google": never switch somebody who tried to choose.
		return back(whySetting, "", false)
	case s.NextKernelSU == "off":
		if t.explicit {
			t.warning = fmt.Sprintf("实例 %d 本次使用 Google 转译：Digitalis 需要 KernelSU，请将 next_kernelsu 改为 on 或 auto", i)
		}
		return back(whyKernelSUOff, "", t.explicit)
	}
	component, err := LoadPlayDigitalis(m.Root)
	if err == nil && !t.explicit && component.Version == "custom" {
		err = errors.New("Digitalis 与整包清单不一致或清单不可用")
	}
	if err != nil {
		reason := whyInvalid
		if errors.Is(err, ErrNoDigitalis) {
			reason = whyMissing
		}
		if t.explicit {
			t.Err = errs.Wrap(errs.NotReady, err, fmt.Sprintf("实例 %d 不能使用 Digitalis：%s", i, translatorReasonText(reason))).
				WithAdvice(translatorAdvice)
		} else if reason == whyInvalid {
			t.warning = fmt.Sprintf("实例 %d 本次使用 Google 转译：%s（%v）", i, translatorReasonText(reason), err)
		}
		return back(reason, "", t.explicit || reason == whyInvalid)
	}
	record := readTranslatorState(in.Dir)
	failed := record.Failed
	known := failed != nil && failed.Component == component.Digest
	switch {
	case google && !known:
		return back(whyVerify, "", true)
	case google || known && !t.explicit:
		return back(translatorWord(failed.Reason), translatorWord(failed.Detail), true)
	}
	t.component = component
	if v := record.Verified; v != nil && v.Digest != component.Digest && (failed == nil || failed.Component != v.Digest) {
		t.previous = v
	}
	return t
}

// TranslatorLaunched drops the previous boot's answer: until this one is
// checked nobody knows what it runs.
func (m Service) TranslatorLaunched(in *avd.Instance, t *TranslatorPlan) {
	if t != nil {
		if t.component != nil {
			m.warnCustomDigitalis(in.Index, &t.component.digitalisBundle)
		}
		m.saveTranslatorStatus(in, TranslatorStatus{Actual: translatorUnknown})
	}
}

// TranslatorBoot tells the start operation whether a cold restart is needed.
type TranslatorBoot struct {
	Restart, Fallback bool // Fallback switches back to Google on restart.
	TraceReason       string
}

type TranslatorSetup struct {
	Launched, Restarting bool
	ProbeRetry           time.Duration
}

// SetupTranslator checks a boot that asked for Digitalis. restarting: the
// KernelSU setup restarts anyway, so a freshly staged module costs no boot of
// its own. On the default path it never fails the start.
func (m Service) SetupTranslator(ctx context.Context, in *avd.Instance, t *TranslatorPlan, setup TranslatorSetup, prog ProgressSink) (TranslatorBoot, error) {
	var boot TranslatorBoot
	if t == nil || t.component == nil {
		return boot, nil
	}
	i, d := in.Index, t.component
	trace := m.traceOf(ctx)
	g := m.linkerIO(ctx, in).GuestIO
	check := traceBegin(trace, "translator-check")
	state, err := d.Probe(g, t.previous)
	if err != nil || state.Selected() && !state.Active {
		// adb may have hiccuped, or zygote was not up yet: look again before judging the component.
		select {
		case <-ctx.Done():
		case <-time.After(setup.ProbeRetry):
		}
		state, err = d.Probe(g, t.previous)
	}
	check.Finish(err)
	if cerr := contract.CtxErr(ctx); cerr != nil {
		return boot, cerr
	}
	if err != nil {
		m.saveTranslatorStatus(in, TranslatorStatus{Actual: translatorUnknown, Reason: whyUnconfirmed})
		m.Log.Warnf("实例 %d 没能核对转译层，下次开机再核对：%v", i, err)
		if errs.OutputOf(err) != "" {
			m.Log.Infof("%s", errs.LogText(err))
		}
		return boot, nil
	}
	launched := setup.Launched
	status := TranslatorStatus{Actual: translatorGoogle}
	running := &verifiedDigitalis{Digest: d.Digest, Version: d.Version, Library: d.library, Runner: d.runner}
	if state.Previous {
		running = t.previous
	}
	if state.Selected() {
		status.Actual, status.Version = translatorDigitalis, running.Version
	}

	var counted *translatorCutShort // set once this boot is known to follow an unfinished one
	// fail ends this boot's attempt. sticky: this component is not tried again by itself.
	fail := func(reason, detail string, sticky bool) (TranslatorBoot, error) {
		status.Reason, status.Detail, status.Fallback = reason, translatorWord(detail), status.Actual == translatorGoogle
		// Going back needs a cold boot only when Digitalis is what runs.
		leave := state.Selected() && launched && !t.explicit
		recorded := m.editTranslatorState(in, func(s *translatorState) {
			s.TranslatorStatus = status
			if counted != nil {
				s.CutShort = counted
			}
			if sticky && (!t.explicit || state.Previous) {
				s.Failed = &translatorFailure{Component: running.Digest, Reason: reason, Detail: status.Detail, At: time.Now().Format(time.RFC3339)}
			}
		}) == nil
		// The guest's own marker is the only guard left when the record could not be written.
		if state.Starting && (recorded || t.explicit) {
			ClearStarting(g)
		}
		if t.explicit {
			advice := translatorAdvice
			if reason == whyInterrupted {
				advice = "再冷启动一次会重试；仍开不了机时，把转译层改成 google"
			}
			return boot, errs.Newf(errs.LaunchFailed, "实例 %d 未能使用 Digitalis：%s", i, status.why()).WithAdvice(advice)
		}
		switch {
		case leave:
			boot = TranslatorBoot{Restart: true, Fallback: true, TraceReason: "translator-fallback"}
			m.Log.Warnf("实例 %d：%s，重启后改用 Google 转译；这份组件不再自动重试", i, status.why())
		case state.Selected():
			m.Log.Warnf("实例 %d：%s，下次冷启动改用 Google 转译；这份组件不再自动重试", i, status.why())
		case sticky:
			m.Log.Warnf("实例 %d 改用 Google 转译：%s；这份组件不再自动重试", i, status.why())
		default:
			m.Log.Warnf("实例 %d 本次使用 Google 转译：%s", i, status.why())
		}
		return boot, nil
	}

	// cutShort handles a boot on Google because the one before never finished. Digitalis is back at the next cold
	// boot, which a pinned choice gets at once.
	cutShort := func() (TranslatorBoot, error) {
		counted = &translatorCutShort{Component: running.Digest, Boots: 1}
		if before := readTranslatorState(in.Dir).CutShort; before != nil && before.Component == running.Digest {
			counted.Boots = before.Boots
			// Without the marker this boot has been counted already: another start took the same boot over.
			if state.Starting {
				counted.Boots++
			}
		}
		status.Reason, status.Fallback = whyInterrupted, true
		recorded := m.editTranslatorState(in, func(s *translatorState) { s.TranslatorStatus, s.CutShort = status, counted }) == nil
		// Uncounted, or with the marker still there, another try could go on forever.
		if counted.Boots >= translatorMaxCutShort || !recorded || !ClearStarting(g) {
			return fail(whyInterrupted, "", counted.Boots >= translatorMaxCutShort)
		}
		if launched && (t.explicit || setup.Restarting) {
			if !setup.Restarting {
				if t.Restarted {
					return fail(whyInterrupted, "", false)
				}
				boot = TranslatorBoot{Restart: true, TraceReason: "translator-switch"}
			}
			m.Log.Infof("实例 %d：%s，重启后恢复 Digitalis", i, status.why())
			return boot, nil
		}
		m.Log.Warnf("实例 %d 本次使用 Google 转译：%s，下次冷启动恢复 Digitalis", i, status.why())
		return boot, nil
	}

	// stage puts the module in place for the next cold boot, a few times at most when it never gets there.
	stage := func() error {
		if state.Staged || !launched {
			return nil
		}
		id := d.ID()
		before := readTranslatorState(in.Dir)
		if before.Module != id {
			before.Stages = 0
		}
		if before.Stages >= translatorMaxStages {
			return errTranslatorStages
		}
		_ = m.editTranslatorState(in, func(s *translatorState) { s.Module, s.Stages = id, before.Stages+1 })
		prog.NeedReady()
		prog.Emit("ksu-install", fmt.Sprintf("实例 %d：安装 Digitalis 转译层", i), 620)
		daemon, err := m.bootstrapDaemon(state.Root)
		if err == nil {
			err = d.Install(g, daemon, trace)
		}
		if cerr := contract.CtxErr(ctx); cerr != nil {
			return cerr
		}
		if err != nil {
			warning := errs.WrapCause(errs.CodeOf(err), err, "实例 %d 安装 Digitalis 转译层失败：%s", i)
			m.Log.Warnf("%s", warning)
			m.Log.Infof("%s", errs.LogText(warning))
		}
		return err
	}
	if state.Disabled {
		return fail(whyDisabled, "", false)
	}
	// Stage a replacement even if the old component failed. A working
	// translator can keep running for this boot if staging fails.
	var stageErr error
	if !state.Current && (!state.Selected() || state.Active || state.Previous) {
		stageErr = stage()
		if cerr := contract.CtxErr(ctx); cerr != nil {
			return boot, cerr
		}
	}
	word, detail, _ := strings.Cut(state.Result, " ")
	switch {
	case state.Active:
		if state.Starting {
			ClearStarting(g)
		}
		if state.Previous {
			if stageErr != nil {
				status.Reason = whyInstall
			} else if launched || state.Staged {
				status.Reason = whyPending
			}
		}
		_ = m.editTranslatorState(in, func(s *translatorState) {
			s.TranslatorStatus, s.Verified, s.Failed, s.CutShort = status, running, nil, nil
			if state.Current {
				s.Module, s.Stages = "", 0
			}
		})
		m.Log.Infof("实例 %d 的转译层：%s", i, status.Text())
		return boot, nil
	case state.Selected():
		return fail(whyVerify, "", true)
	case !state.Current && !state.Previous:
		if stageErr != nil {
			return fail(whyInstall, "", stageErr == errTranslatorStages)
		}
		status.Reason = whyPending
		m.saveTranslatorStatus(in, status)
		if t.explicit && launched && !setup.Restarting {
			boot = TranslatorBoot{Restart: true, TraceReason: "translator-switch"}
		}
		m.Log.Infof("实例 %d 的转译层：%s", i, status.Text())
		return boot, nil
	case word == "interrupted":
		return cutShort()
	case word == "conflict":
		return fail(whyConflict, detail, false)
	case word == "unsupported":
		return fail(whyImage, detail, true)
	}
	if detail == "" && !state.Requested {
		detail = "not requested"
	}
	return fail(whyMount, detail, true)
}

// RecordTranslator writes down a boot that did not ask for Digitalis, from
// what the guest itself reports. SetupTranslator has done the others.
func (m Service) RecordTranslator(ctx context.Context, in *avd.Instance, t *TranslatorPlan) {
	if t == nil || t.component != nil || ctx.Err() != nil {
		return
	}
	status := t.status
	r := m.Shell(ctx, in.Index, "getprop ro.dalvik.vm.native.bridge; getprop ro.berberis.version", contract.StatusAdbTimeout)
	entry, version, _ := strings.Cut(strings.TrimSpace(strings.ReplaceAll(r.Out, "\r\n", "\n")), "\n")
	switch {
	case r.Code == 0 && entry == NextShimName:
		status = TranslatorStatus{Actual: translatorBridge}
		if id := m.NextBridgeID(); len(id) >= 12 {
			status.Version = id[:12]
		}
	case r.Code == 0 && entry == "libndk_translation.so":
		status.Version = translatorWord(version)
	default:
		status = TranslatorStatus{Actual: translatorUnknown, Reason: whyUnconfirmed}
	}
	m.saveTranslatorStatus(in, status)
	if t.warning != "" {
		m.Log.Warnf("%s", t.warning)
	}
	m.Log.Infof("实例 %d 的转译层：%s", in.Index, status.Text())
}
