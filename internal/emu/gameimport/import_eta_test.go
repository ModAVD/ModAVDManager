// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const mib = 1 << 20

func TestEstimateImportTime(t *testing.T) {
	fixedAll := importFixedSeconds(1, true, true, true, true)
	if fixedAll != importInstallSeconds+importSourceBootSeconds+importTargetBootSeconds+importSourceStopSeconds+importTargetStopSeconds {
		t.Fatalf("fixed = %v", fixedAll)
	}
	for _, tc := range []struct {
		name     string
		in       ImportEstimateInput
		seconds  int
		from     string
		speedMiB int64
	}{
		// 800 MiB at the default 40 MiB/s: 20 s, nothing else
		{"default speed, nothing to start", ImportEstimateInput{Bytes: 800 * mib}, 20, "default", 40},
		{"the last speed", ImportEstimateInput{Bytes: 800 * mib, LastSpeed: 80 * mib}, 10, "last", 80},
		{"installs", ImportEstimateInput{Bytes: 800 * mib, Installs: 2}, 20 + 2*importInstallSeconds, "default", 40},
		{"boots and stops", ImportEstimateInput{Bytes: 800 * mib, BootSource: true, BootTarget: true, StopSource: true, StopTarget: true},
			20 + importSourceBootSeconds + importTargetBootSeconds + importSourceStopSeconds + importTargetStopSeconds, "default", 40},
		{"only the target boots", ImportEstimateInput{Bytes: 800 * mib, BootTarget: true, StopTarget: true},
			20 + importTargetBootSeconds + importTargetStopSeconds, "default", 40},
		{"nothing to move", ImportEstimateInput{Installs: 1, BootTarget: true}, importInstallSeconds + importTargetBootSeconds, "default", 40},
		{"negative bytes count as none", ImportEstimateInput{Bytes: -5 * mib}, 0, "default", 40},
		// 100 bytes at 40 MiB/s is a fraction of a second: rounded up
		{"rounded up", ImportEstimateInput{Bytes: 100}, 1, "default", 40},
		// a speed that is no measurement is not used
		{"zero speed", ImportEstimateInput{Bytes: 800 * mib, LastSpeed: 0}, 20, "default", 40},
		{"negative speed", ImportEstimateInput{Bytes: 800 * mib, LastSpeed: -3}, 20, "default", 40},
		{"NaN speed", ImportEstimateInput{Bytes: 800 * mib, LastSpeed: math.NaN()}, 20, "default", 40},
		{"infinite speed", ImportEstimateInput{Bytes: 800 * mib, LastSpeed: math.Inf(1)}, 20, "default", 40},
		{"speed below a floor", ImportEstimateInput{Bytes: 800 * mib, LastSpeed: 1000}, 20, "default", 40},
		{"speed above a ceiling", ImportEstimateInput{Bytes: 800 * mib, LastSpeed: 1 << 40}, 20, "default", 40},
		{"the lowest speed that counts", ImportEstimateInput{Bytes: 8 * mib, LastSpeed: importSpeedFloor}, 8, "last", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := EstimateImportTime(tc.in)
			if got.Seconds != tc.seconds || got.SpeedFrom != tc.from || got.Speed != tc.speedMiB*mib {
				t.Fatalf("got %+v, want %d s from %s at %d MiB/s", got, tc.seconds, tc.from, tc.speedMiB)
			}
		})
	}
	// a very large import is capped, not overflowed
	huge := EstimateImportTime(ImportEstimateInput{Bytes: math.MaxInt64, LastSpeed: importSpeedFloor})
	if huge.Seconds != importMaxSeconds {
		t.Fatalf("huge = %+v", huge)
	}
}

// The three imports measured on 2026-12-14 (classic into new engine, one app each) with what the estimate said at
// the moment of the confirm (the source already running): never short of the real time, and within two and a half
// times of it (the default speed is meant to be low: a user's computer is slower than the one these runs were made on).
func TestEstimateImportTimeAgainstMeasuredRuns(t *testing.T) {
	for _, run := range []struct {
		name   string
		bytes  int64
		actual int // from the confirm to the last shutdown, seconds
	}{
		{"1999", 1990228654 + 19056397775, 14 + 251 + 9},
		{"Arknights", 2000226133 + 16555719868, 13 + 201 + 10},
		{"Onmyoji", 21396 * mib, 10 + 255 + 8},
	} {
		got := EstimateImportTime(ImportEstimateInput{Bytes: run.bytes, Installs: 1, BootTarget: true, StopSource: true, StopTarget: true})
		if got.Seconds < run.actual || float64(got.Seconds) > 2.5*float64(run.actual) {
			t.Errorf("%s: estimate %d s, measured %d s", run.name, got.Seconds, run.actual)
		}
	}
}

func TestImportDurationText(t *testing.T) {
	for _, tc := range []struct {
		sec  float64
		want string
	}{
		{math.NaN(), "不到 1 分钟"},
		{-4, "不到 1 分钟"},
		{0, "不到 1 分钟"},
		{1, "不到 1 分钟"},
		{59.9, "不到 1 分钟"},
		{60, "约 1 分钟"},
		{89, "约 1 分钟"},
		{90, "约 2 分钟"},
		{300, "约 5 分钟"},
		{307, "约 5 分钟"},
		{3569, "约 59 分钟"},
		{3570, "约 1 小时"},
		{3600, "约 1 小时"},
		{3600 + 20*60, "约 1 小时 20 分钟"},
		{3600 + 20*60 + 29, "约 1 小时 20 分钟"},
		{2*3600 + 5*60, "约 2 小时 5 分钟"},
		{math.Inf(1), "约 100 小时"},
		{1e12, "约 100 小时"},
	} {
		if got := ImportDurationText(tc.sec); got != tc.want {
			t.Errorf("ImportDurationText(%v) = %q, want %q", tc.sec, got, tc.want)
		}
	}
	if got := ImportEstimateText(300); got != "预计用时：约 5 分钟" {
		t.Fatalf("estimate text = %q", got)
	}
}

// The line of a progress event: the time left follows the message of a byte stage that has one, and no other stage
// gets any, whatever its numbers.
func TestProgressLineTellsTheTimeLeft(t *testing.T) {
	msg := "正在导入 a.game（5 / 10 MiB）"
	for _, tc := range []struct {
		name string
		p    Progress
		want string
	}{
		{"seconds left", Progress{Step: "copy", Message: msg, Remaining: 20}, msg + "，剩余不到 1 分钟"},
		{"minutes left", Progress{Step: "copy", Message: msg, Remaining: 187}, msg + "，剩余约 3 分钟"},
		{"hours left", Progress{Step: "copy", Message: msg, Remaining: 5400}, msg + "，剩余约 1 小时 30 分钟"},
		{"not known yet", Progress{Step: "copy", Message: msg}, msg},
		{"negative", Progress{Step: "copy", Message: msg, Remaining: -3}, msg},
		{"install", Progress{Step: "install", Message: "正在安装 a.game…", Remaining: 300}, "正在安装 a.game…"},
		{"start", Progress{Step: "start", Message: "正在启动目标实例 2…", Remaining: 300}, "正在启动目标实例 2…"},
		{"estimate", Progress{Step: "estimate", Message: "预计用时：约 5 分钟", Estimate: 300, Remaining: 300}, "预计用时：约 5 分钟"},
		{"a boot step", Progress{Step: "boot", Message: "等安卓开机", Done: 2, Total: 6}, "等安卓开机"},
	} {
		if got := tc.p.Line(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// manualClock is a clock a test moves by hand.
type manualClock struct {
	mu sync.Mutex
	t  time.Time
}

func newManualClock() *manualClock { return &manualClock{t: time.Unix(1_800_000_000, 0)} }
func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *manualClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestImportMeterWaitsBeforeShowingASpeed(t *testing.T) {
	clock := newManualClock()
	var m importMeter
	moved := int64(0)
	m.sample(clock.Now(), moved)
	for sec := 1; sec <= 12; sec++ {
		clock.Add(time.Second)
		moved += 50 * mib
		m.sample(clock.Now(), moved)
		speed, ok := m.speed()
		switch {
		case sec < 5 && ok:
			t.Fatalf("a speed is shown after %d s", sec)
		case sec >= 5 && (!ok || math.Abs(speed-50*mib) > 0.01*50*mib):
			t.Fatalf("after %d s: speed %v ok=%v, want 50 MiB/s", sec, speed, ok)
		}
	}
	// a transfer that has not moved enough bytes yet shows nothing, however long it took
	var slow importMeter
	slow.sample(clock.Now(), 0)
	for sec := 1; sec <= 8; sec++ {
		clock.Add(time.Second)
		slow.sample(clock.Now(), int64(sec)*1024)
	}
	if _, ok := slow.speed(); ok {
		t.Fatal("a speed is shown for a few KiB")
	}
	// no sample at all
	var none importMeter
	if _, ok := none.speed(); ok {
		t.Fatal("a speed without a sample")
	}
}

func TestImportMeterSmoothsAndLeavesPausesOut(t *testing.T) {
	clock := newManualClock()
	var m importMeter
	moved := int64(0)
	m.sample(clock.Now(), 0)
	step := func(rate int64) {
		clock.Add(time.Second)
		moved += rate
		m.sample(clock.Now(), moved)
	}
	for k := 0; k < 20; k++ {
		step(100 * mib)
	}
	// one slow second moves the speed a little, not all the way
	step(10 * mib)
	speed, _ := m.speed()
	if speed >= 100*mib || speed < 85*mib {
		t.Fatalf("after a slow second: %v MiB/s", speed/mib)
	}
	// a pause of a minute is not time spent: the speed and the average stay
	avgBefore, _ := m.average()
	m.pause(clock.Now(), moved)
	clock.Add(time.Minute)
	m.sample(clock.Now(), moved) // ignored while paused
	m.resume(clock.Now(), moved)
	for k := 0; k < 10; k++ {
		step(100 * mib)
	}
	avg, ok := m.average()
	if !ok || math.Abs(avg-avgBefore) > 0.05*avgBefore {
		t.Fatalf("average %v after the pause, %v before", avg/mib, avgBefore/mib)
	}
	if m.active != 31*time.Second {
		t.Fatalf("active = %v, want 31s", m.active)
	}
}

func TestImportMeterAverageNeedsEnoughToMeasure(t *testing.T) {
	clock := newManualClock()
	var short importMeter
	short.sample(clock.Now(), 0)
	clock.Add(2 * time.Second)
	short.sample(clock.Now(), 900*mib)
	if _, ok := short.average(); ok {
		t.Fatal("2 s is not a measurement")
	}
	var small importMeter
	small.sample(clock.Now(), 0)
	clock.Add(30 * time.Second)
	small.sample(clock.Now(), 100*mib)
	if _, ok := small.average(); ok {
		t.Fatal("100 MiB is not a measurement")
	}
	var stalled importMeter
	stalled.sample(clock.Now(), 0)
	clock.Add(time.Hour)
	stalled.sample(clock.Now(), 300*mib) // 0.08 MiB/s: below the floor
	if _, ok := stalled.average(); ok {
		t.Fatal("a stalled stream is a measurement")
	}
}

// job drives an importJob the way importProgress does: each call moves the clock one second and the app by rate bytes.
type jobDriver struct {
	j     *importJob
	clock *manualClock
	done  int64
}

func newJobDriver(planned []int64, stop float64) *jobDriver {
	clock := newManualClock()
	j := newImportJob("modavd", planned, stop)
	j.now = clock.Now
	return &jobDriver{j: j, clock: clock}
}

func (d *jobDriver) second(rate int64) importObservation {
	d.clock.Add(time.Second)
	d.done += rate
	return d.j.observe(d.done)
}

func TestImportJobRemaining(t *testing.T) {
	d := newJobDriver([]int64{100 * mib, 100 * mib}, 5)
	d.j.beginApp(100*mib, true)
	d.j.observe(0)
	// the install of the first app: no bytes, no time left to tell
	if p := d.j.pause(0); p != 0 {
		t.Fatalf("permille at the install = %d", p)
	}
	d.clock.Add(30 * time.Second)
	d.j.resume(0)
	var last importObservation
	for sec := 1; sec <= 8; sec++ {
		last = d.second(10 * mib)
		if sec < 5 && (last.Remaining != 0 || last.Speed != 0) {
			t.Fatalf("a time left after %d s: %+v", sec, last)
		}
	}
	// 80 MiB moved of 200: 120 MiB at 10 MiB/s, one more install, the shutdown
	want := 12.0 + importInstallSeconds + 5
	if math.Abs(last.Remaining-want) > 0.5 || math.Abs(last.Speed-10*mib) > 0.01*10*mib {
		t.Fatalf("observation %+v, want %v s at 10 MiB/s", last, want)
	}
	if last.Permille != 400 {
		t.Fatalf("permille = %d, want 400", last.Permille)
	}
	// the second app goes on from where the first stopped: the bar does not go back
	for sec := 0; sec < 2; sec++ {
		last = d.second(10 * mib)
	}
	d.done = 100 * mib
	last = d.j.observe(d.done)
	if last.Permille != 500 {
		t.Fatalf("end of the first app: permille %d", last.Permille)
	}
	d.j.beginApp(100*mib, true)
	d.done = 0
	last = d.j.observe(0)
	if last.Permille != 500 {
		t.Fatalf("start of the second app: permille %d", last.Permille)
	}
	if last.Remaining < 100*mib/(10*mib)+importInstallSeconds {
		t.Fatalf("second app: %+v", last)
	}
	// the last bytes: only the shutdown is left
	d.done = 100 * mib
	d.j.resume(0)
	last = d.j.observe(d.done)
	if last.Permille != 1000 || math.Abs(last.Remaining-5) > 0.5 {
		t.Fatalf("done: %+v", last)
	}
}

// An app whose APK the target already has takes no install and its bytes are the resources only.
func TestImportJobReusedAPK(t *testing.T) {
	d := newJobDriver([]int64{500 * mib}, 0)
	d.j.beginApp(300*mib, false) // the APK is reused: 200 MiB less than planned
	var last importObservation
	for sec := 1; sec <= 6; sec++ {
		last = d.second(10 * mib)
	}
	// 240 MiB left at 10 MiB/s, no install
	if math.Abs(last.Remaining-24) > 0.5 {
		t.Fatalf("remaining = %v, want 24", last.Remaining)
	}
}

func TestImportJobWithoutAJobDoesNothing(t *testing.T) {
	var j *importJob
	j.beginApp(1, true)
	j.setPlan([]int64{1})
	if o := j.observe(5); o.Remaining != 0 || o.Speed != 0 || o.Permille != -1 {
		t.Fatalf("nil job: %+v", o)
	}
	if j.pause(1) != -1 {
		t.Fatal("nil job pause")
	}
	j.resume(1)
	if _, ok := j.measured(); ok {
		t.Fatal("nil job measured")
	}
	if importJobFrom(context.Background()) != nil {
		t.Fatal("a job from nowhere")
	}
	// the transfer code with no job is the code the tests always ran
	var got []Progress
	p := &importProgress{pkg: "x", total: 4 * mib, report: func(p Progress) { got = append(got, p) }}
	p.attach(context.Background(), true)
	p.done = 2 * mib
	p.update()
	p.pause()
	p.resume()
	if len(got) != 3 || got[0].Done != 500 || got[0].Remaining != 0 || got[1].Step != "install" || got[1].Remaining != 0 || got[2].Step != "copy" {
		t.Fatalf("progress = %+v", got)
	}
}

func rootManager(t *testing.T) *Service {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Root: r, Log: logx.Nop()}
}

// measuredJob is a job that has moved 600 MiB at 60 MiB/s.
func measuredJob(t *testing.T, kind string) *importJob {
	t.Helper()
	d := newJobDriver([]int64{600 * mib}, 0)
	d.j.kind = kind
	d.j.beginApp(600*mib, false)
	d.j.observe(0)
	for sec := 0; sec < 10; sec++ {
		d.second(60 * mib)
	}
	return d.j
}

func TestRecordImportSpeed(t *testing.T) {
	m := rootManager(t)
	if got := m.lastImportSpeed("modavd"); got != 0 {
		t.Fatalf("a root with no import has a speed: %v", got)
	}
	// unrelated metadata is kept
	if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error { o.Set("portBase", jsonord.NewInt(31100)); return nil }); err != nil {
		t.Fatal(err)
	}
	m.recordImportSpeed(measuredJob(t, "modavd"))
	got := m.lastImportSpeed("modavd")
	if math.Abs(got-60*mib) > 0.01*60*mib {
		t.Fatalf("stored speed = %v MiB/s, want 60", got/mib)
	}
	if v, _ := m.Root.MetadataLoose().Obj().Get("portBase").Int(); v != 31100 {
		t.Fatalf("portBase lost: %v", v)
	}
	// the estimate of the next import starts from it
	est := EstimateImportTime(ImportEstimateInput{Bytes: 600 * mib, LastSpeed: m.lastImportSpeed("modavd")})
	if est.SpeedFrom != "last" || est.Seconds != 10 {
		t.Fatalf("estimate = %+v", est)
	}
	// each kind of source has its own speed, and the newest import replaces the old
	if m.lastImportSpeed("mumu") != 0 {
		t.Fatal("mumu has the speed of modavd")
	}
	slow := newJobDriver([]int64{300 * mib}, 0)
	slow.j.beginApp(300*mib, false)
	slow.j.observe(0)
	for sec := 0; sec < 10; sec++ {
		slow.second(30 * mib)
	}
	m.recordImportSpeed(slow.j)
	if got := m.lastImportSpeed("modavd"); math.Abs(got-30*mib) > 0.01*30*mib {
		t.Fatalf("the newest speed is not kept: %v MiB/s", got/mib)
	}
	// a stored value that makes no sense is not used
	if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error {
		all := jsonord.NewObject()
		entry := jsonord.NewObject()
		entry.Obj().Set("bytesPerSecond", jsonord.NewInt(7))
		all.Obj().Set("modavd", entry)
		o.Set(importSpeedKey, all)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := m.lastImportSpeed("modavd"); got != 0 {
		t.Fatalf("7 B/s is used: %v", got)
	}
	if err := m.Root.UpdateMetadata(func(o *jsonord.Obj) error { o.Set(importSpeedKey, jsonord.NewString("fast")); return nil }); err != nil {
		t.Fatal(err)
	}
	if got := m.lastImportSpeed("modavd"); got != 0 {
		t.Fatalf("a string is used: %v", got)
	}
	m.recordImportSpeed(measuredJob(t, "modavd")) // and the next import writes over it
	if got := m.lastImportSpeed("modavd"); got == 0 {
		t.Fatal("the speed was not written over a broken entry")
	}
}

// Only an import that moved everything updates the speed: a failed app, a half done one, an error or a cancel leave it.
func TestFailedOrCanceledImportKeepsTheSpeed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		results []GameImportResult
		err     error
		stored  bool
	}{
		{"finished", []GameImportResult{{Package: "a"}, {Package: "b"}}, nil, true},
		{"one app failed", []GameImportResult{{Package: "a"}, {Package: "b", Error: "boom"}}, nil, false},
		{"one app half done", []GameImportResult{{Package: "a", Incomplete: true}}, nil, false},
		{"canceled", []GameImportResult{{Package: "a"}}, errors.New("已取消"), false},
		{"no result", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := rootManager(t)
			before, _ := os.ReadFile(m.Root.MetadataPath())
			m.recordIfFinished(measuredJob(t, "modavd"), tc.results, tc.err)
			got := m.lastImportSpeed("modavd")
			if tc.stored != (got > 0) {
				t.Fatalf("stored speed = %v, want stored=%v", got, tc.stored)
			}
			if after, _ := os.ReadFile(m.Root.MetadataPath()); !tc.stored && string(before) != string(after) {
				t.Fatalf("mas-avd.json changed: %q -> %q", before, after)
			}
		})
	}
	// an import too small to measure keeps the number there is
	m := rootManager(t)
	m.recordImportSpeed(measuredJob(t, "modavd"))
	first := m.lastImportSpeed("modavd")
	tiny := newJobDriver([]int64{10 * mib}, 0)
	tiny.j.beginApp(10*mib, false)
	tiny.j.observe(0)
	for sec := 0; sec < 3; sec++ {
		tiny.second(3 * mib)
	}
	m.recordIfFinished(tiny.j, []GameImportResult{{Package: "a"}}, nil)
	if got := m.lastImportSpeed("modavd"); got != first {
		t.Fatalf("a tiny import changed the speed: %v -> %v", first, got)
	}
	m.recordIfFinished(nil, []GameImportResult{{Package: "a"}}, nil) // no job: nothing to keep
}

// importInstanceGame with a job in its context: the install pause is no time spent, the stage says what it is, the
// time left is told in the byte stages only, and the bar never goes back.
func TestImportInstanceGameTellsTheTimeLeft(t *testing.T) {
	clock := newManualClock()
	recordStream(t, func(read, write string) int {
		switch {
		case strings.HasPrefix(write, "cat > "):
			return 20 * mib
		case strings.Contains(read, "/obb/"):
			return 10 * mib
		}
		return 30 * mib
	})
	inner := importStreamFunc
	setTestVar(t, &importStreamFunc, func(ctx context.Context, src, dst importDevice, read, write string, copyData func(w io.Writer, r io.Reader) error) error {
		clock.Add(10 * time.Second) // each stream takes 10 s, whatever its size
		return inner(ctx, src, dst, read, write, copyData)
	})
	src, dst, apk := importInstanceGuests(t)
	reply := dst.reply
	dst.reply = func(script string) (string, error) {
		if strings.Contains(script, "pm install") {
			clock.Add(30 * time.Second) // the install
		}
		return reply(script)
	}
	plan := instanceGamePlan{
		Package: "example.game", APKs: []string{apk}, APKBytes: 20 * mib,
		Resources: []instanceResource{
			{Path: "/sdcard/Android/data/example.game/files", Size: 30 * mib},
			{Path: "/sdcard/Android/obb/example.game/main.obb", Size: 10 * mib},
		},
		ResourceBytes: 40 * mib,
	}
	job := newImportJob("modavd", []int64{60 * mib}, 10)
	job.now = clock.Now
	ctx := withImportJob(context.Background(), job)
	var got []Progress
	res, err := importInstanceGame(ctx, src.device(), dst.device(), plan, func(p Progress) { got = append(got, p) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Incomplete || res.APKHash != "match" {
		t.Fatalf("result %+v", res)
	}
	prev, installs, withTime := -1, 0, 0
	for _, p := range got {
		if p.Done < prev {
			t.Fatalf("the bar went back: %d after %d (%+v)", p.Done, prev, got)
		}
		prev = p.Done
		switch p.Step {
		case "install":
			installs++
			if p.Remaining != 0 || p.Speed != 0 || p.Message != "正在安装 example.game…" {
				t.Fatalf("the install stage tells a time: %+v", p)
			}
		case "copy":
			if p.Remaining > 0 {
				withTime++
			}
		}
	}
	if installs != 1 {
		t.Fatalf("install stages = %d in %+v", installs, got)
	}
	last := got[len(got)-1]
	// 60 MiB over 30 s of transfer (the 30 s install left out): 2 MiB/s, nothing left but the shutdown
	if last.Step != "copy" || last.Done != 1000 || last.DoneBytes != 60*mib || last.Remaining != 10 || withTime == 0 {
		t.Fatalf("last report %+v (%d with a time)", last, withTime)
	}
	if math.Abs(last.Speed-2*mib) > 0.02*2*mib {
		t.Fatalf("speed %v MiB/s, want 2", last.Speed/mib)
	}
	// 60 MiB is too little to be kept as a measurement, but the meter holds it: 30 s of transfer, not 60 s
	if avg := float64(job.meter.moved) / job.meter.active.Seconds(); math.Abs(avg-2*mib) > 0.02*2*mib {
		t.Fatalf("average %v MiB/s over %v: the install pause was counted as time", avg/mib, job.meter.active)
	}
}

// The apps of an import report one bar and one time over all of them.
func TestImportInstanceEachHasOneTimeForAllApps(t *testing.T) {
	clock := newManualClock()
	planned := []int64{200 * mib, 200 * mib}
	job := newImportJob("modavd", planned, 0)
	job.now = clock.Now
	ctx := withImportJob(context.Background(), job)
	setTestVar(t, &importInstanceGameFunc, func(ctx context.Context, _, _ importDevice, plan instanceGamePlan, progress func(Progress)) (GameImportResult, error) {
		p := &importProgress{pkg: plan.Package, total: 200 * mib, report: progress}
		p.attach(ctx, false)
		p.update()
		for sec := 0; sec < 10; sec++ {
			clock.Add(time.Second)
			p.done += 20 * mib
			p.update()
		}
		if plan.Package == "bad.app" {
			return GameImportResult{Package: plan.Package, Incomplete: true}, errors.New("boom")
		}
		return GameImportResult{Package: plan.Package}, nil
	})
	m := rootManager(t)
	var got []Progress
	results := m.importInstanceEach(ctx, importDevice{}, importDevice{}, []instanceGamePlan{{Package: "good.app"}, {Package: "bad.app"}},
		func(p Progress) { got = append(got, p) })
	prev := 0
	var firstOfSecond Progress
	for _, p := range got {
		if p.Step != "copy" || p.Total == 0 {
			continue
		}
		if p.Done < prev {
			t.Fatalf("the bar went back at %+v", p)
		}
		prev = p.Done
		if p.DoneBytes == 0 && p.Done >= 500 && firstOfSecond.Total == 0 {
			firstOfSecond = p
		}
	}
	if firstOfSecond.Done != 500 {
		t.Fatalf("the second app starts at %+v, want half way", firstOfSecond)
	}
	// during the first app the time left includes the second one: 280 MiB at 20 MiB/s, and the second app's install
	// (every later app is taken for one that installs)
	var mid Progress
	for _, p := range got {
		if p.Step == "copy" && p.DoneBytes == 120*mib && p.Total > 0 && p.Done < 500 {
			mid = p
		}
	}
	if math.Abs(mid.Remaining-(14+importInstallSeconds)) > 0.5 {
		t.Fatalf("time left at 120 of 400 MiB: %+v", mid)
	}
	// one app failed: the speed of the import is not kept ...
	m.recordIfFinished(job, results, nil)
	if m.lastImportSpeed("modavd") != 0 {
		t.Fatal("an import with a failed app updated the speed")
	}
	// ... though the transfer was long enough to measure
	m.recordIfFinished(job, []GameImportResult{{Package: "good.app"}, {Package: "bad.app"}}, nil)
	if got := m.lastImportSpeed("modavd"); math.Abs(got-20*mib) > 0.01*20*mib {
		t.Fatalf("measured speed %v MiB/s, want 20", got/mib)
	}
}
