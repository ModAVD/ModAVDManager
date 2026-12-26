// Package appproxy manages per-app proxy configuration, host proxy probing,
// and guest modavd-proxyd deployment/status for emulator instances.
package appproxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modavd/internal/adb"
	ap "modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/host"
	"modavd/internal/hostproxy"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Result is `modavd proxy` and the MCP tools' answer.
type Result struct {
	Index      int        `json:"index"`
	Enabled    bool       `json:"enabled"`
	Server     string     `json:"server"`
	Apps       []string   `json:"apps"`
	DNS        string     `json:"dns"`
	Applied    string     `json:"applied"`
	Notes      []string   `json:"notes"`
	Guest      *ap.Status `json:"guest"`
	GuestError string     `json:"guest_error"`
	Error      string     `json:"error"`
}

// Summary is the per-app proxy in InstanceInfo: from mas-avd.json only, no adb.
type Summary struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Apps    int    `json:"apps"`
}

// TestResult is `modavd proxy <i> test`: what speaks at the address, probed from the host.
type TestResult struct {
	Index    int    `json:"index"`
	Server   string `json:"server"`
	HostAddr string `json:"host_addr"`
	ap.ProbeResult
	Guest      *ap.Status `json:"guest"`
	GuestError string     `json:"guest_error"`
	Notes      []string   `json:"notes"`
}

// Probe is a proxy address probed from the host before it is saved.
type Probe struct {
	Server   string `json:"server"`
	HostAddr string `json:"host_addr"`
	ap.ProbeResult
	Notes []string `json:"notes"`
}

// Suggestion is the host's own proxy as the guest reaches it.
type Suggestion struct {
	Server string   `json:"server"`
	Notes  []string `json:"notes"`
	// AuthDropped: the setting had a user name and password, which Server leaves out.
	AuthDropped bool `json:"auth_dropped"`
}

// probeError is a failed probe; details.reason tells a proxy that asks for a password from one that is not there.
func probeError(err error, message string) *errs.Error {
	e := errs.New(errs.ProxyUnavailable, "无法连接这个代理，没能识别原因").WithOutput(message)
	if errors.Is(err, ap.ErrSOCKSAuth) {
		e.Message = "此代理需要账号验证，按应用代理不支持这种连接"
		return errs.WithDetail(e, errs.Reason, "proxy_auth")
	}
	return e
}

// Carried is the guest daemon this modavd carries: a host copy to push and its SHA-256.
type Carried struct {
	Local, Sum string
}

const (
	ProxyExe        = ap.GuestDir + "/" + guest.ProxyDaemonName
	proxyLockWait   = 60 * time.Second
	proxyGuestWait  = 20 * time.Second
	proxyStatusWait = 10 * time.Second
	statusAdbWait   = contract.StatusAdbTimeout
)

// ErrOtherDaemon reports that the guest's daemon does not match this modavd's carried copy.
var ErrOtherDaemon = errors.New("the guest's modavd-proxyd is not this modavd's")

// DefaultDaemonFile extracts the embedded modavd-proxyd for abi to temp storage and returns its path + SHA-256.
func DefaultDaemonFile(abi string) (Carried, error) {
	b, err := guest.ProxyDaemonForABI(abi)
	if err != nil {
		return Carried{}, errs.Wrap(errs.NotReady, err, "当前版本缺少此实例所需的按应用代理组件").WithOutput(err.Error())
	}
	local, err := guest.LocalProxyDaemonForABI(filepath.Join(os.TempDir(), "modavd-guest"), abi)
	if err != nil {
		return Carried{}, errs.Wrap(errs.Internal, err, "无法在电脑上准备按应用代理组件").WithOutput(err.Error())
	}
	sum := sha256.Sum256(b)
	return Carried{Local: local, Sum: hex.EncodeToString(sum[:])}, nil
}

// SettingOf reads instances.<i>.appProxy; a missing one is the zero Setting.
func SettingOf(meta *jsonord.Obj) (ap.Setting, error) {
	var s ap.Setting
	v := meta.Get(ap.MetaKey)
	switch v.Kind() {
	case jsonord.Null:
		return s, nil
	case jsonord.Object:
	default:
		return s, errs.New(errs.MetadataUnreadable, "实例的按应用代理设置格式无效").WithOutput(ap.MetaKey)
	}
	o := v.Obj()
	s.Enabled, _ = o.Get("enabled").BoolVal()
	s.Server, _ = o.Get("server").Str()
	s.DNS, _ = o.Get("dns").Str()
	for _, a := range o.Get("apps").Items() {
		if p, ok := a.Str(); ok {
			s.Apps = append(s.Apps, p)
		}
	}
	if err := s.Validate(); err != nil {
		return s, errs.New(errs.MetadataUnreadable, "实例的按应用代理设置无效").WithOutput(ap.MetaKey + ": " + err.Error()).
			WithAdvice("请重新设置代理地址和应用名单")
	}
	return s, nil
}

// SettingValue formats s for mas-avd.json while preserving unknown keys on old.
func SettingValue(old *jsonord.Value, s ap.Setting) *jsonord.Value {
	v := jsonord.NewObject()
	if old.Kind() == jsonord.Object {
		v = old.Clone()
	}
	o := v.Obj()
	o.Set("enabled", jsonord.NewBool(s.Enabled))
	o.Set("server", jsonord.NewString(s.Server))
	apps := make([]*jsonord.Value, 0, len(s.Apps))
	for _, p := range s.Apps {
		apps = append(apps, jsonord.NewString(p))
	}
	o.Set("apps", jsonord.NewArray(apps...))
	if s.DNS != "" {
		o.Set("dns", jsonord.NewString(s.DNS))
	} else {
		o.Delete("dns")
	}
	return v
}

// SummaryOf returns InstanceInfo.AppProxy; nil when the instance never had one.
func SummaryOf(meta *jsonord.Obj) *Summary {
	if !meta.Has(ap.MetaKey) {
		return nil
	}
	s, _ := SettingOf(meta)
	return &Summary{Enabled: s.Enabled, Server: s.Server, Apps: len(s.Apps)}
}

func newResult(i int, s ap.Setting) *Result {
	apps := slices.Clone(s.Apps)
	if apps == nil {
		apps = []string{}
	}
	return &Result{Index: i, Enabled: s.Enabled, Server: s.Server, Apps: apps, DNS: s.DNS, Notes: []string{}}
}

// NextProxyPending compares a known Next guest daemon observation against saved setting s.
func NextProxyPending(s ap.Setting, g *ap.Status) bool {
	running := g != nil && g.Running
	if s.Active() != running {
		return true
	}
	return running && g.ConfigSHA256 != ap.ConfigSum(s.GuestConfig().Marshal())
}

// ProxyABI resolves the guest ABI for inst from its config or engine spec.
func ProxyABI(inst *avd.Instance) string {
	if inst.Config != nil {
		if abi := strings.ToLower(strings.TrimSpace(inst.Config.Value("abi.type"))); abi != "" {
			return abi
		}
	}
	spec, _ := engine.For(inst.Engine)
	return spec.GuestABI
}

// SumOf extracts a 64-char lowercase hex SHA-256 hash from sha256sum output.
func SumOf(out string) string {
	f := strings.Fields(out)
	if len(f) == 0 || len(f[0]) != 64 || strings.Trim(f[0], "0123456789abcdef") != "" {
		return ""
	}
	return f[0]
}

// ReplaceDaemonScript returns the root sh command to replace exe atomically without executing the old binary.
func ReplaceDaemonScript(exe string) string {
	lock := path.Dir(exe) + "/" + ap.LockName
	return "chmod 755 " + exe + ".new && { p=$(cat " + lock + " 2>/dev/null); case \"$p\" in \"\"|*[!0-9]*) ;; *) " +
		"case \"$(readlink /proc/$p/exe)\" in \"" + exe + "\"|\"" + exe + " (deleted)\") kill -9 \"$p\" ;; esac ;; esac; } && " +
		"mv -f " + exe + ".new " + exe
}

// RootDaemonScript returns the root sh command that verifies exe's SHA-256 before exec'ing cmd.
func RootDaemonScript(exe, sum, cmd string) string {
	return "[ -x " + exe + " ] || exit 127; set -- $(sha256sum " + exe + " 2>/dev/null); [ \"$1\" = \"" + sum +
		"\" ] || exit 126; exec " + exe + " " + cmd
}

// GuestSummary formats a concise log summary for an active proxy daemon.
func GuestSummary(s ap.Setting, st *ap.Status) string {
	installed := 0
	for _, a := range st.Apps {
		if a.UID != 0 {
			installed++
		}
	}
	udp := map[string]string{"ok": "UDP 可用", "unsupported": "UDP 不通（代理不转 UDP）", "failed": "UDP 失败"}[st.Server.UDP]
	if udp == "" {
		udp = "UDP 还没用过"
	}
	rules := "规则就位"
	if st.Rules != ap.RulesOK {
		rules = "规则 " + contract.OrText(st.Rules, "未知")
	}
	return fmt.Sprintf("%d 个应用（%d 个已装）→ %s，%s，%s", len(s.Apps), installed, s.Server, udp, rules)
}

// ProbeAppProxy probes an address as typed from the host.
func ProbeAppProxy(ctx context.Context, server string, withUDP bool) (*Probe, error) {
	v := strings.TrimSpace(server)
	if v == "" || strings.EqualFold(v, ap.Auto) {
		return nil, errs.New(errs.Usage, "没有给代理地址").WithAdvice("写成 socks5://127.0.0.1:端口 或 http://127.0.0.1:端口")
	}
	typed := strings.Contains(v, "://")
	if !typed {
		v = "socks5://" + v
	}
	srv, changed, err := ap.GuestServer(v)
	if err != nil {
		return nil, errs.New(errs.InvalidArgument, err.Error())
	}
	resolver, _ := (&ap.Config{}).Resolver()
	hostServer := ap.Server{Scheme: srv.Scheme, Addr: hostAddr(srv.Addr)}
	res := &Probe{HostAddr: hostServer.Addr.String(), Notes: []string{}}
	if res.ProbeResult, err = ap.Probe(ctx, hostServer, withUDP, resolver); err != nil {
		return nil, probeError(err, err.Error())
	}
	found := ap.Server{Scheme: res.Kind, Addr: srv.Addr}
	res.Server = found.String()
	if changed {
		res.Notes = append(res.Notes, fmt.Sprintf("实例里连宿主要用 %s，代理地址记成 %s", ap.HostLoopback, res.Server))
	}
	if typed && srv.Scheme != res.Kind {
		res.Notes = append(res.Notes, fmt.Sprintf("写的是 %s://，这个端口说的是 %s，改成了 %s", srv.Scheme, kindName(res.Kind), res.Server))
	}
	return res, nil
}

// SuggestAppProxy reads the host's own proxy setting as the guest reaches it.
func SuggestAppProxy(ctx context.Context) (*Suggestion, error) {
	found, note, err := autoServer(ctx)
	if err != nil {
		return nil, err
	}
	srv, changed, err := ap.GuestServer(found)
	if err != nil {
		return nil, errs.New(errs.ProxyUnavailable, err.Error())
	}
	sg, _ := hostproxy.GuestSuggestion() // the setting autoServer read
	res := &Suggestion{Server: srv.String(), Notes: []string{note}, AuthDropped: sg.AuthDropped}
	if changed {
		res.Notes = append(res.Notes, fmt.Sprintf("实例里连宿主要用 %s，代理地址记成 %s", ap.HostLoopback, res.Server))
	}
	return res, nil
}

func kindName(kind string) string {
	if kind == "socks5" {
		return "SOCKS5"
	}
	return "HTTP 代理"
}

func hostAddr(a netip.AddrPort) netip.AddrPort {
	if a.Addr() == netip.MustParseAddr(ap.HostLoopback) {
		return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), a.Port())
	}
	return a
}

func autoServer(ctx context.Context) (string, string, error) {
	sg, ok := hostproxy.GuestSuggestion()
	if !ok {
		return "", "", errs.New(errs.ProxyUnavailable,
			"这台电脑没有可自动使用的代理地址").
			WithAdvice("请到代理软件中查看地址和端口，然后手动填写")
	}
	note := "代理地址取自" + sg.From + "：" + sg.Addr.String()
	if sg.AuthDropped {
		note += "（去掉了设置里的账号密码：按应用走代理不支持要认证的代理，名单里的应用会连不上）"
	}
	kind := sg.Kind
	if kind != "socks5" {
		r, err := ap.Probe(ctx, ap.Server{Addr: sg.Addr}, false, netip.AddrPort{})
		switch {
		case err == nil:
			kind = r.Kind
		case kind == "":
			return "", "", probeError(err, fmt.Sprintf("%s，但%v", note, err))
		default:
			note += "（现在连不上，先照设置记成 " + kind + "）"
		}
	}
	return kind + "://" + sg.Addr.String(), note, nil
}

func withKind(ctx context.Context, typed string) (string, error) {
	v := strings.TrimSpace(typed)
	h, port, ok := strings.Cut(v, ":")
	if strings.EqualFold(h, "localhost") {
		h = "127.0.0.1"
	}
	apPort, err := netip.ParseAddrPort(h + ":" + port)
	if !ok || err != nil {
		return "", errs.New(errs.InvalidArgument, "代理地址格式有误，请填写 socks5://IP:端口 或 http://IP:端口")
	}
	r, err := ap.Probe(ctx, ap.Server{Addr: hostAddr(apPort)}, false, netip.AddrPort{})
	if err != nil {
		return "", probeError(err, err.Error()).
			WithAdvice("代理软件开着时再试，或者写全：socks5://" + v + " 或 http://" + v)
	}
	return r.Kind + "://" + v, nil
}

func settingText(s ap.Setting) string {
	state := "关"
	if s.Enabled {
		state = "开"
	}
	return fmt.Sprintf("%s，%s，%d 个应用", state, contract.OrText(s.Server, "没有地址"), len(s.Apps))
}

func appProxyError(err, autoErr error) error {
	if autoErr != nil && errors.Is(err, autoErr) {
		return autoErr
	}
	if e := (*errs.Error)(nil); errors.As(err, &e) {
		return err
	}
	return errs.New(errs.InvalidArgument, err.Error())
}

// Service manages per-app proxy configuration and guest daemon operations.
type Service struct {
	Root                 *root.Root
	Log                  *logx.Logger
	RequireLifecycle     func() error
	Instance             func(i int) (*avd.Instance, error)
	StrictEngineAt       func(i int, action string) (engine.Spec, error)
	StrictEngineMeta     func(i int, meta *jsonord.Obj) (engine.Spec, error)
	RequireEngineFeature func(spec engine.Spec, have bool, feature string) error
	RequireNextServices  func(inst *avd.Instance, enabling bool) error
	NotCreated           func(i int, action string) error
	QemuOf               func(i int) (host.Process, bool, error)
	BootCompleted        func(ctx context.Context, i int, timeout time.Duration, reregister bool) bool
	Lock                 func(ctx context.Context, i int, kind string, wait time.Duration, busy string) (*host.FileLock, error)
	Push                 func(ctx context.Context, i int, local, remote string) bool
	Shell                func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result
	Su                   func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result
	DaemonFile           func(abi string) (Carried, error)
	NextProxyExe         string
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

func (s *Service) daemonFile(abi string) (Carried, error) {
	if s.DaemonFile != nil {
		return s.DaemonFile(abi)
	}
	return DefaultDaemonFile(abi)
}

func (s *Service) guestUp(ctx context.Context, i int) (bool, error) {
	if _, ok, err := s.QemuOf(i); err != nil || !ok {
		return false, err
	}
	return s.BootCompleted(ctx, i, statusAdbWait, true), nil
}

// Get reads instance i's per-app proxy setting and live guest daemon state if running.
func (s *Service) Get(ctx context.Context, i int) (*Result, error) {
	inst, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	set, err := SettingOf(s.Root.InstanceMeta(i))
	if err != nil {
		return nil, err
	}
	res := newResult(i, set)
	if up, err := s.guestUp(ctx, i); err != nil {
		return nil, err
	} else if up {
		res.Guest, res.GuestError = s.GuestStatus(ctx, i, &res.Notes)
		if inst.Engine == engine.Next && res.GuestError == "" && NextProxyPending(set, res.Guest) {
			res.Applied = "next_boot"
		}
	}
	return res, nil
}

// Set persists the proxy change, applying it live on classic and on next cold boot on Next.
func (s *Service) Set(ctx context.Context, i int, c ap.Change) (*Result, error) {
	if err := s.RequireLifecycle(); err != nil {
		return nil, err
	}
	inst, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	spec, err := s.StrictEngineAt(i, "没有修改")
	if err != nil {
		return nil, err
	}
	if err := s.RequireEngineFeature(spec, spec.Features.AppProxy, "按应用走代理"); err != nil {
		return nil, err
	}
	if err := s.NotCreated(i, "不能修改"); err != nil {
		return nil, err
	}
	if c.Empty() {
		return nil, errs.New(errs.Usage, "没有要改的：on、off、--server、--apps、--add、--remove 至少给一项")
	}
	var found struct {
		server, note string
		err          error
		done         bool
	}
	resolve := func() (string, string, error) {
		if !found.done {
			found.server, found.note, found.err = autoServer(ctx)
			found.done = true
		}
		return found.server, found.note, found.err
	}
	if c.Server != nil && *c.Server != "" && !strings.EqualFold(strings.TrimSpace(*c.Server), ap.Auto) &&
		!strings.Contains(*c.Server, "://") {
		typed, err := withKind(ctx, *c.Server)
		if err != nil {
			return nil, err
		}
		c.Server = &typed
	}
	cur, err := SettingOf(s.Root.InstanceMeta(i))
	if err != nil {
		return nil, err
	}
	preview, _, err := cur.Apply(c, resolve)
	if err != nil {
		return nil, appProxyError(err, found.err)
	}
	payloadChecked := false
	checkPayload := func(st ap.Setting) error {
		abi := ProxyABI(inst)
		if (spec.Kind == engine.Next || abi != "x86_64") && st.Active() && !payloadChecked {
			if err := s.RequireNextServices(inst, true); err != nil {
				return err
			}
			if _, err := guest.ProxyDaemonForABI(abi); err != nil {
				return errs.Wrap(errs.NotReady, err, "当前版本缺少此实例所需的按应用代理组件").WithOutput(err.Error())
			}
			payloadChecked = true
		}
		return nil
	}
	if err := checkPayload(preview); err != nil {
		return nil, err
	}

	entryEngine := spec.Kind
	var next ap.Setting
	var notes []string
	err = s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		spec, err := s.StrictEngineMeta(i, meta)
		if err != nil {
			return err
		}
		if err := s.RequireEngineFeature(spec, spec.Features.AppProxy, "按应用走代理"); err != nil {
			return err
		}
		if spec.Kind != entryEngine || spec.Kind != inst.Engine {
			return errs.New(errs.NotReady, "实例引擎已变更，请重试")
		}
		cur, err := SettingOf(meta)
		if err != nil {
			return err
		}
		if next, notes, err = cur.Apply(c, resolve); err != nil {
			return appProxyError(err, found.err)
		}
		if err := checkPayload(next); err != nil {
			return err
		}
		meta.Set(ap.MetaKey, SettingValue(meta.Get(ap.MetaKey), next))
		return nil
	})
	if err != nil {
		return nil, err
	}
	res := newResult(i, next)
	res.Notes = append(res.Notes, notes...)
	s.log().Infof("已写入实例 %d 的按应用走代理：%s", i, settingText(next))
	if next.Active() {
		if srv, err := ap.ParseServer(next.Server); err == nil {
			if _, err := ap.Probe(ctx, ap.Server{Addr: hostAddr(srv.Addr)}, false, netip.AddrPort{}); err != nil {
				res.Notes = append(res.Notes, "当前无法连接这个代理，名单里的应用可能无法联网")
				s.log().Infof("%s", errs.LogText(err))
			}
		}
	}

	if spec.Kind == engine.Next {
		res.Applied = "next_boot"
		return res, nil
	}
	_, running, err := s.QemuOf(i)
	if err != nil {
		return nil, err
	}
	switch {
	case !running:
		res.Applied = "next_boot"
		if !next.Active() {
			res.Applied = "off"
		}
		return res, nil
	case !s.BootCompleted(ctx, i, statusAdbWait, true):
		res.Applied = "booting"
		return res, nil
	}
	applied, st, err := s.Apply(ctx, i)
	res.Guest = st
	switch {
	case err != nil:
		res.Applied, res.Error = "failed", errs.As(err).Message
		if errs.OutputOf(err) != "" {
			s.log().Infof("%s", errs.LogText(err))
			res.Error = err.Error()
		}
		s.log().Warnf("实例 %d 按应用走代理没生效：%s", i, res.Error)
	case !applied.Active():
		res.Applied = "off"
	default:
		res.Applied = "now"
	}
	return res, nil
}

// Test probes instance i's saved proxy from the host and queries live guest daemon status if running.
func (s *Service) Test(ctx context.Context, i int) (*TestResult, error) {
	if _, err := s.Instance(i); err != nil {
		return nil, err
	}
	set, err := SettingOf(s.Root.InstanceMeta(i))
	if err != nil {
		return nil, err
	}
	if set.Server == "" {
		return nil, errs.Newf(errs.Usage, "实例 %d 还没设代理地址", i).
			WithAdvice(fmt.Sprintf("modavd proxy %d --server socks5://127.0.0.1:端口（或 auto：取这台电脑的代理设置）", i))
	}
	srv, err := ap.ParseServer(set.Server)
	if err != nil {
		return nil, errs.New(errs.InvalidArgument, err.Error())
	}
	cfg := set.GuestConfig()
	resolver, _ := cfg.Resolver()
	res := &TestResult{Index: i, Server: set.Server, HostAddr: hostAddr(srv.Addr).String(), Notes: []string{}}
	if res.ProbeResult, err = ap.Probe(ctx, ap.Server{Scheme: srv.Scheme, Addr: hostAddr(srv.Addr)}, true, resolver); err != nil {
		return nil, errs.New(errs.ProxyUnavailable, err.Error())
	}
	if res.Kind != srv.Scheme {
		res.UDPError = strings.TrimSpace(res.UDPError + fmt.Sprintf("（设的是 %s，那个端口说的是 %s）", srv.Scheme, res.Kind))
	}
	if up, err := s.guestUp(ctx, i); err != nil {
		return nil, err
	} else if up {
		res.Guest, res.GuestError = s.GuestStatus(ctx, i, &res.Notes)
	}
	return res, nil
}

// Apply puts the current persisted setting into the running guest under the proxy lock.
func (s *Service) Apply(ctx context.Context, i int) (ap.Setting, *ap.Status, error) {
	l, err := s.Lock(ctx, i, "proxy", proxyLockWait, "正在设置按应用走代理")
	if err != nil {
		return ap.Setting{}, nil, err
	}
	defer l.Unlock()
	set, err := SettingOf(s.Root.InstanceMeta(i))
	if err != nil {
		return set, nil, err
	}
	st, err := s.put(ctx, i, set)
	return set, st, err
}

func (s *Service) put(ctx context.Context, i int, set ap.Setting) (*ap.Status, error) {
	if !set.Active() {
		return s.stop(ctx, i)
	}
	inst, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	d, err := s.daemonFile(ProxyABI(inst))
	if err != nil {
		return nil, err
	}
	if err := s.ensureDaemon(ctx, i, d); err != nil {
		return nil, err
	}
	cfg := set.GuestConfig().Marshal()
	f, err := os.CreateTemp("", "modavd-proxy-config-*.json")
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, fmt.Sprintf("无法在电脑上暂存实例 %d 的代理设置", i)).
			WithOutput(err.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	_, werr := f.Write(cfg)
	f.Close()
	defer os.Remove(f.Name())
	if werr != nil {
		return nil, errs.Wrap(errs.Internal, werr, fmt.Sprintf("无法在电脑上暂存实例 %d 的代理设置", i)).
			WithOutput(werr.Error()).WithAdvice("检查电脑的剩余磁盘空间后再试")
	}
	conf := ap.GuestDir + "/" + ap.ConfigName
	if !s.Push(ctx, i, f.Name(), conf+".new") {
		return nil, errs.Newf(errs.Internal, "实例 %d 推送代理设置失败", i)
	}
	if r := s.Shell(ctx, i, "mv -f "+conf+".new "+conf, 0); r.Code != 0 {
		return nil, errs.Newf(errs.Internal, "实例 %d 无法更新代理设置，没能识别原因", i).
			WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	st, err := s.proxyDaemon(ctx, i, ProxyExe, d.Sum, "start", proxyGuestWait)
	if err != nil {
		return st, err
	}
	if !st.Running || st.Rules != ap.RulesOK || st.Error != "" {
		why := contract.OrText(st.Error, st.RulesError)
		if why == "" {
			why = "规则状态 " + contract.OrText(st.Rules, "未知")
		}
		return st, errs.Newf(errs.Unsupported, "实例 %d 的按应用走代理没有生效，没能识别原因", i).
			WithOutput(why).
			WithAdvice("重新启动实例后再试。仍然没有生效的话，这个实例的安卓系统可能不支持")
	}
	return st, nil
}

func (s *Service) ensureDaemon(ctx context.Context, i int, d Carried) error {
	if r := s.Shell(ctx, i, "mkdir -p "+ap.GuestDir, 0); r.Code != 0 {
		return errs.Newf(errs.Internal, "实例 %d 无法创建代理所需的文件夹", i).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", ap.GuestDir, r.Code, contract.Tail(r.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	if s.guestDaemonSum(ctx, i) == d.Sum {
		return nil
	}
	if !s.Push(ctx, i, d.Local, ProxyExe+".new") {
		return errs.Newf(errs.Internal, "无法将代理程序复制到实例 %d，没能识别原因", i).
			WithOutput(guest.ProxyDaemonName).WithAdvice("重新启动实例后再试")
	}
	if r := s.Su(ctx, i, ReplaceDaemonScript(ProxyExe), proxyGuestWait); r.Code != 0 {
		return suError(i, r)
	}
	return nil
}

func (s *Service) guestDaemonSum(ctx context.Context, i int) string {
	return SumOf(s.Shell(ctx, i, "sha256sum "+ProxyExe+" 2>/dev/null", 0).Out)
}

func (s *Service) stop(ctx context.Context, i int) (*ap.Status, error) {
	if s.Shell(ctx, i, "test -x "+ProxyExe, 0).Code != 0 {
		return nil, nil
	}
	inst, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	d, err := s.daemonFile(ProxyABI(inst))
	if err != nil {
		return nil, err
	}
	if err := s.ensureDaemon(ctx, i, d); err != nil {
		return nil, err
	}
	return s.proxyDaemon(ctx, i, ProxyExe, d.Sum, "stop", proxyGuestWait)
}

// GuestStatus queries the guest daemon's status without mutating it.
func (s *Service) GuestStatus(ctx context.Context, i int, notes *[]string) (*ap.Status, string) {
	inst, err := s.Instance(i)
	if err != nil {
		return nil, errs.As(err).Message
	}
	d, err := s.daemonFile(ProxyABI(inst))
	if err != nil {
		return nil, ""
	}
	exe := ProxyExe
	if inst.Engine == engine.Next {
		exe = s.NextProxyExe
	}
	st, err := s.proxyDaemon(ctx, i, exe, d.Sum, "status", proxyStatusWait)
	switch {
	case err == nil, errs.CodeOf(err) == errs.NotFound:
		return st, ""
	case errors.Is(err, ErrOtherDaemon):
		*notes = append(*notes, errs.As(err).Message+"；下次开机或改设置时换上")
		return nil, ""
	}
	if errs.OutputOf(err) != "" {
		s.log().Infof("%s", errs.LogText(err))
		return nil, err.Error()
	}
	return nil, errs.As(err).Message
}

func (s *Service) proxyDaemon(ctx context.Context, i int, exe, sum, cmd string, timeout time.Duration) (*ap.Status, error) {
	r := s.Su(ctx, i, RootDaemonScript(exe, sum, cmd), timeout)
	switch {
	case r.Code == 127 && !strings.Contains(r.Out, "{"):
		return nil, errs.Newf(errs.NotFound, "实例 %d 缺少按应用代理组件", i)
	case r.Code == 126 && !strings.Contains(r.Out, "{"):
		return nil, errs.Wrap(errs.Unsupported, ErrOtherDaemon, fmt.Sprintf("实例 %d 内的代理组件与当前管理器不匹配，未运行该组件", i)).WithOutput(guest.ProxyDaemonName)
	}
	lines := strings.Split(strings.TrimSpace(r.Out), "\n")
	var st ap.Status
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[len(lines)-1])), &st); err != nil {
		return nil, suError(i, r)
	}
	return &st, nil
}

func suError(i int, r adb.Result) error {
	out := r.Out
	if strings.Contains(out, "su: not found") || strings.Contains(out, "su: inaccessible") {
		return errs.Newf(errs.Unsupported, "实例 %d 的安卓系统不支持按应用走代理", i).
			WithOutput(fmt.Sprintf("exit %d: %s", r.Code, out))
	}
	return errs.Newf(errs.Internal, "实例 %d 的代理服务未正常响应，没能识别原因", i).
		WithOutput(fmt.Sprintf("exit %d: %s", r.Code, contract.OrText(contract.Tail(out, 300), "没有输出"))).WithAdvice("重新启动实例后再试")
}

// Setup runs the after-boot step for the per-app proxy (best-effort warnings only).
func (s *Service) Setup(ctx context.Context, i int) {
	if !s.Root.InstanceMeta(i).Has(ap.MetaKey) {
		return
	}
	t := time.Now()
	set, st, err := s.Apply(ctx, i)
	if errs.OutputOf(err) != "" {
		s.log().Infof("%s", errs.LogText(err))
	}
	switch {
	case err != nil && set.Active():
		s.log().Warnf("实例 %d 按应用走代理没生效（名单里的应用这次开机直连）：%s", i, errs.As(err).Message)
	case err != nil:
		s.log().Warnf("实例 %d 按应用走代理没设上：%s", i, errs.As(err).Message)
	case !set.Active():
		switch {
		case st == nil:
		case st.RulesError != "" || st.Rules != ap.RulesOff:
			s.log().Warnf("实例 %d 按应用走代理已关，但客体里的规则没撤干净：%s", i, contract.OrText(st.RulesError, "规则状态 "+st.Rules))
		default:
			s.log().Infof("实例 %d 按应用走代理：已关，客体里没有在跑的客体程序，也没有它的规则", i)
		}
	default:
		s.log().Infof("实例 %d 按应用走代理：%s（%.1f 秒）", i, GuestSummary(set, st), time.Since(t).Seconds())
	}
}
