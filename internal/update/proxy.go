// Copyright 2026 qyac

package update

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/hostproxy"
)

// The address is stored as plain text. Accept only an endpoint, never
// credentials or subscription URLs, and never quote a rejected input.
func parseUpdateProxy(raw string) (*url.URL, error) {
	invalid := errs.New(errs.InvalidArgument, "请填写更新代理的地址和端口，不要包含账号、密码或路径")
	if len(raw) > 512 || strings.ContainsAny(raw, "@?#%\\") {
		return nil, invalid
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	p, err := url.Parse(raw)
	if err != nil || !validEndpoint(p, true) || p.Path != "" && p.Path != "/" {
		return nil, invalid
	}
	switch p.Scheme {
	case "http", "https", "socks5":
	default:
		return nil, invalid
	}
	p.Path = ""
	return p, nil
}

func validEndpoint(p *url.URL, requirePort bool) bool {
	host := p.Hostname()
	if host == "" || p.User != nil || strings.ContainsAny(host, ",;=*") {
		return false
	}
	if strings.HasPrefix(p.Host, "[") && net.ParseIP(host) == nil {
		return false
	}
	if p.Port() == "" {
		return !requirePort && (!strings.Contains(p.Host, ":") || strings.HasSuffix(p.Host, "]"))
	}
	_, port, err := net.SplitHostPort(p.Host)
	if err != nil {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0
}

// Both sources run concurrently. Snapshot the settings once for each online
// operation, including retries, redirects and range requests. Never change
// a shared transport or open credentials for offline installation.
func (u *Updater) forNetwork() (*Updater, error) {
	set := u.settings()
	run := *u
	run.networkSettings = &set
	if set.HasProxy() {
		proxy, err := parseUpdateProxy(set.proxy)
		if err != nil {
			return nil, err
		}
		run.httpClient = download.NewHTTPClient(0)
		run.httpClient.Transport.(*http.Transport).Proxy = hostproxy.Fixed(proxy)
	}
	return &run, nil
}

func (u *Updater) manualProxy() bool {
	return u.networkSettings != nil && u.networkSettings.HasProxy()
}

func (u *Updater) proxyLabel() string {
	if u.manualProxy() {
		return "更新代理"
	}
	return hostproxy.CurrentMode().Label()
}

func (u *Updater) proxyAdvice() string {
	if u.manualProxy() {
		return "请检查设置里的更新代理地址和端口，或恢复自动选择"
	}
	return hostproxy.Advice()
}
