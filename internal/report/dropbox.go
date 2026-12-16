package report

// Android's dropbox (/data/system/dropbox) keeps the app crashes, ANRs, native crashes, system server
// crashes / ANRs / watchdogs and tombstones. `dumpsys dropbox` reads it as the ordinary shell user: no root, on
// user builds as well as userdebug ones. collect-info.ps1 has nothing like it.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Limits of one instance's dropbox records; variables so tests can lower them.
var (
	dropboxMaxBytes   int64 = 2 << 20
	dropboxMaxEntries       = 40
	dropboxMaxAge           = 72 * time.Hour
	dropboxTimeout          = 30 * time.Second
)

// dropboxTags are the categories collected, in the order the summary counts them.
var dropboxTags = []string{
	"data_app_crash", "data_app_anr", "data_app_native_crash",
	"system_app_crash", "system_app_anr", "system_app_native_crash",
	"system_server_crash", "system_server_anr", "system_server_watchdog",
	"SYSTEM_TOMBSTONE",
}

const dropboxStampLayout = "2006-01-02 15:04:05"

// dropboxEntry is one entry of `dumpsys dropbox`'s listing.
type dropboxEntry struct {
	stamp string // the device's local time, exactly as listed
	tag   string
	size  int64
}

// dropboxEntryLine is one listing line: "2026-01-10 08:00:00 data_app_crash (text, 1234 bytes)" (also
// "compressed text" and "data"); an entry with no file or lost contents does not match.
var dropboxEntryLine = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}) (.+) \((?:compressed )?(?:text|data), ([0-9]+) bytes\)$`)

// parseDropboxListing reads the entry lines of `dumpsys dropbox` (or of a --print output).
func parseDropboxListing(text string) []dropboxEntry {
	var out []dropboxEntry
	for _, line := range splitCRLF(text) {
		m := dropboxEntryLine.FindStringSubmatch(netTrimEnd(line))
		if m == nil {
			continue
		}
		n, err := strconv.ParseInt(m[3], 10, 64)
		if err != nil {
			continue
		}
		out = append(out, dropboxEntry{stamp: m[1], tag: m[2], size: n})
	}
	return out
}

// selectDropbox keeps the newest entries of the wanted tags, no older than cutoff (a device-local stamp, compared
// as text: both have the same fixed layout): at most dropboxMaxEntries and, by the listed sizes,
// dropboxMaxBytes. Entries past either limit are counted in dropped. all is the listing, oldest first.
func selectDropbox(all []dropboxEntry, cutoff string) (taken []dropboxEntry, dropped int) {
	wanted := make(map[string]bool, len(dropboxTags))
	for _, t := range dropboxTags {
		wanted[t] = true
	}
	var match []dropboxEntry
	for i := len(all) - 1; i >= 0; i-- {
		e := all[i]
		// the listing is oldest first: once one is older than the cutoff, every earlier one is
		if e.stamp < cutoff {
			break
		}
		if wanted[e.tag] {
			match = append(match, e)
		}
	}
	var used int64
	for _, e := range match {
		if len(taken) >= dropboxMaxEntries || used >= dropboxMaxBytes {
			dropped++
			continue
		}
		taken = append(taken, e)
		used += e.size
	}
	return taken, dropped
}

// capBuffer writes at most limit bytes and counts the rest: a dropbox entry over the budget is cut, not an error.
type capBuffer struct {
	buf     bytes.Buffer
	limit   int64
	dropped int64
}

func (w *capBuffer) Write(p []byte) (int, error) {
	n := int64(len(p))
	if room := w.limit - int64(w.buf.Len()); room > 0 {
		if n > room {
			w.buf.Write(p[:room])
			w.dropped += n - room
		} else {
			w.buf.Write(p)
		}
	} else {
		w.dropped += n
	}
	return len(p), nil
}

// dropboxNoteReserve keeps room in the byte budget for the notes written after the entries.
const dropboxNoteReserve = 512

// dropbox collects one running instance's dropbox records into live/<name>-dropbox.txt and writes one summary
// line. Every adb command here is a plain shell command (never su); a timeout or a broken adb only ends this
// step, not the report.
func (c *collector) dropbox(name, serial, liveDir string) {
	ctx, cancel := context.WithTimeout(c.ctx, dropboxTimeout)
	defer cancel()
	res, err := c.liveAdbCtx(ctx, name, serial, dropboxTimeout, nil, "shell", "dumpsys dropbox")
	if errors.Is(err, errLiveStopped) {
		return // the identity gate wrote its line
	}
	if err != nil {
		c.L("  dropbox：读取失败：" + err.Error())
		return
	}
	if res.TimedOut {
		c.L("  dropbox：超时（30 秒），已放弃")
		return
	}
	if res.ExitCode != 0 && len(res.Stdout) == 0 {
		c.L(fmt.Sprintf("  dropbox：读取失败（退出码 %d %s）", res.ExitCode, netTrim(res.Stderr)))
		return
	}
	all := parseDropboxListing(decodeText(res.Stdout))
	cutoff, base, ok := c.dropboxCutoff(ctx, name, serial)
	if !ok {
		return
	}
	taken, dropped := selectDropbox(all, cutoff)

	var body strings.Builder
	fmt.Fprintf(&body, "# %s 的系统记录（dropbox；普通 shell，不用 root）\n", name)
	fmt.Fprintf(&body, "# 时间基准：%s，只要最近 3 天（%s 之后）\n", base, cutoff)
	body.WriteString("# 清单：dumpsys dropbox；正文：dumpsys dropbox --print <时间> <类别>\n")

	counts := map[string]int{}
	entries := 0
	problem := ""
	timedOut := false
	for _, e := range taken {
		if ctx.Err() != nil {
			timedOut = true
			break
		}
		remaining := dropboxMaxBytes - int64(body.Len()) - dropboxNoteReserve
		if remaining <= 0 {
			break
		}
		w := &capBuffer{limit: remaining}
		res, err := c.liveAdbCtx(ctx, name, serial, dropboxTimeout, w, "shell", "dumpsys dropbox --print "+e.stamp+" "+e.tag)
		if errors.Is(err, errLiveStopped) {
			break
		}
		if err != nil {
			problem = err.Error()
			fmt.Fprintf(&body, "# %s %s：读取失败：%s\n", e.stamp, e.tag, err)
			break
		}
		if res.TimedOut {
			timedOut = true
			break
		}
		text := w.buf.String()
		if res.ExitCode != 0 && text == "" {
			problem = fmt.Sprintf("退出码 %d %s", res.ExitCode, netTrim(res.Stderr))
			fmt.Fprintf(&body, "# %s %s：读取失败（%s）\n", e.stamp, e.tag, problem)
			break
		}
		if text != "" {
			body.WriteString(text)
			if !strings.HasSuffix(text, "\n") {
				body.WriteString("\n")
			}
		}
		found := parseDropboxListing(text)
		if len(found) == 0 {
			counts[e.tag]++
			entries++
		} else {
			for _, pe := range found {
				counts[pe.tag]++
			}
			entries += len(found)
		}
		if w.dropped > 0 {
			fmt.Fprintf(&body, "# 上面这条后面还有 %d 字节没存（超过单台 %s 的上限）\n", w.dropped, formatSize(float64(dropboxMaxBytes)))
			break
		}
	}
	if dropped > 0 {
		fmt.Fprintf(&body, "# 上限 %d 条 / %s：另有 %d 条没取\n", dropboxMaxEntries, formatSize(float64(dropboxMaxBytes)), dropped)
	}
	if timedOut {
		body.WriteString("# 超时（30 秒），后面的没取\n")
	}
	if entries == 0 {
		body.WriteString("# 没有崩溃或无响应记录\n")
	}
	if err := os.WriteFile(filepath.Join(liveDir, name+"-dropbox.txt"), []byte(body.String()), 0o644); err != nil {
		c.L("  dropbox：写文件失败：" + errText(err))
		return
	}

	switch {
	case problem != "" && entries > 0:
		c.L(fmt.Sprintf("  dropbox：读取中断（%s），已存 %d 条", problem, entries))
	case problem != "":
		c.L("  dropbox：读取失败：" + problem)
	case timedOut && entries > 0:
		c.L(fmt.Sprintf("  dropbox：超时（30 秒），已放弃，已存 %d 条", entries))
	case timedOut:
		c.L("  dropbox：超时（30 秒），已放弃")
	case entries == 0:
		c.L("  dropbox：没有崩溃或无响应记录")
	default:
		c.L(fmt.Sprintf("  dropbox：采到 %d 条（%s）", entries, dropboxCountsText(counts)))
	}
}

// dropboxCutoff is the oldest listed stamp still taken, and what its clock is: the device's own local time (so an
// instance in another time zone is still 3 days), else this computer's. ok=false when the identity gate stopped
// the step.
func (c *collector) dropboxCutoff(ctx context.Context, name, serial string) (cutoff, base string, ok bool) {
	now := c.now()
	base = "本机时间"
	res, err := c.liveAdbCtx(ctx, name, serial, dropboxTimeout, nil, "shell", `date '+%Y-%m-%d %H:%M:%S'`)
	if errors.Is(err, errLiveStopped) {
		return "", "", false
	}
	if err == nil && !res.TimedOut && res.ExitCode == 0 {
		if t, perr := time.Parse(dropboxStampLayout, netTrim(string(res.Stdout))); perr == nil {
			now, base = t, "设备时间"
		}
	}
	return now.Add(-dropboxMaxAge).Format(dropboxStampLayout), base, true
}

// dropboxCountsText is "data_app_crash 3、data_app_anr 1" in dropboxTags order.
func dropboxCountsText(counts map[string]int) string {
	var parts []string
	seen := map[string]bool{}
	for _, tag := range dropboxTags {
		seen[tag] = true
		if n := counts[tag]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", tag, n))
		}
	}
	var rest []string
	for tag := range counts {
		if !seen[tag] {
			rest = append(rest, tag)
		}
	}
	sort.Strings(rest)
	for _, tag := range rest {
		if n := counts[tag]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", tag, n))
		}
	}
	return strings.Join(parts, "、")
}
