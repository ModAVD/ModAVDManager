// Package update updates the ModAVD package of a root (emulator, components, scripts and this manager) from GitHub
// or MirrorChyan, the way AUTO-MAS's own updater does and on the same files under <root>\.update (state.go), so the
// two can take over each other's half-done work. Callers (AUTO-MAS, the manager's 更新 through the command line,
// update/handoff.go) run it as `modavd update`; one with settings of its own passes them for one run
// (Options.Source / CDK: `modavd update --source`, `--cdk-dpapi`), and they are never saved.
//
// Nothing here runs on its own: no check at start-up, no background download. Each step is asked for: check (ask
// MirrorChyan and GitHub), prepare (download, unpack, verify, stage — instances may run), install (prepare if needed, then
// swap sdk\emulator and the package's other files; every instance must be off), recover (finish or undo a swap that
// was cut off). Each step first recovers.
//
// The full package of Linux goes another way: it is a .tar.gz without an engine, and the manager in it installs it
// (linux_package.go, linux_swap.go, linux_update.go). Only the release lookup, the download and the settings are shared.
package update

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/download"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// minFreeBytes is what an update may take at once on the root's drive: download, stage and the old version.
const minFreeBytes = 1825361100

// Progress is one step of a running update.
type Progress struct {
	Stage   string  `json:"stage"` // checking / downloading / extracting / verifying / installing
	Message string  `json:"message"`
	Percent float64 `json:"percent"` // -1 when unknown
	Done    int64   `json:"done_bytes"`
	Total   int64   `json:"total_bytes"`
}

// Options of an update run.
type Options struct {
	// AutoMASVersion is the calling AUTO-MAS's version; a release that needs a newer one is not installed. "" (a
	// person, the manager) skips that check.
	AutoMASVersion string
	// PackagePath and PackageSHA256 select an explicit local macOS update ZIP.
	// The caller must obtain the digest from a trusted source independently.
	PackagePath, PackageSHA256 string
	// Progress, when set, is told about each step.
	Progress func(Progress)
	// Source, when not "", is the update source of this run instead of the saved setting (SourceGitHub or
	// SourceMirrorChyan; `modavd update --source`). Never saved.
	Source string
	// Channel, when not "", is the update channel of this run instead of the root's (ChannelStable or ChannelBeta;
	// `modavd update --channel`). Never saved.
	Channel string
	// CDK, when not nil, is the MirrorChyan CDK of this run instead of the saved one, "" for none (`modavd update
	// --cdk-dpapi`, already checked by CallerCDK). Never saved, logged or reported.
	CDK *string
}

// Fields is p for a log line (logx.LogFields): {"progress":{"stage","percent","done_bytes","total_bytes"}}, the
// message being the line's own msg.
func (p Progress) Fields() logx.Fields {
	return logx.Fields{"progress": struct {
		Stage   string  `json:"stage"`
		Percent float64 `json:"percent"`
		Done    int64   `json:"done_bytes"`
		Total   int64   `json:"total_bytes"`
	}{p.Stage, p.Percent, p.Done, p.Total}}
}

// Updater updates one root.
type Updater struct {
	Root            *root.Root
	Log             *logx.Logger
	Opt             Options
	l               layout
	networkSettings *Settings

	// test hooks
	githubAPI, mirrorAPI string
	httpClient           *http.Client
	apiWait              func(context.Context, time.Duration) error
	stallTimeout         time.Duration
	scan                 func(programs bool) ([]processUse, error)
	localOperation       bool // offline updates do not open saved credentials
}

func unsupportedUpdatePlatform() error {
	if !supported() {
		return errs.New(errs.Unsupported, "当前平台暂不支持更新")
	}
	return nil
}

// New is the updater of r.
func New(r *root.Root, log *logx.Logger, opt Options) *Updater {
	if log == nil {
		log = logx.Nop()
	}
	return &Updater{Root: r, Log: log, Opt: opt, l: layout{root: r.Dir}, httpClient: download.NewHTTPClient(0)}
}

func (u *Updater) progress(stage, msg string, percent float64, done, total int64) {
	if u.Opt.Progress != nil {
		u.Opt.Progress(Progress{Stage: stage, Message: msg, Percent: percent, Done: done, Total: total})
	}
}

// step logs a new stage, with its progress as fields (one line with a progress object in `modavd update --json`).
func (u *Updater) step(stage, msg string) {
	p := Progress{Stage: stage, Message: msg, Percent: -1}
	u.Log.LogFields(logx.Info, msg, p.Fields())
	if u.Opt.Progress != nil {
		u.Opt.Progress(p)
	}
}

// settings are the saved settings with this run's Source and CDK on top.
func (u *Updater) settings() Settings {
	if u.networkSettings != nil {
		return *u.networkSettings
	}
	s := LoadSettings()
	if u.Opt.Source != "" {
		s.Source = u.Opt.Source
	}
	if u.Opt.CDK != nil {
		s.cdk = *u.Opt.CDK
	}
	return s
}

// Status is the result of every update command (`modavd update --json`, the manager's settings).
type Status struct {
	Root                   string   `json:"root"`
	Updatable              bool     `json:"updatable"`
	NotUpdatableReason     string   `json:"not_updatable_reason"`
	CurrentVersion         string   `json:"current_version"`          // vX.Y.Z, "" when unknown
	EngineDamaged          bool     `json:"engine_damaged,omitempty"` // the package is known but its engine is incomplete
	CurrentBuild           string   `json:"current_build"`            // Pkg.BuildId: mas-N (legacy, up to 0.41) or X.Y.Z; "" when unknown
	LinuxPackage           bool     `json:"linux_package"`            // the manager itself installs the package here (linux_update.go); package_id is needed for that
	PackageID              string   `json:"package_id"`               // the exact package a check offered, "" when none or not a Linux package
	Source                 string   `json:"source"`                   // in effect: --source, else the setting (github / mirrorchyan)
	Channel                string   `json:"channel"`                  // in effect: --channel, else the root's (stable / beta)
	CDKSet                 bool     `json:"cdk_set"`                  // a MirrorChyan CDK is in effect (--cdk-dpapi or saved; never the CDK)
	GitHubTokenSet         bool     `json:"github_token_set"`
	Checked                bool     `json:"checked"` // a source was asked and answered
	CheckError             string   `json:"check_error"`
	LatestVersion          string   `json:"latest_version"` // vX.Y.Z of the latest release, "" when not asked
	LatestSource           string   `json:"latest_source"`
	LatestSize             int64    `json:"latest_size"`  // bytes of the latest release's package, 0 when not known
	GitHubNewer            string   `json:"github_newer"` // vX.Y.Z GitHub already has when that is higher than latest_version, else ""
	UpdateAvailable        bool     `json:"update_available"`
	RequiredAutoMAS        string   `json:"required_automas"` // the latest release's min_automas, "" when none
	UpdaterUpgradeRequired bool     `json:"updater_upgrade_required,omitempty"`
	RequiredUpdater        string   `json:"required_updater"` // the latest release's min_updater, "" when none
	NextOnly               bool     `json:"next_only"`        // the latest release carries only the Next engine
	ReleaseURL             string   `json:"release_url"`
	Phase                  string   `json:"phase"`            // idle / preparing / staged / swapping (.update\state.json)
	PreparedVersion        string   `json:"prepared_version"` // vX.Y.Z downloaded and verified, waiting for install
	LastResult             any      `json:"last_result"`      // state.json's lastResult, null when none
	Recovered              string   `json:"recovered"`        // what recovery did before this command, "" when nothing
	Updated                bool     `json:"updated"`          // install swapped a new version in
	Message                string   `json:"message"`
	Advice                 string   `json:"advice,omitempty"` // what to do about NotUpdatableReason, or the minimum-updater instructions
	Notices                []string `json:"notices"`          // e.g. MirrorChyan failed and GitHub was used

	blocked error // the whole of NotUpdatableReason, with its advice and output
}

// updateBlocked is notUpdatable as an error (nil when the root can be updated): with the advice and the output of
// the error behind it, where there is one.
func (u *Updater) updateBlocked() error {
	if linuxPackages {
		return u.linuxBlocked()
	}
	reason := u.notUpdatable()
	if reason == "" {
		return nil
	}
	if err := u.checkMetadata(); err != nil && errs.As(err).Message == reason {
		return err
	}
	return errs.New(errs.NotReady, reason)
}

// notUpdatable is why this root cannot be updated ("" when it can).
func (u *Updater) notUpdatable() string {
	if err := unsupportedUpdatePlatform(); err != nil {
		return errs.As(err).Message
	}
	if err := u.checkMetadata(); err != nil {
		return errs.As(err).Message
	}
	if u.Root.LocalSDKRoot() != "" {
		return "这个根目录在 mas-avd.json 里设了 sdkRoot（开发用的本地 SDK），不更新"
	}
	// Either engine's launcher: the classic one, or the new engine's under engine-next (ENGINE-DESIGN §7.2). The
	// engine package says where each is; the new engine is Windows-only, so a host that cannot run it must not
	// accept its launcher as the root's emulator.
	next, nextOK := engine.For(engine.Next)
	platform := root.CurrentPlatform()
	classic := filepath.Join(u.l.emulator(), platform.Emulator)
	// A root whose package lists a launcher that is gone (an antivirus quarantined it) needs the update to get it back.
	if !isFile(classic) && !(nextOK && isFile(filepath.Join(u.l.emulator(), next.Dir, next.Launcher))) &&
		!(platform.Windows() && u.Root.PackageListsEmulator()) {
		return `这个根目录里没有 sdk\emulator，请先放好 ModAVD`
	}
	return ""
}

// status fills what needs no network.
func (u *Updater) status() *Status {
	set := Settings{Source: SourceGitHub}
	if u.Opt.PackagePath == "" && !u.hasNativeTransaction() && !u.localOperation {
		set = u.settings()
	}
	st := &Status{Root: u.Root.Dir, Source: set.Source, Channel: u.channel(), CDKSet: set.HasCDK(), GitHubTokenSet: set.githubToken != "", Notices: []string{},
		LinuxPackage: linuxPackages}
	if linuxPackages {
		st.Source = SourceGitHub
	}
	if st.blocked = u.updateBlocked(); st.blocked != nil {
		e := errs.As(st.blocked)
		st.NotUpdatableReason, st.Advice = e.Message, e.Advice
	}
	st.Updatable = st.blocked == nil
	if v, ok := LocalVersion(u.Root); ok {
		st.CurrentVersion = v.String()
	} else {
		_, st.EngineDamaged = damagedVersion(u.Root)
	}
	kind := root.ClassicEngineName
	if u.Root.NextOnlyPackage() {
		kind = root.NextEngineName
	}
	if b, ok := u.Root.EmulatorBuildFor(kind); ok {
		st.CurrentBuild = b.String()
	}
	state := u.l.readState()
	st.Phase = phaseOf(state)
	if v, ok := u.l.stagedVersion(); ok && u.onChannel(v) {
		st.PreparedVersion = v.String()
	}
	if lr := state.Get("lastResult"); lr.Kind() == jsonord.Object {
		st.LastResult = lr.ToGo()
	}
	return st
}

// Status is the update state without asking any source.
func (u *Updater) Status() *Status { return u.status() }

// Check asks for this platform's latest version. Whatever the saved source is, MirrorChyan's answer (without the CDK,
// which costs nothing) counts, and GitHub's when it has none; a higher version on GitHub is only mentioned. A Linux root
// that is not a package has nothing to compare, and no source is asked.
func (u *Updater) Check(ctx context.Context) (*Status, error) {
	st := u.status()
	err := unsupportedUpdatePlatform()
	if err == nil && linuxPackages {
		err = st.blocked
	}
	if err != nil {
		st.CheckError = errs.As(err).Message
		return st, err
	}
	u, err = u.forNetwork()
	if err != nil {
		st.CheckError = errs.As(err).Message
		return st, err
	}
	r, ahead, err := u.latest(ctx, st)
	if linuxPackages && errors.Is(err, errNoPackage) && st.CurrentVersion != "" {
		st.Checked, st.Message = true, "没有找到更新的 Linux 整包"
		return st, nil
	}
	if err != nil {
		st.CheckError = errs.As(err).Message
		return st, err
	}
	if _, damaged := damagedVersion(u.Root); damaged && ahead != nil && !u.Offers(r.version) {
		r, ahead = ahead, nil // only GitHub has a version that can repair this root
	}
	u.fillLatest(st, r)
	if local, ok := LocalVersion(u.Root); ahead != nil && (!ok || local.Less(ahead.version)) {
		st.GitHubNewer = ahead.version.String()
		st.Notices = append(st.Notices, fmt.Sprintf("GitHub 已发布 %s，Mirror 酱尚未同步", ahead.version.Display()))
	}
	if linuxPackages {
		if st.UpdateAvailable {
			st.PackageID = r.packageID()
		}
		return st, nil // there never was a classic engine
	}
	if st.Updatable && st.UpdateAvailable && !st.UpdaterUpgradeRequired && r.nextOnly {
		if _, err := u.checkKnownClassicSource(ctx, retainedCore); err != nil {
			st.CheckError = errs.As(err).Message
			return st, err
		}
	}
	return st, nil
}

func (u *Updater) fillLatest(st *Status, r *release) {
	st.Checked, st.LatestVersion, st.LatestSource, st.LatestSize, st.RequiredAutoMAS, st.ReleaseURL =
		true, r.version.String(), r.source, r.size, r.minAutoMAS, r.pageURL
	st.RequiredUpdater, st.NextOnly = r.minUpdater, r.nextOnly
	u.saveLatestNotes(r)
	local, ok := LocalVersion(u.Root)
	st.UpdateAvailable = u.Offers(r.version)
	want := u.RefreshUpdaterRequirement(st)
	switch {
	case st.UpdaterUpgradeRequired:
		st.Message = fmt.Sprintf("有新版本 %s，但须先升级到 %s", r.version.Display(), want.Display())
	case st.EngineDamaged:
		st.Message = st.RepairMessage(false)
	case st.UpdateAvailable:
		st.Message = "有新版本 " + r.version.Display()
	case ok && local.Preview() && st.Channel == ChannelStable:
		st.Message = "装着预览版 " + local.Display() + "，有更新的正式版时再更新"
	case ok:
		st.Message = "已经是最新版本（" + local.Display() + "）"
	}
}

// githubGrace is how long a check still waits for GitHub once MirrorChyan has answered.
var githubGrace = 3 * time.Second

// latest is the latest release for a check. Both sources are asked at once and MirrorChyan's answer counts; GitHub's
// is used when MirrorChyan has none. ahead is GitHub's release when it is higher than the one MirrorChyan gave, nil
// otherwise. --source github asks only GitHub, and so do Linux packages: MirrorChyan has none.
func (u *Updater) latest(ctx context.Context, st *Status) (r, ahead *release, err error) {
	u.step("checking", "查最新版本")
	if u.Opt.Source == SourceGitHub || linuxPackages {
		r, err = u.githubLatest(ctx)
		return r, nil, err
	}
	type answer struct {
		r   *release
		err error
	}
	githubCtx, stop := context.WithCancel(ctx)
	defer stop()
	github := make(chan answer, 1)
	go func() {
		r, err := u.githubLatest(githubCtx)
		github <- answer{r, err}
	}()
	var base *Version
	if v, ok := LocalVersion(u.Root); ok {
		base = &v
	}
	r, mirrorErr := u.mirrorLatest(ctx, "", base)
	if mirrorErr == nil {
		grace := time.NewTimer(githubGrace)
		defer grace.Stop()
		select {
		case gh := <-github:
			if gh.err == nil && r.version.Less(gh.r.version) {
				ahead = gh.r
			}
		case <-grace.C:
			stop()
			<-github
		}
		return r, ahead, nil
	}
	gh := <-github
	if cause := ctx.Err(); cause != nil {
		return nil, nil, errs.Wrap(errs.Canceled, cause, "已取消")
	}
	if gh.err != nil && st.Source == SourceMirrorChyan {
		// MirrorChyan is the chosen source: its error leads, and a bad token only explains the GitHub half.
		return nil, nil, sourceError("mirrorchyan: %v；github: %v", mirrorErr, errs.As(gh.err).Message).
			WithAdvice(errs.As(gh.err).Advice)
	}
	return gh.r, nil, gh.err
}

const windowsUpdateLockWait = 2 * time.Second

// lock is .update\modavd.lock: one modavd update step per root at a time.
// The Windows receipt reader never waits; writers give that brief refresh a
// bounded chance to finish. Keep the existing behavior on other platforms.
func (u *Updater) lock(ctx context.Context) (*host.FileLock, error) {
	if cause := ctx.Err(); cause != nil {
		return nil, errs.Wrap(errs.Canceled, cause, "已取消")
	}
	if u.nativeUpdates() {
		if err := u.validateNativeWorkspace(); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(u.l.dir(), 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建更新工作文件夹").WithOutput(err.Error())
	}
	l, ok, err := takeUpdateLock(ctx, u.l.lock())
	if cause := ctx.Err(); cause != nil {
		if l != nil {
			l.Unlock()
		}
		return nil, errs.Wrap(errs.Canceled, cause, "已取消")
	}
	if err != nil {
		return nil, errs.WrapCause(errs.Internal, err, "无法取得此安装的更新权限：%s")
	}
	if !ok {
		return nil, errs.New(errs.Busy, "这个根目录正在更新").WithAdvice("等它做完")
	}
	return l, nil
}

// begin takes the lock and recovers; every step that writes starts here.
func (u *Updater) begin(ctx context.Context, st *Status) (*host.FileLock, error) {
	lock, err := u.lock(ctx)
	if err != nil {
		return nil, err
	}
	msg, err := u.recover()
	if err != nil {
		lock.Unlock()
		if code := errs.CodeOf(err); code == errs.Busy || code == errs.NotReady {
			return nil, err
		}
		return nil, errs.WrapCause(errs.Internal, err, "上一次更新尚未收尾，当前版本未确认：%s")
	}
	if msg != "" {
		u.Log.Infof("%s", msg)
	}
	st.Recovered = msg
	return lock, nil
}

// Recover finishes or undoes a swap that was cut off and drops a preparation that was.
func (u *Updater) Recover(ctx context.Context) (*Status, error) {
	if linuxPackages {
		return u.Status(), managerOnly()
	}
	if err := unsupportedUpdatePlatform(); err != nil {
		return u.Status(), err
	}
	st := u.status()
	lock, err := u.begin(ctx, st)
	if err != nil {
		return st, err
	}
	lock.Unlock()
	rec := st.Recovered
	st = u.status()
	st.Recovered = rec
	st.Message = rec
	if st.Message == "" {
		st.Message = "没有要收拾的"
	}
	return st, nil
}

// Prepare downloads, verifies and stages the latest version (instances may keep running).
func (u *Updater) Prepare(ctx context.Context) (*Status, error) {
	if linuxPackages {
		return u.Status(), managerOnly()
	}
	if u.nativeUpdates() || u.Opt.PackagePath != "" || u.Opt.PackageSHA256 != "" {
		return u.nativeUpdate(ctx, false)
	}
	if err := unsupportedUpdatePlatform(); err != nil {
		return u.Status(), err
	}
	st := u.status()
	if !st.Updatable {
		return st, st.blocked
	}
	lock, err := u.begin(ctx, st)
	if err != nil {
		return st, err
	}
	defer lock.Unlock()
	if err := u.prepare(ctx, st); err != nil {
		rec, notices := st.Recovered, st.Notices
		*st = *u.status()
		st.Recovered, st.Notices = rec, notices
		return st, err
	}
	// Keep what the source answered: it can be older than what an earlier check was told by the other source, and the
	// manager would go on offering a version that cannot be had.
	*st = *u.finish(st)
	if st.PreparedVersion != "" {
		st.Message = displayVersion(st.PreparedVersion) + " 已下载并核对好，可以安装"
	}
	return st, nil
}

// prepare stages the latest version unless it is not newer or already staged; st gets the check.
func (u *Updater) prepare(ctx context.Context, st *Status) error {
	if phaseOf(u.l.readState()) == phaseSwapping {
		return errs.New(errs.Busy, "上一次换上还没收尾，请稍后再试")
	}
	if v, ok := u.l.stagedVersion(); ok && !u.onChannel(v) {
		u.l.abortStaging("准备好的是预览版，这个根目录现在只用正式版")
	}
	u, err := u.forNetwork()
	if err != nil {
		return err
	}
	r, err := u.pick(ctx, st)
	if err != nil {
		return err
	}
	if r == nil {
		if _, damaged := damagedVersion(u.Root); damaged {
			return errRepairUnavailable()
		}
		return nil
	}
	if v, ok := u.l.stagedVersion(); ok && v == r.version {
		return nil
	}
	if err := u.checkSpace(); err != nil {
		return err
	}
	// The package source may fall back to GitHub. Verify the whole old
	// receipt at most once in this Prepare, before fetching a known Next-only
	// payload. The subsequent install must still verify under swap locks.
	fullClassicChecked := false
	checkClassic := func(r *release) error {
		if r.nextOnly && !fullClassicChecked {
			if _, err := u.checkKnownClassicSource(ctx, retainedFull); err != nil {
				return err
			}
			fullClassicChecked = true
		}
		return nil
	}
	if err := checkClassic(r); err != nil {
		return err
	}
	err = u.stage(ctx, r, st)
	if err != nil && r.source == SourceMirrorChyan && errs.CodeOf(err) == errs.UpdateRejected {
		note := "Mirror 酱的包核对不过，改从 GitHub 下载"
		if r.incremental {
			note = "Mirror 酱的增量包核对不过，改从 GitHub 下载"
		}
		note = fmt.Sprintf("%s：%s", note, download.PublicReason(err))
		u.Log.Warnf("%s", note)
		u.Log.Infof("%s", errs.LogText(err))
		st.Notices = append(st.Notices, note)
		gh, gerr := u.githubNewer(ctx)
		if gerr != nil {
			return gerr
		}
		if err := checkClassic(gh); err != nil {
			return err
		}
		err = u.stage(ctx, gh, st)
	}
	return err
}

// pick is AUTO-MAS _pick_package: the release to download, nil when nothing is newer. MirrorChyan with the CDK when
// that is the choice, GitHub otherwise or as the fallback.
func (u *Updater) pick(ctx context.Context, st *Status) (*release, error) {
	set := u.settings()
	local, haveLocal := LocalVersion(u.Root)
	_, damaged := damagedVersion(u.Root)
	newer := func(r *release) bool { return u.Offers(r.version) }
	if set.Source == SourceMirrorChyan && set.HasCDK() {
		var base *Version
		// Native updates need a full package. Asking for a download
		// URL already counts against the CDK, even if the package is unusable.
		if haveLocal && !u.nativeUpdates() && patchBaseOK(u.Root, local) {
			base = &local
		}
		r, err := u.mirrorLatest(ctx, set.CDK(), base)
		if cause := ctx.Err(); err != nil && cause != nil {
			return nil, errs.Wrap(errs.Canceled, cause, "已取消")
		}
		var me *mirrorError
		switch {
		case err == nil && r.url != "" && newer(r):
			u.fillLatest(st, r)
			if err := u.releaseChecks(ctx, r); err != nil {
				return nil, err
			}
			return r, nil
		case err == nil && !newer(r) && !damaged: // a damaged root still asks GitHub, which may be ahead
			u.fillLatest(st, r)
			return nil, nil
		case errors.As(err, &me) && me.Code != 8001:
			note := me.Msg
			if !strings.Contains(note, "Mirror 酱") {
				note = "Mirror 酱：" + note
			}
			st.Notices = append(st.Notices, note+"，改从 GitHub 下载")
			u.Log.Warnf("%s，改从 GitHub 下载", note)
		}
	}
	r, err := u.githubLatest(ctx)
	if err != nil {
		hint := "（更新源选的是 GitHub）"
		if set.Source == SourceMirrorChyan {
			hint = "（没有填 Mirror 酱 CDK 时只能从 GitHub 下载）"
			if set.HasCDK() {
				hint = ""
			}
		}
		st.CheckError = errs.As(err).Message
		if errors.Is(err, errGitHubToken) {
			return nil, err
		}
		return nil, errs.Wrap(errs.As(err).Code, err, errs.As(err).Message+hint).WithAdvice(errs.As(err).Advice)
	}
	u.fillLatest(st, r)
	if !newer(r) {
		return nil, nil
	}
	if err := u.releaseChecks(ctx, r); err != nil {
		return nil, err
	}
	return r, nil
}

// githubNewer is githubLatest, which must be newer than the root's.
func (u *Updater) githubNewer(ctx context.Context) (*release, error) {
	r, err := u.githubLatest(ctx)
	if err != nil {
		return nil, err
	}
	if !u.Offers(r.version) {
		local, ok := LocalVersion(u.Root)
		if !ok {
			local, _ = damagedVersion(u.Root)
		}
		return nil, sourceError("GitHub 上的最新版本是 %s，不比装着的 %s 新", r.version.Display(), local.Display())
	}
	return r, u.releaseChecks(ctx, r)
}

// releaseChecks are the "this release cannot be installed" checks that need only the release's metadata (its
// machine line), run before anything is downloaded. The package's own contents are checked again when staging.
func (u *Updater) releaseChecks(ctx context.Context, r *release) error {
	if err := u.autoMASCheck(r); err != nil {
		return err
	}
	if err := u.minUpdaterCheck(r); err != nil {
		return err
	}
	if r.source == SourceGitHub && u.networkSettings != nil {
		if err := r.setGitHubRoutes(u.networkSettings.githubMirror); err != nil {
			return err
		}
	}
	if r.nextOnly {
		extra, err := u.checkKnownClassicSource(ctx, retainedCore)
		if err != nil {
			return err
		}
		return u.checkSpaceExtra(extra)
	}
	return nil
}

func (u *Updater) autoMASCheck(r *release) error {
	if u.Opt.AutoMASVersion == "" || r.minAutoMAS == "" {
		return nil
	}
	if versionLess(u.Opt.AutoMASVersion, r.minAutoMAS) {
		return errs.Newf(errs.NotReady, "%s 需要 AUTO-MAS %s 或更新的版本，请先更新 AUTO-MAS", r.version.Display(), r.minAutoMAS)
	}
	return nil
}

// The requirement refers to the installed ModAVD package, not the running manager.
// A missing package identity cannot satisfy a valid prerequisite.
func (u *Updater) minUpdaterCheck(r *release) error {
	if r.minUpdater == "" {
		return nil
	}
	if want, blocked := u.minimumUpdater(r.minUpdater); blocked {
		return errs.Newf(errs.NotReady, "这一版要求先升级到 %s 版或更新版本", want.Display()).
			WithAdvice(u.minimumUpdaterAdvice(want))
	}
	return nil
}

// RefreshUpdaterRequirement recomputes the prerequisite for the current root,
// including when the release metadata is carried forward from an earlier check.
func (u *Updater) RefreshUpdaterRequirement(st *Status) Version {
	st.UpdaterUpgradeRequired = false
	if !st.Updatable {
		return Version{} // Advice says what to do about NotUpdatableReason
	}
	st.Advice = ""
	if !st.UpdateAvailable || st.RequiredUpdater == "" {
		return Version{}
	}
	local, known := ParseVersion(st.CurrentVersion)
	if !known {
		local, known = damagedVersion(u.Root)
	}
	want, blocked := minUpdaterBlocked(local, known, st.RequiredUpdater)
	st.UpdaterUpgradeRequired = blocked
	if blocked {
		st.Advice = u.minimumUpdaterAdvice(want)
	}
	return want
}

func (u *Updater) minimumUpdaterAdvice(want Version) string {
	if linuxPackages {
		return fmt.Sprintf("%s。然后打开管理器，再更新到最新版", u.l.linuxByHand(linuxReleases+"/tag/"+want.String()))
	}
	if u.nativeUpdates() {
		return fmt.Sprintf("请先退出所有实例和管理器，从 ModAVD 发布页下载 %s 版 macOS ARM64 整包（https://github.com/ModAVD/ModAVD/releases/tag/%s），按该版本的说明手动升级后重试。独立管理器 ZIP 不能用作整包更新。", want.Display(), want.String())
	}
	if u.needsRetainedClassic() {
		if root.CurrentPlatform().Windows() && u.Root.NextOnlyPackage() {
			if classic, exists := u.Root.EmulatorBuild(); exists && !root.VerifyRetainedClassic(u.l.emulator(), u.Root.ManifestPath(), classic) {
				return classicOverlayAdvice
			}
		}
		return fmt.Sprintf("请从 ModAVD 发布页下载 %s 版整包 ZIP（https://github.com/ModAVD/ModAVD/releases/tag/%s）。关掉所有实例，从托盘菜单退出管理器，等半分钟。这个根目录里还有安卓 14 实例：要覆盖的这一版整包必须带经典引擎（发布说明会写明），只带新引擎的整包会让这些实例开不了机。然后删除原根目录中的 sdk\\emulator。把 ZIP 解压到原根目录并覆盖同名文件，重开管理器后再更新到最新版。", want.Display(), want.String())
	}
	// The 1.0 minimum is the dual-engine 0.54.x bridge; revisit these instructions if the minimum becomes Next-only.
	return fmt.Sprintf("请从 ModAVD 发布页下载 %s 版整包 ZIP（https://github.com/ModAVD/ModAVD/releases/tag/%s）。关掉所有实例，从托盘菜单退出管理器，等半分钟，再删除原根目录中的 sdk\\emulator。把 ZIP 解压到原根目录并覆盖同名文件，重开管理器后再更新到最新版。", want.Display(), want.String())
}

func (u *Updater) minimumUpdater(min string) (Version, bool) {
	local, ok := LocalVersion(u.Root)
	if !ok {
		// Damaged engine files do not change which package is installed.
		local, ok = damagedVersion(u.Root)
	}
	return minUpdaterBlocked(local, ok, min)
}

// minUpdaterBlocked is whether local must first reach min: the parsed minimum and true. A malformed or absent
// minimum blocks nothing. A preview has the updater of its release.
func minUpdaterBlocked(local Version, known bool, min string) (Version, bool) {
	if min == "" {
		return Version{}, false
	}
	want, ok := parseRelease(min)
	if !ok || (known && !local.Release().Less(want)) {
		return Version{}, false
	}
	return want, true
}

func (u *Updater) checkMetadata() error {
	if _, err := u.Root.ReadMetadata(); err != nil {
		return errs.WrapCause(errs.NotReady, err, "暂不能更新：%s").WithAdvice("请先恢复或修复实例清单（mas-avd.json），再运行更新")
	}
	return nil
}

var numRe = regexp.MustCompile(`[0-9]+`)

// versionLess compares the numbers of two dotted versions (5.8.0 < 5.10.0); pre-release tags are ignored.
func versionLess(a, b string) bool {
	x, y := numRe.FindAllString(a, 4), numRe.FindAllString(b, 4)
	for k := 0; k < max(len(x), len(y)); k++ {
		var p, q int
		if k < len(x) {
			p, _ = strconv.Atoi(x[k])
		}
		if k < len(y) {
			q, _ = strconv.Atoi(y[k])
		}
		if p != q {
			return p < q
		}
	}
	return false
}

var diskFree = host.DiskFree // tests replace it

func (u *Updater) checkSpace() error { return u.checkSpaceExtra(0) }

func (u *Updater) checkSpaceExtra(extra int64) error {
	if u.nativeUpdates() {
		return u.nativeCheckSpace()
	}
	free, err := diskFree(u.Root.Dir)
	if err != nil || free >= uint64(minFreeBytes+extra) {
		return nil
	}
	if extra > 0 {
		return errs.Newf(errs.PrecheckFailed, "%s 剩余空间 %.1f GB，整包更新和保留经典引擎约需 %.1f GB，请先清理", filepath.VolumeName(u.Root.Dir), float64(free)/(1<<30), float64(minFreeBytes+extra)/(1<<30))
	}
	return errs.Newf(errs.PrecheckFailed, "%s 剩余空间 %.1f GB，更新需临时使用约 %.1f GB，请先清理",
		filepath.VolumeName(u.Root.Dir), float64(free)/(1<<30), float64(minFreeBytes)/(1<<30))
}

func (u *Updater) checkCopyDiskSpace(extra int64) error {
	free, err := diskFree(u.Root.Dir)
	if err == nil && free < uint64(extra+(8<<20)) {
		return errs.Newf(errs.PrecheckFailed, "%s 剩余空间不足，保留经典引擎还需约 %.0f MB，请先清理", filepath.VolumeName(u.Root.Dir), float64(extra)/(1<<20))
	}
	return nil
}

// stage is AUTO-MAS _stage_release: preparing → download → unpack → verify → stage → staged; any failure goes back
// to idle with the reason (and drops a download that turned out bad). GitHub's full package is first tried by range
// (range.go: only the changed files); when that does not work the reason goes into st's notices and the whole
// package is downloaded.
func (u *Updater) stage(ctx context.Context, r *release, st *Status) (err error) {
	if r.assetName == "" || r.url == "" {
		return sourceError("%s 没有能下载的包", r.version.Display())
	}
	target := r.target()
	if err := u.l.beginStaging(target); err != nil {
		return errs.Wrap(errs.Internal, err, "无法准备更新文件夹").WithOutput(err.Error())
	}
	archive := ""
	defer func() {
		if err == nil {
			return
		}
		if archive != "" && errs.CodeOf(err) == errs.UpdateRejected {
			os.Remove(archive)
		}
		reason := errs.As(err).Message
		if errs.CodeOf(err) == errs.Canceled {
			reason = "被取消了，没做完"
		}
		u.l.abortStaging(reason)
	}()
	var files int
	var verified, mode string
	if u.rangeAllowed(r) {
		files, verified, err = u.stageByRange(ctx, r)
		var ru *rangeUnavailable
		switch {
		case err == nil:
			mode = "range"
		case errors.As(err, &ru):
			if len(r.githubRoutes) > 0 {
				break // A full download can still succeed without a user-visible warning.
			}
			note := rangeNotice(err)
			u.Log.Infof("%s", note)
			if !ru.normal {
				st.Notices = append(st.Notices, note)
			}
		default:
			return err
		}
	}
	if mode == "" {
		if archive, err = u.download(ctx, r); err != nil {
			return err
		}
		if r.incremental {
			u.step("extracting", "正在按增量包拼新版")
			files, err = u.l.buildPatchedPackage(u.Root, archive, r.base)
		} else {
			u.step("extracting", "正在解包")
			files, err = u.l.extractPackage(archive, r.topDir, nil)
		}
		if err != nil {
			return err
		}
		u.step("verifying", "正在按清单核对每个文件")
		if verified, err = u.l.verifyPackage(r.version, r.tag); err != nil {
			return err
		}
		mode = "full"
		if r.incremental {
			mode = "incremental"
		}
	}
	if _, _, _, err := u.packageRetention(r.nextOnly, r.minUpdater); err != nil {
		return err
	}
	if err := u.l.buildStage(r.version); err != nil {
		return err
	}
	if err := u.l.finishStaging(target, verified, files, mode); err != nil {
		return errs.Wrap(errs.Internal, err, "无法保存已准备好的更新记录").WithOutput(err.Error())
	}
	return nil
}

// Install brings the root to the latest version: prepares it when it is newer and not staged yet, then swaps it in
// (every instance off, no other program of the root running). Nothing newer and nothing staged: up to date.
func (u *Updater) Install(ctx context.Context) (*Status, error) {
	return u.install(ctx, false)
}

// InstallHandoff reuses a newer staged Windows package without asking a remote
// source again. The stage and installed version are still checked under the
// update lock, and swapIn retains all occupancy, image and recovery checks.
func (u *Updater) InstallHandoff(ctx context.Context) (*Status, error) {
	return u.install(ctx, root.CurrentPlatform().Windows())
}

func (u *Updater) install(ctx context.Context, handoff bool) (*Status, error) {
	if linuxPackages {
		return u.Status(), managerOnly()
	}
	if u.nativeUpdates() || u.Opt.PackagePath != "" || u.Opt.PackageSHA256 != "" {
		return u.nativeUpdate(ctx, true)
	}
	if err := unsupportedUpdatePlatform(); err != nil {
		return u.Status(), err
	}
	st := u.status()
	if !st.Updatable {
		return st, st.blocked
	}
	lock, err := u.begin(ctx, st)
	if err != nil {
		return st, err
	}
	defer lock.Unlock()
	var perr error
	staged, haveStaged := u.l.stagedVersion()
	if handoff && u.Opt.AutoMASVersion == "" && haveStaged && u.stagedUsable(staged) {
		if err := u.l.checkStaged(u.l.readState()); err != nil {
			return u.finish(st), err
		}
	} else {
		perr = u.prepare(ctx, st)
	}
	staged, haveStaged = u.l.stagedVersion()
	if perr != nil && !haveStaged {
		return u.finish(st), perr
	}
	if !haveStaged {
		out := u.finish(st)
		if out.Message == "" {
			out.Message = "已经是最新版本"
		}
		return out, nil
	}
	if !u.Offers(staged) {
		u.l.abortStaging("准备好的版本不比装着的新")
		out := u.finish(st)
		local, ok := LocalVersion(u.Root)
		if !ok {
			// A damaged root newer than the stage: the preparation above found nothing that repairs it.
			return out, cmp.Or(perr, errRepairUnavailable())
		}
		out.Message = "已经是最新版本（" + local.Display() + "）"
		return out, nil
	}
	// A refusal from the fresh check (a release note edited after staging) must not be swallowed by the staged copy.
	if err := u.recheckMinUpdater(st, staged); err != nil {
		return u.finish(st), err
	}
	if perr != nil {
		// the check failed but an earlier preparation is there: install that one
		u.Log.Warnf("查新版本没成（%s），装已经准备好的 %s", download.PublicReason(perr), staged.Display())
		u.Log.Infof("%s", errs.LogText(perr))
	}
	if err := ctx.Err(); err != nil {
		return u.finish(st), errs.Wrap(errs.Canceled, err, "已取消")
	}
	u.step("installing", "正在换上新版")
	version, err := u.swapIn(ctx)
	out := u.finish(st)
	if err != nil {
		if errs.CodeOf(err) == errs.Busy {
			return out, errs.Newf(errs.Busy, "%s 已下载并核对好，但现在不能换上：%s。处理好后再装就直接换上，不用重新下载",
				staged.Display(), errs.As(err).Message).WithOutput(errs.OutputOf(err)).WithAdvice(errs.As(err).Advice)
		}
		return out, err
	}
	out.Updated = true
	out.Message = "已更新到 " + displayVersion(version)
	if len(st.Notices) > 0 {
		out.Message += "（" + strings.Join(st.Notices, "；") + "）"
	}
	u.Log.Infof("%s", out.Message)
	return out, nil
}

// finish is the status after a step, keeping what the step learned (check, notices, recovery).
func (u *Updater) finish(st *Status) *Status {
	out := u.status()
	out.Checked, out.CheckError, out.LatestVersion, out.LatestSource = st.Checked, st.CheckError, st.LatestVersion, st.LatestSource
	out.LatestSize = st.LatestSize
	out.RequiredAutoMAS, out.ReleaseURL, out.Recovered, out.Notices = st.RequiredAutoMAS, st.ReleaseURL, st.Recovered, st.Notices
	out.RequiredUpdater, out.NextOnly = st.RequiredUpdater, st.NextOnly
	if latest, ok := ParseVersion(out.LatestVersion); ok {
		local, known := ParseVersion(out.CurrentVersion)
		out.UpdateAvailable = known && local.Less(latest) || !known && u.Offers(latest)
	}
	u.RefreshUpdaterRequirement(out)
	out.Message = st.Message
	return out
}

// configNamesNext is whether the instance's own config.ini points at the new engine's image, by the product's own
// rule (avd.ConfigEngine), ignoring case and path separators.
func configNamesNext(cfg *avd.Ini) bool {
	lower := avd.NewIni()
	for _, key := range []string{"target", "image.sysdir.1"} {
		lower.Set(key, strings.ToLower(strings.ReplaceAll(cfg.Value(key), "\\", "/")))
	}
	target, image := lower.Value("target"), lower.Value("image.sysdir.1")
	if target != "" && !strings.HasPrefix(target, "android-37") || image != "" && !strings.Contains(image, "android-37.0") {
		return false
	}
	return avd.ConfigEngine(lower) == engine.Next
}
