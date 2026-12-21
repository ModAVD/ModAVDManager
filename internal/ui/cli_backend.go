package ui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"modavd/internal/appproxy"
	"modavd/internal/buildinfo"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// cliBackend delegates all feasible backend methods to the root's packaged CLI
// (tools\modavd.exe on Windows, modavd on Unix) so the UI executes the CLI's
// logic rather than an in-process copy of emu.Manager.
// Only Serial, RootInfo, and AdbRun remain on managerBackend.
type cliBackend struct {
	managerBackend
	cliPath string
	log     *logx.Logger
}

var _ backend = cliBackend{}

const cliWaitDelay = 40 * time.Second

// cliCancelKillGrace is how long runCLIJSON waits after closing stdin before
// killing a child process that ignores MODAVD_CANCEL_ON_EOF=1.
var cliCancelKillGrace = 35 * time.Second

var (
	browseTimerDuration = 10 * time.Minute
	browseTimerAfter    = time.AfterFunc

	browseTimersMu sync.Mutex
	browseTimers   = map[browseTimerKey]*browseTimerEntry{}
)

type browseTimerKey struct {
	cliPath string
	rootDir string
	kind    string
	index   int
	install string
}

type browseTimerEntry struct {
	timer *time.Timer
}

func newDefaultBackend(r *root.Root, l *logx.Logger) backend {
	base := managerBackend{emu.New(r, l)}
	cliPath := findRootCLI(r.Dir)
	if cliPath == "" {
		return base
	}
	if !rootCLIMatchesManager(cliPath, l) {
		return base
	}
	return cliBackend{managerBackend: base, cliPath: cliPath, log: l}
}

// cliVersionChecks caches the version probe per CLI file (path, size, mtime), so a backend built for every job
// does not start modavd.exe each time.
var cliVersionChecks sync.Map // string -> bool

// rootCLIMatchesManager is false when the packaged CLI is a different version from this manager: its newer
// subcommands (free-index, device-options, ...) would all fail, so the manager keeps running them in-process.
func rootCLIMatchesManager(cliPath string, l *logx.Logger) bool {
	st, err := os.Stat(cliPath)
	if err != nil {
		return false
	}
	key := cliPath + "|" + strconv.FormatInt(st.Size(), 10) + "|" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	if v, ok := cliVersionChecks.Load(key); ok {
		return v.(bool)
	}
	ok := false
	v, err := realCLIVersion(cliPath)
	switch {
	case err != nil:
		if l != nil {
			l.Warnf("读不出 %s 的版本，管理器改在自己进程里执行操作: %v", cliPath, err)
		}
	case v != buildinfo.Version:
		if l != nil {
			l.Warnf("%s 的版本（%s）和管理器（%s）不一样，管理器改在自己进程里执行操作", cliPath, v, buildinfo.Version)
		}
	default:
		ok = true
	}
	cliVersionChecks.Store(key, ok)
	return ok
}

func findRootCLI(rootDir string) string {
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			filepath.Join(rootDir, "tools", "modavd.exe"),
			filepath.Join(rootDir, "modavd.exe"),
		}
	} else {
		candidates = []string{
			filepath.Join(rootDir, "modavd"),
			filepath.Join(rootDir, "tools", "modavd"),
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

type cliEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Advice  string            `json:"advice"`
		Details map[string]string `json:"details"`
	} `json:"error"`
}

type cliStderrProgress struct {
	Step             string        `json:"step"`
	Stage            string        `json:"stage"`
	Message          string        `json:"message"`
	Done             *int          `json:"done"`
	Total            *int          `json:"total"`
	Percent          *float64      `json:"percent"`
	CreateETA        emu.CreateETA `json:"create_eta"`
	DoneBytes        int64         `json:"done_bytes"`
	TotalBytes       int64         `json:"total_bytes"`
	Speed            float64       `json:"speed"`
	RemainingSeconds float64       `json:"remaining_seconds"`
	EstimateSeconds  int           `json:"estimate_seconds"`
}

type cliStderrEntry struct {
	Time     string             `json:"time"`
	Level    string             `json:"level"`
	Msg      string             `json:"msg"`
	Progress *cliStderrProgress `json:"progress"`
}

var cliProgressRE = regexp.MustCompile(`(?:新建中|复制中)\s+(\d+)%[：:]\s*(.+)`)

func ceilSeconds(d time.Duration) int {
	return max(1, int(math.Ceil(d.Seconds())))
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func formatSourceIndex(s gamesource.Source) string {
	if s.Install != "" {
		return strconv.Itoa(s.Index) + "@" + s.Install
	}
	return strconv.Itoa(s.Index)
}

func (b cliBackend) rootDir() string {
	if b.Manager != nil && b.Root != nil {
		return b.Root.Dir
	}
	return ""
}

func (b cliBackend) runCLIJSON(ctx context.Context, args []string, progress func(emu.Progress), out any) error {
	var fullArgs []string
	if dir := b.rootDir(); dir != "" {
		fullArgs = append(fullArgs, "--root="+dir)
	}
	fullArgs = append(fullArgs, "--json")
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, b.cliPath, fullArgs...)
	cmd.WaitDelay = cliWaitDelay
	cmd.Env = append(os.Environ(), "MODAVD_CANCEL_ON_EOF=1")
	host.HideConsoleCmd(cmd)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return errs.Wrap(errs.Internal, err, "创建命令行输入管道失败")
	}
	var closeStdinOnce sync.Once
	closeStdin := func() {
		closeStdinOnce.Do(func() {
			_ = stdinPipe.Close()
		})
	}
	defer closeStdin()

	var (
		killMu    sync.Mutex
		killTimer *time.Timer
		waitDone  atomic.Bool
	)
	cmd.Cancel = func() error {
		closeStdin()
		killMu.Lock()
		if !waitDone.Load() && killTimer == nil {
			killTimer = time.AfterFunc(cliCancelKillGrace, func() {
				if p := cmd.Process; p != nil {
					_ = p.Kill()
				}
			})
		}
		killMu.Unlock()
		return nil
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return errs.Wrap(errs.Internal, err, "创建命令行输出管道失败")
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return errs.Wrap(errs.Internal, err, "创建命令行错误管道失败")
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		return errs.Wrap(errs.LaunchFailed, err, "启动命令行工具失败: "+b.cliPath)
	}

	var stdout bytes.Buffer
	var stderrLines []string
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&stdout, stdoutPipe)
	}()
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderrPipe)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			stderrLines = append(stderrLines, line)
			b.handleStderrLine(line, progress)
		}
	}()

	wg.Wait()
	waitErr := cmd.Wait()
	killMu.Lock()
	waitDone.Store(true)
	if killTimer != nil {
		killTimer.Stop()
	}
	killMu.Unlock()

	var env cliEnvelope
	raw := bytes.TrimSpace(stdout.Bytes())
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &env); err == nil {
			if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
				if err := json.Unmarshal(env.Data, out); err != nil && env.OK {
					return errs.Wrap(errs.Internal, err, "解析命令行输出失败")
				}
			}
			if !env.OK {
				code := errs.Internal
				msg := "命令行执行失败"
				advice := ""
				var details map[string]string
				if env.Error != nil {
					if env.Error.Code != "" {
						code = env.Error.Code
					}
					if env.Error.Message != "" {
						msg = env.Error.Message
					}
					advice = env.Error.Advice
					details = env.Error.Details
				}
				e := errs.New(code, msg)
				if advice != "" {
					e = e.WithAdvice(advice)
				}
				if len(details) > 0 {
					e = errs.WithDetails(e, details)
				}
				return e
			}
			return nil
		}
	}

	if ctx.Err() != nil {
		return errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
	if waitErr != nil {
		msg := waitErr.Error()
		if len(stderrLines) > 0 {
			msg = stderrLines[len(stderrLines)-1]
		}
		return errs.Wrap(errs.Internal, waitErr, msg)
	}
	return nil
}

func (b cliBackend) handleStderrLine(line string, progress func(emu.Progress)) {
	var entry cliStderrEntry
	if json.Unmarshal([]byte(line), &entry) == nil && (entry.Level != "" || entry.Msg != "" || entry.Time != "" || entry.Progress != nil) {
		if b.log != nil && (entry.Msg != "" || entry.Level != "") {
			switch strings.ToLower(entry.Level) {
			case "debug":
				b.log.Debugf("%s", entry.Msg)
			case "warn":
				b.log.Warnf("%s", entry.Msg)
			case "error":
				b.log.Errorf("%s", entry.Msg)
			default:
				b.log.Infof("%s", entry.Msg)
			}
		}
		if progress != nil && entry.Progress != nil {
			p := entry.Progress
			step := p.Step
			if step == "" {
				step = p.Stage
			}
			msg := p.Message
			if msg == "" {
				msg = entry.Msg
			}
			done, total := 0, 0
			if p.Done != nil {
				done = *p.Done
			}
			if p.Total != nil {
				total = *p.Total
			}
			if p.Done == nil && p.Total == nil && p.Percent != nil && *p.Percent >= 0 {
				done = int(math.Round(*p.Percent * 10))
				total = 1000
			}
			progress(emu.Progress{
				CreateETA:  p.CreateETA,
				Step:       step,
				Message:    msg,
				Done:       done,
				Total:      total,
				DoneBytes:  p.DoneBytes,
				TotalBytes: p.TotalBytes,
				Speed:      p.Speed,
				Remaining:  p.RemainingSeconds,
				Estimate:   p.EstimateSeconds,
			})
		}
		return
	}
	if b.log != nil {
		b.log.Infof("%s", line)
	}
	if progress != nil {
		if m := cliProgressRE.FindStringSubmatch(line); len(m) == 3 {
			if pct, err := strconv.Atoi(m[1]); err == nil {
				progress(emu.Progress{Done: pct * 10, Total: 1000, Message: strings.TrimSpace(m[2])})
			}
		}
	}
}

// ---- shared package-level browse timer registry ---------------------------------------------------------------

func (b cliBackend) browseKey(source gamesource.Source) browseTimerKey {
	return browseTimerKey{
		cliPath: b.cliPath,
		rootDir: b.rootDir(),
		kind:    source.Kind,
		index:   source.Index,
		install: source.Install,
	}
}

func (b cliBackend) refreshBrowseTimer(source gamesource.Source) {
	if source.Kind != "modavd" {
		return
	}
	key := b.browseKey(source)
	entry := &browseTimerEntry{}
	browseTimersMu.Lock()
	if prev := browseTimers[key]; prev != nil && prev.timer != nil {
		prev.timer.Stop()
	}
	browseTimers[key] = entry
	entry.timer = browseTimerAfter(browseTimerDuration, func() {
		browseTimersMu.Lock()
		if browseTimers[key] != entry {
			browseTimersMu.Unlock()
			return
		}
		delete(browseTimers, key)
		browseTimersMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		b.endSourceBrowseCLI(ctx, source)
	})
	browseTimersMu.Unlock()
}

func (b cliBackend) cancelBrowseTimer(source gamesource.Source) {
	if source.Kind != "modavd" {
		return
	}
	key := b.browseKey(source)
	browseTimersMu.Lock()
	if prev := browseTimers[key]; prev != nil {
		if prev.timer != nil {
			prev.timer.Stop()
		}
		delete(browseTimers, key)
	}
	browseTimersMu.Unlock()
}

func (b cliBackend) endSourceBrowseCLI(ctx context.Context, source gamesource.Source) {
	if source.Kind != "modavd" {
		return
	}
	_ = b.runCLIJSON(ctx, []string{"game-browse-end", "--", source.Kind, formatSourceIndex(source)}, nil, nil)
}

// ---- game import & browsing ------------------------------------------------------------------------------------

func (b cliBackend) SourcePlayers(ctx context.Context, target int) ([]gamesource.Player, error) {
	args := []string{"game-sources"}
	if target >= 0 {
		args = append(args, "--target="+strconv.Itoa(target))
	}
	var res []gamesource.Player
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func (b cliBackend) BrowseSourceApps(ctx context.Context, source gamesource.Source, target int) ([]emu.ImportApp, error) {
	args := []string{"game-apps", "--names", "--keep-browse"}
	if target >= 0 {
		args = append(args, "--target="+strconv.Itoa(target))
	}
	args = append(args, "--", source.Kind, formatSourceIndex(source))
	var res []emu.ImportApp
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	b.refreshBrowseTimer(source)
	return res, nil
}

func (b cliBackend) SourcePackages(ctx context.Context, source gamesource.Source) ([]string, error) {
	args := []string{"game-apps", "--", source.Kind, formatSourceIndex(source)}
	var res []string
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func (b cliBackend) SourceApps(ctx context.Context, source gamesource.Source, target int) ([]emu.ImportApp, error) {
	args := []string{"game-apps", "--keep-browse"}
	if target >= 0 {
		args = append(args, "--target="+strconv.Itoa(target))
	}
	args = append(args, "--", source.Kind, formatSourceIndex(source))
	var res []emu.ImportApp
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	b.refreshBrowseTimer(source)
	return res, nil
}

func (b cliBackend) SourceFiles(ctx context.Context, source gamesource.Source, pkg, sub string, target int) ([]emu.ResourceEntry, error) {
	args := []string{"game-files", "--keep-browse"}
	if target >= 0 {
		args = append(args, "--target="+strconv.Itoa(target))
	}
	args = append(args, "--", source.Kind, formatSourceIndex(source), pkg)
	if sub != "" {
		args = append(args, sub)
	}
	var res []emu.ResourceEntry
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	b.refreshBrowseTimer(source)
	return res, nil
}

func (b cliBackend) EndSourceBrowse(ctx context.Context, source gamesource.Source) {
	b.cancelBrowseTimer(source)
	b.endSourceBrowseCLI(ctx, source)
}

func (b cliBackend) ImportGames(ctx context.Context, target int, source gamesource.Source, games []emu.ImportGame, progress func(emu.Progress)) ([]emu.GameImportResult, error) {
	b.cancelBrowseTimer(source)
	b.cancelBrowseTimer(gamesource.Source{Kind: "modavd", Index: target})

	gamesJSON, err := json.Marshal(games)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "编码游戏列表失败")
	}
	args := []string{"import-game", "--games-json=" + string(gamesJSON), "--", source.Kind, formatSourceIndex(source), strconv.Itoa(target)}
	var res []emu.GameImportResult
	err = b.runCLIJSON(ctx, args, progress, &res)
	return res, err
}

func (b cliBackend) EstimateImportGames(ctx context.Context, target int, source gamesource.Source, games []emu.ImportEstimateGame) (emu.ImportEstimate, error) {
	gamesJSON, err := json.Marshal(games)
	if err != nil {
		return emu.ImportEstimate{}, errs.Wrap(errs.Internal, err, "编码游戏列表失败")
	}
	args := []string{"game-estimate", "--games-json=" + string(gamesJSON)}
	if target >= 0 {
		args = append(args, "--target="+strconv.Itoa(target))
	}
	args = append(args, "--", source.Kind, formatSourceIndex(source))
	var res emu.ImportEstimate
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return emu.ImportEstimate{}, err
	}
	return res, nil
}

// ---- instance queries, creation, settings, lifecycle ----------------------------------------------------------

func (b cliBackend) List(ctx context.Context) (*emu.ListResult, error) {
	return b.managerBackend.List(ctx)
}

func (b cliBackend) Info(ctx context.Context, i int) (*emu.InstanceInfo, error) {
	var res emu.InstanceInfo
	if err := b.runCLIJSON(ctx, []string{"info", strconv.Itoa(i)}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) Create(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
	args := []string{"create"}
	if req.Resume {
		if req.Index == nil {
			return nil, errs.New(errs.InvalidArgument, "resume 缺少实例编号")
		}
		args = append(args, "--resume="+strconv.Itoa(*req.Index))
	} else {
		if req.Index != nil {
			args = append(args, "--index="+strconv.Itoa(*req.Index))
		}
		if req.Title != "" {
			args = append(args, "--title="+req.Title)
		}
		if req.MemoryMB != nil {
			args = append(args, "--memory="+strconv.Itoa(*req.MemoryMB))
		}
		if req.CPU != nil {
			args = append(args, "--cpu="+strconv.Itoa(*req.CPU))
		}
		if req.DataPartitionGB != nil {
			args = append(args, "--data-gb="+strconv.Itoa(*req.DataPartitionGB))
		}
		if req.DataEncryption != nil && *req.DataEncryption != "" {
			args = append(args, "--data-encryption="+*req.DataEncryption)
		}
		if req.FPS != nil {
			args = append(args, "--fps="+strconv.Itoa(*req.FPS))
		}
		if req.Resolution != nil {
			args = append(args, "--resolution="+strconv.Itoa(*req.Resolution))
		}
		if req.DPI != nil {
			if *req.DPI == 0 {
				args = append(args, "--dpi=auto")
			} else {
				args = append(args, "--dpi="+strconv.Itoa(*req.DPI))
			}
		}
		if req.Orientation != nil && *req.Orientation != "" {
			args = append(args, "--orientation="+*req.Orientation)
		}
		if req.Language != nil && *req.Language != "" {
			args = append(args, "--language="+*req.Language)
		}
		if req.TimeZone != nil && *req.TimeZone != "" {
			args = append(args, "--timezone="+*req.TimeZone)
		}
		if req.Engine != "" {
			args = append(args, "--engine="+string(req.Engine))
		}
		if req.NoBridge {
			args = append(args, "--no-bridge")
		}
		if req.StockInstaller {
			args = append(args, "--stock-installer")
		}
		if req.Timeout > 0 {
			args = append(args, "--timeout="+strconv.Itoa(ceilSeconds(req.Timeout)))
		}
	}
	var res emu.InstanceInfo
	if err := b.runCLIJSON(ctx, args, req.Progress, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) FreeIndex() (int, error) {
	var res struct {
		Index int `json:"index"`
	}
	if err := b.runCLIJSON(context.Background(), []string{"free-index"}, nil, &res); err != nil {
		return 0, err
	}
	return res.Index, nil
}

func (b cliBackend) FreeIndexes(n int) ([]int, error) {
	var res struct {
		Indexes []int `json:"indexes"`
	}
	if err := b.runCLIJSON(context.Background(), []string{"free-index", "--count=" + strconv.Itoa(n)}, nil, &res); err != nil {
		return nil, err
	}
	return res.Indexes, nil
}

func (b cliBackend) CreateSpaceError() error {
	return b.runCLIJSON(context.Background(), []string{"create-space-check"}, nil, nil)
}

func (b cliBackend) DeviceOptions(ctx context.Context, i int) (*emu.DeviceOptions, error) {
	var res emu.DeviceOptions
	if err := b.runCLIJSON(ctx, []string{"device-options", strconv.Itoa(i)}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) Update(ctx context.Context, i int, req emu.UpdateRequest) (*emu.UpdateResult, error) {
	if req.DataDiskAuto && req.DataPartitionGB != nil {
		return nil, errs.New(errs.InvalidArgument, "数据盘只能二选一：自动扩盘，或者指定大小")
	}
	args := []string{"set", strconv.Itoa(i)}
	if req.Title != nil {
		args = append(args, "--title="+*req.Title)
	}
	if req.MemoryMB != nil {
		args = append(args, "--memory="+strconv.Itoa(*req.MemoryMB))
	}
	if req.CPU != nil {
		args = append(args, "--cpu="+strconv.Itoa(*req.CPU))
	}
	if req.FPS != nil {
		args = append(args, "--fps="+strconv.Itoa(*req.FPS))
	}
	if req.Resolution != nil {
		args = append(args, "--resolution="+strconv.Itoa(*req.Resolution))
	}
	if req.DPI != nil {
		if *req.DPI == 0 {
			args = append(args, "--dpi=auto")
		} else {
			args = append(args, "--dpi="+strconv.Itoa(*req.DPI))
		}
	}
	if req.Orientation != nil {
		args = append(args, "--orientation="+*req.Orientation)
	}
	if req.DataDiskAuto {
		args = append(args, "--data-gb=auto")
	} else if req.DataPartitionGB != nil {
		args = append(args, "--data-gb="+strconv.Itoa(*req.DataPartitionGB))
	}
	if req.Language != nil {
		args = append(args, "--language="+*req.Language)
	}
	if req.TimeZone != nil {
		args = append(args, "--timezone="+*req.TimeZone)
	}
	if req.Diagnostics != nil {
		args = append(args, "--diagnostics="+onOff(*req.Diagnostics))
	}
	if req.Sound != nil {
		args = append(args, "--sound="+string(*req.Sound))
	}
	if req.AppKeepalive != nil {
		args = append(args, "--app-keepalive="+onOff(*req.AppKeepalive))
	}
	if req.BossKey != nil {
		args = append(args, "--boss-key="+*req.BossKey)
	}
	if req.ShowWindowFPS != nil {
		args = append(args, "--show-window-fps="+onOff(*req.ShowWindowFPS))
	}
	if req.DeviceProfile != nil {
		args = append(args, "--device-profile="+*req.DeviceProfile)
	}
	if req.SmartMemoryOptimization != nil {
		args = append(args, "--smart-memory-optimization="+onOff(*req.SmartMemoryOptimization))
	}
	var res emu.UpdateResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) PreviewDiagnostics(ctx context.Context, i int) (*emu.DiagnosticsPreview, error) {
	var res emu.DiagnosticsPreview
	if err := b.runCLIJSON(ctx, []string{"diagnostics-preview", strconv.Itoa(i)}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) Delete(ctx context.Context, i int) (*emu.DeleteResult, error) {
	var res emu.DeleteResult
	if err := b.runCLIJSON(ctx, []string{"delete", strconv.Itoa(i), "--yes"}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) Clone(ctx context.Context, i int, req emu.CloneRequest) (*emu.CloneResult, error) {
	args := []string{"clone", strconv.Itoa(i)}
	if req.Title != "" {
		args = append(args, "--title="+req.Title)
	}
	var res emu.CloneResult
	if err := b.runCLIJSON(ctx, args, req.Progress, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) Start(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
	args := []string{"start", strconv.Itoa(i)}
	if opt.Window {
		args = append(args, "--window")
	} else if opt.Headless {
		args = append(args, "--headless")
	}
	if opt.Timeout > 0 {
		args = append(args, "--timeout="+strconv.Itoa(ceilSeconds(opt.Timeout)))
	}
	if opt.NoBridge {
		args = append(args, "--no-bridge")
	}
	if opt.Launch != nil {
		target := opt.Launch.Package
		if opt.Launch.Activity != "" {
			target += "/" + opt.Launch.Activity
		}
		args = append(args, "--launch="+target)
	}
	var res emu.StartResult
	if err := b.runCLIJSON(ctx, args, opt.Progress, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) RestoreBridge(ctx context.Context, i int) (*emu.StartResult, error) {
	var res emu.StartResult
	if err := b.runCLIJSON(ctx, []string{"bridge", strconv.Itoa(i), "restore", "--start-result"}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) Stop(ctx context.Context, i int, opt emu.StopOptions) (*emu.StopResult, error) {
	// BeforeShutdown must only run after the stop lock and bridge restart lock are held.
	// Keep this path in-process so a concurrent boot/bridge restart cannot be canceled early.
	if opt.BeforeShutdown != nil {
		return b.managerBackend.Stop(ctx, i, opt)
	}
	args := []string{"stop", strconv.Itoa(i)}
	if opt.Force {
		args = append(args, "--force")
	}
	if opt.CancelCreate {
		args = append(args, "--cancel-create")
	}
	var res emu.StopResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) CheckBridgeRestart(i int) error {
	return b.runCLIJSON(context.Background(), []string{"bridge", strconv.Itoa(i), "check-restart"}, nil, nil)
}

func (b cliBackend) StopTargets(ctx context.Context) ([]int, error) {
	var res struct {
		Targets []int `json:"targets"`
	}
	if err := b.runCLIJSON(ctx, []string{"stop", "--targets"}, nil, &res); err != nil {
		return nil, err
	}
	if res.Targets == nil {
		res.Targets = []int{}
	}
	return res.Targets, nil
}

func (b cliBackend) Check(ctx context.Context, opt emu.CheckOptions) (*emu.CheckResult, error) {
	args := []string{"check"}
	if opt.MemoryMB > 0 {
		args = append(args, "--memory="+strconv.Itoa(opt.MemoryMB))
	}
	if opt.Refresh {
		args = append(args, "--refresh")
	}
	var res emu.CheckResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) Shell(ctx context.Context, i int, command string, timeout time.Duration) (*emu.ShellResult, error) {
	args := []string{"shell", strconv.Itoa(i)}
	if timeout > 0 {
		args = append(args, "--timeout="+strconv.Itoa(ceilSeconds(timeout)))
	}
	args = append(args, "--", command)
	var res emu.ShellResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) InstallAPK(ctx context.Context, i int, apkPath string) (*emu.InstallResult, error) {
	var res emu.InstallResult
	if err := b.runCLIJSON(ctx, []string{"install", strconv.Itoa(i), "--", apkPath}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ---- disk ------------------------------------------------------------------------------------------------------

func (b cliBackend) DiskDetails(ctx context.Context, i int) (*emu.DiskDetailsResult, error) {
	var res emu.DiskDetailsResult
	if err := b.runCLIJSON(ctx, []string{"disk", strconv.Itoa(i), "details"}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) DiskCompact(ctx context.Context, i int) (*emu.DiskCompactResult, error) {
	var res emu.DiskCompactResult
	if err := b.runCLIJSON(ctx, []string{"disk", strconv.Itoa(i), "compact"}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) DiskReclaim(ctx context.Context, i int, opt emu.DiskReclaimOptions) (*emu.DiskReclaimResult, error) {
	args := []string{"disk", strconv.Itoa(i), "reclaim"}
	if opt.Yes {
		args = append(args, "--yes")
	}
	var res *emu.DiskReclaimResult
	err := b.runCLIJSON(ctx, args, opt.Progress, &res)
	return res, err
}

// ---- playstore, approot, kernelsu, gles32 ----------------------------------------------------------------------

func (b cliBackend) PlayStore(ctx context.Context, i int, action string) (*emu.PlayStoreResult, error) {
	var res emu.PlayStoreResult
	if err := b.runCLIJSON(ctx, []string{"playstore", strconv.Itoa(i), "--", action}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) PlayStoreCheck(i int, action string) error {
	return b.runCLIJSON(context.Background(), []string{"playstore", strconv.Itoa(i), "check", "--", action}, nil, nil)
}

func (b cliBackend) AppRoot(ctx context.Context, i int, action string) (*emu.AppRootStatus, error) {
	var res emu.AppRootStatus
	if err := b.runCLIJSON(ctx, []string{"app-root", strconv.Itoa(i), "--", action}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) PlayStoreGSFID(ctx context.Context, i int) (*emu.PlayStoreGSFIDResult, error) {
	var res emu.PlayStoreGSFIDResult
	if err := b.runCLIJSON(ctx, []string{"playstore", strconv.Itoa(i), "gsfid"}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) KernelSU(ctx context.Context, i int, action string, purge bool) (*emu.KernelSUResult, error) {
	args := []string{"ksu", strconv.Itoa(i)}
	if action == "uninstall" && purge {
		args = append(args, "--purge", "--yes")
	}
	args = append(args, "--", action)
	var res emu.KernelSUResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) KernelSUCheck(i int, action string) error {
	return b.runCLIJSON(context.Background(), []string{"ksu", strconv.Itoa(i), "check", "--", action}, nil, nil)
}

func (b cliBackend) KernelSUModules(ctx context.Context, i int) ([]emu.KernelSUModule, error) {
	var res struct {
		Index   int                  `json:"index"`
		Modules []emu.KernelSUModule `json:"modules"`
	}
	if err := b.runCLIJSON(ctx, []string{"ksu", strconv.Itoa(i), "modules"}, nil, &res); err != nil {
		return nil, err
	}
	if res.Modules == nil {
		res.Modules = []emu.KernelSUModule{}
	}
	return res.Modules, nil
}

func (b cliBackend) KernelSUInstallModules(ctx context.Context, i int, zipPaths []string, restart bool) (*emu.KernelSUModuleInstallResult, error) {
	args := []string{"ksu", strconv.Itoa(i), "module", "install"}
	if !restart {
		args = append(args, "--no-reboot")
	}
	args = append(args, "--")
	args = append(args, zipPaths...)
	var res emu.KernelSUModuleInstallResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) KernelSURemoveModule(ctx context.Context, i int, id string, restart bool) (*emu.KernelSUModuleRemoveResult, error) {
	args := []string{"ksu", strconv.Itoa(i), "module", "remove"}
	if !restart {
		args = append(args, "--no-reboot")
	}
	args = append(args, "--", id)
	var res emu.KernelSUModuleRemoveResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) GLES32(ctx context.Context, i int, action string) (*emu.GLES32Result, error) {
	var res emu.GLES32Result
	if err := b.runCLIJSON(ctx, []string{"gles32", strconv.Itoa(i), "--", action}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) GLES32Check(i int, action string) error {
	return b.runCLIJSON(context.Background(), []string{"gles32", strconv.Itoa(i), "check", "--", action}, nil, nil)
}

// ---- per-app proxy ---------------------------------------------------------------------------------------------

func (b cliBackend) AppProxy(ctx context.Context, i int) (*emu.AppProxyResult, error) {
	return b.managerBackend.AppProxy(ctx, i)
}

func (b cliBackend) SetAppProxy(ctx context.Context, i int, c appproxy.Change) (*emu.AppProxyResult, error) {
	if c.Empty() {
		return nil, errs.New(errs.Usage, "没有要改的：on、off、--server、--apps、--add、--remove 至少给一项")
	}
	args := []string{"proxy", strconv.Itoa(i)}
	if c.Enabled != nil {
		args = append(args, onOff(*c.Enabled))
	}
	if c.Server != nil {
		if *c.Server == "" {
			args = append(args, "--clear")
		} else {
			args = append(args, "--server="+*c.Server)
		}
	}
	if c.Apps != nil {
		if len(*c.Apps) == 0 {
			args = append(args, "--apps=")
		} else {
			args = append(args, "--apps="+strings.Join(*c.Apps, ","))
		}
	}
	for _, a := range c.Add {
		args = append(args, "--add="+a)
	}
	for _, r := range c.Remove {
		args = append(args, "--remove="+r)
	}
	var res emu.AppProxyResult
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) SuggestAppProxy(ctx context.Context) (*emu.AppProxySuggestion, error) {
	var res emu.AppProxySuggestion
	if err := b.runCLIJSON(ctx, []string{"proxy-suggest"}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) ProbeAppProxy(ctx context.Context, server string, withUDP bool) (*emu.AppProxyProbe, error) {
	args := []string{"proxy-probe"}
	if withUDP {
		args = append(args, "--udp")
	}
	args = append(args, "--", server)
	var res emu.AppProxyProbe
	if err := b.runCLIJSON(ctx, args, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ---- boss keys & windows ---------------------------------------------------------------------------------------

func (b cliBackend) BossKeyTargets(ctx context.Context) ([]emu.BossKeyTarget, error) {
	return b.managerBackend.BossKeyTargets(ctx)
}

func (b cliBackend) ToggleBossKey(ctx context.Context, key string) (*emu.BossKeyToggle, error) {
	var res emu.BossKeyToggle
	if err := b.runCLIJSON(ctx, []string{"bosskey", "toggle", "--", key}, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b cliBackend) ShowHiddenWindows(ctx context.Context) ([]int, error) {
	var res struct {
		Instances []int `json:"instances"`
	}
	if err := b.runCLIJSON(ctx, []string{"window", "show-hidden"}, nil, &res); err != nil {
		return nil, err
	}
	if res.Instances == nil {
		res.Instances = []int{}
	}
	return res.Instances, nil
}

func (b cliBackend) ArrangeWindows(ctx context.Context) (int, error) {
	var res struct {
		Count int `json:"count"`
	}
	if err := b.runCLIJSON(ctx, []string{"window", "arrange"}, nil, &res); err != nil {
		return 0, err
	}
	return res.Count, nil
}
