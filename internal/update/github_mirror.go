// Copyright 2026 qyac

package update

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"modavd/internal/download"
	"modavd/internal/errs"
)

// A mirror consumes the original public URL as its path suffix. Do not use
// JoinPath: cleaning the second "https://" changes what the mirror receives.
func githubMirrorPrefix(value string) (string, error) {
	raw := strings.TrimSpace(value)
	if raw == "" || raw == "off" {
		return raw, nil
	}
	invalid := errs.New(errs.InvalidArgument, "请填写以 https:// 开头的 GitHub 下载镜像前缀，不要包含账号、密码或查询参数")
	p, err := url.Parse(raw)
	if err != nil || len(raw) > 1024 || p.Scheme != "https" || !validEndpoint(p, false) ||
		strings.ContainsAny(raw, "?#%\\ \r\n\t") || strings.Contains(p.Path, "://") {
		return "", invalid
	}
	for _, part := range strings.Split(p.Path, "/") {
		if part == "." || part == ".." {
			return "", invalid
		}
	}
	// Normalize the authority for deduplication, keeping the path case-sensitive.
	host := strings.ToLower(strings.TrimSuffix(p.Host, ":443"))
	return "https://" + host + strings.TrimRight(p.Path, "/") + "/", nil
}

// The empty prefix means GitHub itself. Only an exact public release URL
// with an accompanying digest from GitHub qualifies for third-party downloads.
func (r *release) setGitHubRoutes(value string) error {
	r.githubRoutes = nil
	if value == "off" || r.source != SourceGitHub || !sha256Hex.MatchString(r.sha256) ||
		r.url != "https://github.com/ModAVD/ModAVD/releases/download/"+r.tag+"/"+r.assetName {
		return nil
	}
	prefix, err := githubMirrorPrefix(value)
	if err != nil {
		return err
	}
	if prefix != "" {
		r.githubRoutes = append(r.githubRoutes, prefix)
	}
	for _, base := range []string{"", "https://gh-proxy.org/", "https://ghproxy.net/", "https://gh-proxy.com/"} {
		if !slices.Contains(r.githubRoutes, base) {
			r.githubRoutes = append(r.githubRoutes, base)
		}
	}
	return nil
}

// The first entry is the current attempt. Keep the official URL in state.json.
func (r *release) mirrorURL() string {
	if len(r.githubRoutes) == 0 || r.githubRoutes[0] == "" {
		return ""
	}
	return r.githubRoutes[0] + r.url
}

// Start with the plain update client so a GitHub token cannot be sent to
// the mirror. Keep the proxy and redirect limit, and disallow TLS downgrades.
func mirrorClient(base *http.Client) *http.Client {
	client := *base
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.User != nil || len(via) >= download.MaxRedirects {
			return errors.New("invalid GitHub mirror redirect")
		}
		req.Header.Del("Referer")
		if base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		return nil
	}
	return &client
}
