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

// selectDropbox keeps the entries of the wanted tags, no older than cutoff (a device-local stamp, compared as
// text: both have the same fixed layout), newest first. all is the listing, oldest first. The entry and byte
// limits are applied while collecting, to what was really read back (dropbox).
func selectDropbox(all []dropboxEntry, cutoff string) []dropboxEntry {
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
	return match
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

// dropbox collects one running instance's dropbox records. The full text goes into
// crash/android/<name>-dropbox.txt, which is never meant to be published; live/<name>-dropbox.txt keeps only the
// per-tag counts and the status (found, read back, what was not, and why), and one summary line is written. Every
// adb command here is a plain shell command (never su); a timeout or a broken adb only ends this step, not the
// report.
func (c *collector) dropbox(name, serial, liveDir, androidDir string) {
	ctx, cancel := context.WithTimeout(c.ctx, dropboxTimeout)
	defer cancel()
	res, err := c.liveAdbCtx(ctx, name, serial, dropboxTimeout, nil, "shell", "dumpsys dropbox")
	if errors.Is(err, errLiveStopped) {
		return // the identity gate wrote its line
	}
	if err != nil {
		c.L("  dropbox：读取失败（读取中断）")
		return
	}
	if res.TimedOut {
		c.L("  dropbox：超时（30 秒），已放弃")
		return
	}
	if res.ExitCode != 0 && len(res.Stdout) == 0 {
		c.L(fmt.Sprintf("  dropbox：读取失败（adb 失败，退出码 %d）", res.ExitCode))
		return
	}
	all := parseDropboxListing(decodeText(res.Stdout))
	cutoff, base, ok := c.dropboxCutoff(ctx, name, serial)
	if !ok {
		return
	}
	match := selectDropbox(all, cutoff)

	var body strings.Builder
	var errLog strings.Builder // raw error text: crash/android/<name>-dropbox-errors.txt, never live/
	fmt.Fprintf(&body, "# %s 的系统记录（dropbox；普通 shell，不用 root）\n", name)
	fmt.Fprintf(&body, "# 时间基准：%s，只要最近 3 天（%s 之后）\n", base, cutoff)
	body.WriteString("# 清单：dumpsys dropbox；正文：dumpsys dropbox --print <时间> <类别>\n")

	counts := map[string]int{}
	found, retrieved, missedByLimit := 0, 0, 0
	var misses []string // "stamp tag（why）" of records found in the listing but not read back
	problem := ""
	timedOut, bodyFull := false, false
	seen := map[string]bool{}
	for _, e := range match {
		// the same second and tag is one print (it returns every record of that stamp and tag); a
		// duplicated listing entry is not a second record
		key := e.stamp + " " + e.tag
		if seen[key] {
			continue
		}
		seen[key] = true
		found++ // at least one record; a print can return more, counted below
		if ctx.Err() != nil {
			timedOut = true
			missedByLimit++
			continue
		}
		if bodyFull || retrieved >= dropboxMaxEntries {
			missedByLimit++
			continue
		}
		remaining := dropboxMaxBytes - int64(body.Len()) - dropboxNoteReserve
		if remaining <= 0 {
			missedByLimit++
			continue
		}
		w := &capBuffer{limit: remaining}
		res, err := c.liveAdbCtx(ctx, name, serial, dropboxTimeout, w, "shell", "dumpsys dropbox --print "+e.stamp+" "+e.tag)
		if errors.Is(err, errLiveStopped) {
			break
		}
		why := ""
		switch {
		case err != nil:
			why, problem = "读取中断", "读取中断"
			fmt.Fprintf(&errLog, "%s %s：%s\n", e.stamp, e.tag, err.Error())
		case res.TimedOut:
			why, timedOut = "超时", true
		case res.ExitCode != 0 && w.buf.Len() == 0:
			why, problem = fmt.Sprintf("adb 失败，退出码 %d", res.ExitCode), "adb 失败"
			fmt.Fprintf(&errLog, "%s %s：退出码 %d\n%s\n", e.stamp, e.tag, res.ExitCode, netTrim(res.Stderr))
		}
		text := w.buf.String()
		read := parseDropboxListing(text)
		// only the categories this request asked for are counted in anything public; a returned name
		// outside the list stays in the private error file
		var kept []dropboxEntry
		var foreign []string
		for _, pe := range read {
			if dropboxTagAllowed(pe.tag) {
				kept = append(kept, pe)
			} else {
				foreign = append(foreign, pe.tag)
			}
		}
		if len(foreign) > 0 {
			fmt.Fprintf(&errLog, "%s %s：有 %d 条类别不符的记录（%s）\n", e.stamp, e.tag, len(foreign), strings.Join(foreign, "、"))
		}
		if why == "" && len(kept) == 0 {
			// the listing has a record, the print gave none of a wanted category back: a failed
			// read, not "no records"
			why, problem = "正文没有取回", "正文没有取回"
		}
		if why != "" {
			misses = append(misses, e.stamp+" "+e.tag+"（"+why+"）")
			fmt.Fprintf(&body, "# %s %s：找到了，但没取回（%s）\n", e.stamp, e.tag, why)
			continue
		}
		found += len(kept) - 1
		allowed := dropboxMaxEntries - retrieved
		if allowed < 0 {
			allowed = 0
		}
		if allowed < len(kept) {
			// one print can return several records: keep only what the entry budget still allows
			text = dropboxFirstRecords(text, allowed, dropboxTagAllowed)
			missedByLimit += len(kept) - allowed
			kept = kept[:allowed]
			bodyFull = true
		}
		body.WriteString(text)
		if !strings.HasSuffix(text, "\n") {
			body.WriteString("\n")
		}
		for _, pe := range kept {
			counts[pe.tag]++
		}
		retrieved += len(kept)
		if w.dropped > 0 {
			fmt.Fprintf(&body, "# 上面这条后面还有 %d 字节没存（超过单台 %s 的上限）\n", w.dropped, formatSize(float64(dropboxMaxBytes)))
			bodyFull = true
		}
	}
	missed := found - retrieved
	if missedByLimit > 0 {
		fmt.Fprintf(&body, "# 上限 %d 条 / %s：另有 %d 条没取\n", dropboxMaxEntries, formatSize(float64(dropboxMaxBytes)), missedByLimit)
	}
	if timedOut {
		body.WriteString("# 超时（30 秒），后面的没取\n")
	}
	if found == 0 {
		body.WriteString("# 没有崩溃或无响应记录\n")
	}
	if err := os.MkdirAll(androidDir, 0o755); err != nil {
		c.L("  dropbox：建不了目录：" + errText(err))
		return
	}
	if err := os.WriteFile(filepath.Join(androidDir, name+"-dropbox.txt"), []byte(body.String()), 0o644); err != nil {
		c.L("  dropbox：写文件失败：" + errText(err))
		return
	}
	if errLog.Len() > 0 {
		text := "# " + name + " 的 dropbox 错误原文（不要公开）\n" + errLog.String()
		if err := os.WriteFile(filepath.Join(androidDir, name+"-dropbox-errors.txt"), []byte(text), 0o644); err != nil {
			c.L("  dropbox：写错误原文失败：" + errText(err))
		}
	}

	var live strings.Builder
	fmt.Fprintf(&live, "# %s 的安卓崩溃记录（dropbox）\n", name)
	fmt.Fprintf(&live, "# 找到 %d 条，取回 %d 条", found, retrieved)
	if missed > 0 {
		fmt.Fprintf(&live, "，没取回 %d 条", missed)
	}
	live.WriteString("\n")
	if len(counts) > 0 {
		fmt.Fprintf(&live, "# 按类别：%s\n", dropboxCountsText(counts))
	}
	for _, m := range misses {
		live.WriteString("# 没取回：" + m + "\n")
	}
	if missedByLimit > 0 {
		fmt.Fprintf(&live, "# 另有 %d 条超过上限或没来得及\n", missedByLimit)
	}
	if timedOut {
		live.WriteString("# 超时（30 秒），后面的没取\n")
	}
	if found == 0 {
		live.WriteString("# 没有崩溃或无响应记录\n")
	}
	if err := os.WriteFile(filepath.Join(liveDir, name+"-dropbox.txt"), []byte(live.String()), 0o644); err != nil {
		c.L("  dropbox：写文件失败：" + errText(err))
		return
	}

	switch {
	case found == 0:
		c.L("  dropbox：没有崩溃或无响应记录")
	case retrieved == 0:
		c.L(fmt.Sprintf("  dropbox：找到了 %d 条，但一条也没取回（%s）", found, dropboxMissText(problem, timedOut)))
	case missed > 0:
		c.L(fmt.Sprintf("  dropbox：部分取回，已存 %d 条，另有 %d 条没取回（%s）", retrieved, missed, dropboxMissText(problem, timedOut)))
	default:
		c.L(fmt.Sprintf("  dropbox：采到 %d 条（%s）", retrieved, dropboxCountsText(counts)))
	}
}

// dropboxTagAllowed reports whether tag is one of the categories this request collects.
func dropboxTagAllowed(tag string) bool {
	for _, t := range dropboxTags {
		if t == tag {
			return true
		}
	}
	return false
}

// dropboxFirstRecords keeps the first n records of one --print output whose tag keep accepts: each record
// starts at its entry line, usually preceded by a "====" separator, and the rest is cut. The caller counts
// records with parseDropboxListing, so the cut is at the (n+1)-th line that parser counts and keep accepts.
func dropboxFirstRecords(text string, n int, keep func(tag string) bool) string {
	if n <= 0 {
		return ""
	}
	seen := 0
	for offset := 0; offset < len(text); {
		end := len(text)
		if i := strings.IndexByte(text[offset:], '\n'); i >= 0 {
			end = offset + i + 1
		}
		if m := dropboxEntryLine.FindStringSubmatch(netTrimEnd(text[offset:end])); m != nil && keep(m[2]) {
			seen++
			if seen > n {
				cut := offset
				if offset > 0 {
					// the separator line just above the entry belongs to the record being cut
					prev := strings.LastIndexByte(text[:offset-1], '\n') + 1
					if strings.Trim(netTrimEnd(text[prev:offset]), "=") == "" {
						cut = prev
					}
				}
				return text[:cut]
			}
		}
		offset = end
	}
	return text
}

// dropboxMissText says why records were not read back: the last read problem, a timeout, or the limits.
func dropboxMissText(problem string, timedOut bool) string {
	var parts []string
	if problem != "" {
		parts = append(parts, problem)
	}
	if timedOut {
		parts = append(parts, "超时")
	}
	if len(parts) == 0 {
		parts = append(parts, "超过上限")
	}
	return strings.Join(parts, "、")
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

// dropboxCountsText is "data_app_crash 3、data_app_anr 1" in dropboxTags order: only the categories this
// request collects are ever shown, never a name taken from a returned record.
func dropboxCountsText(counts map[string]int) string {
	var parts []string
	for _, tag := range dropboxTags {
		if n := counts[tag]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", tag, n))
		}
	}
	return strings.Join(parts, "、")
}
