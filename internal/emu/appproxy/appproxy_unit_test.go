package appproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	ap "modavd/internal/appproxy"
	"modavd/internal/appproxy/testproxy"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
)

func startTestProxy(t *testing.T, mode testproxy.Mode) *testproxy.Proxy {
	t.Helper()
	// Nothing here needs a target. A CONNECT answers 502 at once, not after a real dial that has to fail within the
	// probe's 3 s.
	p, err := testproxy.Start(testproxy.Options{Mode: mode, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("test proxy: no targets")
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func deadPort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

func noHostProxy(t *testing.T) {
	for _, k := range []string{"ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy",
		"NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
}

func TestProbeAppProxy(t *testing.T) {
	ctx := context.Background()
	socks := startTestProxy(t, testproxy.ModeSOCKS5NoUDP)
	httpP := startTestProxy(t, testproxy.ModeHTTP)
	port := func(p *testproxy.Proxy) string { return fmt.Sprint(p.Addr().Port()) }

	r, err := ProbeAppProxy(ctx, " localhost:"+port(socks), true)
	if err != nil || r.Server != "socks5://10.0.2.2:"+port(socks) || r.HostAddr != "127.0.0.1:"+port(socks) || r.Kind != "socks5" ||
		r.UDP != "unsupported" || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "10.0.2.2") {
		t.Fatalf("no kind: %+v %v", r, err)
	}
	r, err = ProbeAppProxy(ctx, "socks5://127.0.0.1:"+port(httpP), false)
	if err != nil || r.Server != "http://10.0.2.2:"+port(httpP) || r.Kind != "http" || r.UDP != "" || len(r.Notes) != 2 ||
		!strings.Contains(r.Notes[1], "改成了 http://10.0.2.2:"+port(httpP)) {
		t.Fatalf("other kind: %+v %v", r, err)
	}
	var connections atomic.Int32
	httpFirst := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("expected CONNECT, got %s", r.Method)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	httpFirst.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	httpFirst.Start()
	t.Cleanup(httpFirst.Close)
	hostAddress := httpFirst.Listener.Addr().String()
	guestServer := fmt.Sprintf("http://10.0.2.2:%d", httpFirst.Listener.Addr().(*net.TCPAddr).Port)
	r, err = ProbeAppProxy(ctx, guestServer, true)
	if err != nil || r.Server != guestServer || r.HostAddr != hostAddress || r.UDP != "unsupported" || len(r.Notes) != 0 {
		t.Fatalf("guest address: %+v %v", r, err)
	}
	if got := connections.Load(); got != 1 {
		t.Errorf("explicit HTTP opened %d connections, want only the HTTP probe", got)
	}
	r, err = ProbeAppProxy(ctx, "http://10.0.2.2:"+port(socks), false)
	if err != nil || r.Kind != "socks5" || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "改成了 socks5://") {
		t.Fatalf("explicit HTTP with a SOCKS5 port: %+v %v", r, err)
	}
	for in, code := range map[string]string{
		"":                                       errs.Usage,
		"auto":                                   errs.Usage,
		"proxy.lan:1080":                         errs.InvalidArgument,
		"ftp://127.0.0.1:21":                     errs.InvalidArgument,
		fmt.Sprintf("127.0.0.1:%d", deadPort(t)): errs.ProxyUnavailable,
	} {
		if r, err := ProbeAppProxy(ctx, in, false); errs.CodeOf(err) != code {
			t.Errorf("%q: %+v %v, want %s", in, r, err, code)
		}
	}
}

func TestSuggestAppProxy(t *testing.T) {
	ctx := context.Background()
	socks := startTestProxy(t, testproxy.ModeSOCKS5NoUDP)
	noHostProxy(t)
	t.Setenv("ALL_PROXY", fmt.Sprintf("socks5://user:pw@127.0.0.1:%d", socks.Addr().Port()))
	r, err := SuggestAppProxy(ctx)
	if err != nil || r.Server != fmt.Sprintf("socks5://10.0.2.2:%d", socks.Addr().Port()) || len(r.Notes) != 2 || !r.AuthDropped ||
		!strings.Contains(r.Notes[0], "ALL_PROXY") || !strings.Contains(r.Notes[0], "账号密码") || !strings.Contains(r.Notes[1], "10.0.2.2") {
		t.Fatalf("ALL_PROXY: %+v %v", r, err)
	}
	noHostProxy(t)
	dead := deadPort(t)
	t.Setenv("HTTP_PROXY", fmt.Sprintf("http://127.0.0.1:%d", dead))
	r, err = SuggestAppProxy(ctx)
	if err != nil || r.Server != fmt.Sprintf("http://10.0.2.2:%d", dead) || r.AuthDropped || !strings.Contains(r.Notes[0], "现在连不上") {
		t.Fatalf("HTTP_PROXY down: %+v %v", r, err)
	}
}

// A SOCKS5 proxy that asks for a password is told from one that is not there.
func TestProxyAuthReason(t *testing.T) {
	ctx := context.Background()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			var hello [3]byte
			if _, err := io.ReadFull(c, hello[:]); err == nil {
				c.Write([]byte{5, 0xff}) // none of the offered methods
			}
			c.Close()
		}
	}()
	address := l.Addr().String()
	reason := func(err error) string { return errs.CodeOf(err) + " " + errs.DetailsOf(err)[errs.Reason] }
	want := errs.ProxyUnavailable + " proxy_auth"
	if _, err := ProbeAppProxy(ctx, "socks5://"+address, true); reason(err) != want {
		t.Errorf("probe: %v (%s)", err, reason(err))
	}
	if _, err := withKind(ctx, address); reason(err) != want {
		t.Errorf("saved without a kind: %v (%s)", err, reason(err))
	}
	if _, err := ProbeAppProxy(ctx, fmt.Sprintf("127.0.0.1:%d", deadPort(t)), false); reason(err) != errs.ProxyUnavailable+" " {
		t.Errorf("nothing there: %v (%s)", err, reason(err))
	}
}

func TestSettingValueKeepsOtherKeys(t *testing.T) {
	old, err := jsonord.Parse([]byte(`{"server": "socks5://10.0.2.2:1", "future": 1, "dns": "8.8.8.8:53"}`))
	if err != nil {
		t.Fatal(err)
	}
	v := SettingValue(old, ap.Setting{Enabled: true, Server: "http://10.0.2.2:2", Apps: []string{"a.b"}})
	if got := v.Obj().Keys(); !slices.Equal(got, []string{"server", "future", "enabled", "apps"}) {
		t.Fatalf("keys %v", got)
	}
	s, err := SettingOf(func() *jsonord.Obj { o := jsonord.NewObject(); o.Obj().Set(ap.MetaKey, v); return o.Obj() }())
	if err != nil || !s.Enabled || s.Server != "http://10.0.2.2:2" || s.DNS != "" || !slices.Equal(s.Apps, []string{"a.b"}) {
		t.Fatalf("round trip %+v %v", s, err)
	}
}

func TestSumOf(t *testing.T) {
	h := strings.Repeat("0123456789abcdef", 4)
	for out, want := range map[string]string{
		h + "  /data/local/tmp/modavd-proxy/modavd-proxyd\n": h,
		"": "",
		"sha256sum: /data/local/tmp/modavd-proxy/modavd-proxyd: No such file or directory": "",
		strings.ToUpper(h) + "  f": "",
		h[:63] + "  f":             "",
		"error: device offline":    "",
	} {
		if got := SumOf(out); got != want {
			t.Errorf("%q: %q", out, got)
		}
	}
}

func TestGuestSummary(t *testing.T) {
	s := ap.Setting{Enabled: true, Server: "socks5://10.0.2.2:7890", Apps: []string{"a.b", "c.d"}}
	st := &ap.Status{Rules: ap.RulesOK, Server: ap.ServerStatus{UDP: "ok"},
		Apps: []ap.AppStatus{{Package: "a.b", UID: 10100}, {Package: "c.d"}}}
	if got := GuestSummary(s, st); got != "2 个应用（1 个已装）→ socks5://10.0.2.2:7890，UDP 可用，规则就位" {
		t.Errorf("%q", got)
	}
}
