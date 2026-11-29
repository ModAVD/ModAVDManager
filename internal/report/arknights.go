package report

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"modavd/internal/root"
)

// ModAVD/ModAVD#89: Arknights now and then fails to reload its resources right after START on the title screen
// ("[ResourceManager] Init failed", DoReloadAllMainAssets in the stack), decides its local files are invalid and
// downloads the whole 14 GB again on the next start. It is rare on our machines and frequent on some users', so the
// problem package itself classifies each start of the game from the logcats it carries, lists what the guest's
// resource watch (modavd-reswatch) wrote at the moment of the failure, and carries the guest kernel logs modavd saved
// before each shutdown. collect-info.ps1 never had any of it (goOnlySections, goOnlyLine in the parity tests).

const sectionArknights = "明日方舟启动记录（按 logcat 归类）"

// stagedLogcat is a logcat emulatorLogs copied into the package; truncated: the file was longer than the copy when the
// copy ended (a running instance's logcat goes on being written), so what follows the copy's end is missing.
type stagedLogcat struct {
	instance, stamp, path string
	truncated             bool
}

var (
	// arkLogLine is logcat's threadtime format: date, time, pid, tid, level, tag, message.
	arkLogLine = regexp.MustCompile(`^(\d\d-\d\d) (\d\d:\d\d:\d\d\.\d{3})\s+(\d+)\s+(\d+) (\w) ([^:]*?)\s*: (.*)$`)
	// arkProcStart is the start of a main process of the game, the official server's or the bilibili one's (not
	// :GP7Service and the like: the package is followed by the comma).
	arkProcStart = regexp.MustCompile(`am_proc_start: \[0,(\d+),\d+,(com\.hypergryph\.arknights(?:\.bilibili)?),`)
	arkForcedBy  = regexp.MustCompile(`from pid (\d+)`)
	// The resource watch's block of an Init failed: only the tag and the words are known here, so it is matched loosely.
	arkWatchBegin = regexp.MustCompile(`(?i)\bbegin\b`)
	arkWatchEnd   = regexp.MustCompile(`(?i)\bend\b`)
)

const (
	arkWatchTag = "modavd-reswatch"
	// arkStackLines: the lines after an Init failed searched for the stack that says which kind it is.
	arkStackLines = 80
	// arkLongDownloadMs: a download service this long means the game was fetching more than a patch.
	arkLongDownloadMs = 60000
	// arkWatchBlocks / arkWatchBlockLines: the resource watch's blocks listed per instance (the newest) and the
	// lines listed of each.
	arkWatchBlocks     = 3
	arkWatchBlockLines = 40
	// arkMaxLine: a longer logcat line is cut (they are not meant to be that long; this bounds the memory).
	arkMaxLine = 64 << 10
	// arkShownLine: a resource watch line longer than this is cut in summary.txt.
	arkShownLine = 1000
	// arkShownItems: the Init faileds / download segments listed in one process's line.
	arkShownItems = 5
	// arkShownProcs: the processes listed per instance, the newest (the others are only counted).
	arkShownProcs = 30
)

type arkInitFailed struct{ time, kind string }

type arkDownload struct {
	start string
	ms    int64 // -1: the stop's duration was unreadable
	open  bool  // still running when the process ended
	eof   bool  // … at the end of the log
}

// arkProc is one main process of the game, from its am_proc_start to the next one of the same package or the end of
// the file.
type arkProc struct {
	instance, pkg, pid, start string
	initFailed                []arkInitFailed
	downloads                 []arkDownload
	dlStart                   string
	dlOpen                    bool
	forceStop, forcedBy       string
	login                     string
	cut                       bool // the logcat's copy ends inside this process
}

// arkPending is an Init failed whose stack is still being read.
type arkPending struct {
	p    *arkProc
	i    int // into p.initFailed
	left int
}

func (p *arkProc) longDownload() bool {
	for _, d := range p.downloads {
		if d.open || d.ms >= arkLongDownloadMs {
			return true
		}
	}
	return false
}

// verdict: a reload failure (B: after START or after the update check) makes the game download everything again; any
// other Init failed is at start-up and goes away on a restart.
func (p *arkProc) verdict() string {
	var other bool
	for _, f := range p.initFailed {
		if strings.HasPrefix(f.kind, "B") {
			return "重载失败"
		}
		other = true
	}
	switch {
	case other:
		return "启动时初始化失败"
	case p.longDownload():
		return "长下载"
	case p.login != "":
		return "正常"
	}
	return "没到登录"
}

var arkVerdicts = []string{"正常", "重载失败", "启动时初始化失败", "长下载", "没到登录"}

// line is the process's line of summary.txt.
func (p *arkProc) line() string {
	head := p.instance + " " + p.start + " pid " + p.pid
	if strings.HasSuffix(p.pkg, ".bilibili") {
		head += "（bilibili 服）"
	}
	parts := []string{p.verdict()}
	if len(p.initFailed) > 0 {
		var fails []string
		for _, f := range p.initFailed {
			fails = append(fails, f.time+" "+f.kind)
		}
		parts = append(parts, "Init failed "+shownItems(fails))
	}
	if len(p.downloads) > 0 {
		var ds []string
		for _, d := range p.downloads {
			start := orQuestion(d.start)
			switch {
			case d.open && d.eof:
				ds = append(ds, start+" 到日志结束没停")
			case d.open:
				ds = append(ds, start+" 到进程结束没停")
			case d.ms < 0:
				ds = append(ds, start+" 时长读不出")
			default:
				ds = append(ds, start+" "+formatN(float64(d.ms)/1000, 1)+" 秒")
			}
		}
		parts = append(parts, "下载 "+shownItems(ds))
	}
	if p.forceStop != "" {
		by := ""
		if p.forcedBy != "" {
			by = "（pid " + p.forcedBy + " 发起）"
		}
		parts = append(parts, "强停 "+p.forceStop+by)
	}
	if p.login != "" {
		parts = append(parts, "登录 "+p.login)
	}
	s := head + "：" + strings.Join(parts, "；")
	if p.cut {
		s += "（这份 logcat 拷进问题包时截断在这个进程里，后面的记录没有）"
	}
	return s
}

func orQuestion(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// shownItems joins at most arkShownItems of items.
func shownItems(items []string) string {
	if len(items) <= arkShownItems {
		return strings.Join(items, "、")
	}
	return strings.Join(items[:arkShownItems], "、") + fmt.Sprintf(" 等共 %d 处", len(items))
}

// arkWatchBlock is one block of the resource watch: its lines as they are in the logcat.
type arkWatchBlock struct {
	file   string
	line   int // of the begin line, 1-based
	lines  []string
	more   int  // lines past arkWatchBlockLines
	closed bool // its end line was seen
}

// arkScan is what one pass over an instance's logcats found.
type arkScan struct {
	procs  []*arkProc
	blocks []*arkWatchBlock // the newest arkWatchBlocks
}

// arkScanFile reads one staged logcat once, line by line, classifying the game's processes as the classification
// script checked against real problem packages for ModAVD/ModAVD#89 does (but for its guess from the length of the
// Awake frame: normal starts measured within 20 ms of its threshold) and keeping the resource watch's blocks.
func arkScanFile(s *arkScan, instance string, lf stagedLogcat) error {
	f, err := root.OpenShared(lf.path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 256<<10)
	open := map[string]*arkProc{} // by package
	var pending []arkPending
	var block *arkWatchBlock
	name := filepath.Base(lf.path)
	keepBlock := func(b *arkWatchBlock) {
		s.blocks = append(s.blocks, b)
		if len(s.blocks) > arkWatchBlocks {
			s.blocks = s.blocks[1:]
		}
	}
	n := 0
	scanLine := func(line string) {
		n++
		started := ""
		var m []string
		if strings.Contains(line, "am_proc_start") {
			if m = arkProcStart.FindStringSubmatch(line); m != nil {
				started = m[2]
			}
		}
		// the stacks of the Init faileds before this line; a new process of the package ends its window
		if len(pending) > 0 {
			kept := pending[:0]
			for _, pd := range pending {
				if pd.p.pkg == started {
					continue
				}
				if kind, done := arkStackKind(line); done {
					if kind != "" {
						pd.p.initFailed[pd.i].kind = kind
					}
					continue
				}
				if pd.left--; pd.left > 0 {
					kept = append(kept, pd)
				}
			}
			pending = kept
		}
		if started != "" {
			p := &arkProc{instance: instance, pkg: started, pid: m[1]}
			if lm := arkLogLine.FindStringSubmatch(line); lm != nil {
				p.start = lm[1] + " " + lm[2]
			}
			if old := open[started]; old != nil {
				old.finish(false)
			}
			open[started] = p
			s.procs = append(s.procs, p)
		}
		if !arkInteresting(line) {
			return
		}
		lm := arkLogLine.FindStringSubmatch(line)
		var t, lpid, tag, msg string
		if lm != nil {
			t, lpid, tag, msg = lm[2], lm[3], lm[6], lm[7]
		}
		// the resource watch: its own tag, or the tag's name in a line that is not threadtime
		if tag == arkWatchTag || lm == nil && strings.Contains(line, arkWatchTag) {
			text := msg
			if lm == nil {
				text = line
			}
			switch {
			case strings.Contains(text, "Init failed") && arkWatchBegin.MatchString(text):
				if block != nil {
					keepBlock(block)
				}
				block = &arkWatchBlock{file: name, line: n}
				block.add(line)
			case block != nil:
				block.add(line)
				if arkWatchEnd.MatchString(text) {
					block.closed = true
					keepBlock(block)
					block = nil
				}
			}
		}
		if lm != nil {
			for _, p := range open {
				p.see(t, lpid, tag, msg, &pending)
			}
		}
	}
	for {
		raw, err := readLogLine(r)
		if len(raw) > 0 {
			scanLine(strings.TrimRight(string(raw), "\r\n"))
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if block != nil {
		keepBlock(block)
	}
	for _, p := range open {
		p.finish(true)
		if lf.truncated {
			p.cut = true
		}
	}
	return nil
}

// readLogLine is one line with its newline; a line longer than arkMaxLine is cut there (the rest is skipped).
func readLogLine(r *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		b, err := r.ReadSlice('\n')
		if len(out) < arkMaxLine {
			out = append(out, b[:min(len(b), arkMaxLine-len(out))]...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(out) == 0 && err != nil {
			return nil, err
		}
		return out, err
	}
}

// arkInteresting: the line may matter to a process or to the resource watch (the cheap test before the regexp).
func arkInteresting(line string) bool {
	return strings.Contains(line, "Init failed") || strings.Contains(line, "login with custom data") ||
		strings.Contains(line, "HGDownloadService") || strings.Contains(line, "Force stopping ") ||
		strings.Contains(line, arkWatchTag)
}

// arkStackKind reads a line after an Init failed: the kind when it names one, done when the search ends there (a kind,
// or the next Init failed).
func arkStackKind(line string) (kind string, done bool) {
	switch {
	case strings.Contains(line, "DoReloadAllMainAssets"):
		return "B（点开始后的重载）", true
	case strings.Contains(line, "OnCheckPassed"):
		return "B2（检查更新后的重载）", true
	case strings.Contains(line, "SysInit"), strings.Contains(line, "GetAndroidSOCOrModelName"):
		return "A-重试", true
	case strings.Contains(line, "_DoInitInAwake"):
		return "A（Awake）", true
	case strings.Contains(line, "Init failed"):
		return "", true
	}
	return "", false
}

// see applies one threadtime line to the process: the game's own lines by its pid, the system's about its package.
func (p *arkProc) see(t, lpid, tag, msg string, pending *[]arkPending) {
	if lpid == p.pid {
		switch {
		case strings.Contains(msg, "[ResourceManager] Init failed"):
			p.initFailed = append(p.initFailed, arkInitFailed{time: t, kind: "类型不明"})
			*pending = append(*pending, arkPending{p: p, i: len(p.initFailed) - 1, left: arkStackLines - 1})
		case p.login == "" && strings.Contains(msg, "login with custom data"):
			p.login = t
		}
	}
	service := p.pkg + "/"
	switch {
	case tag == "am_foreground_service_start" && strings.Contains(msg, service) && strings.Contains(msg, "HGDownloadService"):
		if p.dlOpen {
			// a start without its stop: keep the one before, its length unknown
			p.downloads = append(p.downloads, arkDownload{start: p.dlStart, ms: -1})
		}
		p.dlStart, p.dlOpen = t, true
	case tag == "am_foreground_service_stop" && strings.Contains(msg, service) && strings.Contains(msg, "HGDownloadService"):
		// [user,component,...,duration ms (the ninth),...]
		ms := int64(-1)
		if fields := strings.Split(strings.Trim(msg, "[] "), ","); len(fields) > 8 {
			if v, err := strconv.ParseInt(strings.TrimSpace(fields[8]), 10, 64); err == nil {
				ms = v
			}
		}
		start := ""
		if p.dlOpen {
			start = p.dlStart
		}
		p.downloads = append(p.downloads, arkDownload{start: start, ms: ms})
		p.dlStart, p.dlOpen = "", false
	case p.forceStop == "" && strings.HasPrefix(msg, "Force stopping "+p.pkg+" "):
		p.forceStop = t
		if m := arkForcedBy.FindStringSubmatch(msg); m != nil {
			p.forcedBy = m[1]
		}
	}
}

// finish closes the process (eof: at the end of the log, not at the next start of the package): a download still
// running is one that did not stop.
func (p *arkProc) finish(eof bool) {
	if p.dlOpen {
		p.downloads = append(p.downloads, arkDownload{start: p.dlStart, open: true, eof: eof})
		p.dlStart, p.dlOpen = "", false
	}
}

func (b *arkWatchBlock) add(line string) {
	if len(b.lines) >= arkWatchBlockLines {
		b.more++
		return
	}
	if len(line) > arkShownLine {
		line = strings.ToValidUTF8(line[:arkShownLine], "") + "…"
	}
	b.lines = append(b.lines, strings.ToValidUTF8(line, "�"))
}

// arknightsLaunches is the section: each start of the game in the logcats copied into the package, one line, and a
// count per instance; then the resource watch's blocks.
func (c *collector) arknightsLaunches() error {
	c.section(sectionArknights)
	byInstance := map[string][]stagedLogcat{}
	var names []string
	for _, lf := range c.stagedLogcats {
		key := strings.ToLower(lf.instance)
		if _, ok := byInstance[key]; !ok {
			names = append(names, lf.instance)
		}
		byInstance[key] = append(byInstance[key], lf)
	}
	sortCulture(names)
	type result struct {
		name string
		scan arkScan
	}
	var results []result
	found := false
	for _, n := range names {
		files := byInstance[strings.ToLower(n)]
		// the time in the name is the boot time: by name, ascending, is oldest first
		sort.SliceStable(files, func(i, j int) bool { return cultureCompare(files[i].stamp, files[j].stamp) < 0 })
		r := result{name: n}
		for _, lf := range files {
			if err := c.ctx.Err(); err != nil {
				return err
			}
			if err := arkScanFile(&r.scan, n, lf); err != nil {
				c.L("  读 " + filepath.Base(lf.path) + " 失败：" + errText(err))
			}
		}
		if len(r.scan.procs) > 0 {
			found = true
		}
		results = append(results, r)
	}
	if !found {
		c.L("logcat 里没有明日方舟的启动记录")
	} else {
		c.L("每个游戏主进程一行（时间是 logcat 原文的客体时间，没有换算；重载失败的下次启动会整包重下，见 ModAVD/ModAVD#89）：")
		for _, r := range results {
			if len(r.scan.procs) == 0 {
				continue
			}
			count := map[string]int{}
			if skip := len(r.scan.procs) - arkShownProcs; skip > 0 {
				c.L(fmt.Sprintf("  %s：更早的 %d 个进程不逐个列，只算进合计", r.name, skip))
			}
			for i, p := range r.scan.procs {
				if i >= len(r.scan.procs)-arkShownProcs {
					c.L("  " + p.line())
				}
				count[p.verdict()]++
			}
			var parts []string
			for _, v := range arkVerdicts {
				parts = append(parts, fmt.Sprintf("%s %d", v, count[v]))
			}
			c.L("  " + r.name + " 合计：" + strings.Join(parts, "、"))
		}
	}
	header := false
	for _, r := range results {
		for _, b := range r.scan.blocks {
			if !header {
				c.L(fmt.Sprintf("客体资源守护（%s）记下的 Init failed 现场（每个实例最近 %d 块，每块最多 %d 行，原样）：", arkWatchTag, arkWatchBlocks, arkWatchBlockLines))
				header = true
			}
			c.L(fmt.Sprintf("  %s：%s 第 %d 行起", r.name, b.file, b.line))
			for _, l := range b.lines {
				c.L("    " + l)
			}
			if b.more > 0 {
				c.L(fmt.Sprintf("    ……这块后面还有 %d 行没列，见 logs\\%s", b.more, b.file))
			}
			if !b.closed {
				c.L("    ……没有 end 行（日志在这里结束，或下一块开始了）")
			}
		}
	}
	return nil
}

// ---- 关机前存下的客体内核日志 ------------------------------------------------------------------------------------

// kernelLogName is logs\<instance>-<time>-kernel.txt, the guest's kernel log modavd saves before each shutdown
// (ModAVD/ModAVD#89). The -kernel after the time keeps it out of logName, as -clocksource does.
var kernelLogName = regexp.MustCompile(`(?i)^(.+)-[0-9]{8}-[0-9]{6}-kernel\.txt$`)

// kernelLogsKeep: saved kernel logs taken per instance, the newest by the time in the name.
const kernelLogsKeep = 3

// kernelLogMaxBytes: each is at most 4 MiB as written; a larger one is cut to that (a variable for the tests).
var kernelLogMaxBytes int64 = 4 << 20

// kernelLogs copies the newest kernelLogsKeep kernel logs saved before shutdown of each instance into logs\ of the
// package, outside the log cap like the thread dumps, with one line per instance (names: the instances the emulator
// logs were looked for).
func (c *collector) kernelLogs(logDir string, all []fs.FileInfo, names []string) {
	byInstance := map[string][]fs.FileInfo{}
	shown := append([]string(nil), names...)
	for _, f := range all {
		m := kernelLogName.FindStringSubmatch(f.Name())
		if m == nil || !f.Mode().IsRegular() {
			continue
		}
		key := strings.ToLower(m[1])
		byInstance[key] = append(byInstance[key], f)
		if !containsFold(shown, m[1]) {
			shown = append(shown, m[1])
		}
	}
	sortCulture(shown)
	for _, n := range shown {
		files := byInstance[strings.ToLower(n)]
		if len(files) == 0 {
			c.L(n + "：关机前的内核日志没有")
			continue
		}
		sort.SliceStable(files, func(i, j int) bool { return cultureCompare(files[i].Name(), files[j].Name()) > 0 })
		taken := 0
		for k, f := range files {
			if k == kernelLogsKeep {
				break
			}
			if _, _, err := c.copyBounded(filepath.Join(logDir, f.Name()), filepath.Join(c.stage, root.LogsDir, f.Name()), min(f.Size(), kernelLogMaxBytes)); err != nil {
				c.L("  复制 " + f.Name() + " 失败：" + errText(err))
				continue
			}
			taken++
		}
		c.L(fmt.Sprintf("%s：关机前的内核日志 %d 份（取最新 %d 份）", n, taken, kernelLogsKeep))
	}
}
