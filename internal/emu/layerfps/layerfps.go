// Package layerfps samples one foreground SurfaceView, never the host window.
package layerfps

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Shell must return an error for nonzero guest exit status.
type Shell func(context.Context, string, time.Duration) (string, error)

var ErrUnavailable = errors.New("foreground frame timings unavailable")

type Result struct {
	DisplayHz  float64 `json:"display_hz"`
	RenderHz   float64 `json:"render_hz"`
	SFPeriodHz float64 `json:"sf_period_hz"`
	Presented  int     `json:"presented"`
	Seconds    float64 `json:"seconds"`
	PresentFPS float64 `json:"present_fps"`
	// Rate range from query durations and the centisecond guest clock.
	FPSLow  float64 `json:"fps_low"`
	FPSHigh float64 `json:"fps_high"`
	// Nearest rank over adjacent newly observed presents only. No stale anchor.
	Intervals int     `json:"intervals"`
	P95MS     float64 `json:"p95_ms"`
}

var (
	activity = regexp.MustCompile(`topResumedActivity=\s*ActivityRecord\{([0-9a-fA-F]+) u0 ([A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z][A-Za-z0-9_]*)+)/([A-Za-z0-9_.$]+)[ }\t]`)
	resumed  = regexp.MustCompile(`\bmResumedActivity[=:]\s*ActivityRecord\{([a-fA-F0-9]+) `)
	vsync    = regexp.MustCompile(`\bvsyncRate=([0-9.]+)`)
	render   = regexp.MustCompile(`\bmActiveRenderFrameRate=([0-9.]+)`)
	pid      = regexp.MustCompile(`^[1-9][0-9]*$`)
	surface  = regexp.MustCompile(`^(?:[a-fA-F0-9]+ )?SurfaceView\[([a-zA-Z0-9_.]+)/([a-zA-Z0-9_.$]+)\]\(BLAST\)#[0-9]+$`)
)

type target struct {
	token, pid, layer string
	display, render   float64
}

func rate(out string, key *regexp.Regexp) float64 {
	found := key.FindAllStringSubmatch(out, -1)
	if len(found) != 1 {
		return 0
	}
	n, err := strconv.ParseFloat(found[0][1], 64)
	if err != nil || n < 1 || n > 500.1 {
		return 0
	}
	return n
}

func identify(ctx context.Context, shell Shell) (target, error) {
	const current = `dumpsys activity activities | grep -E 'topResumedActivity=|mResumedActivity[=:]'
dumpsys display | grep -E 'mActiveSfDisplayMode=|mActiveRenderFrameRate='`
	out, err := shell(ctx, current, 3*time.Second)
	if err != nil {
		return target{}, err
	}
	a := activity.FindStringSubmatch(out)
	t := target{display: rate(out, vsync), render: rate(out, render)}
	if strings.Count(out, "topResumedActivity=") != 1 || a == nil || t.display == 0 || t.render == 0 {
		return target{}, ErrUnavailable
	}
	// In split screen, another task may be resumed alongside the top one.
	// A repeated record for the same Activity is harmless.
	for _, other := range resumed.FindAllStringSubmatch(out, -1) {
		if other[1] != a[1] {
			return target{}, ErrUnavailable
		}
	}
	pkg := a[2]
	full := func(name string) string {
		if strings.HasPrefix(name, ".") {
			return pkg + name
		}
		return name
	}
	// pkg and the final layer are strictly matched before shell interpolation.
	out, err = shell(ctx, "pidof '"+pkg+"' && dumpsys SurfaceFlinger --list | grep -F 'SurfaceView["+pkg+"/'", 3*time.Second)
	if err != nil {
		return target{}, err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	t.token, t.pid = a[1], strings.TrimSpace(lines[0])
	if !pid.MatchString(t.pid) {
		return target{}, ErrUnavailable
	}
	for _, line := range lines[1:] {
		name := strings.TrimSpace(line)
		name = strings.TrimPrefix(name, "RequestedLayerState")
		if strings.HasPrefix(name, "{") && strings.HasSuffix(name, "}") {
			name, _, _ = strings.Cut(name[1:len(name)-1], " parentId=")
		}
		found := surface.FindStringSubmatch(name)
		if found == nil {
			if strings.Contains(name, "](BLAST)#") && !strings.Contains(name, "Background for ") {
				return target{}, ErrUnavailable
			}
			continue
		}
		if t.layer != "" || found[1] != pkg || full(found[2]) != full(a[3]) {
			return target{}, ErrUnavailable
		}
		t.layer = name
	}
	if t.layer == "" {
		return target{}, ErrUnavailable
	}
	return t, nil
}

// Measure makes a bounded read-only batch, with identity checks at both ends.
// The second SF column counts distinct presentation timestamps. It does not
// establish scene changes, simulation rate, or application submission rate.
func Measure(ctx context.Context, shell Shell) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	before, err := identify(ctx, shell)
	if err != nil {
		return Result{}, err
	}
	// Even at 500 Hz, nominally <=75 new rows per poll in a 127-entry ring.
	polls, delay := 11, "0.300"
	if before.display > 240.1 {
		polls, delay = 21, "0.150"
	}
	script := fmt.Sprintf(`i=0
while :; do
  read up rest < /proc/uptime || exit 1
  echo "@$up"
  dumpsys SurfaceFlinger --latency '%s' || exit 1
  read up rest < /proc/uptime || exit 1
  echo "!$up"
  i=$((i+1))
  [ "$i" -lt %d ] || break
  sleep %s || exit 1
done`, before.layer, polls, delay)
	raw, err := shell(ctx, script, 8*time.Second)
	if err != nil {
		return Result{}, err
	}
	after, err := identify(ctx, shell)
	if err != nil {
		return Result{}, err
	}
	if before != after {
		return Result{}, ErrUnavailable
	}
	return parse(raw, polls, before)
}

func clock(s string, prefix byte) int64 {
	if len(s) < 5 || s[0] != prefix || s[len(s)-3] != '.' {
		return -1
	}
	n, err := strconv.ParseUint(s[1:len(s)-3]+s[len(s)-2:], 10, 56)
	if err != nil {
		return -1
	}
	return int64(n)
}

func parse(raw string, polls int, t target) (Result, error) {
	invalid := Result{}
	chunks := strings.Split("\n"+strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n")), "\n@")
	if len(chunks) != polls+1 || chunks[0] != "" {
		return invalid, ErrUnavailable
	}
	var period, firstOpen, firstClose, lastOpen, lastClose, newest int64
	var anchor int64
	observed := make(map[int64]struct{})
	for i, chunk := range chunks[1:] {
		lines := strings.Split(strings.TrimSpace(chunk), "\n")
		if len(lines) < 4 {
			return invalid, ErrUnavailable
		}
		lastOpen = clock("@"+lines[0], '@')
		closeAt := clock(lines[len(lines)-1], '!')
		ns, err := strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64)
		if err != nil || ns < 1_999_000 || ns > 1_000_000_000 || lastOpen < 0 || closeAt < lastOpen {
			return invalid, ErrUnavailable
		}
		if i > 0 && (period != ns || lastOpen-lastClose < int64(300/(polls-1)-1)) {
			return invalid, ErrUnavailable
		}
		period, lastClose = ns, closeAt
		if i == 0 {
			firstOpen, firstClose = lastOpen, lastClose
		}
		// Require overlap with the previous newest row. A lost interval
		// invalidates the sample even if subsequent polls look smooth.
		previous := newest
		overlap := i == 0
		for _, line := range lines[2 : len(lines)-1] {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if len(fields) != 3 {
				return invalid, ErrUnavailable
			}
			var stamp int64
			for col, field := range fields {
				value, err := strconv.ParseInt(field, 10, 64)
				if err != nil {
					return invalid, ErrUnavailable
				}
				if col == 1 {
					stamp = value
				}
			}
			if stamp < -1 {
				return invalid, ErrUnavailable
			}
			if stamp <= 0 || stamp == math.MaxInt64 {
				continue
			}
			if stamp == previous {
				overlap = true
			}
			// A fence may first resolve after a later presentation. Deduplicate
			// across the entire window instead of dropping late arrivals.
			if i != 0 && stamp > anchor {
				observed[stamp] = struct{}{}
			}
			if stamp > newest {
				newest = stamp
			}
		}
		if i == 0 {
			anchor = newest
		}
		if newest == 0 || !overlap {
			return invalid, ErrUnavailable
		}
	}
	// First poll is an anchor. Include elapsed guest time even if no new
	// frames arrive at the end. Each /proc/uptime read is truncated to 10 ms.
	lo := float64(lastOpen-firstClose-1) / 100
	hi := float64(lastClose-firstOpen+1) / 100
	count := len(observed)
	if lo < 2.9 || hi-lo > 0.25 || count < 2 || float64(count) > math.Ceil(t.display*hi)+1 {
		return invalid, ErrUnavailable
	}
	secs := (lo + hi) / 2
	n := float64(count)
	presents := slices.Sorted(maps.Keys(observed))
	// Durations are comparable even if guest uptime and SF clocks have a
	// constant offset. New timestamps must fit the outer sampling bracket.
	if float64(presents[count-1]-presents[0])/1e9 > hi {
		return invalid, ErrUnavailable
	}
	gaps := make([]int64, count-1)
	for j := range gaps {
		gaps[j] = presents[j+1] - presents[j]
	}
	slices.Sort(gaps)
	return Result{
		DisplayHz: t.display, RenderHz: t.render, SFPeriodHz: 1e9 / float64(period),
		Presented: count, Seconds: secs, PresentFPS: n / secs,
		FPSLow: n / hi, FPSHigh: n / lo, Intervals: len(gaps),
		P95MS: float64(gaps[(95*len(gaps)-1)/100]) / 1e6,
	}, nil
}
