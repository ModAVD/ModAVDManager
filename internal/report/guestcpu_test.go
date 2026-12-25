package report

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

func guestLogcat(t *testing.T, dir, instance, stamp, text string) stagedLogcat {
	t.Helper()
	p := filepath.Join(dir, "logcat-"+instance+"-"+stamp+".txt")
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return stagedLogcat{instance: instance, stamp: stamp, path: p}
}

func TestCollectGuestCPU(t *testing.T) {
	const pre = "  1582  1616 I am_cpu  : "
	log := "--------- beginning of events\r\n" +
		// the first seconds of a boot do not count
		"12-25 20:03:30.258" + pre + "[1,0,init,5556,0,60]\r\n" +
		"12-25 20:08:33.656" + pre + "[3647,10240,libili.azurlane,300047,150000,150000]\r\n" +
		// one record goes on in the next second; a name may have commas; a new process covers less time
		"12-25 20:08:34.001" + pre + "[400,1000,a,b,300048,0,30005]\r\n" +
		"12-25 20:08:34.002" + pre + "[9000,2000,sleep,0,0,0]\r\n" +
		"12-25 20:08:34.003  1582  1616 I am_kill : [0,1,x]\r\n" +
		"12-25 20:13:33.742" + pre + "[3647,10240,libili.azurlane,300000,30000,90000]\r\n" +
		// not listed before: its figures are since the boot. How much falls into these five minutes is not known
		"12-25 20:13:33.742" + pre + "[77,1000,surfaceflinger,600000,0,60000]\r\n" +
		"12-25 20:13:33.743" + pre + "[78,1000,adbd,300001,0,3000]" // cut without a line end
	dir := testutil.TempDir(t)
	c := &collector{ctx: context.Background(), stagedLogcats: []stagedLogcat{
		guestLogcat(t, dir, "mas_0", "20261225-184220", strings.ReplaceAll(log, "azurlane", "older")),
		guestLogcat(t, dir, "mas_0", "20261225-200348", log),
		guestLogcat(t, dir, "mas_1", "20261225-200000", "12-25 20:03:30.258"+pre+"[1,0,init,5556,0,60]\n"),
	}}
	if err := c.guestCPU(); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{"", "== " + sectionGuestCPU + " ==",
		"名字是安卓截短过的；核数是平均值，1 核是一个虚拟核一直在忙",
		"mas_0（logcat-mas_0-20261225-200348.txt）：",
		"  到 12-25 20:08 为止的 5 分钟：共 1.10 核，内核态 55 %；libili.azurlane 1.00 核（内核态 50 %）；a,b 0.10 核（内核态 100 %）",
		"  到 12-25 20:13 为止的 5 分钟：共 0.41 核，内核态 76 %；libili.azurlane 0.40 核（内核态 75 %）；adbd 0.01 核（内核态 100 %）。没算进去的（统计时间更长）：surfaceflinger（10 分钟）平均 0.10 核",
		"mas_1：logcat-mas_1-20261225-200000.txt 里没有（开机不到 5 分钟，或系统没有记）"}, "\n")
	if got := strings.Join(c.lines, "\n"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Only the newest records are listed, and a canceled collection stops.
func TestCollectGuestCPULimits(t *testing.T) {
	dir, text := testutil.TempDir(t), ""
	for _, at := range []string{"10:05", "10:10", "10:15", "10:20"} {
		text += "12-25 " + at + ":00.000  1  1 I am_cpu  : [1,0,init,300000,300,300]\n"
	}
	lf := guestLogcat(t, dir, "mas_0", "20261225-100000", text)
	b, err := readGuestCPU(context.Background(), lf.path)
	if err != nil || len(b) != guestCPUBatches || b[0].first.Format("15:04") != "10:10" {
		t.Errorf("batches %+v, %v", b, err)
	}
	c := &collector{ctx: context.Background(), stagedLogcats: []stagedLogcat{{instance: "mas_0", stamp: "x", path: filepath.Join(dir, "gone.txt")}}}
	if err := c.guestCPU(); err != nil || !strings.Contains(strings.Join(c.lines, "\n"), "读 gone.txt 失败") {
		t.Errorf("missing file: %v, %q", err, c.lines)
	}
	c = &collector{ctx: context.Background()}
	if err := c.guestCPU(); err != nil || !strings.HasSuffix(strings.Join(c.lines, "\n"), "没有拷进问题包的 logcat") {
		t.Errorf("no logcat: %v, %q", err, c.lines)
	}
}
