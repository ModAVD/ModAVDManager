package report

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/root"
)

// sectionGuestCPU: who uses the processor inside Android, from the am_cpu events the system writes to logcat every
// five minutes. The boot watch's records only know qemu as a whole; a guest that spends most of its time in the kernel
// is one that reads a slow clock, or waits on a driver (ModAVD/ModAVD#888).
const sectionGuestCPU = "安卓里的 CPU 占用（系统约每 5 分钟记一次）"

const (
	// guestCPUMinWindow: the records of the first minute cover a few seconds of booting.
	guestCPUMinWindow = time.Minute
	guestCPUBatches   = 3
	guestCPUTop       = 5
	// guestCPUOlderMin: smaller averages over a longer time are not worth a mention.
	guestCPUOlderMin = 0.005
	// guestCPUGap: the lines of one record are written within milliseconds.
	guestCPUGap = 2 * time.Second
)

// guestCPULine: am_cpu is [pid, uid, name, uptime ms the figures cover, user ms, system ms]; a name may have commas.
var guestCPULine = regexp.MustCompile(`^(\d\d-\d\d \d\d:\d\d:\d\d\.\d{3})\s+\d+\s+\d+ I am_cpu\s*: \[\d+,-?\d+,(.*),(\d+),(\d+),(\d+)\]\s*$`)

// guestCPUProc: user and system are the ms used in the window ms before the record.
type guestCPUProc struct {
	name                 string
	window, user, system int64
}

type guestCPUBatch struct {
	first, last time.Time
	procs       []guestCPUProc
}

// window is the time since the record before, in ms: what most processes cover, to the second. A process the system
// had not listed before covers all the time since it started, which can be since the boot.
func (b guestCPUBatch) window() int64 {
	count := map[int64]int{}
	var best int64
	for _, p := range b.procs {
		s := (p.window + 500) / 1000
		if count[s]++; s > 0 && (count[s] > count[best] || best == 0 || count[s] == count[best] && s < best) {
			best = s
		}
	}
	return best * 1000
}

// older: the figures reach back beyond the record's window. How much of them falls into the window is not known, so they
// count neither in its total nor in its ranking. A shorter one started within the window: all of it counts.
func (p guestCPUProc) older(window int64) bool { return p.window > window+1000 }

// readGuestCPU returns the newest records of a logcat that cover at least guestCPUMinWindow, oldest first.
func readGuestCPU(ctx context.Context, path string) ([]guestCPUBatch, error) {
	f, err := root.OpenShared(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []guestCPUBatch
	var cur *guestCPUBatch
	flush := func() {
		if cur != nil && time.Duration(cur.window())*time.Millisecond >= guestCPUMinWindow {
			out = append(out, *cur)
			if len(out) > guestCPUBatches {
				out = out[1:]
			}
		}
		cur = nil
	}
	r := bufio.NewReaderSize(f, arkMaxLine)
	for n := 1; ; n++ {
		if n%arkCtxLines == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) { // no am_cpu line is that long: its pieces match nothing
			continue
		}
		if m := matchGuestCPU(line); m != nil {
			at, perr := time.Parse(arkStampLayout, m[1])
			if perr == nil {
				if cur != nil && (at.Before(cur.last) || at.Sub(cur.last) > guestCPUGap) {
					flush()
				}
				if cur == nil {
					cur = &guestCPUBatch{first: at}
				}
				cur.last = at
				window, _ := strconv.ParseInt(m[3], 10, 64)
				user, _ := strconv.ParseInt(m[4], 10, 64)
				system, _ := strconv.ParseInt(m[5], 10, 64)
				cur.procs = append(cur.procs, guestCPUProc{m[2], window, user, system})
			}
		}
		if err != nil {
			break
		}
	}
	flush()
	return out, nil
}

func matchGuestCPU(line []byte) []string {
	if s := string(line); strings.Contains(s, " am_cpu") {
		return guestCPULine.FindStringSubmatch(strings.TrimRight(s, "\r\n"))
	}
	return nil
}

func percent(part, whole float64) float64 {
	if whole == 0 {
		return 0
	}
	return part * 100 / whole
}

// text is one record: the cores used in all, how much of that in the kernel, and the busiest processes.
func (b guestCPUBatch) text() string {
	type load struct {
		name        string
		all, system float64
	}
	window := b.window()
	var total load
	var loads, older []load
	for _, p := range b.procs {
		if p.older(window) {
			if l := (load{fmt.Sprintf("%s（%.0f 分钟）", p.name, (time.Duration(p.window) * time.Millisecond).Minutes()),
				float64(p.user+p.system) / float64(p.window), 0}); l.all >= guestCPUOlderMin {
				older = append(older, l)
			}
			continue
		}
		user, system := float64(p.user)/float64(window), float64(p.system)/float64(window)
		total.all, total.system = total.all+user+system, total.system+system
		if user+system > 0 {
			loads = append(loads, load{p.name, user + system, system})
		}
	}
	sort.SliceStable(loads, func(i, j int) bool { return loads[i].all > loads[j].all })
	var top []string
	for _, l := range loads[:min(guestCPUTop, len(loads))] {
		top = append(top, fmt.Sprintf("%s %.2f 核（内核态 %.0f %%）", l.name, l.all, percent(l.system, l.all)))
	}
	out := fmt.Sprintf("到 %s 为止的 %.0f 分钟：共 %.2f 核，内核态 %.0f %%；%s", b.first.Format("01-02 15:04"),
		(time.Duration(window) * time.Millisecond).Minutes(), total.all, percent(total.system, total.all), strings.Join(top, "；"))
	if len(older) == 0 {
		return out
	}
	sort.SliceStable(older, func(i, j int) bool { return older[i].all > older[j].all })
	var rest []string
	for _, l := range older[:min(guestCPUTop, len(older))] {
		rest = append(rest, fmt.Sprintf("%s平均 %.2f 核", l.name, l.all))
	}
	return out + "。没算进去的（统计时间更长）：" + strings.Join(rest, "；")
}

// guestCPU lists the last records of each instance's newest logcat.
func (c *collector) guestCPU() error {
	c.section(sectionGuestCPU)
	newest := map[string]stagedLogcat{}
	var names []string
	for _, lf := range c.stagedLogcats {
		old, ok := newest[lf.instance]
		if !ok {
			names = append(names, lf.instance)
		}
		if !ok || cultureCompare(lf.stamp, old.stamp) >= 0 {
			newest[lf.instance] = lf
		}
	}
	if len(names) == 0 {
		c.L("没有拷进问题包的 logcat")
		return nil
	}
	sortCulture(names)
	c.L("名字是安卓截短过的；核数是平均值，1 核是一个虚拟核一直在忙")
	for _, n := range names {
		lf := newest[n]
		batches, err := readGuestCPU(c.ctx, lf.path)
		switch {
		case c.ctx.Err() != nil:
			return c.ctx.Err()
		case err != nil:
			c.L(n + "：读 " + filepath.Base(lf.path) + " 失败：" + errText(err))
			continue
		case len(batches) == 0:
			c.L(n + "：" + filepath.Base(lf.path) + " 里没有（开机不到 5 分钟，或系统没有记）")
			continue
		}
		c.L(n + "（" + filepath.Base(lf.path) + "）：")
		for _, b := range batches {
			c.L("  " + b.text())
		}
	}
	return nil
}
