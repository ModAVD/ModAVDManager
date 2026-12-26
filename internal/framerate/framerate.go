// Package framerate reads from SurfaceFlinger's timestats what an instance really showed, and defines the line a minute
// kept of it in logs\mas_<i>-fps.log. The logcat capture helper (internal/emu/diag) writes that log and the problem
// report reads it, so a report collected after the instance has closed still says how smoothly a game ran.
package framerate

import (
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const timestats = "dumpsys SurfaceFlinger --timestats "

const (
	// StartCommand starts a recording. SurfaceFlinger clears before it enables, whatever the order of the arguments.
	StartCommand = timestats + "-clear -enable >/dev/null"
	// RecordCommand prints what was recorded since the last clear and goes on recording from there. SurfaceFlinger
	// dumps, clears and enables in this order in one call; the enable is for a guest whose recording was stopped.
	RecordCommand = timestats + "-dump -maxlayers 5 -clear -enable"
	// StopCommand ends a recording nobody else needs.
	StopCommand = timestats + "-disable -clear >/dev/null 2>&1"
)

// SlowMS: a frame that came this much later than the one before is one somebody sees as a hitch.
const SlowMS = 100

// sampleApps is how many apps a sample keeps, the busiest first.
const sampleApps = 3

// recordingFresh: a log touched this recently has a recorder behind it (it does so when it starts and every minute).
const recordingFresh = 3 * time.Minute

// LogName is the log of an instance (avd is its name, mas_<i>).
func LogName(avd string) string { return avd + "-fps.log" }

// LockPath is held around every use of an instance's timestats: the recorder clears them, which would cut the problem
// report's own sample short.
func LockPath(logsDir, avd string) string { return filepath.Join(logsDir, "."+LogName(avd)+".lock") }

// Recording reports whether the recorder of a log with this mtime is running, also before its first line and while the
// guest does not answer.
func Recording(mtime, now time.Time) bool { return now.Sub(mtime) < recordingFresh }

// Sample is one line of the log.
type Sample struct {
	Time    string `json:"time"` // the end of the window, RFC 3339
	QemuPID uint32 `json:"qemu_pid"`
	WindowS int    `json:"window_s"`
	Apps    []App  `json:"apps,omitempty"` // none: nothing on the screen changed
}

// App is what one app showed in a window: its busiest layer, which for a game is the game's own surface.
type App struct {
	App    string  `json:"app"` // the package, or the layer's name when it has none
	Frames int     `json:"frames"`
	FPS    float64 `json:"fps"`    // frames over the whole window
	P50MS  int     `json:"p50_ms"` // between two frames
	P95MS  int     `json:"p95_ms"`
	Slow   int     `json:"slow"` // intervals of SlowMS or more
	MaxMS  int     `json:"max_ms"`
}

// NewSample reads RecordCommand's output. elapsed, the time since the last sample, is the window when the dump does not
// give a believable one. ok is false for anything that is not a timestats dump.
func NewSample(out string, at time.Time, qemuPID uint32, elapsed time.Duration) (s Sample, ok bool) {
	window, ok := statsWindow(out)
	if !ok {
		return Sample{}, false
	}
	if window <= 0 || window > elapsed+recordingFresh {
		window = elapsed
	}
	seconds := max(1, int(window.Round(time.Second)/time.Second))
	s = Sample{Time: at.Format(time.RFC3339), QemuPID: qemuPID, WindowS: seconds}
	busiest := map[string]Layer{}
	for _, l := range ParseTimestats(out) {
		if l.Frames == 0 {
			continue
		}
		app := AppOf(l.Name)
		if old, seen := busiest[app]; !seen || l.Frames > old.Frames {
			busiest[app] = l
		}
	}
	for app, l := range busiest {
		a := App{App: app, Frames: l.Frames, FPS: math.Round(float64(l.Frames)/float64(seconds)*10) / 10}
		a.P50MS, a.P95MS, _ = Percentiles(l.Intervals)
		for ms, n := range l.Intervals {
			a.MaxMS = max(a.MaxMS, ms)
			if ms >= SlowMS {
				a.Slow += n
			}
		}
		s.Apps = append(s.Apps, a)
	}
	sort.Slice(s.Apps, func(i, j int) bool {
		if s.Apps[i].Frames != s.Apps[j].Frames {
			return s.Apps[i].Frames > s.Apps[j].Frames
		}
		return s.Apps[i].App < s.Apps[j].App
	})
	s.Apps = s.Apps[:min(len(s.Apps), sampleApps)]
	return s, true
}

var (
	statsStart = regexp.MustCompile(`(?m)^statsStart = ([0-9]+)`)
	statsEnd   = regexp.MustCompile(`(?m)^statsEnd = ([0-9]+)`)
	// layerPackage is the package of "5d9c4fb SurfaceView[com.example.game/com.example.game.Main](BLAST)#121" and of
	// "com.example.app/com.example.app.Main#201".
	layerPackage = regexp.MustCompile(`([A-Za-z]\w*(?:\.\w+)+)/`)
	layerSerial  = regexp.MustCompile(`#[0-9]+$`)
	layerHandle  = regexp.MustCompile(`^[0-9a-f]{5,8} `)
)

// statsWindow is how long the dump says it recorded (Unix seconds at both ends); ok says that out is a dump at all.
func statsWindow(out string) (time.Duration, bool) {
	from, to := statsStart.FindStringSubmatch(out), statsEnd.FindStringSubmatch(out)
	if from == nil || to == nil {
		return 0, false
	}
	a, _ := strconv.ParseInt(from[1], 10, 64)
	b, _ := strconv.ParseInt(to[1], 10, 64)
	if a <= 0 || b < a || b-a > int64(24*time.Hour/time.Second) {
		return 0, true
	}
	return time.Duration(b-a) * time.Second, true
}

// AppOf is the package a layer belongs to; a system layer without one keeps its name, less what changes every boot.
func AppOf(layer string) string {
	if m := layerPackage.FindStringSubmatch(layer); m != nil {
		return m[1]
	}
	return layerHandle.ReplaceAllString(layerSerial.ReplaceAllString(layer, ""), "")
}

// Layer is one layer block of a dump.
type Layer struct {
	Name       string
	Frames     int
	AverageFPS float64
	Intervals  map[int]int // present to present, ms bucket → frames
}

var (
	field      = regexp.MustCompile(`^\s*(\w+) = (.*)$`)
	histBucket = regexp.MustCompile(`([0-9]+)ms=([0-9]+)`)
)

// ParseTimestats reads the per-layer blocks of `dumpsys SurfaceFlinger --timestats -dump`: each starts with
// "layerName = …"; the global block before the first one is skipped.
func ParseTimestats(out string) []Layer {
	var layers []Layer
	var cur *Layer
	nextHist := false
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if nextHist {
			nextHist = false
			if cur != nil {
				for _, m := range histBucket.FindAllStringSubmatch(line, -1) {
					ms, _ := strconv.Atoi(m[1])
					n, _ := strconv.Atoi(m[2])
					if n > 0 {
						cur.Intervals[ms] += n
					}
				}
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "present2present histogram") {
			nextHist = true
			continue
		}
		m := field.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key, val := m[1], strings.TrimSpace(m[2])
		switch {
		case key == "layerName":
			layers = append(layers, Layer{Name: val, Intervals: map[int]int{}})
			cur = &layers[len(layers)-1]
		case cur == nil:
		case key == "totalFrames":
			cur.Frames, _ = strconv.Atoi(val)
		case key == "averageFPS":
			cur.AverageFPS, _ = strconv.ParseFloat(val, 64)
		}
	}
	return layers
}

// Percentiles: the buckets holding the median and the 95th percentile frame.
func Percentiles(h map[int]int) (med, p95 int, ok bool) {
	total := 0
	keys := make([]int, 0, len(h))
	for k, n := range h {
		total += n
		keys = append(keys, k)
	}
	if total == 0 {
		return 0, 0, false
	}
	sort.Ints(keys)
	at := func(q float64) int {
		need := int(q*float64(total) + 0.999999)
		seen := 0
		for _, k := range keys {
			if seen += h[k]; seen >= need {
				return k
			}
		}
		return keys[len(keys)-1]
	}
	return at(0.5), at(0.95), true
}
