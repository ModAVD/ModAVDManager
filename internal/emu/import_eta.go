// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

// The time of a game import (ModAVD/ModAVD#576): the estimate shown before it starts (the import dialog, `game-apps`,
// the first line of `import-game`) and the time left while it runs. The manager's page, the HTTP answers and the
// command line all read the numbers from here.
//
// Before the start: bytes / speed + fixed times. The bytes are what the source counted (the APKs and the resources);
// the speed is the one the last finished import of this root from that kind of source measured (importSpeed in
// mas-avd.json), else ImportDefaultSpeed. The fixed times are the starts of the instances the import has to start itself, the install of
// each APK and the shutdown of the instances it started.
//
// While it runs: the bytes still to move / the speed the transfer has now (a sliding average of the bytes moved per
// second, install pauses left out), plus the installs still to come and the shutdown. Nothing is said before the
// speed has settled, and nothing in the stages that move no bytes (starting, installing, shutting down).
//
// The numbers come from the runs of 2026-12-14 (a classic instance into a new-engine one, local disk): 1999
// (20071 MiB), Arknights (17696 MiB) and Onmyoji (21396 MiB) took 4:56, 4:04 and 4:50 in all.
//   - source instance: 17–21 s from the start to the end of counting the sizes (boot included): 20 s.
//   - target instance: 10–14 s from its start to the first byte: 15 s.
//   - installing the APK (the pause in the byte count, the hash check included): 15, 17 and 32 s: 30 s each.
//   - shutdown: the target 1.0–2.6 s, the source 5.0–7.2 s: 3 s and 7 s.
//   - bytes: 236, 184 and 223 s without the install pause = 85, 96 and 96 MiB/s. That is a development computer; users'
//     are slower and a too-short estimate is worse than a too-long one, so the default is 40 MiB/s, less than half of
//     the slowest run. The first import of a root measures its own speed, and the estimates after it use that.

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"modavd/internal/jsonord"
)

const (
	// ImportDefaultSpeed is bytes per second (40 MiB/s) when the root has no measurement of its own.
	ImportDefaultSpeed = 40 << 20

	importSourceBootSeconds = 20
	importTargetBootSeconds = 15
	importInstallSeconds    = 30
	importSourceStopSeconds = 7
	importTargetStopSeconds = 3

	// A speed outside these is no measurement of a transfer (a clock jump, a stalled stream): it is not stored and a
	// stored one outside them is not used.
	importSpeedFloor   = 1 << 20
	importSpeedCeiling = 4 << 30
	// What a finished import has to have moved, and for how long (install pauses left out), to count as a measurement.
	importSpeedMinBytes = 256 << 20
	importSpeedMinTime  = 5 * time.Second
	// The time left is not shown before this much has moved for this long: the first seconds of a transfer say
	// little about the rest.
	importShowAfterTime  = 5 * time.Second
	importShowAfterBytes = 16 << 20
	// importSpeedTau is the time constant of the sliding average.
	importSpeedTau = 10 * time.Second
	// importMaxSeconds keeps the text readable and the integers small.
	importMaxSeconds = 100 * 3600

	// importSpeedKey is mas-avd.json's importSpeed: {"<source kind>": {"bytesPerSecond", "at"}}, the speed the last
	// finished import from that kind of source measured, in bytes per second and when (Unix seconds).
	importSpeedKey = "importSpeed"
)

// ImportEstimateInput is what an estimate takes.
type ImportEstimateInput struct {
	// Bytes is the APKs and resources to move; Installs the apps whose APK is installed (all of them when it is not
	// known that the target has the same one).
	Bytes    int64
	Installs int
	// BootSource and BootTarget: the instance still has to be started for this import. StopSource and StopTarget: the
	// import shuts it down at the end (it started it, or took over the start of the browsing).
	BootSource, BootTarget bool
	StopSource, StopTarget bool
	// LastSpeed is the speed the root's last import measured, bytes per second; 0 when there is none.
	LastSpeed float64
}

// ImportEstimate is the answer. Speed is the bytes per second the estimate used, SpeedFrom where it comes from:
// "last" (this root's last import) or "default".
type ImportEstimate struct {
	Seconds   int    `json:"seconds"`
	Bytes     int64  `json:"bytes"`
	Speed     int64  `json:"speed"`
	SpeedFrom string `json:"speed_from"`
}

func importSpeedValid(v float64) bool {
	return !math.IsNaN(v) && v >= importSpeedFloor && v <= importSpeedCeiling
}

// importSpeedOrDefault is the speed to estimate with, and where it came from.
func importSpeedOrDefault(last float64) (float64, string) {
	if importSpeedValid(last) {
		return last, "last"
	}
	return ImportDefaultSpeed, "default"
}

// importFixedSeconds is the time of the stages that move no bytes.
func importFixedSeconds(installs int, bootSource, bootTarget, stopSource, stopTarget bool) float64 {
	s := float64(max(0, installs) * importInstallSeconds)
	if bootSource {
		s += importSourceBootSeconds
	}
	if bootTarget {
		s += importTargetBootSeconds
	}
	if stopSource {
		s += importSourceStopSeconds
	}
	if stopTarget {
		s += importTargetStopSeconds
	}
	return s
}

// EstimateImportTime is the time of an import that has not started, rounded up to whole seconds.
func EstimateImportTime(in ImportEstimateInput) ImportEstimate {
	speed, from := importSpeedOrDefault(in.LastSpeed)
	bytes := max(0, in.Bytes)
	sec := float64(bytes)/speed + importFixedSeconds(in.Installs, in.BootSource, in.BootTarget, in.StopSource, in.StopTarget)
	return ImportEstimate{Seconds: int(math.Ceil(min(sec, importMaxSeconds))), Bytes: bytes, Speed: int64(speed), SpeedFrom: from}
}

// ImportDurationText is a time in the words of the dialog and the command line: "不到 1 分钟" below a minute, then
// "约 N 分钟", and from an hour on "约 N 小时 M 分钟" ("约 N 小时" on the hour).
func ImportDurationText(seconds float64) string {
	if !(seconds >= 60) {
		return "不到 1 分钟"
	}
	minutes := int(math.Round(min(seconds, importMaxSeconds) / 60))
	if minutes < 60 {
		return fmt.Sprintf("约 %d 分钟", minutes)
	}
	if m := minutes % 60; m > 0 {
		return fmt.Sprintf("约 %d 小时 %d 分钟", minutes/60, m)
	}
	return fmt.Sprintf("约 %d 小时", minutes/60)
}

// ImportEstimateText is the line before the start.
func ImportEstimateText(seconds float64) string {
	return fmt.Sprintf("预计用时：%s", ImportDurationText(seconds))
}

// Line is the message of a progress event for people: while the bytes of a game import move and the transfer has a
// time left to tell, the message is followed by it ("正在导入 …（5 / 10 MiB），剩余约 3 分钟"). The command line and the
// manager (cards, activity list) both show this one, so the time left is worked out and worded in one place; the
// stages that move no bytes (install, start, estimate) have none.
func (p Progress) Line() string {
	if p.Step == "copy" && p.Remaining > 0 {
		return fmt.Sprintf("%s，剩余%s", p.Message, ImportDurationText(p.Remaining))
	}
	return p.Message
}

// importMeter measures the speed of one transfer from the running total of bytes moved. A pause (an install) is not
// part of the time.
type importMeter struct {
	started   bool
	paused    bool
	last      time.Time
	lastBytes int64
	active    time.Duration
	moved     int64
	ema       float64
}

// sample records that total bytes have moved by now.
func (m *importMeter) sample(now time.Time, total int64) {
	if !m.started {
		m.started, m.last, m.lastBytes = true, now, total
		return
	}
	if m.paused {
		return
	}
	dt := now.Sub(m.last)
	if dt <= 0 {
		return
	}
	db := max(0, total-m.lastBytes)
	m.active += dt
	m.moved += db
	if dt >= 100*time.Millisecond {
		inst := float64(db) / dt.Seconds()
		switch {
		case m.ema == 0:
			m.ema = inst
		default:
			m.ema += (1 - math.Exp(-dt.Seconds()/importSpeedTau.Seconds())) * (inst - m.ema)
		}
	}
	m.last, m.lastBytes = now, total
}

func (m *importMeter) pause(now time.Time, total int64) {
	m.sample(now, total)
	m.paused = true
}

func (m *importMeter) resume(now time.Time, total int64) {
	if m.paused {
		m.paused, m.last, m.lastBytes = false, now, total
	}
}

// speed is the current speed once it is worth showing.
func (m *importMeter) speed() (float64, bool) {
	if !m.started || m.active < importShowAfterTime || m.moved < importShowAfterBytes || !importSpeedValid(m.ema) {
		return 0, false
	}
	return m.ema, true
}

// average is the speed over the whole transfer, when it moved enough to say anything.
func (m *importMeter) average() (float64, bool) {
	if m.active < importSpeedMinTime || m.moved < importSpeedMinBytes {
		return 0, false
	}
	v := float64(m.moved) / m.active.Seconds()
	return v, importSpeedValid(v)
}

// importJob follows one import over all its apps: the bytes moved so far, the bytes still to come, the installs
// still to come. importProgress (one per app) feeds it; it is passed down in the context so the functions the
// tests replace keep their signatures.
type importJob struct {
	mu   sync.Mutex
	now  func() time.Time
	kind string // the source kind: the key the measured speed is stored under

	stop    float64 // seconds the shutdown at the end takes
	planned []int64 // bytes of each app, in order (an app's own total replaces its entry when it begins)
	begun   int     // apps begun

	base           int64 // bytes moved by the apps before the current one
	done, total    int64 // the current app
	installPending bool  // the current app's APK is not installed yet
	meter          importMeter
}

func newImportJob(kind string, planned []int64, stop float64) *importJob {
	return &importJob{now: time.Now, kind: kind, planned: append([]int64(nil), planned...), stop: stop}
}

type importJobKey struct{}

func withImportJob(ctx context.Context, j *importJob) context.Context {
	return context.WithValue(ctx, importJobKey{}, j)
}

// importJobFrom is the job of ctx, nil when there is none (every method of a nil job does nothing).
func importJobFrom(ctx context.Context) *importJob {
	j, _ := ctx.Value(importJobKey{}).(*importJob)
	return j
}

// hasPlan reports whether the job knows its apps.
func (j *importJob) hasPlan() bool {
	if j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.planned) > 0
}

// setPlan gives a job made before the sizes were known its apps.
func (j *importJob) setPlan(planned []int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.planned = append([]int64(nil), planned...)
}

// beginApp: the next app starts, its own total (reuse already taken off) and whether it installs an APK.
func (j *importJob) beginApp(total int64, installs bool) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.base += j.done
	j.done, j.total, j.installPending = 0, total, installs
	if j.begun < len(j.planned) {
		j.planned[j.begun] = total
	} else {
		j.planned = append(j.planned, total)
	}
	j.begun++
}

// importObservation is what a job tells at one moment: the speed and the time left (0 and 0 while they are not worth
// showing) and how far the whole import is, in thousandths (-1: not known, the caller uses its own app's).
type importObservation struct {
	Speed, Remaining float64
	Permille         int
}

// left is the bytes still to move in all, and the apps after the current one (caller holds mu).
func (j *importJob) left() (bytes int64, laterApps int) {
	bytes = max(0, j.total-j.done)
	for _, b := range j.planned[min(j.begun, len(j.planned)):] {
		bytes += b
		laterApps++
	}
	return bytes, laterApps
}

// permille is the progress of the whole import, so that the bar of a job with several apps goes on from one app to
// the next (the page drops an update that is behind the last one).
func (j *importJob) permille() int {
	left, _ := j.left()
	moved := j.base + j.done
	return int(max(0, min(1000, 1000*moved/max(1, moved+left))))
}

// observe records that the current app has moved done bytes and says where the import is.
func (j *importJob) observe(done int64) importObservation {
	if j == nil {
		return importObservation{Permille: -1}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.done = done
	j.meter.sample(j.now(), j.base+done)
	obs := importObservation{Permille: j.permille()}
	speed, ok := j.meter.speed()
	if !ok {
		return obs
	}
	left, laterApps := j.left()
	installs := laterApps
	if j.installPending {
		installs++
	}
	sec := float64(left)/speed + float64(installs*importInstallSeconds) + j.stop
	obs.Speed, obs.Remaining = speed, max(1, min(sec, importMaxSeconds))
	return obs
}

// pause: the current app starts its install. It returns the progress of the whole import (-1 when not known).
func (j *importJob) pause(done int64) int {
	if j == nil {
		return -1
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.done = done
	j.meter.pause(j.now(), j.base+done)
	return j.permille()
}

// resume ends the pause of an install: the APK of the current app is in.
func (j *importJob) resume(done int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.done = done
	j.installPending = false
	j.meter.resume(j.now(), j.base+done)
}

// measured is the speed of the whole transfer so far, bytes per second, when it is enough to be a measurement.
func (j *importJob) measured() (float64, bool) {
	if j == nil {
		return 0, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.meter.average()
}

// lastImportSpeed is the speed the last finished import from a source of this kind measured in this root, 0 if none.
func (m *Manager) lastImportSpeed(kind string) float64 {
	if m == nil || m.Root == nil {
		return 0
	}
	v, ok := m.Root.MetadataLoose().Obj().Get(importSpeedKey).Obj().Get(kind).Obj().Get("bytesPerSecond").Int()
	if !ok || !importSpeedValid(float64(v)) {
		return 0
	}
	return float64(v)
}

// recordIfFinished keeps the speed of an import that moved everything: it ended without an error (a failure, a cancel)
// and no app of it failed or was left half done. Only such an import says how fast this computer moves a game.
func (m *Manager) recordIfFinished(j *importJob, results []GameImportResult, err error) {
	if j == nil || err != nil || len(results) == 0 {
		return
	}
	for _, r := range results {
		if r.Error != "" || r.Incomplete {
			return
		}
	}
	m.recordImportSpeed(j)
}

// recordImportSpeed keeps what a finished import measured as the speed the next estimate of this root starts from.
// It is called only for an import that finished without a failure or a cancel, and only a transfer long enough to
// measure is kept; failing to write it is only logged.
func (m *Manager) recordImportSpeed(j *importJob) {
	speed, ok := j.measured()
	if !ok {
		return
	}
	err := m.Root.EditMetadata(func(o *jsonord.Obj) (bool, error) {
		all := o.Get(importSpeedKey).Clone()
		if all == nil || all.Kind() != jsonord.Object {
			all = jsonord.NewObject()
		}
		entry := jsonord.NewObject()
		entry.Obj().Set("bytesPerSecond", jsonord.NewInt(int64(speed)))
		entry.Obj().Set("at", jsonord.NewInt(time.Now().Unix()))
		all.Obj().Set(j.kind, entry)
		o.Set(importSpeedKey, all)
		return true, nil
	})
	if err != nil {
		m.Log.Warnf("没能记下这次导入的速度：%v", err)
	}
}
