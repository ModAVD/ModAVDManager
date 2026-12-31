// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package ui

import (
	"bufio"
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu"
)

type displayRotation uint8

const (
	rotation0 displayRotation = iota
	rotation90
	rotation180
	rotation270
	rotationPending // the launching activity is temporarily transformed
)

// A shared frame is the emulator's canvas as is; the guest's current display rotation says how to turn it upright.
// A watcher (one adb shell per instance: a dumpsys snapshot, then logcat events) follows the rotation. While it knows
// none (it has just started, or adb is gone), a frame is turned the way it was last known in this run, else by the
// instance's setting (holdShotRotation), and is never held back or sent to adb for it: once the watcher knows the
// rotation, the frames turned without it are dropped. Such a frame may lie on its side, but a finger on it still finds
// its place: it goes to the pixel of the canvas under it, turned back by the angle that the frame was turned by.
const (
	// shotRotationStart: how long a new watcher may take for its first rotation (adb connection plus dumpsys,
	// slow while a game keeps the guest busy) before it is given up; nothing waits for it meanwhile.
	shotRotationStart = 5 * time.Second
	shotRotationIdle  = 12 * time.Second
	// shotRotationRetry: no new watcher this long after one ended without a rotation (adb not up yet, an image whose
	// dumpsys says something else); thumbnails keep the instance's setting meanwhile.
	shotRotationRetry = 15 * time.Second
)

type shotRotation struct {
	ctx      context.Context
	cancel   context.CancelFunc
	expiry   *time.Timer
	lastUsed time.Time
	angle    displayRotation
	known    bool
}

// settledRotation is the last one a watcher knew, and the run of the instance it was in (InstanceInfo.StartedAt, empty
// while that is not known): the next boot starts with its own.
type settledRotation struct {
	angle displayRotation
	known bool
	run   string
}

type shotRotationSample struct {
	angle    displayRotation
	revision uint64
}

func (s *server) currentShotRotation(e *shotEntry) (shotRotationSample, bool) {
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	return e.sampleRotation(time.Now())
}

// Under shots.mu. A pending launch invalidates input even if the final
// angle stays the same. The live views can keep their last picture.
func (e *shotEntry) sampleRotation(now time.Time) (shotRotationSample, bool) {
	r := e.rotation
	if r == nil || r.ctx.Err() != nil {
		return shotRotationSample{}, false
	}
	r.lastUsed = now
	if !r.known && r.angle != rotationPending {
		return shotRotationSample{}, false // it has said nothing yet: the same as no watcher
	}
	return shotRotationSample{angle: r.angle, revision: e.rotationRevision}, r.known
}

// shotRotationFor is the guest's display rotation when the watcher knows it. Otherwise it starts the watcher (outside
// the hold-back after a failed one) and returns at once: the caller turns the frame without it (holdShotRotation).
func (s *server) shotRotationFor(i int, e *shotEntry) (shotRotationSample, bool) {
	if s.readDisplayRotation == nil {
		return shotRotationSample{}, false
	}
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	now := time.Now()
	if s.shots.by[i] != e || s.ctx.Err() != nil {
		return shotRotationSample{}, false
	}
	r := e.rotation
	if r == nil {
		if now.Before(e.rotationRetry) {
			return shotRotationSample{}, false
		}
		watchCtx, cancel := context.WithCancel(s.ctx)
		r = &shotRotation{ctx: watchCtx, cancel: cancel, lastUsed: now}
		e.rotation = r
		r.expiry = time.AfterFunc(shotRotationStart, func() { s.expireShotRotation(i, e, r) })
		go s.runShotRotation(i, e, r)
	}
	return e.sampleRotation(now)
}

// holdShotRotation turns a frame while the guest's rotation is unknown, and gives it a layout when fingers can be put on
// it (emu.CanTouch). inst keeps the instance's configuration for the attempts of one read.
func (s *server) holdShotRotation(i int, e *shotEntry, frame *sharedFrame, inst **avd.Instance) displayRotation {
	if *inst == nil {
		in, err := avd.Get(s.root, i)
		if err != nil {
			return rotation0
		}
		*inst = in
	}
	now, _ := s.hub.cachedInstance(i, time.Hour)
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	if last := &e.settled; now.StartedAt != "" {
		if last.run == "" {
			last.run = now.StartedAt
		} else if last.run != now.StartedAt {
			*last = settledRotation{}
		}
	}
	angle := e.settled.angle
	if !e.settled.known {
		angle = userShotRotation((*inst).Orientation(), *frame)
	}
	// While an app that is starting is turned inside the old display, the picture is held, and so are the fingers.
	turning := e.rotation != nil && e.rotation.ctx.Err() == nil && e.rotation.angle == rotationPending
	if emu.CanTouch(string((*inst).Engine)) && !turning {
		frame.holdLayout(e.rotationRevision, angle)
	}
	return angle
}

// userShotRotation is the rotation the manager sets at boot (emu's userRotationFor): a portrait instance on the wide
// canvas is ROTATION_270, a landscape one on an old tall canvas ROTATION_90, anything else as is.
func userShotRotation(orientation string, frame sharedFrame) displayRotation {
	switch {
	case orientation == avd.OrientationPortrait && frame.width > frame.height:
		return rotation270
	case orientation == avd.OrientationLandscape && frame.height > frame.width:
		return rotation90
	}
	return rotation0
}
func (s *server) expireShotRotation(i int, e *shotEntry, r *shotRotation) {
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	if s.shots.by[i] != e || e.rotation != r || r.ctx.Err() != nil {
		return
	}
	// A pending launch is a live observation. Keep the reader that will
	// announce the settled orientation, even across the startup deadline.
	if remaining := time.Until(r.lastUsed.Add(shotRotationIdle)); (r.known || r.angle == rotationPending) && remaining > 0 {
		r.expiry.Reset(remaining)
		return
	}
	r.cancel()
}

func (s *server) runShotRotation(i int, e *shotEntry, r *shotRotation) {
	defer func() {
		s.shots.mu.Lock()
		defer s.shots.mu.Unlock()
		r.expiry.Stop()
		r.cancel()
		if s.shots.by[i] != e || e.rotation != r {
			return
		}
		e.rotation = nil
		if !r.known && r.angle != rotationPending {
			e.rotationRetry = time.Now().Add(shotRotationRetry)
		}
		if r.known {
			e.invalidateShotRotation()
		}
	}()

	s.readDisplayRotation(r.ctx, s.root.AdbServerPort(), s.mgr.Serial(i), func(angle displayRotation) {
		now, _ := s.hub.cachedInstance(i, time.Hour)
		s.shots.mu.Lock()
		defer s.shots.mu.Unlock()
		if s.shots.by[i] != e || e.rotation != r || r.ctx.Err() != nil {
			return
		}
		// the first rotation too: frames until now were turned without it
		known := angle != rotationPending
		if r.angle != angle || r.known != known {
			e.invalidateShotRotation()
		}
		r.angle, r.known = angle, known
		if known {
			e.settled = settledRotation{angle: angle, known: true, run: now.StartedAt}
		}
	})
}

// Recreating an instance's cache must not revive a layout from its previous
// boot, even if it has the same size, angle and shared frame number.
var nextRotationRevision atomic.Uint64

func (e *shotEntry) invalidateShotRotation() {
	e.rotationRevision = nextRotationRevision.Add(1)
	e.full.data = nil
	for _, shot := range e.thumbnails {
		shot.data = nil
	}
}

// Subscribe from before the snapshot. WindowManager can lead the input
// viewport, and a fixed-rotation launch can run in the old viewport for
// an entire animation before either changes. Check the primary display on
// activity resume. Poll only while that transform is in progress, including
// cancellation (which need not generate a rotation event). Android's mksh
// reads logcat as a coprocess so the shell that adbd hangs up can stop its
// own reader without waiting for the next foreground event.
const shotRotationCommand = `
since=$(date +%s.%N) || exit 1
snapshot() {
    while :; do
        state=$(dumpsys window displays | sed -n -E '
            /^[[:space:]]*Display: mDisplayId=0([[:space:]]|$)/,/^[[:space:]]*Display: /{
                /^[[:space:]]*mFixedRotationLaunchingApp=ActivityRecord/s/.*/pending/p
                /^[[:space:]]*mRotation=[0-3]([[:space:]]|$)/p
            }')
        case "$state" in
            *pending*) echo pending || exit 1; sleep 0.1 ;;
            '') dumpsys input | sed -n '/^[[:space:]]*Viewport INTERNAL: displayId=0,/p'; break ;;
            *) echo "$state"; break ;;
        esac
    done
}
snapshot
logcat -b system -b events --uid=1000 -v tag -T "$since" \
    -e '^Override config changes=.* for displayId=0$|^\[[0-9]+,' \
    WindowManager:I wm_set_resumed_activity:I '*:S' |&
watcher=$!
trap 'kill "$watcher" 2>/dev/null; exit' HUP INT TERM PIPE
while IFS= read -rp line; do
    case "$line" in
        I/wm_set_resumed_activity:*) snapshot ;;
        I/WindowManager:\ Override*) printf '%s\n' "${line#*: }" || exit 1 ;;
    esac
done
`

var (
	shotRotationSnapshot = regexp.MustCompile(`^(?:mRotation=|Viewport INTERNAL: displayId=0, .* orientation=)([0-3])(?:[, ]|$)`)
	shotRotationEvent    = regexp.MustCompile(`^Override config changes=.* mDisplayRotation=ROTATION_(0|90|180|270) .* for displayId=0$`)
)

func watchDisplayRotation(ctx context.Context, port int, serial string, publish func(displayRotation)) {
	shell, err := adb.OpenBinaryShell(ctx, port, serial, shotRotationCommand)
	if err != nil {
		return
	}
	defer shell.Close()
	lines := bufio.NewScanner(shell)
	for lines.Scan() {
		if angle, ok := parseShotRotation(lines.Text()); ok {
			publish(angle)
		}
	}
}

func parseShotRotation(line string) (displayRotation, bool) {
	line = strings.TrimSpace(line)
	if line == "pending" {
		return rotationPending, true
	}
	if match := shotRotationSnapshot.FindStringSubmatch(line); match != nil {
		return displayRotation(match[1][0] - '0'), true
	}
	if match := shotRotationEvent.FindStringSubmatch(line); match != nil {
		switch match[1] {
		case "0":
			return rotation0, true
		case "90":
			return rotation90, true
		case "180":
			return rotation180, true
		case "270":
			return rotation270, true
		}
	}
	return rotation0, false
}
