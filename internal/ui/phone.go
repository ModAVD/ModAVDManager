package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/phone"
	"modavd/internal/remotemodule"
	"modavd/internal/root"
	"modavd/internal/typing"
	phonepage "modavd/internal/ui/phone"
)

// 手机访问: the manager's side of the phone port (internal/phone). handlePhone… are what the page on this computer calls;
// phoneBackend is all a phone can reach, in words of the phone's page: no path, log line or error text goes through it.

func newPhone(s *server, hook func(*phone.Options)) (*phone.Server, error) {
	files, err := phonepage.Files()
	if err != nil {
		return nil, err
	}
	opt := phone.Options{Path: phone.SettingsPath(s.root.Dir), Backend: phoneBackend{s}, Files: files, Log: s.log,
		Supported: sharedMemoryScreenshots, Changed: s.phoneChanged}
	if hook != nil {
		hook(&opt)
	}
	return phone.New(opt)
}

// phoneChanged sends the phone event when it says something new.
func (s *server) phoneChanged() {
	s.phoneSent.Lock()
	defer s.phoneSent.Unlock()
	data, err := json.Marshal(s.phone.View())
	if err != nil || bytes.Equal(data, s.phoneSent.view) {
		return
	}
	s.phoneSent.view = data
	s.hub.send("phone", data)
}

func (s *server) handlePhone(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.phone.View())
}

// phoneDone answers a change with what is so now.
func (s *server) phoneDone(w http.ResponseWriter, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.phone.View())
}

func (s *server) handlePhoneSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
		Port    *int  `json:"port"`
	}
	if decode(w, r, &body) {
		s.phoneDone(w, s.phone.Set(body.Enabled, body.Port))
	}
}

func (s *server) handlePhoneNetwork(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID    string `json:"id"`
		Allow *bool  `json:"allow"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Allow == nil {
		writeError(w, errs.New(errs.Usage, "缺少 allow"))
		return
	}
	s.phoneDone(w, s.phone.ChooseNetwork(body.ID, *body.Allow))
}

func (s *server) handlePhonePairing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Open  *bool `json:"open"`
		Renew bool  `json:"renew"`
	}
	if decode(w, r, &body) {
		s.phoneDone(w, s.phone.Pairing(body.Open, body.Renew))
	}
}

func (s *server) handlePhoneRefuse(w http.ResponseWriter, r *http.Request) {
	if decode(w, r, &struct{}{}) {
		s.phoneDone(w, s.phone.RefuseRequest(r.PathValue("id")))
	}
}

func (s *server) handlePhoneControl(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Control *bool `json:"control"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Control == nil {
		writeError(w, errs.New(errs.Usage, "缺少 control"))
		return
	}
	s.phoneDone(w, s.phone.SetControl(r.PathValue("id"), *body.Control))
}

func (s *server) handlePhoneRemove(w http.ResponseWriter, r *http.Request) {
	s.phoneDone(w, s.phone.Remove(r.PathValue("id")))
}

func (s *server) handlePhoneDisconnect(w http.ResponseWriter, r *http.Request) {
	if decode(w, r, &struct{}{}) {
		s.phoneDone(w, s.phone.Disconnect(r.PathValue("id")))
	}
}

func (s *server) handlePhoneRestore(w http.ResponseWriter, r *http.Request) {
	if decode(w, r, &struct{}{}) {
		s.phoneDone(w, s.phone.Restore(r.PathValue("id")))
	}
}

// The remote access module (internal/remotemodule): a file the user has built, one at a time.
func (s *server) handleRemoteImport(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "multipart/form-data" {
		writeError(w, errs.New(errs.Usage, "导入要用 multipart/form-data 上传，文件字段名 file（每个文件一个）"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, remotemodule.MaxFile+1<<20)
	dir, files, err := receiveBoundedImport(r, 1, remotemodule.MaxFile)
	if err != nil {
		writeError(w, err)
		return
	}
	defer os.RemoveAll(dir)
	s.phoneDone(w, s.phone.ImportModule(files[0].Path))
}

func (s *server) handleRemoteSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
		Public  *bool `json:"public"`
	}
	if decode(w, r, &body) {
		s.phoneDone(w, s.phone.SetRemote(body.Enabled, body.Public))
	}
}

func (s *server) handleRemoteRemove(w http.ResponseWriter, _ *http.Request) {
	s.phoneDone(w, s.phone.RemoveModule())
}

func (s *server) handlePhoneConfirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Allow *bool `json:"allow"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Allow == nil {
		writeError(w, errs.New(errs.Usage, "缺少 allow"))
		return
	}
	s.phoneDone(w, s.phone.Confirm(r.PathValue("id"), *body.Allow))
}

// ---- what a phone can do -----------------------------------------------------------------------------------------

type phoneBackend struct{ s *server }

var _ phone.Backend = phoneBackend{}

// refusal turns an error into what the phone's page has words for; anything else is logged here and is only "internal"
// there.
func (b phoneBackend) refusal(what string, i int, err error) error {
	var known *phone.Refusal
	if err == nil || errors.As(err, &known) {
		return err
	}
	switch errs.CodeOf(err) { // what a phone may well ask for at the wrong moment is no news for the log
	case errs.NotFound:
		return phone.Refuse(http.StatusNotFound, "not_found")
	case errs.Busy:
		return phone.Refuse(http.StatusConflict, "busy")
	}
	if !errors.Is(err, context.Canceled) && errs.CodeOf(err) != errs.Canceled && b.s.phoneLogs.may(what, i) {
		b.s.log.Warnf("手机访问：实例 %d %s失败: %v", i, what, err)
	}
	return err
}

// phoneLogs keeps the phones from filling the manager's log: one line a minute for each instance and kind of failure.
type phoneLogs struct {
	mu sync.Mutex
	at map[string]time.Time
}

func (l *phoneLogs) may(what string, i int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := what + strconv.Itoa(i)
	if at, ok := l.at[key]; ok && time.Since(at) < time.Minute {
		return false
	}
	if l.at == nil {
		l.at = map[string]time.Time{}
	}
	l.at[key] = time.Now()
	return true
}

func (b phoneBackend) list(ctx context.Context) (*emu.ListResult, error) {
	s := b.s
	const recent = 2 * pollInterval // the poll runs while a phone listens to the events
	if res := s.hub.listWithin(recent); res != nil {
		return res, nil
	}
	s.phoneList.Lock()
	defer s.phoneList.Unlock()
	if res := s.hub.listWithin(recent); res != nil {
		return res, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := s.poll.List(ctx)
	if err != nil {
		return nil, err
	}
	s.hub.storeList(res)
	return res, nil
}

func (b phoneBackend) Instances(ctx context.Context) ([]phone.Instance, error) {
	res, err := b.list(ctx)
	if err != nil {
		if ctx.Err() == nil && b.s.phoneLogs.may("list", -1) {
			b.s.log.Warnf("手机访问：未能读取实例列表")
			b.s.log.Infof("%s", errs.LogText(err))
		}
		return nil, err
	}
	jobs, now := b.s.listJobs(), time.Now()
	out := []phone.Instance{}
	for _, in := range res.Instances {
		if root.ValidIndex(in.Index) {
			out = append(out, phoneInstance(in, jobs, b.s.phoneBootable(in), now))
		}
	}
	return out, nil
}

// one is instance i as the phone sees it, and as it is.
func (b phoneBackend) one(ctx context.Context, i int) (phone.Instance, emu.InstanceInfo, error) {
	res, err := b.list(ctx)
	if err != nil {
		return phone.Instance{}, emu.InstanceInfo{}, err
	}
	for _, in := range res.Instances {
		if in.Index == i && root.ValidIndex(i) {
			return phoneInstance(in, b.s.listJobs(), b.s.phoneBootable(in), time.Now()), in, nil
		}
	}
	return phone.Instance{}, emu.InstanceInfo{}, phone.Refuse(http.StatusNotFound, "not_found")
}

// notNow is the answer to an action the instance's state does not allow.
func notNow(state string) error {
	if state == "blocked" || state == "half" {
		return phone.Refuse(http.StatusConflict, "blocked")
	}
	return phone.Refuse(http.StatusConflict, "busy")
}

// Start boots an instance that is off, without its window: nothing opens on the computer.
func (b phoneBackend) Start(ctx context.Context, i int) error {
	in, _, err := b.one(ctx, i)
	if err != nil {
		return b.refusal("开机", i, err)
	}
	if in.State != "off" && in.State != "fail" {
		return notNow(in.State)
	}
	_, err = b.s.startInstanceJob(i, nil, false, true)
	return b.refusal("开机", i, err)
}

// Stop is the shutdown that can be taken back for three seconds; never a forced one.
func (b phoneBackend) Stop(ctx context.Context, i int) error {
	in, _, err := b.one(ctx, i)
	if err != nil {
		return b.refusal("关机", i, err)
	}
	if in.State != "on" {
		return notNow(in.State)
	}
	_, err = b.s.stopInstanceJob(i, false, false, true)
	return b.refusal("关机", i, err)
}

// Cancel takes a waiting shutdown back, or ends a boot the way the manager's page does: by a normal shutdown.
func (b phoneBackend) Cancel(ctx context.Context, i int) error {
	if b.s.cancelGrace(i) {
		return nil
	}
	in, _, err := b.one(ctx, i)
	if err != nil {
		return b.refusal("取消", i, err)
	}
	if in.State != "boot" {
		return notNow(in.State)
	}
	_, err = b.s.stopInstanceJob(i, false, false, false)
	return b.refusal("取消", i, err)
}

// phoneThumbs has the last small picture of every instance. One is made at a time, for all phones together.
type phoneThumbs struct {
	sync.Mutex
	by map[int]phoneThumb
}

type phoneThumb struct {
	edge  int
	at    time.Time
	frame phone.Frame
}

const phoneThumbReuse = time.Second

func (b phoneBackend) Thumb(ctx context.Context, i, edge int) (phone.Frame, error) {
	edge = min(thumbnailMaxEdge, (edge+thumbnailStep-1)/thumbnailStep*thumbnailStep)
	t := &b.s.phoneThumbs
	t.Lock()
	defer t.Unlock()
	last, after := t.by[i], ""
	if last.edge == edge {
		after = last.frame.ID
		if time.Since(last.at) < phoneThumbReuse {
			return last.frame, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return phone.Frame{}, err
	}
	frame, err := b.Frame(ctx, i, edge, 70, after)
	if err != nil {
		delete(t.by, i)
		return phone.Frame{}, err
	}
	if frame.JPEG == nil {
		frame = last.frame
	}
	if t.by == nil {
		t.by = map[int]phoneThumb{}
	}
	t.by[i] = phoneThumb{edge, time.Now(), frame}
	return frame, nil
}

// running: Android is up in instance i.
func (b phoneBackend) running(ctx context.Context, i int) error {
	if !root.ValidIndex(i) {
		return phone.Refuse(http.StatusNotFound, "not_found")
	}
	in, err := b.s.instanceNow(ctx, i)
	if err != nil {
		return err
	}
	if !in.Booted {
		return phone.Refuse(http.StatusConflict, "off")
	}
	return nil
}

// Frame reads the shared memory the way the manager's own pictures do, one copy at a time; the JPEG is made after the
// next reader has been let in.
func (b phoneBackend) Frame(ctx context.Context, i, edge, quality int, after string) (phone.Frame, error) {
	s := b.s
	if err := b.running(ctx, i); err != nil {
		return phone.Frame{}, b.refusal("取画面", i, err)
	}
	s.shots.mu.Lock()
	e := s.shots.entry(i)
	s.shots.mu.Unlock()
	same := func(id string) bool { return id != "" && id == after }
	frame, angle, id, err := s.readSharedFrame(i, e, mxFmtBGRA, same)
	defer frame.releasePixels()
	if err != nil {
		// it logs the failure, at most twice a minute, and finds out whether the instance is still up
		if err = s.screenshotError(ctx, i, e, err); errs.CodeOf(err) == errs.Busy {
			return phone.Frame{}, phone.Refuse(http.StatusConflict, "off")
		}
		return phone.Frame{}, err
	}
	if same(id) || (after != "" && frame.turning) {
		return phone.Frame{ID: after}, nil
	}
	data, size, err := frame.jpeg(angle, edge, quality)
	if err != nil {
		return phone.Frame{}, err
	}
	return phone.Frame{JPEG: data, Width: size.X, Height: size.Y, ID: id, Layout: frame.layout}, nil
}

// onScreen turns places given as shares of the picture into the guest's pixels.
func (b phoneBackend) onScreen(i int, matches phone.ScreenCheck, at ...float64) ([]int, error) {
	w, h, layout, err := b.s.inputLayout(i)
	if err != nil {
		return nil, err
	}
	if layout == "" || matches == nil || !matches(layout) {
		return nil, phone.Refuse(http.StatusConflict, "stale_screen")
	}
	size := [2]int{w, h}
	out := make([]int, len(at))
	for k, v := range at {
		most := size[k%2]
		if math.IsNaN(v) || v < 0 || v > 1 || most < 1 {
			return nil, errs.New(errs.InvalidArgument, "点击位置不在画面里")
		}
		out[k] = min(most-1, int(v*float64(most)))
	}
	return out, nil
}

func (b phoneBackend) send(ctx context.Context, i int, command func() (string, error)) error {
	if err := b.running(ctx, i); err != nil {
		return b.refusal("操作", i, err)
	}
	return b.refusal("操作", i, b.s.sendInput(ctx, i, command))
}

func (b phoneBackend) Tap(ctx context.Context, i int, x, y float64, matches phone.ScreenCheck) error {
	return b.send(ctx, i, func() (string, error) {
		at, err := b.onScreen(i, matches, x, y)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("input tap %d %d", at[0], at[1]), nil
	})
}

func (b phoneBackend) Swipe(ctx context.Context, i int, x, y, toX, toY float64, ms int, matches phone.ScreenCheck) error {
	return b.send(ctx, i, func() (string, error) {
		at, err := b.onScreen(i, matches, x, y, toX, toY)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("input swipe %d %d %d %d %d", at[0], at[1], at[2], at[3], ms), nil
	})
}

func (b phoneBackend) Key(ctx context.Context, i int, key string) error {
	code, ok := keyCodes[key]
	if !ok {
		return phone.Refuse(http.StatusBadRequest, "bad_request")
	}
	return b.send(ctx, i, func() (string, error) { return "input keyevent " + code, nil })
}

func (b phoneBackend) Touch(ctx context.Context, i int, device string, fingers []phone.Finger, matches phone.ScreenCheck) error {
	on := make([]emu.Finger, len(fingers))
	for k, f := range fingers {
		on[k] = emu.Finger(f)
	}
	err := b.s.touch(ctx, i, "phone "+device, on, matches)
	if errors.Is(err, errStaleScreen) {
		return phone.Refuse(http.StatusConflict, "stale_screen")
	}
	return b.refusal("触摸", i, err)
}

const phoneTextTime = 7 * time.Second

// Type goes through the host IME, which is the only way in for Chinese. It also takes text while the instance has a
// window; only one from before 1.2, in an instance that has not been restarted since, belongs to the window alone
// (emu.TypeInUse). Neither the text nor its length is logged.
func (b phoneBackend) Type(ctx context.Context, i int, ops []typing.Op) error {
	if err := b.running(ctx, i); err != nil {
		return b.refusal("打字", i, err)
	}
	return b.refusal("打字", i, b.s.whileBooted(ctx, i, func(in emu.InstanceInfo) error {
		if code := phoneNoText(in); code != "" {
			return phone.Refuse(http.StatusConflict, code)
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), phoneTextTime)
		defer cancel()
		err := b.s.mgr.Type(ctx, i, ops)
		if err == nil {
			return nil
		}
		switch errs.DetailsOf(err)[errs.Reason] {
		case emu.TypeNoField:
			return phone.Refuse(http.StatusConflict, "no_field")
		case emu.TypeInUse:
			return phone.Refuse(http.StatusConflict, "ime_window")
		}
		if b.s.phoneLogs.may("text", i) {
			b.s.log.Warnf("手机访问：输入的文字未能发送到实例 %d", i)
			// Do not log the text the user entered or raw output that might echo it.
			b.s.log.Infof("phone text: %s", errs.CodeOf(err))
		}
		return phone.Refuse(http.StatusConflict, "ime_unavailable")
	}))
}

func (b phoneBackend) TypingDone(i int) { b.s.mgr.TypingDone(i) }

// phoneNoText is why no text can get into a running instance; "" when it can, unless its host IME turns out not to answer.
func phoneNoText(in emu.InstanceInfo) string {
	if in.Engine != "next" {
		return "ime_unavailable"
	}
	return ""
}

// ---- how an instance looks to a phone ----------------------------------------------------------------------------

// phoneHolds are the jobs that have an instance to themselves (HOLDS of web/js/cardlook.js).
var phoneHolds = map[string]bool{
	kindClone: true, kindInstanceExport: true, kindDiskCompact: true, kindDiskReclaim: true, kindAppRoot: true, kindBridgeRestore: true,
	kindPlayStoreInstall: true, kindPlayStoreUninstall: true, kindKernelSUInstall: true, kindKernelSUUninstall: true,
	kindKernelSUModuleInstall: true, kindKernelSUModuleRemove: true, kindGLES32On: true, kindGLES32Off: true,
}

// phoneBootable: a start of the instance would be accepted now, as far as the manager knows: this version can boot it,
// the last check of this computer found nothing missing for its engine, and no other work is in the way.
func (s *server) phoneBootable(in emu.InstanceInfo) bool {
	if in.LegacyNextImage || in.BridgeRecovery && !in.BridgeRetry || in.EngineCaps != nil && !in.EngineCaps.Boot {
		return false
	}
	kind := "classic"
	if in.Engine != "" {
		kind = in.Engine
	}
	s.check.mu.Lock()
	res := s.check.res
	s.check.mu.Unlock()
	if res != nil {
		for _, gate := range res.EngineChecks {
			if gate.Kind == kind && !gate.Ready {
				return false
			}
		}
	}
	return s.checkFree(kindStart, in.Index) == nil
}

// phoneInstance is what the card in the manager's page says (viewState and look in web/js/cardlook.js), in the states the
// phone's page knows. jobs are newest first.
func phoneInstance(in emu.InstanceInfo, jobs []jobView, bootable bool, now time.Time) phone.Instance {
	var last, running *jobView
	for k := range jobs {
		if j := &jobs[k]; j.Index == in.Index {
			if last == nil {
				last = j
			}
			if running == nil && j.State == stateRunning {
				running = j
			}
		}
	}
	kind := ""
	var p *jobProgress
	if running != nil {
		kind, p = running.Kind, running.Progress
	}
	out := phone.Instance{Index: in.Index, Title: in.Title, Portrait: in.Config.Orientation == "portrait", Touch: emu.CanTouch(in.Engine)}
	switch {
	case kind == kindStop && p != nil && p.Step == "grace":
		out.State = "grace"
		left := int(math.Ceil(stopGrace.Seconds()))
		if since, err := time.Parse(time.RFC3339, running.CreatedAt); err == nil {
			left = max(0, min(left, int(math.Ceil((stopGrace-now.Sub(since)).Seconds()))))
		}
		out.Progress = &phone.Progress{LeftS: &left}
	case phoneHolds[kind]:
		out.State = "blocked"
	case kind == kindCreate || in.Status == emu.StatusCreating:
		out.State, out.Progress = "create", createProgress(in, p, now)
	case in.Status == emu.StatusCreateFailed:
		out.State = "half"
	case kind == kindStop || in.Busy == "stopping":
		out.State, out.Progress = "stop", &phone.Progress{}
	case kind == kindStart || in.Status == emu.StatusStarting || in.Busy == "starting" || in.Busy == "bridging":
		out.State, out.Progress = "boot", bootProgress(in, p)
	case in.Status == emu.StatusOnline:
		out.State, out.NoText = "on", phoneNoText(in)
	case in.Status != emu.StatusOffline || !bootable:
		out.State = "blocked"
	case last != nil && last.State == stateFailed && (last.Kind == kindStart || last.Kind == kindBridgeRestore):
		out.State = "fail"
	default:
		out.State = "off"
	}
	return out
}

func shareOf(p *jobProgress) (float64, bool) {
	if p == nil || p.Total <= 0 {
		return 0, false
	}
	return max(0, min(1, float64(p.Done)/float64(p.Total))), true
}

// stepAt names the step a share is in; ends are where the steps end (PLANS of web/js/steps.js).
func stepAt(prefix string, share float64, ends []float64) string {
	at := len(ends)
	for k, end := range ends {
		if share < end {
			at = k + 1
			break
		}
	}
	return prefix + strconv.Itoa(at)
}

func bootProgress(in emu.InstanceInfo, p *jobProgress) *phone.Progress {
	share, ok := shareOf(p)
	if !ok && in.BootProgress > 0 {
		share, ok = min(1, float64(in.BootProgress)/1000), true
	}
	if !ok {
		return &phone.Progress{Step: "boot1"}
	}
	share = percent(share)
	return &phone.Progress{Step: stepAt("boot", share, []float64{0.1, 0.61, 1}), Share: &share}
}

// createSteps are the server's step names of a creation, by the step of the page; any other is the third.
var createSteps = map[string]int{"queued": 1, "create": 1, "launch": 2, "boot": 2, "create_stop": 4, "done": 4}

func createProgress(in emu.InstanceInfo, p *jobProgress, now time.Time) *phone.Progress {
	eta, name := in.CreateETA, ""
	if p != nil {
		name = p.Step
		if p.CreateETA.TotalMS > 0 {
			eta = p.CreateETA
		}
	}
	share, ok := shareOf(p)
	if !ok {
		share = float64(in.CreationProgress) / 100
	}
	out := &phone.Progress{}
	if eta.TotalMS > 0 {
		left := max(0, eta.EndMS-now.UnixMilli())
		share = max(share, 1-float64(left)/float64(eta.TotalMS))
		if s := int((left + 999) / 1000); s > 0 {
			out.LeftS = &s
		}
	}
	ends := []float64{0.04, 0.76, 0.88, 1}
	share = min(0.95, share)
	if name != "" {
		step := createSteps[name]
		if step == 0 {
			step = 3
		}
		share = min(share, ends[step-1])
		out.Step = "new" + strconv.Itoa(step)
	} else {
		out.Step = stepAt("new", share, ends)
	}
	share = percent(share)
	out.Share = &share
	return out
}

// percent: whole ones, so that a phone is not told of every thousandth.
func percent(share float64) float64 { return math.Floor(share*100+1e-9) / 100 }
