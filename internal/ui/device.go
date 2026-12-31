package ui

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/typing"
)

const (
	// A non-live request can reuse a recent capture of the same size.
	shotReuse        = 300 * time.Millisecond
	thumbnailStep    = 128
	thumbnailMaxEdge = 1024
	// statusMaxAge: how old a polled instance list may be to decide "not booted" without asking adb.
	statusMaxAge    = 10 * time.Second
	inputTimeout    = 10 * time.Second
	maxInputSwipeMS = 5000 // same upper bound as phone input, below inputTimeout
)

// shotCache holds at most one capture in flight per instance and its last result.
type shotCache struct {
	mu sync.Mutex
	by map[int]*shotEntry
}

type shotEntry struct {
	full             shotImage
	thumbnails       map[int]*shotImage
	failureLogged    time.Time
	rotation         *shotRotation
	rotationRetry    time.Time
	rotationRevision uint64
	settled          settledRotation
}

type shotImage struct {
	edge   int
	data   []byte
	id     string
	at     time.Time
	flight *shotCall
}

type shotCall struct {
	done chan struct{}
	data []byte
	id   string
	err  error
}

// Keep the current thumbnail size and any captures already in flight. Sizes
// are bucketed, so a resize can neither reuse the wrong PNG nor grow the cache.
func (e *shotEntry) image(edge int) *shotImage {
	if edge == 0 {
		return &e.full
	}
	for size, shot := range e.thumbnails {
		if size != edge && shot.flight == nil {
			delete(e.thumbnails, size)
		}
	}
	shot := e.thumbnails[edge]
	if shot == nil {
		if e.thumbnails == nil {
			e.thumbnails = make(map[int]*shotImage)
		}
		shot = &shotImage{edge: edge}
		e.thumbnails[edge] = shot
	}
	return shot
}

func (c *shotCache) entry(i int) *shotEntry {
	if c.by == nil {
		c.by = map[int]*shotEntry{}
	}
	e := c.by[i]
	if e == nil {
		e = &shotEntry{}
		c.by[i] = e
	}
	return e
}

func (c *shotCache) forget(i int) {
	c.mu.Lock()
	if e := c.by[i]; e != nil && e.rotation != nil {
		e.rotation.cancel()
	}
	delete(c.by, i)
	c.mu.Unlock()
}

// A visible thumbnail can keep the rotation watcher alive long after a
// full-size screenshot was saved. Age each PNG independently, including
// on platforms without a watcher. Callers still own their response bytes.
func (c *shotCache) expireIdle(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.by {
		e.full.expireIdle(now)
		for _, shot := range e.thumbnails {
			shot.expireIdle(now)
		}
	}
}

func (shot *shotImage) expireIdle(now time.Time) {
	if shot.flight == nil && now.Sub(shot.at) >= shotRotationIdle {
		shot.data = nil
	}
}

func (s *server) handleScreenshot(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	if query.Get("format") == "rgba" {
		s.handleRawScreenshot(w, r, i, query.Get("after"))
		return
	}
	edge := 0
	if sharedMemoryScreenshots && query.Get("format") == "thumbnail" {
		pixels, err := strconv.Atoi(query.Get("edge"))
		if err != nil || pixels < 1 || pixels > thumbnailMaxEdge {
			writeError(w, errs.Newf(errs.InvalidArgument, "缩略图边长必须在 1 到 %d 像素之间", thumbnailMaxEdge))
			return
		}
		edge = (pixels + thumbnailStep - 1) / thumbnailStep * thumbnailStep
	}
	data, id, err := s.screenshot(r.Context(), i, query.Has("after"), edge)
	if err != nil {
		writeError(w, err)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if id != "" && edge != 0 {
		id += "-t" + strconv.Itoa(edge)
	}
	if id != "" && id == query.Get("after") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h.Set("Content-Type", "image/png")
	if id != "" {
		h.Set("X-Shot-Frame", id)
	}
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

func (s *server) handleRawScreenshot(w http.ResponseWriter, r *http.Request, i int, after string) {
	if !sharedMemoryScreenshots {
		s.handleNoAPI(w, r)
		return
	}
	if in, ok := s.hub.cachedInstance(i, statusMaxAge); ok && !in.Running {
		writeError(w, notBooted(i))
		return
	}
	s.shots.mu.Lock()
	e := s.shots.entry(i)
	s.shots.mu.Unlock()
	ctx := r.Context()
	frame, rotation, id, err := s.readSharedFrame(i, e, mxFmtRGBA, func(id string) bool { return id == after })
	defer frame.releasePixels() // Write may still be using the pixels until the handler returns.
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		writeError(w, s.screenshotError(ctx, i, e, err))
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if after != "" && (frame.turning || id == after) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.Itoa(len(frame.pixels)))
	h.Set("X-Shot-Width", strconv.Itoa(frame.width))
	h.Set("X-Shot-Height", strconv.Itoa(frame.height))
	h.Set("X-Shot-Stride", strconv.Itoa(frame.stride))
	h.Set("X-Shot-Rotation", strconv.Itoa(int(rotation)*90))
	h.Set("X-Shot-Layout", frame.layout)
	if id != "" {
		h.Set("X-Shot-Frame", id)
	}
	w.Write(frame.pixels)
}

func (s *server) screenshot(ctx context.Context, i int, live bool, edge int) ([]byte, string, error) {
	s.shots.mu.Lock()
	e := s.shots.entry(i)
	shot := e.image(edge)
	if !live && shot.data != nil && time.Since(shot.at) < shotReuse {
		data, id := shot.data, shot.id
		s.shots.mu.Unlock()
		return data, id, nil
	}
	call := shot.flight
	if call == nil {
		call = &shotCall{done: make(chan struct{})}
		shot.flight = call
		go s.capture(i, e, shot, call)
	}
	s.shots.mu.Unlock()
	select {
	case <-call.done:
		return call.data, call.id, call.err
	case <-ctx.Done():
		return nil, "", errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
}

func (s *server) capture(i int, e *shotEntry, shot *shotImage, call *shotCall) {
	s.shots.mu.Lock()
	revision := e.rotationRevision
	s.shots.mu.Unlock()
	data, id, err := s.captureOnce(i, e, shot)
	s.shots.mu.Lock()
	shot.flight = nil
	if err != nil {
		shot.data = nil
	} else if revision == e.rotationRevision {
		shot.data, shot.id, shot.at = data, id, time.Now()
		e.failureLogged = time.Time{}
	}
	s.shots.mu.Unlock()
	call.data, call.id, call.err = data, id, err
	close(call.done)
}

func notBooted(i int) error {
	// 409 per API.md; busy is the code of the 409 group that fits "not now" best
	return errs.Newf(errs.Busy, "实例 %d 没有开机", i).WithAdvice("开机后再看画面")
}

func (s *server) captureOnce(i int, e *shotEntry, shot *shotImage) ([]byte, string, error) {
	if in, ok := s.hub.cachedInstance(i, statusMaxAge); ok && !in.Running {
		return nil, "", notBooted(i)
	}
	data, id, err := s.capturePlatformFrame(i, e, shot)
	if err != nil {
		return nil, "", s.screenshotError(s.ctx, i, e, err)
	}
	return data, id, nil
}

func (s *server) screenshotError(ctx context.Context, i int, e *shotEntry, err error) error {
	s.shots.mu.Lock()
	logFailure := time.Since(e.failureLogged) >= 30*time.Second
	if logFailure {
		e.failureLogged = time.Now()
	}
	s.shots.mu.Unlock()
	if logFailure {
		s.log.Warnf("未能获取实例 %d 的画面", i)
		s.log.Infof("%s", errs.LogText(err))
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	in, statusErr := s.instanceNow(ctx, i)
	if statusErr != nil {
		return statusErr
	}
	if !in.Booted {
		return notBooted(i)
	}
	if !sharedMemoryScreenshots {
		return err
	}
	return errs.New(errs.Internal, "取不到画面").WithAdvice("到顶栏「组件」检查共享内存截图组件和设置")
}

func (s *server) captureSharedFrame(i int, e *shotEntry, shot *shotImage) ([]byte, string, error) {
	var cached []byte
	frame, angle, id, err := s.readSharedFrame(i, e, mxFmtBGRA, func(id string) bool {
		cached = s.cachedSharedFrame(shot, id)
		return cached != nil
	})
	defer frame.releasePixels()
	if err != nil {
		return nil, "", err
	}
	if cached != nil {
		return cached, id, nil
	}
	data, err := frame.png(angle, shot.edge)
	return data, id, err
}

// readSharedFrame shares the rotation watcher between raw frames and thumbnails. If a
// metadata-only read can no longer be reused, or rotation changed, read again with pixels.
func (s *server) readSharedFrame(i int, e *shotEntry, format uint32, reusable func(string) bool) (sharedFrame, displayRotation, string, error) {
	for attempt := 0; ; attempt++ {
		// The metadata probe and pixel copy may have different dimensions.
		// Reuse only the instance's configuration for this attempt.
		var inst *avd.Instance
		before, knownBefore := s.currentShotRotation(e)
		var skipPixels func(sharedFrame) bool
		if attempt == 0 {
			skipPixels = func(frame sharedFrame) bool {
				angle := before.angle
				if knownBefore {
					frame.setLayout(before)
				} else {
					angle = s.holdShotRotation(i, e, &frame, &inst)
				}
				id := frame.id(angle)
				return id != "" && reusable(id)
			}
		}
		frame, err := s.frame(s.root.Dir, s.mgr.Serial(i), format, skipPixels)
		if err != nil {
			return frame, rotation0, "", err
		}
		rotation, known := s.shotRotationFor(i, e)
		overtaken := false
		if knownBefore != known || before != rotation {
			if attempt == 0 {
				frame.releasePixels()
				continue
			}
			// A second turn overtook even the retry. A placeholder is fine,
			// but never authorize coordinates on pixels we cannot place.
			known, overtaken = false, true
		}
		angle := rotation.angle
		frame.turning = angle == rotationPending
		if known {
			frame.setLayout(rotation)
		} else {
			angle = s.holdShotRotation(i, e, &frame, &inst)
			if overtaken {
				frame.layout = ""
			}
		}
		id := frame.id(angle)
		if reuse := reusable(id); !reuse && frame.pixels == nil && attempt == 0 {
			continue
		}
		return frame, angle, id, nil
	}
}

func (s *server) cachedSharedFrame(shot *shotImage, id string) []byte {
	s.shots.mu.Lock()
	defer s.shots.mu.Unlock()
	if id != "" && shot.id == id {
		return shot.data
	}
	return nil
}

// clip keeps the first n bytes of s on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

var keyCodes = map[string]string{
	"back":    "KEYCODE_BACK",
	"home":    "KEYCODE_HOME",
	"recents": "KEYCODE_APP_SWITCH",
}

// instanceNow is instance i from a recent poll, else from emu (one getprop).
func (s *server) instanceNow(ctx context.Context, i int) (emu.InstanceInfo, error) {
	if in, ok := s.hub.cachedInstance(i, statusMaxAge); ok {
		return in, nil
	}
	in, err := s.mgr.Info(ctx, i)
	if err != nil {
		return emu.InstanceInfo{}, err
	}
	return *in, nil
}

// Re-read the live layout inside sendInput, after acquiring the instance.
// The shared memory header suffices, no PNG or JPEG needs to be encoded.
//
// It is for `input tap` and `input swipe`, which take the pixels of the display as Android turns it: there is no layout
// for them while that rotation is unknown.
func (s *server) inputLayout(i int) (width, height int, layout string, err error) {
	f, angle, err := s.inputScreen(i)
	if f.held {
		f.layout = ""
	}
	if angle == rotation90 || angle == rotation270 {
		return f.height, f.width, f.layout, err
	}
	return f.width, f.height, f.layout, err
}

// inputScreen is the picture as it is now, without its pixels; angle is how it was turned to stand upright.
func (s *server) inputScreen(i int) (f sharedFrame, angle displayRotation, err error) {
	s.shots.mu.Lock()
	e := s.shots.entry(i)
	s.shots.mu.Unlock()
	f, angle, _, err = s.readSharedFrame(i, e, mxFmtBGRA, func(string) bool { return true })
	f.releasePixels()
	return f, angle, err
}

// handleInput is POST /api/instances/{i}/input: a tap or swipe in display pixels, or back / home / recents.
func (s *server) handleInput(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	var body struct {
		Type    string       `json:"type"`
		X       *float64     `json:"x"`
		Y       *float64     `json:"y"`
		ToX     *float64     `json:"to_x"`
		ToY     *float64     `json:"to_y"`
		MS      int          `json:"ms"`
		Key     string       `json:"key"`
		Layout  *string      `json:"layout"`
		Ops     []typing.Op  `json:"ops"`
		Fingers []emu.Finger `json:"fingers"`
	}
	if !decode(w, r, &body) {
		return
	}
	var command string
	switch body.Type {
	case "tap":
		if body.X == nil || body.Y == nil {
			writeError(w, errs.New(errs.Usage, "点击要给 x 和 y"))
			return
		}
	case "swipe":
		if body.X == nil || body.Y == nil || body.ToX == nil || body.ToY == nil || body.MS < 1 {
			writeError(w, errs.New(errs.InvalidArgument, "滑动需要 x、y、to_x、to_y 和正数 ms"))
			return
		}
	case "key":
		code, ok := keyCodes[body.Key]
		if !ok {
			writeError(w, errs.Newf(errs.InvalidArgument, "key 只能是 back、home 或 recents（给的是 %q）", body.Key))
			return
		}
		command = "input keyevent " + code
	case "typing":
		s.handleTyping(w, r, i, body.Ops)
		return
	case "touch":
		layout := ""
		if body.Layout != nil {
			layout = *body.Layout
		}
		if err := s.touch(r.Context(), i, "desk", body.Fingers, func(now string) bool { return now == layout }); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
		return
	case "typing_end":
		s.mgr.TypingDone(i)
		writeJSON(w, http.StatusOK, struct{}{})
		return
	default:
		writeError(w, errs.Newf(errs.InvalidArgument, "type 只能是 tap、swipe、key、touch、typing 或 typing_end（给的是 %q）", body.Type))
		return
	}

	err := s.sendInput(r.Context(), i, func() (string, error) {
		if body.Type == "key" {
			return command, nil
		}
		// Config describes the next boot. A running guest may still use the previous
		// preset, so validate against the current screenshot dimensions.
		var wd, ht int
		if body.Layout != nil {
			w, h, current, err := s.inputLayout(i)
			if err != nil {
				return "", err
			}
			if current == "" || current != *body.Layout {
				return "", errs.New(errs.Busy, "画面已变化，请在新画面上重试")
			}
			wd, ht = w, h
		} else {
			// Keep the existing pixel API for non-stream clients.
			data, _, err := s.screenshot(r.Context(), i, false, 0)
			if err != nil {
				return "", err
			}
			display, err := png.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				return "", errs.New(errs.Internal, "截图的显示尺寸读不出")
			}
			wd, ht = display.Width, display.Height
		}
		x, y := *body.X, *body.Y
		if math.IsNaN(x) || math.IsNaN(y) || x < 0 || y < 0 || x >= float64(wd) || y >= float64(ht) {
			return "", errs.Newf(errs.InvalidArgument, "点击位置 (%g, %g) 不在 %d×%d 的画面里", x, y, wd, ht)
		}
		if body.Type == "swipe" {
			toX, toY := *body.ToX, *body.ToY
			if math.IsNaN(toX) || math.IsNaN(toY) || toX < 0 || toY < 0 || toX >= float64(wd) || toY >= float64(ht) {
				return "", errs.Newf(errs.InvalidArgument, "滑动结束位置 (%g, %g) 不在 %d×%d 的画面里", toX, toY, wd, ht)
			}
			return fmt.Sprintf("input swipe %d %d %d %d %d", int(x), int(y), int(toX), int(toY), min(body.MS, maxInputSwipeMS)), nil
		}
		return fmt.Sprintf("input tap %d %d", int(x), int(y)), nil
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// errStaleScreen: the picture is another one by now, turned or of another size.
var errStaleScreen = errs.New(errs.Busy, "画面已变化，请在新画面上重试")

// touch says which fingers of source are on the picture of instance i, by shares of the picture (0–1) as it stands
// upright. matches: the picture is still the one they are on; when it is not, they are lifted. No finger is lifting too,
// and that is always possible.
func (s *server) touch(ctx context.Context, i int, source string, fingers []emu.Finger, matches func(layout string) bool) error {
	ctx = context.WithoutCancel(ctx)
	if len(fingers) == 0 {
		return s.mgr.Touch(ctx, i, source, nil)
	}
	for _, f := range fingers {
		if !(f.X >= 0 && f.X <= 1 && f.Y >= 0 && f.Y <= 1) { // also NaN
			return errs.New(errs.InvalidArgument, "点击位置不在画面里")
		}
	}
	return s.whileBooted(ctx, i, func(emu.InstanceInfo) error {
		f, angle, err := s.inputScreen(i)
		if err != nil {
			return err
		}
		if f.layout == "" || !matches(f.layout) {
			s.mgr.Touch(ctx, i, source, nil)
			return errStaleScreen
		}
		return s.mgr.Touch(ctx, i, source, onHardware(angle, fingers))
	})
}

// onHardware is the way back of sharedFrame.upright: from the upright picture to the screen as the hardware has it.
func onHardware(angle displayRotation, fingers []emu.Finger) []emu.Finger {
	out := slices.Clone(fingers)
	for k, f := range out {
		switch angle {
		case rotation90:
			out[k].X, out[k].Y = 1-f.Y, f.X
		case rotation180:
			out[k].X, out[k].Y = 1-f.X, 1-f.Y
		case rotation270:
			out[k].X, out[k].Y = f.Y, 1-f.X
		}
	}
	return out
}

const typingTime = 7 * time.Second

// handleTyping puts what is typed at the large picture into Android. What it was is in no log and no error.
func (s *server) handleTyping(w http.ResponseWriter, r *http.Request, i int, ops []typing.Op) {
	if typing.Check(ops) != nil {
		writeError(w, errs.New(errs.InvalidArgument, "ops 要给 1 到 64 步，每步是一段文字或一个支持的按键"))
		return
	}
	err := s.whileBooted(r.Context(), i, func(in emu.InstanceInfo) error {
		switch phoneNoText(in) {
		case "ime_window":
			return errs.WithDetail(errs.New(errs.Busy, "实例窗口正在使用电脑输入法"), errs.Reason, emu.TypeInUse)
		case "":
		default:
			return errs.New(errs.Unsupported, "这台实例不支持在预览里打字")
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), typingTime)
		defer cancel()
		return s.mgr.Type(ctx, i, ops)
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// sendInput runs one input command in a booted instance, unless an update or a deletion is going on; command says which
// once the instance is known to be up.
func (s *server) sendInput(ctx context.Context, i int, command func() (string, error)) error {
	return s.whileBooted(ctx, i, func(emu.InstanceInfo) error {
		text, err := command()
		if err != nil {
			return err
		}
		res, err := s.mgr.Shell(context.WithoutCancel(ctx), i, text, inputTimeout)
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return errs.Newf(errs.Internal, "未能将操作发送给实例 %d", i).WithOutput(fmt.Sprintf("%s: exit=%d\n%s", text, res.ExitCode, clip(res.Output, 300)))
		}
		return nil
	})
}

func (s *server) whileBooted(ctx context.Context, i int, do func(emu.InstanceInfo) error) error {
	release, err := s.beginInstanceAction(kindInput, i)
	if err != nil {
		return err
	}
	defer release()
	in, err := s.instanceNow(ctx, i)
	if err != nil {
		return err
	}
	if !in.Booted {
		return notBooted(i)
	}
	return do(in)
}
