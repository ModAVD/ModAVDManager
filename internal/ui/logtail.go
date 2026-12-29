package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/root"
)

const (
	defaultLogLines = 300
	maxLogLines     = 10000
	// maxLogTail: a logcat grows by megabytes a minute; the page only shows the end.
	maxLogTail = 1 << 20
	// liveLogTimeout bounds a whole live read, liveReadTimeout each of its logcat commands.
	liveLogTimeout  = 8 * time.Second
	liveReadTimeout = 5 * time.Second
)

var bootLogName = regexp.MustCompile(`^mas_([0-9])-([0-9]{8}-[0-9]{6})((?:-[0-9]+)?\.log|-bootfail)$`)

func (s *server) handleRecentInstances(w http.ResponseWriter, _ *http.Request) {
	dir := s.root.LogsDir()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		writeError(w, errs.Wrap(errs.Internal, err, "无法读取日志文件夹").WithOutput(err.Error()))
		return
	}
	now := time.Now()
	since := now.Add(-7 * 24 * time.Hour)
	var recent [root.MaxIndex + 1]bool
	for _, e := range entries {
		m := bootLogName.FindStringSubmatch(e.Name())
		if m == nil || (m[3] == "-bootfail" && !e.IsDir()) || (m[3] != "-bootfail" && !e.Type().IsRegular()) {
			continue
		}
		i, _ := strconv.Atoi(m[1])
		if !root.ValidIndex(i) || recent[i] {
			continue
		}
		boot, err := time.ParseInLocation("20060102-150405", m[2], time.Local)
		recent[i] = err == nil && !boot.Before(since) && !boot.After(now)
	}
	indices := []int{}
	for i, found := range recent {
		if found {
			indices = append(indices, i)
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Instances []int `json:"instances"`
	}{indices})
}

// handleLog is GET /api/instances/{i}/log?kind=emulator|logcat|crash&lines=N: the end of the newest log of that kind.
// Where the host keeps no logcat file (RootInfo.live_logcat_supported), logcat is read from the running instance, and
// so is crash, which exists only there.
func (s *server) handleLog(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	kind := q.Get("kind")
	if kind == "" {
		kind = "emulator"
	}
	live := kind != "emulator" && s.mgr.RootInfo().LiveLogcatSupported
	switch {
	case kind == "emulator", kind == "logcat", kind == "crash" && live:
	case live:
		writeError(w, errs.Newf(errs.InvalidArgument, "kind 只能是 emulator、logcat 或 crash（给的是 %q）", kind))
		return
	default:
		writeError(w, errs.Newf(errs.InvalidArgument, "kind 只能是 emulator 或 logcat（给的是 %q）", kind))
		return
	}
	lines := defaultLogLines
	if v := q.Get("lines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLogLines {
			writeError(w, errs.Newf(errs.InvalidArgument, "lines 要是 1–%d 的整数（给的是 %q）", maxLogLines, v))
			return
		}
		lines = n
	}
	text, err := s.logText(r.Context(), i, kind, lines, live)
	if err != nil {
		writeError(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, text)
}

// logText is the text handleLog answers with. A running instance is never answered with an old file: that would pass
// for its present log.
func (s *server) logText(ctx context.Context, i int, kind string, lines int, live bool) (string, error) {
	var stopped error
	if live {
		ctx, cancel := context.WithTimeout(ctx, liveLogTimeout)
		defer cancel()
		in, err := s.mgr.Info(ctx, i)
		if err == nil && in.Running {
			return s.liveLog(ctx, in, kind, lines)
		}
		if err == nil {
			stopped = errs.Newf(errs.NotReady, "实例 %d 未开机，无法读取安卓日志", i).WithAdvice("请先开机")
			err = stopped
		}
		// A saved logcat can be read when the instance is off, and outlives an instance that was deleted.
		if kind == "crash" || stopped == nil && errs.CodeOf(err) != errs.NotFound {
			return "", err
		}
	}
	path, err := newestLog(s.root.LogsDir(), i, kind)
	if err != nil {
		if stopped != nil && errs.CodeOf(err) == errs.NotFound {
			return "", stopped
		}
		return "", err
	}
	text, err := tailLines(path, lines, maxLogTail)
	if err != nil {
		return "", errs.Wrap(errs.Internal, err, "无法读取日志文件").WithOutput(err.Error())
	}
	return text, nil
}

// liveLog reads the log of a running instance once. Nothing is written to disk.
func (s *server) liveLog(ctx context.Context, in *emu.InstanceInfo, kind string, lines int) (string, error) {
	read := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, liveReadTimeout)
		defer cancel()
		var out tailWriter
		res := s.mgr.AdbRun(ctx, adb.RunOptions{Serial: in.Serial, Timeout: liveReadTimeout, Stdout: &out},
			append([]string{"logcat", "-d", "-v", "threadtime"}, args...)...)
		if res.Code == 0 {
			return root.DecodeUTF8Replace(out.buf.Bytes()), nil
		}
		var err *errs.Error
		switch {
		case !in.Booted: // adb logcat waits for a device that is not there yet
			err = errs.Newf(errs.NotReady, "实例 %d 尚未开机完成，无法读取安卓日志", in.Index)
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			err = errs.Newf(errs.Timeout, "读取实例 %d 的安卓日志超时", in.Index)
		default:
			err = errs.Newf(errs.Internal, "无法读取实例 %d 的安卓日志", in.Index)
		}
		return "", err.WithOutput(fmt.Sprintf("exit=%d\n%s", res.Code, clip(res.Out, 300)))
	}
	count := strconv.Itoa(lines)
	if kind == "logcat" {
		text, err := read("-b", "main,system,crash,events", "-t", count)
		return tailText(text, lines, maxLogTail), err
	}
	crash, err := read("-b", "crash", "-t", count)
	if err != nil {
		return "", err
	}
	// Unity catches SIGSEGV itself and only writes E/CRASH to main (ModAVD/ModAVD#580). The guest filters the whole
	// buffer, so other apps' lines cannot crowd it out.
	unity, err := read("-b", "main", "-s", "CRASH:E")
	crash, unity = dropLoneDivider(crash), dropLoneDivider(unity)
	if err != nil {
		if crash == "" {
			return "", err
		}
		unity = "--------- logcat -b main -s CRASH:E failed\n"
	}
	// One after the other. Unity keeps up to half of the lines and of the bytes, and gets what the crash buffer leaves.
	crash = tailText(crash, lines-min(strings.Count(unity, "\n"), lines/2), maxLogTail-min(len(unity), maxLogTail/2))
	if rest := lines - strings.Count(crash, "\n"); rest > 0 {
		crash += tailText(unity, rest, maxLogTail-len(crash))
	}
	return crash, nil
}

// dropLoneDivider empties the text of one buffer when it has no record: logcat announces a buffer ("--------- beginning
// of main") before it filters the records.
func dropLoneDivider(text string) string {
	if strings.HasPrefix(text, "--------- ") && strings.Count(text, "\n") == 1 {
		return ""
	}
	return text
}

// tailWriter keeps the end of what is written to it: maxLogTail bytes and the one before them, which tells tailText
// whether they start with a whole line.
type tailWriter struct{ buf bytes.Buffer }

func (w *tailWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if over := w.buf.Len() - (maxLogTail + 1); over > 0 {
		w.buf.Next(over)
	}
	return n, err
}

// tailText returns the last n lines of text, at most maxBytes and only whole lines.
func tailText(text string, n, maxBytes int) string {
	if start := len(text) - maxBytes; start > 0 {
		k := strings.IndexByte(text[start-1:], '\n')
		if k < 0 {
			return ""
		}
		text = text[start+k:]
	}
	return text[lastLines([]byte(text), n):]
}

// newestLog is the newest (by modification time, then name) mas_<i>-*.log or logcat-mas_<i>-*.txt in dir; the names
// emu gives them.
func newestLog(dir string, i int, kind string) (string, error) {
	prefix, suffix, what := root.AvdName(i)+"-", ".log", "模拟器日志"
	if kind == "logcat" {
		prefix, suffix, what = "logcat-"+root.AvdName(i)+"-", ".txt", "客体日志（logcat）"
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", errs.Wrap(errs.Internal, err, "无法读取日志文件夹").WithOutput(err.Error())
	}
	var best string
	var bestInfo fs.FileInfo
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if bestInfo == nil || info.ModTime().After(bestInfo.ModTime()) ||
			(info.ModTime().Equal(bestInfo.ModTime()) && name > best) {
			best, bestInfo = name, info
		}
	}
	if best == "" {
		return "", errs.Newf(errs.NotFound, "实例 %d 还没有%s", i, what)
	}
	return filepath.Join(dir, best), nil
}

// tailLines returns the last n lines of the file, reading at most maxBytes from its end. A cut through a line drops
// that partial line; the text is made valid UTF-8 (the emulator may print in the ANSI code page).
func tailLines(path string, n int, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := st.Size()
	start := max(size-maxBytes, 0)
	buf := make([]byte, size-start)
	m, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	buf = buf[:m]
	if start > 0 {
		if k := bytes.IndexByte(buf, '\n'); k >= 0 {
			buf = buf[k+1:]
		} else {
			buf = nil
		}
	}
	return root.DecodeUTF8Replace(buf[lastLines(buf, n):]), nil
}

// lastLines is where the last n lines of buf start.
func lastLines(buf []byte, n int) int {
	// count n line ends back from the end, ignoring the end of the last line
	end := len(buf)
	if end > 0 && buf[end-1] == '\n' {
		end--
	}
	for k, seen := end-1, 0; k >= 0; k-- {
		if buf[k] == '\n' {
			if seen++; seen == n {
				return k + 1
			}
		}
	}
	return 0
}
