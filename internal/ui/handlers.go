package ui

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/buildinfo"
	"modavd/internal/components"
	"modavd/internal/emu"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Mutations run on a context the browser cannot cancel: a closed tab must not leave half-written instance files.
func detached(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }

// infoView is GET /api/info.
type infoView struct {
	Version            string       `json:"version"`
	Protocol           int          `json:"protocol"`
	APIVersion         int          `json:"api_version"`
	Root               emu.RootInfo `json:"root"`
	CustomResolution   bool         `json:"custom_resolution"`
	LiveScreenshots    bool         `json:"live_screenshots"`
	LiveTouch          bool         `json:"live_touch,omitempty"` // new-engine instances take fingers while they move
	BugReportSupported bool         `json:"bug_report_supported"`
	HostGPUSupported   bool         `json:"host_gpu_supported,omitempty"`
	GameSessions       bool         `json:"game_sessions,omitempty"`
	InstallNewPackage  bool         `json:"install_new_package,omitempty"`
	APKDialog          bool         `json:"apk_dialog,omitempty"`       // POST …/install/pick works here
	WindowStart        bool         `json:"window_start"`               // a start without headless opens a window now
	DesktopShortcut    bool         `json:"desktop_shortcut,omitempty"` // POST …/shortcut works here
}

func (s *server) handleInfo(w http.ResponseWriter, r *http.Request) {
	sessions := emu.GameSessionsSupported()
	writeJSON(w, http.StatusOK, infoView{
		Version:            buildinfo.Version,
		Protocol:           buildinfo.Protocol,
		APIVersion:         buildinfo.HTTPAPIVersion,
		Root:               s.mgr.RootInfo(),
		CustomResolution:   true,
		LiveScreenshots:    sharedMemoryScreenshots,
		LiveTouch:          sharedMemoryScreenshots && emu.CanTouch("next"),
		BugReportSupported: diagCheckBugReport() == nil,
		HostGPUSupported:   emu.HostGPUSupported(),
		GameSessions:       sessions && !HeadlessHost(),
		InstallNewPackage:  true,
		APKDialog:          apkDialog,
		WindowStart:        emu.WindowStartReady(s.root, sessions),
		DesktopShortcut:    s.shortcuts,
	})
}

func (s *server) handleList(w http.ResponseWriter, r *http.Request) {
	res, err := s.mgr.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	s.hub.storeList(res)
	writeJSON(w, http.StatusOK, withMemory(res))
}

func (s *server) handleGet(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.Info(r.Context(), i)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		StorageDir      string  `json:"storage_dir"`
		Language        *string `json:"language"`
		TimeZone        *string `json:"time_zone"`
		Title           *string `json:"title"`
		Index           *int    `json:"index"`
		Engine          *string `json:"engine"`
		MemoryMB        *int    `json:"memory_mb"`
		CPU             *int    `json:"cpu"`
		DataPartitionGB *int    `json:"data_partition_gb"`
		DataEncryption  *string `json:"data_encryption"`
		FPS             *int    `json:"fps"`
		Resolution      *int    `json:"resolution"`
		Width           *int    `json:"width"`
		Height          *int    `json:"height"`
		DPI             *int    `json:"dpi"`
		Orientation     *string `json:"orientation"`
		Count           *int    `json:"count"`
	}
	if !decode(w, r, &body) {
		return
	}
	size, err := avd.DisplayRequest(body.Resolution, body.Width, body.Height)
	if err != nil {
		writeError(w, err)
		return
	}
	req := emu.CreateRequest{StorageDir: body.StorageDir, Engine: engine.DefaultForHost(), Index: body.Index, MemoryMB: body.MemoryMB, CPU: body.CPU,
		Language: body.Language, TimeZone: body.TimeZone,
		DataPartitionGB: body.DataPartitionGB, DataEncryption: body.DataEncryption, FPS: body.FPS, Resolution: body.Resolution, Size: size,
		DPI: body.DPI, Orientation: body.Orientation}
	if body.Engine != nil && *body.Engine != "" { // "" is as good as omitted
		k, ok := engine.Parse(*body.Engine)
		if !ok {
			writeError(w, errs.Newf(errs.InvalidArgument, "未知引擎 %q（只能是 classic 或 next）", *body.Engine))
			return
		}
		req.Engine = k
	}
	// The engine choice (the preview mechanism, when one is behind it, and the
	// host) is enforced here as on the other entry points, before a job starts.
	if _, err := avd.NewInstanceSpec(req.Engine); err != nil {
		writeError(w, err)
		return
	}
	if body.Title != nil {
		req.Title = *body.Title
	}
	if body.Count != nil && (*body.Count < 1 || *body.Count > 9) {
		writeError(w, errs.Newf(errs.InvalidArgument, "count 要是 1–9 的整数，收到 %d", *body.Count))
		return
	}
	if body.Count != nil && *body.Count > 1 {
		if req.Index != nil {
			writeError(w, errs.New(errs.Usage, "一次新建几台时不能指定 index：按空闲编号的顺序取"))
			return
		}
		s.startCreateBatch(w, req, *body.Count)
		return
	}
	// The job is the instance's from the start (its card shows the progress): pick the index now when none is given.
	if req.Index == nil {
		indexes, err := s.mgr.FreeIndexesAt(1, req.StorageDir)
		if err != nil {
			writeError(w, err)
			return
		}
		req.Index = &indexes[0]
	}
	s.startCreateJob(w, *req.Index, req)
}

// handleResumeCreate runs the setup of an instance whose create failed again (emu create --resume).
func (s *server) handleResumeCreate(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok || !decode(w, r, &struct{}{}) {
		return
	}
	s.startCreateJob(w, i, emu.CreateRequest{Index: &i, Resume: true})
}

// startCreateJob: create sets the instance up with a headless boot of a few minutes (emu createinit.go), so it runs
// as a job with progress; a closed window waits for it.
func (s *server) startCreateJob(w http.ResponseWriter, i int, req emu.CreateRequest) {
	v, err := s.startJob(kindCreate, i, func(ctx context.Context, j *job, b backend) (any, error) {
		return s.create(ctx, j, b, req)
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, v)
}

func (s *server) create(ctx context.Context, j *job, b backend, req emu.CreateRequest) (any, error) {
	req.Progress = s.progressFn(j)
	s.hub.requestRefresh() // the new instance shows up as creating at once
	res, err := b.Create(ctx, req)
	s.hub.dropCached()
	s.hub.requestRefresh()
	return res, err
}

func (s *server) handleDeviceOptions(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	res, err := s.mgr.DeviceOptions(r.Context(), i)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body struct {
		Language        *string `json:"language"`
		TimeZone        *string `json:"time_zone"`
		Title           *string `json:"title"`
		Diagnostics     *bool   `json:"diagnostics"`
		MemoryMB        *int    `json:"memory_mb"`
		CPU             *int    `json:"cpu"`
		FPS             *int    `json:"fps"`
		Resolution      *int    `json:"resolution"`
		Width           *int    `json:"width"`
		Height          *int    `json:"height"`
		DPI             *int    `json:"dpi"`
		Orientation     *string `json:"orientation"`
		DataPartitionGB *int    `json:"data_partition_gb"`
		DataDiskAuto    bool    `json:"data_disk_auto"`
		BossKey         *string `json:"boss_key"`
		AppKeepalive    *bool   `json:"app_keepalive"`
		ShowWindowFPS   *bool   `json:"show_window_fps"`
		FrameGeneration *string `json:"frame_generation"`
		FrameMultiplier *int    `json:"frame_multiplier"`
		SuperResolution *string `json:"super_resolution"`
		NextTranslator  *string `json:"next_translator"`
		GraphicsBackend *string `json:"graphics_backend"`
		NextInstaller   *string `json:"next_installer"`
		HostGPU         *string `json:"host_gpu"`
		avd.DeviceNames
		DeviceProfile           *string         `json:"device_profile"`
		SmartMemoryOptimization *bool           `json:"smart_memory_optimization"`
		Sound                   json.RawMessage `json:"sound"` // a mode (always / window / off) or the boolean of older callers
	}
	if !decode(w, r, &body) {
		return
	}
	size, err := avd.DisplayRequest(body.Resolution, body.Width, body.Height)
	if err != nil {
		writeError(w, err)
		return
	}
	sound, err := avd.SoundModeJSON(body.Sound)
	if err != nil {
		writeError(w, err)
		return
	}
	frames := framegen.Change{Backend: body.FrameGeneration, Multiplier: body.FrameMultiplier, Upscale: body.SuperResolution}
	if body.Title == nil && body.MemoryMB == nil && body.CPU == nil && body.FPS == nil && body.Resolution == nil && size == nil && body.DPI == nil && body.Orientation == nil &&
		body.DataPartitionGB == nil && !body.DataDiskAuto && body.Diagnostics == nil && sound == nil && body.AppKeepalive == nil && body.SmartMemoryOptimization == nil && !body.DeviceNames.Changed() && body.DeviceProfile == nil && body.ShowWindowFPS == nil && !frames.Any() && body.NextTranslator == nil && body.NextInstaller == nil && body.GraphicsBackend == nil && body.HostGPU == nil && body.BossKey == nil && body.Language == nil && body.TimeZone == nil {
		writeError(w, errs.New(errs.Usage, "没有要改的设置").WithAdvice("至少给出 title、memory_mb、cpu、fps、resolution、dpi、orientation、data_partition_gb、data_disk_auto、language、time_zone、diagnostics、sound、app_keepalive、boss_key、smart_memory_optimization、device_profile、show_window_fps、frame_generation、frame_multiplier、super_resolution、next_translator、next_installer、graphics_backend、host_gpu 中的一项"))
		return
	}
	release, err := s.beginInstanceAction(kindSettings, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()
	res, err := s.mgr.Update(detached(r), i, emu.UpdateRequest{Title: body.Title, MemoryMB: body.MemoryMB, CPU: body.CPU,
		Language: body.Language, TimeZone: body.TimeZone,
		FPS: body.FPS, Resolution: body.Resolution, Size: size, DPI: body.DPI, Orientation: body.Orientation,
		DataPartitionGB: body.DataPartitionGB, DataDiskAuto: body.DataDiskAuto,
		Diagnostics: body.Diagnostics, BossKey: body.BossKey, Sound: sound, AppKeepalive: body.AppKeepalive, SmartMemoryOptimization: body.SmartMemoryOptimization, DeviceProfile: body.DeviceProfile, DeviceNames: body.DeviceNames, ShowWindowFPS: body.ShowWindowFPS, FrameGeneration: frames, NextTranslator: body.NextTranslator, NextInstaller: body.NextInstaller, GraphicsBackend: body.GraphicsBackend, HostGPU: body.HostGPU})
	if err != nil {
		writeError(w, err)
		return
	}
	s.hub.requestRefresh()
	if body.BossKey != nil && s.boss != nil {
		// the new key takes effect now: tried at once (shown on the settings page), registered by the next sync
		taken := s.boss.check(res.Instance.BossKey)
		s.kickBossKeys()
		writeJSON(w, http.StatusOK, struct {
			*emu.UpdateResult
			BossKeyTaken bool `json:"boss_key_taken"`
		}{res, taken})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) handleDiagnosticsPreview(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	result, err := s.mgr.PreviewDiagnostics(r.Context(), i)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) handleDelete(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	// URL.Query drops malformed fields. Never turn a malformed resume into
	// a normal deletion by silently discarding its guard.
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["confirm"]) != 1 || query.Get("confirm") != "1" {
		writeError(w, errs.Newf(errs.Usage, "删除实例 %d 要带 confirm=1", i).
			WithAdvice("删除会连同游戏数据一起删掉，确认后再发 DELETE /api/instances/"+r.PathValue("i")+"?confirm=1"))
		return
	}
	// emu refuses a running instance by its locks; a job of ours that has not taken them yet is refused here.
	release, err := s.beginInstanceAction(kindDelete, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()
	remove := s.mgr.Delete
	if mode, ok := query["resume_storage"]; ok {
		// Use the existing guarded parameter: older servers reject an
		// unknown value instead of silently treating it as a normal delete.
		id, local := strings.CutPrefix(query.Get("resume_storage"), "local.")
		attempt, pending := strings.CutPrefix(query.Get("resume_storage"), "pending.")
		switch {
		case len(mode) == 1 && mode[0] == "1":
			remove = s.mgr.ResumeStorageRemoval
		case len(mode) == 1 && local && isSHA256Hex(id):
			remove = func(ctx context.Context, i int) (*emu.DeleteResult, error) {
				return s.mgr.ResumeLocalRemoval(ctx, i, id)
			}
		case len(mode) == 1 && pending && isSHA256Hex(attempt):
			remove = func(ctx context.Context, i int) (*emu.DeleteResult, error) {
				return s.mgr.ResumePendingRemoval(ctx, i, attempt)
			}
		default:
			writeError(w, errs.New(errs.InvalidArgument, "继续删除的确认信息无效，请刷新实例列表后重试"))
			return
		}
	}
	res, err := remove(detached(r), i)
	if err != nil {
		// A failed deletion may have removed config.ini and left only a
		// recovery card. Refresh even though the request returned an error.
		s.hub.dropCached()
		s.hub.requestRefresh()
		writeError(w, err)
		return
	}
	s.dropInstanceCaches(i)
	writeJSON(w, http.StatusOK, res)
}

type forgetStorageResult struct {
	Index int `json:"index"`
}

func (s *server) handleForgetStorage(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body struct {
		Confirm bool `json:"confirm_forget_storage"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !body.Confirm {
		writeError(w, errs.Newf(errs.Usage, "仅移除实例 %d 的登记需要单独确认", i))
		return
	}
	release, err := s.beginInstanceAction(kindForgetStorage, i)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()
	if err := s.mgr.ForgetStorage(detached(r), i); err != nil {
		writeError(w, err)
		return
	}
	s.dropInstanceCaches(i)
	writeJSON(w, http.StatusOK, forgetStorageResult{Index: i})
}

func (s *server) dropInstanceCaches(i int) {
	s.shots.forget(i)
	s.hub.dropCached()
	s.hub.requestRefresh()
}

func (s *server) handleArrangeWindows(w http.ResponseWriter, r *http.Request) {
	count, err := s.mgr.ArrangeWindows(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Count int `json:"count"`
	}{count})
}

// handleClone is POST /api/instances/{i}/clone {"title","shared"}: copies the stopped instance into a new one (emu clone.go).
// The job is the source's (its card shows the copy's progress); the new instance shows up when it is done. emu
// refuses a running source and a volume without room; canceling the job removes the half-made copy.
func (s *server) handleClone(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body struct {
		Shared     bool   `json:"shared"`
		Title      string `json:"title"`
		StorageDir string `json:"storage_dir"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.respondJob(w)(s.startJob(kindClone, i, func(ctx context.Context, j *job, b backend) (any, error) {
		res, err := b.Clone(ctx, i, emu.CloneRequest{Shared: body.Shared, StorageDir: body.StorageDir, Title: body.Title, Progress: s.progressFn(j)})
		s.hub.dropCached()
		s.hub.requestRefresh()
		return res, err
	}))
}

// handleStart boots an instance, with its window unless {"headless": true} asks for none. One that runs already keeps the
// way it runs (emu: no switch while it runs).
//
// {"launch": "<package>[/<activity>]"} also opens that app once the instance is up (emu.StartOptions.Launch); a bad
// name is 400 before any job, an app that cannot be opened is in the result's app, the job still done.
func (s *server) handleStart(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body struct {
		Launch   *string `json:"launch"`
		Game     bool    `json:"game"`
		Headless bool    `json:"headless"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.respondJob(w)(s.startInstanceJob(i, body.Launch, body.Game, body.Headless))
}

// HeadlessHost reports whether the Linux manager has no display for either
// the browser or the emulator. --no-window only suppresses the manager window.
func HeadlessHost() bool {
	return root.CurrentPlatform().Headless()
}

// startsWithoutWindow: where the windows belong to a separate display program (macOS), an ordinary start runs in the
// background until that program is there. Like a Linux host without a display, it is not an error.
func startsWithoutWindow(rt engine.Runtime, displayReady bool) bool {
	return rt.UsesDisplaySession() && !displayReady
}

func startOptions(launch *string, game, supported, headless bool) (emu.StartOptions, error) {
	var target *emu.AppTarget
	if launch != nil {
		t, err := emu.ParseAppTarget(*launch)
		if err != nil {
			return emu.StartOptions{}, err
		}
		target = &t
	}
	if game && target == nil {
		return emu.StartOptions{}, errs.New(errs.InvalidArgument, "游戏会话需要带窗口启动并指定应用")
	}
	if game && (!supported || headless) {
		return emu.StartOptions{}, errs.New(errs.Unsupported, "当前环境不支持带窗口启动游戏")
	}
	return emu.StartOptions{Window: !headless, Headless: headless, Launch: target, Game: game}, nil
}

// startInstanceJob is the start job of instance i, with the app to open afterwards when launch is given (nil: none;
// an empty name is a bad name like any other, not "none").
func (s *server) startInstanceJob(i int, launch *string, game, headless bool) (jobView, error) {
	sessions := emu.GameSessionsSupported()
	opt, err := startOptions(launch, game, sessions, headless || HeadlessHost() || startsWithoutWindow(engine.Next.Runtime(), sessions))
	if err != nil {
		return jobView{}, err
	}
	return s.startJob(kindStart, i, func(ctx context.Context, j *job, b backend) (any, error) {
		opt.Progress = s.progressFn(j)
		res, err := startWithSession(ctx, b, i, opt)
		if err == nil && res != nil && (res.Game == nil || !res.Game.Interrupted) {
			// An interrupted game launch may have lost this boot's identity.
			// Refresh only after setup is complete on the intended guest.
			s.saveProxyPackagesAsync(b, i, packagesWait)
			s.refreshApps(i)
		}
		return res, err
	})
}

func (s *server) handleRestoreBridge(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok || !decode(w, r, &struct{}{}) {
		return
	}
	s.respondJob(w)(s.startJob(kindBridgeRestore, i, func(ctx context.Context, j *job, b backend) (any, error) {
		s.setProgress(j, jobProgress{Step: kindBridgeRestore, Message: "正在恢复执行桥…", Total: progressTotal})
		return b.RestoreBridge(ctx, i)
	}))
}

// stopGrace is how long 关机 can be taken back; the page draws its countdown for the same three seconds (app.css .drain).
var stopGrace = 3 * time.Second // shortened by tests

func (s *server) handleStop(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body struct {
		Force        bool `json:"force"`
		CancelCreate bool `json:"cancel_create"`
		Grace        bool `json:"grace"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.respondJob(w)(s.stopInstanceJob(i, body.Force, body.CancelCreate, body.Grace))
}

// stopInstanceJob is the stop job of instance i.
func (s *server) stopInstanceJob(i int, force, cancelCreate, grace bool) (jobView, error) {
	if runtime.GOOS == "windows" {
		if err := s.mgr.CheckBridgeRestart(i); err != nil {
			return jobView{}, err
		}
	}
	var first *jobProgress
	if grace {
		first = &jobProgress{Step: "grace", Message: fmt.Sprintf("实例 %d 将在 %d 秒后关机", i, int(stopGrace.Seconds())), Total: progressTotal}
	}
	return s.startJobAt(kindStop, i, first, func(ctx context.Context, j *job, b backend) (any, error) {
		if first != nil {
			// 关机 in the page can be taken back for a moment, by canceling this job. The wait is here, not in the page:
			// closing the window right after the click must not lose the shutdown.
			select {
			case <-ctx.Done():
				return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
			case <-time.After(stopGrace):
			}
		}
		opt := emu.StopOptions{Force: force, CancelCreate: cancelCreate}
		prepare := func() {
			s.stopStarts(ctx, j, i)
			s.setProgress(j, jobProgress{Step: "stop", Message: fmt.Sprintf("实例 %d 正在关机", i), Total: progressTotal})
			if !force {
				// Android is still reachable here. A short snapshot attempt must never hold up normal shutdown.
				s.saveProxyPackages(ctx, b, i, packagesSaveWait)
			}
		}
		if runtime.GOOS == "windows" {
			s.setProgress(j, jobProgress{Step: "stop", Message: fmt.Sprintf("实例 %d 正在准备关机", i), Total: progressTotal})
			// A cancellation before Stop takes the restart lock would release
			// the very lock that should reject this request.
			opt.BeforeShutdown = prepare
		} else {
			prepare()
		}
		res, err := b.Stop(ctx, i, opt)
		if err != nil {
			return nil, err
		}
		s.setProgress(j, jobProgress{Step: "done", Message: stopMessage(res), Done: progressTotal, Total: progressTotal})
		return res, nil
	})
}

func stopMessage(res *emu.StopResult) string {
	if res.Method == "already_offline" {
		return fmt.Sprintf("实例 %d 本来就没开机", res.Index)
	}
	return fmt.Sprintf("实例 %d 已关机（%.1f 秒）", res.Index, res.Seconds)
}

// respondJob answers a job request: 202 with the job, or the error.
func (s *server) respondJob(w http.ResponseWriter) func(jobView, error) {
	return func(v jobView, err error) {
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, v)
	}
}

// homepageURL is the project page the title bar opens in the default browser.
const homepageURL = "https://github.com/ModAVD/ModAVD"

// moduleSourceURL is where the source of the remote access module is. There is nothing to download: users build it themselves.
const moduleSourceURL = "https://github.com/ModAVD/ModAVDRemote"

// windowsFeatures is the program behind 「启用或关闭 Windows 功能」, in the folder of Windows itself.
func windowsFeatures() string {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "OptionalFeatures.exe")
}

func (s *server) handleOpen(w http.ResponseWriter, r *http.Request) {
	platform := root.CurrentPlatform()
	caps := platform.Capabilities()
	if !caps.OpenFolders {
		message := "当前平台暂不支持打开目录"
		if platform.Linux() {
			message = "在 Linux 上打开目录或主页需要桌面环境和 xdg-open"
		}
		writeError(w, errs.New(errs.Unsupported, message))
		return
	}
	var body struct {
		What  string `json:"what"`
		Index *int   `json:"index"`
		Job   string `json:"job"`
	}
	if !decode(w, r, &body) {
		return
	}
	var dir string
	switch body.What {
	case "homepage", "uncertified":
		// a fixed address, never one the page names
		url := homepageURL
		if body.What == "uncertified" {
			url = emu.PlayStoreUncertifiedURL // where a GSF ID is registered
		}

		if err := s.openPath(url); err != nil {
			writeError(w, errs.Wrap(errs.Internal, err, "默认浏览器未能打开网页").WithOutput(url+"\n"+err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
		return
	case "windows-features":
		// 组件 leads here while hardware virtualization is off; a fixed program of Windows, which asks for the rights itself
		if !caps.WindowsFeatures {
			writeError(w, errs.New(errs.Unsupported, "只有 Windows 有「启用或关闭 Windows 功能」"))
			return
		}
		if err := s.openPath(windowsFeatures()); err != nil {
			writeError(w, errs.Wrap(errs.Internal, err, "无法打开「启用或关闭 Windows 功能」").WithOutput(err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
		return
	case "module-source":
		// for the remote access module, which runs on Windows only
		if !caps.WindowsFeatures {
			writeError(w, errs.New(errs.Unsupported, "当前平台暂不支持远程访问模块"))
			return
		}
		if err := s.openPath(moduleSourceURL); err != nil {
			writeError(w, errs.Wrap(errs.Internal, err, "默认浏览器未能打开网页").WithOutput(moduleSourceURL+"\n"+err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
		return
	case "firewall":
		// for a phone that cannot reach this computer (手机访问)
		if !caps.WindowsFeatures {
			writeError(w, errs.New(errs.Unsupported, "当前平台暂不支持打开防火墙设置"))
			return
		}
		if err := s.firewall(); err != nil {
			writeError(w, errs.Wrap(errs.Internal, err, "无法打开 Windows 防火墙设置").WithOutput(err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
		return
	case "root":
		dir = s.root.Dir
	case "logs":
		dir = s.root.LogsDir()
		// a root that never booted has no logs folder yet; an empty one is what there is to see
		if err := os.MkdirAll(dir, 0o755); err != nil {
			writeError(w, errs.Wrap(errs.Internal, err, "无法创建日志文件夹").WithOutput(err.Error()))
			return
		}
	case "instance":
		if body.Index == nil {
			writeError(w, errs.New(errs.Usage, "打开实例文件夹要给 index"))
			return
		}
		if !root.ValidIndex(*body.Index) {
			writeError(w, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", *body.Index))
			return
		}
		dir = s.root.InstanceDir(*body.Index)
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			writeError(w, errs.Newf(errs.NotFound, "找不到实例 %d 的文件夹", *body.Index).WithOutput(dir))
			return
		}
	case "pictures":
		// where a screenshot was saved (zoom.go)
		d, why := s.picturesDir()
		if d == "" {
			writeError(w, noPictures(why))
			return
		}
		dir = d
	case "downloads":
		// where the window saves what the page exports (a key mapping, a macro)
		d, why := s.downloadsDir()
		if d == "" {
			writeError(w, errs.New(errs.NotFound, "找不到「下载」文件夹").WithOutput(why))
			return
		}
		dir = d
	case "collect-info":
		// only the folder of a problem package this manager made: the page names the job, never a path
		zip, err := s.collectZip(body.Job)
		if err != nil {
			writeError(w, err)
			return
		}
		dir = filepath.Dir(zip)
	default:
		writeError(w, errs.Newf(errs.InvalidArgument, "what 只能是 root、logs、instance、pictures、downloads、collect-info、homepage、uncertified、windows-features、firewall 或 module-source（给的是 %q）", body.What))
		return
	}
	if err := s.openPath(dir); err != nil {
		writeError(w, errs.Wrap(errs.Internal, err, "无法打开所选文件夹").WithOutput(dir+"\n"+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// collectZip is the problem package of a finished 收集问题信息 job (errs.NotFound when the job is not one, or the
// package is gone).
func (s *server) collectZip(id string) (string, error) {
	if id == "" {
		return "", errs.New(errs.Usage, "打开问题包所在文件夹要给 job（收集问题信息的任务 id）")
	}
	j, err := s.jobByID(id)
	if err != nil {
		return "", err
	}
	v := s.jobView(j)
	res, ok := v.Result.(*DiagCollectResult)
	if v.Kind != kindCollect || v.State != stateDone || !ok || res == nil || res.ZipPath == "" {
		return "", errs.Newf(errs.NotFound, "任务 %s 不是做完了的收集问题信息", id)
	}
	if st, err := os.Stat(res.ZipPath); err != nil || st.IsDir() {
		return "", errs.New(errs.NotFound, "找不到已生成的问题包").WithOutput(res.ZipPath)
	}
	return res.ZipPath, nil
}

func (s *server) handleComponents(w http.ResponseWriter, r *http.Request) {
	res, err := s.diag.Components(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	// Prefer Next when the host or the installed package only offers Next.
	name := r.URL.Query().Get("engine")
	if name == "" && s.root != nil && (engine.NextOnlyHost() || s.root.NextOnlyPackage()) {
		name = string(engine.Next)
	}
	if name != "" {
		k, ok := engine.Parse(name)
		if !ok {
			writeError(w, errs.Newf(errs.InvalidArgument, "未知引擎 %q（只能是 classic 或 next）", name))
			return
		}
		if _, err := avd.EngineSpec(k); err != nil {
			writeError(w, err)
			return
		}
		if k == engine.Next {
			res.Engine = string(k)
			res.Components = toDiagComponents(emu.ComponentStatuses(s.root.EngineComponents(string(k))))
			res.PlayStore = components.BuiltInPlayStore(s.root)
		}
	}
	writeJSON(w, http.StatusOK, res)
}

// handleLegacyComponents is what the 0.51 preview left in sdk\ and could be cleaned now.
func (s *server) handleLegacyComponents(w http.ResponseWriter, r *http.Request) {
	res, err := components.Legacy(s.root)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handlePruneLegacyComponents only removes items in the confirmed preview.
func (s *server) handlePruneLegacyComponents(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if !decode(w, r, &body) {
		return
	}
	res, err := components.PruneLegacyItems(s.root, body.IDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) handleComponentLicense(w http.ResponseWriter, r *http.Request) {
	source := components.LoadSourceSettings()
	if q := r.URL.Query(); q.Get("source") != "" || q.Get("mirror") != "" || len(q["mirror_urls"]) > 0 {
		urls := append([]string(nil), q["mirror_urls"]...)
		var err error
		source, err = componentSourceFromFields(q.Get("source"), q.Get("mirror"), urls)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	res, err := s.diag.License(r.Context(), source)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type componentSourceView struct {
	Source     string   `json:"source"`
	Mirror     string   `json:"mirror"`
	MirrorURLs []string `json:"mirror_urls"`
	Configured bool     `json:"configured"`
}

func componentSourceViewOf(s components.SourceSettings) componentSourceView {
	source := "auto"
	if len(s.MirrorURLs) > 0 {
		source = "custom"
	} else if s.Mirror != "" {
		source = s.Mirror
	}
	urls := append([]string{}, s.MirrorURLs...)
	return componentSourceView{Source: source, Mirror: s.Mirror, MirrorURLs: urls, Configured: s.Set}
}

func componentSourceFromFields(source, mirror string, urls []string) (components.SourceSettings, error) {
	source = strings.ToLower(strings.TrimSpace(source))
	mirror = strings.TrimSpace(mirror)
	switch source {
	case "auto":
		mirror, urls = "", nil
	case "googledownloads_cn", "tencent", "google":
		mirror, urls = source, nil
	case "custom":
		if len(urls) == 0 {
			return components.SourceSettings{}, errs.New(errs.Usage, "自定义组件下载源至少要有一个地址")
		}
		mirror = ""
	case "":
		if mirror == "" && len(urls) == 0 {
			return components.SourceSettings{}, errs.New(errs.Usage, "组件下载源必须给 source 或 mirror_urls")
		}
	default:
		return components.SourceSettings{}, errs.Newf(errs.InvalidArgument, "组件下载源只能是 auto、googledownloads_cn、tencent、google 或 custom，收到「%s」", source)
	}
	return components.SourceSettings{Mirror: mirror, MirrorURLs: urls, Set: true}, nil
}

func (s *server) handleComponentSource(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, componentSourceViewOf(components.LoadSourceSettings()))
		return
	}
	var body struct {
		Source     string   `json:"source"`
		Mirror     string   `json:"mirror"`
		MirrorURLs []string `json:"mirror_urls"`
	}
	if !decode(w, r, &body) {
		return
	}
	source, err := componentSourceFromFields(body.Source, body.Mirror, body.MirrorURLs)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := components.SaveSourceSettings(source.Mirror, source.MirrorURLs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, componentSourceViewOf(saved))
}

func (s *server) handleComponentsFetch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AcceptLicense *bool    `json:"accept_license"`
		Source        string   `json:"source"`
		Mirror        string   `json:"mirror"`
		MirrorURLs    []string `json:"mirror_urls"`
		LicenseSHA256 string   `json:"license_sha256"`
		PlayStore     bool     `json:"play_store"` // also the optional Google Play Store
		Engine        *string  `json:"engine"`     // omitted: Android 17
	}
	if !decode(w, r, &body) {
		return
	}
	kind := engine.DefaultForHost()
	if body.Engine != nil && *body.Engine != "" {
		var ok bool
		kind, ok = engine.Parse(*body.Engine)
		if !ok {
			writeError(w, errs.Newf(errs.InvalidArgument, "未知引擎 %q（只能是 classic 或 next）", *body.Engine))
			return
		}
	}
	if _, err := avd.NewInstanceSpec(kind); err != nil {
		writeError(w, err)
		return
	}
	if body.PlayStore && root.CurrentPlatform().Windows() {
		writeError(w, errs.New(errs.Usage, root.ClassicImageDownloadRetired))
		return
	}
	if body.AcceptLicense == nil || !*body.AcceptLicense {
		writeError(w, errs.New(errs.Usage, "补全组件必须明确同意许可协议").WithAdvice("先阅读许可协议，再发送 accept_license: true"))
		return
	}
	// the consent is to the text the dialog showed: GET /api/components/license gave its SHA-256, and the fetch stops
	// when the mirror now serves another one
	if !isSHA256Hex(body.LicenseSHA256) {
		writeError(w, errs.New(errs.Usage, "补全组件要带上看过的许可协议的 license_sha256").
			WithAdvice("先用 GET /api/components/license 取许可协议（和这次一样的下载源），把它的 license_sha256 原样带上"))
		return
	}
	source := components.LoadSourceSettings()
	if body.Source != "" || body.Mirror != "" || len(body.MirrorURLs) > 0 {
		var err error
		source, err = componentSourceFromFields(body.Source, body.Mirror, body.MirrorURLs)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	engineNext := kind == engine.Next
	playStore := body.PlayStore && !engineNext
	v, err := s.startRootJob(kindComponents, func(ctx context.Context, j *job, _ backend) (any, error) {
		return s.jobDiag(j).Fetch(ctx, true, playStore, engineNext, source, body.LicenseSHA256, func(p DiagProgress) { s.setDiagProgress(j, p) })
	})
	s.respondJob(w)(v, err)
}

// jobDiag is the diagnostic backend of one job: its messages are the job's (file log tagged with the job id, the
// job's lines in the event stream, warnings), like the instance backend startJob gives the other jobs.
func (s *server) jobDiag(j *job) diagBackend {
	return s.newDiag(logx.New(s.jobLogSink(j)))
}

func isSHA256Hex(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func (s *server) handleDiagCollect(w http.ResponseWriter, r *http.Request) {
	var body DiagCollectOptions
	if !decode(w, r, &body) {
		return
	}
	for _, index := range body.Instances {
		if !root.ValidIndex(index) {
			writeError(w, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", index))
			return
		}
	}
	if body.BugReport {
		if err := diagCheckBugReport(); err != nil {
			writeError(w, err)
			return
		}
	}
	v, err := s.startRootJob(kindCollect, func(ctx context.Context, j *job, _ backend) (any, error) {
		return s.jobDiag(j).Collect(ctx, body, func(p DiagProgress) { s.setDiagProgress(j, p) })
	})
	s.respondJob(w)(v, err)
}

func (s *server) handleReportConfig(w http.ResponseWriter, r *http.Request) {
	text, err := s.diag.ReportConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Text string `json:"text"`
	}{text})
}

func (s *server) handleCheck(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, errs.New(errs.InvalidArgument, "检查参数不合法"))
		return
	}
	// The check is the host's and the root's, the same for every instance: host memory is not checked.
	refresh := query.Get("refresh") == "1"
	writeResult := func(res *emu.CheckResult) { writeJSON(w, http.StatusOK, res) }
	asked := time.Now()
	c := &s.check
	if err := c.lock(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	defer c.unlock()
	// A refresh may share a refresh that finished while it waited, but a normal
	// check may have reused the hardware probes' caches.
	c.mu.Lock()
	cached, cachedAt := c.res, c.at
	cachedRefreshed := c.refreshed
	generation := c.generation
	c.mu.Unlock()
	if cached != nil && (!refresh || (cachedRefreshed && cachedAt.After(asked))) {
		writeResult(cached)
		return
	}
	res, err := s.mgr.Check(r.Context(), emu.CheckOptions{Refresh: refresh})
	if err != nil {
		writeError(w, err)
		return
	}
	c.mu.Lock()
	if c.generation == generation {
		c.res, c.at, c.refreshed = res, time.Now(), refresh
	}
	c.mu.Unlock()
	writeResult(res)
}

// jobList is GET /api/jobs.
type jobList struct {
	Jobs []jobView `json:"jobs"`
}

func (s *server) handleJobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, jobList{s.listJobs()})
}

func (s *server) handleJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobByID(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.jobView(j))
}

func (s *server) handleCancel(w http.ResponseWriter, r *http.Request) {
	v, err := s.cancelJob(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// A CLI-backed job must use play. Passing Game to an older Start adapter
// would silently turn it into a plain start --launch.
func startWithSession(ctx context.Context, b backend, i int, opt emu.StartOptions) (*emu.StartResult, error) {
	if cli, ok := b.(interface {
		runCLIJSON(context.Context, []string, func(emu.Progress), any) error
	}); ok && opt.Game {
		if opt.Launch == nil || !opt.Window || opt.Headless {
			return nil, errs.New(errs.InvalidArgument, "游戏会话需要带窗口启动并指定应用")
		}
		args := []string{"play", strconv.Itoa(i), emu.FormatAppTarget(*opt.Launch)}
		if opt.WaitGame {
			args = append(args, "--wait")
		}
		if opt.Timeout > 0 {
			args = append(args, "--timeout="+strconv.Itoa(int((opt.Timeout-1)/time.Second)+1))
		}
		var result emu.StartResult
		if err := cli.runCLIJSON(ctx, args, opt.Progress, &result); err != nil {
			return nil, err
		}
		return &result, nil
	}
	return b.Start(ctx, i, opt)
}
