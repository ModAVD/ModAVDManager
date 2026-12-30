package installerx

// Which system package installer a Windows new-engine Google Play instance has: Android's own, or InstallerX-Revived
// (ModAVD/ModAVD#661, with the rules of ModAVD/ModAVD#410).
//
// The host decides before each launch (PlanNext) and names the module in a kernel argument; without the argument the
// guest boots with its own installer. After the boot SetupNext checks what runs, stages the module when it is chosen
// and not there yet, and records why a boot fell back.
//
// Another InstallerX from the package goes in only when the user chooses it again. The module's scripts and allowlist
// are ours: with the same InstallerX a newer module is staged without asking and without a restart. And a module that
// does not know the system image gives way to the package's, whatever InstallerX that has.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/ksu"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

// Values of NextStatus.Actual. The first two are also the choices in modavd.toml.
const (
	NextInstallerX = "installerx"
	NextStock      = "stock"
	nextUnknown    = "unknown"
)

// Reasons in NextStatus.Reason and in the failure record.
const (
	whyKernelSUOff = "kernelsu_off"
	whyMissing     = "component_missing" // this package has no InstallerX at all
	whyInvalid     = "component_invalid"
	whyPending     = "next_boot" // staged or chosen, takes effect on the next cold boot
	whyInstall     = "install_failed"
	whyBoot        = "boot_failed"
	whyUnfinished  = "boot_unfinished" // boots cut short, by whomever; InstallerX is back at the next one
	whyMount       = "mount_failed"
	whyImage       = "image_unsupported"
	whyConflict    = "conflict"
	whyDisabled    = "module_disabled"
	whyUnconfirmed = "unconfirmed"
)

func nextReasonText(reason string) string {
	switch reason {
	case whyKernelSUOff:
		return "KernelSU 已关闭"
	case whyMissing:
		return "整包没有带 InstallerX"
	case whyInvalid:
		return "整包里的 InstallerX 校验不对"
	case whyPending:
		return "下次冷启动换成 InstallerX"
	case whyInstall:
		return "InstallerX 模块没装上"
	case whyBoot:
		return "用 InstallerX 没有开完机"
	case whyUnfinished:
		return "连续几次没有开完机，下次开机恢复 InstallerX"
	case whyMount:
		return "InstallerX 未能加载"
	case whyImage:
		return "InstallerX 模块不支持当前系统镜像"
	case whyConflict:
		return "InstallerX 和其它模块冲突"
	case whyDisabled:
		return "InstallerX 模块在 KernelSU 里被停用，重新选择 InstallerX 会启用它"
	case whyUnconfirmed:
		return "没能核对应用安装器"
	}
	return "原因未知"
}

// NextStatus is the system installer of the last cold boot.
type NextStatus struct {
	Actual  string `json:"actual"`            // installerx, stock or unknown
	Version string `json:"version,omitempty"` // of InstallerX
	Reason  string `json:"reason,omitempty"`  // why it is not (or not yet) the chosen one
	Detail  string `json:"detail,omitempty"`  // the guest hook's own words for the step that failed
	// Failed: InstallerX did not work here and is not tried again until it is chosen again.
	Failed bool `json:"failed,omitempty"`
}

// Text is the status in one line for people.
func (s NextStatus) Text() string {
	name := map[string]string{NextInstallerX: "InstallerX", NextStock: "安卓自带"}[s.Actual]
	if name == "" {
		name = "未知"
	}
	if s.Version != "" {
		name += " " + s.Version
	}
	if s.Reason == "" {
		return name
	}
	return fmt.Sprintf("%s（%s）", name, s.why())
}

func (s NextStatus) why() string {
	text := nextReasonText(s.Reason)
	if s.Reason == whyPending && s.Actual == NextInstallerX {
		text = "下次冷启动更新 InstallerX"
	}
	if s.Detail != "" {
		text += " [" + s.Detail + "]"
	}
	return text
}

// nextInstalled names one module.
type nextInstalled struct {
	ID      string `json:"id"`  // the APK, the allowlist and the scripts together; the boot argument
	APK     string `json:"apk"` // SHA-256 of its InstallerX
	Version string `json:"version,omitempty"`
}

type nextFailure struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
	Module string `json:"module,omitempty"` // the one that failed
	At     string `json:"at,omitempty"`
}

// nextState is kept beside the data disk: a copy of the instance carries the guest module and this record together.
type nextState struct {
	NextStatus
	Module  *nextInstalled `json:"module,omitempty"`   // the module last seen working in this guest
	InGuest bool           `json:"in_guest,omitempty"` // a module was staged there and not taken out since
	Update  bool           `json:"update,omitempty"`   // the user asked for the package's InstallerX
	Failure *nextFailure   `json:"failure,omitempty"`  // stops further attempts until the next choice
	Skip    string         `json:"skip,omitempty"`     // the package's module that would not go in beside a working one
	Stages  int            `json:"stages,omitempty"`   // starts that staged a module without it ever becoming active
	KeepApp bool           `json:"keep_app,omitempty"` // the user had InstallerX as an ordinary app before
}

const (
	nextStateName = "modavd-installer.json"
	nextMaxStages = 3
)

// SupportsNext: the instance can have InstallerX as a KernelSU module.
func SupportsNext(in *avd.Instance) bool { return ksu.WindowsTranslator(in) }

func readNextState(dir string) nextState {
	none := nextState{NextStatus: NextStatus{Actual: nextUnknown}}
	f, err := os.Open(filepath.Join(dir, nextStateName))
	if err != nil {
		return none
	}
	defer f.Close()
	var s nextState
	data, err := io.ReadAll(io.LimitReader(f, 8<<10))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return none
	}
	if s.Actual != NextInstallerX && s.Actual != NextStock {
		s.Actual = nextUnknown
	}
	if s.Module != nil && !contract.IsSHA256Hex(s.Module.ID) {
		s.Module = nil
	}
	// These go into problem reports: nothing but our own short words.
	s.Version, s.Reason, s.Detail = nextWord(s.Version), nextWord(s.Reason), nextWord(s.Detail)
	s.Failed = s.Failure != nil
	return s
}

func nextWord(s string) string {
	if len(s) > 80 || strings.ContainsFunc(s, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(" ._-/", c))
	}) {
		return ""
	}
	return s
}

// LastNextStatus is the status recorded in instance directory dir.
func LastNextStatus(dir string) *NextStatus {
	s := readNextState(dir).NextStatus
	return &s
}

func (s Service) editNextState(in *avd.Instance, edit func(*nextState)) error {
	st := readNextState(in.Dir)
	edit(&st)
	st.Failed = st.Failure != nil
	data, err := json.Marshal(st)
	if err == nil {
		err = contract.WriteFileReplace(filepath.Join(in.Dir, nextStateName), append(data, '\n'), fmt.Sprint(os.Getpid()))
	}
	if err != nil {
		s.warn("实例 %d 的应用安装器记录写不进去：%v", in.Index, err)
	}
	return err
}

func (s Service) saveNextStatus(in *avd.Instance, status NextStatus) {
	_ = s.editNextState(in, func(st *nextState) { st.NextStatus = status })
}

// NextSetting is the choice written in modavd.toml.
func NextSetting(s instsettings.Settings) string {
	if s.Source(instsettings.KeyNextInstaller) == instsettings.Auto {
		return instsettings.AutoValue
	}
	return s.NextInstaller
}

// SetNext requires the start lock. It edits modavd.toml in place; the next cold boot goes by it. Choosing InstallerX
// again gives one that failed here another try, and brings an installed one to the package's version.
func (s Service) SetNext(in *avd.Instance, value string) error {
	path := instsettings.Path(in.Dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = instsettings.Template(in.Engine)
	} else if err != nil {
		return err
	}
	updated, err := instsettings.WithNextInstaller(data, value)
	if err != nil {
		return errs.Wrap(errs.InvalidArgument, err, err.Error())
	}
	if err := contract.WriteFileReplace(path, updated, fmt.Sprint(os.Getpid())); err != nil {
		return err
	}
	st := readNextState(in.Dir)
	update := value == NextInstallerX && st.InGuest
	// What kept InstallerX away is no longer the last word on it.
	retry := value == NextInstallerX && (st.Failure != nil || st.Reason == whyDisabled)
	if st.Failure == nil && st.Skip == "" && st.Stages == 0 && st.Update == update && !retry {
		return nil
	}
	return s.editNextState(in, func(st *nextState) {
		st.Failure, st.Skip, st.Stages, st.Update = nil, "", 0, update
		if retry {
			st.Reason, st.Detail = whyPending, ""
		}
	})
}

// PreferInstallerX makes InstallerX the installer of an instance that is being created, when the package has it.
func (s Service) PreferInstallerX(in *avd.Instance) error {
	if !SupportsNext(in) {
		return nil
	}
	if _, err := s.NextModule(); err != nil {
		if errors.Is(err, errNoPayload) {
			return nil
		}
		return err
	}
	return s.SetNext(in, NextInstallerX)
}

// NextPlan is this start's choice, made before the launch.
type NextPlan struct {
	module    *NextModule // non-nil: goes into the guest when it is not there yet
	quiet     bool        // only the scripts differ: with InstallerX running, the next cold boot is soon enough for it
	chosen    bool        // the user asked for InstallerX since it last worked
	frozen    bool        // the settings cannot be read: install nothing
	ids       []string    // the modules this boot may use, the wanted one first; empty: Android's own installer
	modules   map[string]nextInstalled
	remove    bool       // Android's own installer is chosen, and the module is still in the guest
	restarted bool       // this start has already used its restart for KernelSU changes
	status    NextStatus // without ids: why
	warning   string     // said once the instance is up
}

// IDs are the boot arguments, empty when the guest should keep its own installer.
func (p *NextPlan) IDs() []string {
	if p == nil {
		return nil
	}
	return p.ids
}

// PlanNext chooses for this start; nil when the instance has no choice.
func (s Service) PlanNext(in *avd.Instance, set *instsettings.Settings, restarted bool) *NextPlan {
	if !SupportsNext(in) {
		return nil
	}
	return s.planNext(in, set, restarted)
}

func (s Service) planNext(in *avd.Instance, set *instsettings.Settings, restarted bool) *NextPlan {
	st := readNextState(in.Dir)
	p := &NextPlan{restarted: restarted, modules: map[string]nextInstalled{}, status: NextStatus{Actual: NextStock}}
	// A file that cannot be read says nothing about the choice. Going back would delete InstallerX's settings, so
	// keep what is installed, and install nothing.
	p.frozen = set.Unreadable() || set.Invalid(instsettings.KeyNextInstaller)
	if set.NextInstaller != NextInstallerX && !(p.frozen && st.Module != nil) {
		p.remove = st.InGuest && set.NextKernelSU != "off"
		return p
	}
	back := func(reason, detail string) *NextPlan {
		p.status.Reason, p.status.Detail = reason, detail
		return p
	}
	if set.NextKernelSU == "off" {
		return back(whyKernelSUOff, "")
	}
	packaged, failed := s.packagedID(), func() *NextPlan { return back(nextWord(st.Failure.Reason), nextWord(st.Failure.Detail)) }
	if f := st.Failure; f != nil && (f.Reason != whyImage || f.Module == "" || f.Module == packaged || p.frozen) {
		return failed()
	}
	use := func(m nextInstalled) {
		if !slices.Contains(p.ids, m.ID) {
			p.ids = append(p.ids, m.ID)
			p.modules[m.ID] = m
		}
	}
	p.chosen = st.Update && !p.frozen
	p.quiet = st.Module != nil && !p.chosen && st.Failure == nil // nothing but a newer module of ours to look for
	if !p.quiet || !p.frozen && st.Module.APK == s.fallbackSHA256() && st.Module.ID != packaged && st.Skip != packaged {
		module, err := s.NextModule()
		if err == nil {
			p.module = module
			use(module.nextInstalled)
		} else if st.Failure != nil {
			return failed()
		} else if st.Module == nil {
			if errors.Is(err, errNoPayload) {
				return back(whyMissing, "")
			}
			p.warning = fmt.Sprintf("实例 %d 本次使用安卓自带的应用安装器：%s（%v）", in.Index, nextReasonText(whyInvalid), err)
			return back(whyInvalid, "")
		} else if !p.quiet && !errors.Is(err, errNoPayload) {
			s.payloadWarning(err)
		}
	}
	// While a new version is staged the installed one stays: a boot in between with Android's own installer would
	// delete InstallerX's settings.
	if st.Module != nil {
		use(*st.Module)
	}
	return p
}

// NextLaunched drops the previous boot's answer: until this one is checked nobody knows what it runs.
func (s Service) NextLaunched(in *avd.Instance, p *NextPlan) {
	if p != nil {
		s.saveNextStatus(in, NextStatus{Actual: nextUnknown})
	}
}

// NextSetup says how SetupNext may act on this boot.
type NextSetup struct {
	Launched   bool // this start launched it: a module may be staged and the instance restarted
	ProbeRetry time.Duration
}

// SetupNext checks a boot that asked for InstallerX and stages the module when it is not there. restart: a cold
// restart puts it to use. Only a cancellation is an error; an installer never fails a start.
func (s Service) SetupNext(ctx context.Context, in *avd.Instance, p *NextPlan, setup NextSetup, prog ksu.ProgressSink) (restart bool, err error) {
	if len(p.IDs()) == 0 {
		return false, nil
	}
	i := in.Index
	g := s.GuestAt(ctx, in)
	guest, err := probeNext(g)
	if err != nil {
		select { // adb may have hiccuped
		case <-ctx.Done():
		case <-time.After(setup.ProbeRetry):
		}
		guest, err = probeNext(g)
	}
	if cerr := contract.CtxErr(ctx); cerr != nil {
		return false, cerr
	}
	if err != nil {
		s.saveNextStatus(in, NextStatus{Actual: nextUnknown, Reason: whyUnconfirmed})
		s.warn("实例 %d 没能核对应用安装器，下次开机再核对：%v", i, err)
		if s.Log != nil && errs.OutputOf(err) != "" {
			s.Log.Infof("%s", errs.LogText(err))
		}
		return false, nil
	}
	known := slices.Contains(p.ids, guest.Live)
	active := guest.Mounted && known
	word, detail, _ := strings.Cut(guest.Result, " ")
	// The installed module does not know this system image: whatever module the package has instead goes in, now. So it
	// does for one whose files are damaged, once the user has chosen InstallerX again.
	replace := known && !active && !guest.Disabled && setup.Launched && !p.frozen &&
		(word == "unsupported" && guest.Live != s.packagedID() || guest.Result == "failed payload" && p.chosen)
	if replace {
		if p.module == nil {
			p.module, _ = s.NextModule()
		}
		replace = p.module != nil
	}
	wanted := p.module == nil || guest.Live == p.module.ID
	status := NextStatus{Actual: NextStock}
	if active {
		status.Actual, status.Version = NextInstallerX, guest.version(p.modules[guest.Live].Version)
	}
	before := readNextState(in.Dir)
	// fail ends this boot's attempt. sticky: not tried again until the user chooses InstallerX again.
	fail := func(reason, detail string, sticky bool) {
		status.Reason, status.Detail = reason, nextWord(detail)
		recorded := s.editNextState(in, func(st *nextState) {
			st.NextStatus = status
			if sticky {
				st.Failure = &nextFailure{Reason: reason, Detail: status.Detail, Module: guest.Live, At: time.Now().Format(time.RFC3339)}
			}
		}) == nil
		if sticky && recorded && known {
			clearNextStarting(g)
		}
		switch {
		case active:
			s.warn("实例 %d 没能更新应用安装器，继续用现有的：%s", i, status.why())
		case sticky:
			s.warn("实例 %d 改用安卓自带的应用安装器：%s；重新选择 InstallerX 才会再试", i, status.why())
		default:
			s.warn("实例 %d 本次使用安卓自带的应用安装器：%s", i, status.why())
		}
	}
	switch {
	case active:
		err := s.editNextState(in, func(st *nextState) {
			module := p.modules[guest.Live]
			st.NextStatus, st.Module, st.InGuest = status, &module, true
			if wanted {
				st.Failure, st.Stages, st.Update = nil, 0, false
			}
		})
		if guest.Starting {
			clearNextStarting(g) // boot-completed.sh does it too, when it runs
		}
		if wanted || err != nil {
			s.logNext(i, status)
			return false, nil
		}
	case known && guest.Disabled:
		if p.chosen && setup.Launched && before.Stages < nextMaxStages && enableNext(g) {
			status.Reason = whyPending
			_ = s.editNextState(in, func(st *nextState) { st.NextStatus, st.Stages = status, st.Stages+1 })
			s.logNext(i, status)
			return !p.restarted, nil
		}
		fail(whyDisabled, "", false)
		return false, nil
	case known && guest.Result != "" && !replace:
		switch {
		case word == "interrupted":
			fail(whyBoot, "", true)
		case word == "unfinished":
			fail(whyUnfinished, "", false)
			clearNextStarting(g) // boot-completed.sh does it too, when it runs
		case strings.HasPrefix(detail, "crash-loop"):
			fail(whyBoot, detail, true)
		case word == "conflict":
			fail(whyConflict, detail, false)
		case word == "unsupported":
			fail(whyImage, detail, true)
		default:
			fail(whyMount, detail, true)
		}
		return false, nil
	case known && !replace:
		// The hook ran without a word, or this boot was launched with another choice than the one read now.
		if !setup.Launched || !guest.Requested {
			s.saveNextStatus(in, NextStatus{Actual: status.Actual, Reason: whyPending})
			return false, nil
		}
		fail(whyMount, "not run", true)
		return false, nil
	}

	// The wanted module is not the one this boot could use.
	quiet := p.quiet && active
	if !quiet {
		status.Reason = whyPending
	}
	if p.module == nil {
		// It was recorded and is gone (another disk, or removed inside Android): the next start installs it afresh.
		_ = s.editNextState(in, func(st *nextState) { st.NextStatus, st.Module = status, nil })
		s.logNext(i, status)
		return false, nil
	}
	if !setup.Launched {
		s.saveNextStatus(in, status)
		return false, nil
	}
	if before.Stages >= nextMaxStages {
		fail(whyInstall, "", !active)
		if active { // what works goes on, and is left alone from now on
			_ = s.editNextState(in, func(st *nextState) { st.Update, st.Stages, st.Skip = false, 0, p.module.ID })
		}
		return false, nil
	}
	_ = s.editNextState(in, func(st *nextState) {
		st.NextStatus = status
		if !p.restarted {
			st.Stages++
		}
		st.Failure = nil // only one that a newer module may not share gets here
		if replace {     // like an update the user asked for, until the new module runs
			st.Update = true
		}
		if !st.InGuest {
			st.InGuest, st.KeepApp = true, guest.UserApp
		}
	})
	if guest.Pending != p.module.ID {
		if prog != nil {
			prog.NeedReady()
			prog.Emit("ksu-install", fmt.Sprintf("实例 %d：安装应用安装器 InstallerX", i), 620)
		}
		err := s.InstallModule(ctx, g, guest.Root, p.module.files)
		if cerr := contract.CtxErr(ctx); cerr != nil {
			return false, cerr
		}
		if err != nil {
			fail(whyInstall, "", false)
			if s.Log != nil {
				s.Log.Infof("%s", errs.LogText(errs.Wrap(errs.CodeOf(err), err, "InstallerX 模块没装上")))
			}
			return false, nil
		}
	}
	s.logNext(i, status)
	return !p.restarted && !quiet, nil
}

func (s Service) logNext(i int, status NextStatus) {
	if s.Log != nil {
		s.Log.Infof("实例 %d 的应用安装器：%s", i, status.Text())
	}
}

// RecordNext writes down a boot that did not ask for InstallerX. SetupNext has done the others. launched: after the
// user went back to Android's own installer, the first such boot also takes the module out of the guest.
func (s Service) RecordNext(ctx context.Context, in *avd.Instance, p *NextPlan, launched bool) {
	if p == nil || len(p.ids) != 0 || ctx.Err() != nil {
		return
	}
	st, status := readNextState(in.Dir), p.status
	removed := p.remove && launched && removeNext(s.GuestAt(ctx, in), st.KeepApp)
	if !launched && st.InGuest {
		// Taken over: this boot may have been launched before Android's own was chosen.
		if guest, err := probeNext(s.GuestAt(ctx, in)); err == nil && guest.Mounted {
			status = NextStatus{Actual: NextInstallerX, Version: guest.version("")}
			if st.Module != nil && st.Module.ID == guest.Live {
				status.Version = guest.version(st.Module.Version)
			}
		}
	}
	_ = s.editNextState(in, func(st *nextState) {
		st.NextStatus = status
		if removed {
			*st = nextState{NextStatus: status}
		}
	})
	if p.remove && launched && !removed {
		s.warn("实例 %d 已改用安卓自带的应用安装器，但 InstallerX 的模块没有删掉，下次开机再删", in.Index)
	}
	if p.warning != "" {
		s.warn("%s", p.warning)
	}
	if p.remove || status.Reason != "" {
		s.logNext(in.Index, status)
	}
}
