package update

// Where a new ModAVD comes from: the highest release of ModAVD/ModAVD on GitHub that has this platform's package (a
// release may carry the package of only some platforms), or MirrorChyan (RID ModAVD, which answers per platform).
// AUTO-MAS update_source.py, with the same messages; the CDK goes only into MirrorChyan's query and never into an
// error, a log line or state.json.

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	githubReleases = "https://api.github.com/repos/ModAVD/ModAVD/releases"
	githubAPI      = githubReleases + "?per_page=30"
	mirrorAPI      = "https://mirrorchyan.com/api/resources"
	mirrorRID      = "ModAVD"
	apiTimeout     = 15 * time.Second
	maxAPIBytes    = 4 << 20
	userAgentApp   = "ModAVDManager"
	apiAttempts    = 3
	apiContentType = 80
)

var apiRetryDelays = [...]time.Duration{time.Second, 2 * time.Second}

const (
	apiSourceGitHub = "GitHub"
	apiSourceMirror = "Mirror 酱"

	apiConnectionMessage    = "连接中断，请检查网络或代理"
	apiTimeoutMessage       = "连接超时，请检查网络或代理"
	apiDNSMessage           = "解析不了服务器的域名，请检查网络或代理"
	apiCertificateMessage   = "服务器证书校验没通过，请检查系统时间或代理"
	githubTooLargeResponse  = "GitHub 的响应超过 %d MiB"
	mirrorTooLargeResponse  = "Mirror 酱的响应超过 %d MiB"
	apiAttemptFailedMessage = "查询 %s 最新版本第 %d/%d 次失败：HTTP 状态码 %d，Content-Type：%s，已读 %d 字节；原因：%s"
	apiRetryMessage         = "查询 %s 最新版本失败，%s 后重试（第 %d/%d 次尝试）"
	apiQueryMessage         = "查询 %s 最新版本（代理类型：%s）"
)

// errNoPackage: GitHub's list was read, but none of its releases has a package for this computer.
var errNoPackage = errors.New("no release has a matching asset")

var errGitHubToken = errs.New(errs.UpdateUnavailable, "GitHub token 无效或已过期").
	WithAdvice("到设置里替换或清除 GitHub token")

// release is a version to install and the package to download for it.
type release struct {
	source        string // SourceGitHub / SourceMirrorChyan
	tag           string // GitHub tag_name or MirrorChyan version_name
	version       Version
	minAutoMAS    string
	minUpdater    string // the machine line's min_updater, "" when none or malformed
	nextOnly      bool   // the machine line says the package carries only the Next engine
	assetName     string
	url           string // "" when MirrorChyan gave none (no CDK)
	size          int64
	sha256        string // lower hex, "" when unknown
	topDir        string // legacy GitHub packages only
	incremental   bool
	base          Version // incremental only
	pageURL       string
	githubRoutes  []string // ordered prefixes for this operation, never persisted
	githubAssetID int64
	githubToken   string
}

// target is the release as state.json's "target" (the MirrorChyan URL, which is good for one download, is never
// written).
func (r *release) target() *jsonord.Obj {
	asset := jsonord.NewObject().Obj()
	asset.Set("name", jsonord.NewString(r.assetName))
	if r.source == SourceMirrorChyan {
		asset.Set("url", jsonord.NewString(""))
	} else {
		asset.Set("url", jsonord.NewString(r.url))
	}
	asset.Set("size", jsonord.NewInt(r.size))
	if r.sha256 != "" {
		asset.Set("sha256", jsonord.NewString(r.sha256))
	} else {
		asset.Set("sha256", jsonord.NewNull())
	}
	asset.Set("topDir", jsonord.NewString(r.topDir))
	asset.Set("incremental", jsonord.NewBool(r.incremental))
	base := ""
	if r.incremental {
		base = r.base.String()
	}
	asset.Set("base", jsonord.NewString(base))
	t := jsonord.NewObject().Obj()
	t.Set("source", jsonord.NewString(r.source))
	t.Set("tag", jsonord.NewString(r.tag))
	t.Set("version", jsonord.NewString(r.version.String()))
	t.Set("asset", objVal(asset))
	if r.nextOnly {
		t.Set("nextOnly", jsonord.NewBool(true))
	}
	if r.minUpdater != "" {
		t.Set("minUpdater", jsonord.NewString(r.minUpdater))
	}
	return t
}

// sourceError: a source could not be asked or answered unusably (offline, rate limited, HTTP error).
func sourceError(format string, args ...any) *errs.Error {
	return errs.Newf(errs.UpdateUnavailable, format, args...)
}

// apiReply includes a GitHub rate limit even when the error body was interrupted.
// Callers inspect its status and JSON; only apiGet retries.
type apiReply struct {
	status, attempts, bytesRead int
	contentType                 string
	body                        []byte
	bodyError                   string
}

type apiFailure struct {
	tooLarge                    bool
	status, attempts, bytesRead int
	contentType, reason         string
	message                     string // for the user, "" for a plain interruption
}

// userMessage says what went wrong without any error text, address or URL.
func (f *apiFailure) userMessage() string {
	if f.message == "" {
		return apiConnectionMessage
	}
	return f.message
}

// httpError reports whether the server did answer, with an error status: that status matters more than a broken body.
func (f *apiFailure) httpError() bool { return f.status != 0 && !apiStatusOK(f.status) }

func apiNetworkMessage(err error) string {
	var cert *tls.CertificateVerificationError
	var dns *net.DNSError
	var network net.Error
	switch {
	case errors.As(err, &cert):
		return apiCertificateMessage
	case errors.As(err, &dns):
		return apiDNSMessage
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return apiTimeoutMessage
	}
	return apiConnectionMessage
}

// apiGet performs one API query with at most two retries. Every retry reuses the same request deadline, so slow
// servers and backoff share the 15-second budget. A non-2xx response is a final answer even if its body breaks.
func (u *Updater) apiGet(ctx context.Context, source string, client *http.Client,
	newRequest func(context.Context) (*http.Request, error)) (*apiReply, *apiFailure) {
	u.Log.Infof(apiQueryMessage, source, u.proxyLabel())
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	var failed *apiFailure
	for attempt := 1; attempt <= apiAttempts; attempt++ {
		failed = nil
		req, err := newRequest(ctx)
		if err != nil {
			failed = &apiFailure{attempts: attempt, contentType: "-", reason: "request: " + apiErrorTypes(err)}
			u.warnAPIAttempt(source, failed)
			return nil, failed
		}
		resp, err := client.Do(req)
		if err != nil {
			failed = &apiFailure{attempts: attempt, contentType: "-", reason: "transport: " + apiErrorTypes(err), message: apiNetworkMessage(err)}
			if resp != nil {
				failed.status, failed.contentType = resp.StatusCode, apiContentTypeName(resp.Header)
				if resp.Body != nil {
					_ = resp.Body.Close()
				}
				u.warnAPIAttempt(source, failed)
				return nil, failed
			}
			u.warnAPIAttempt(source, failed)
			if !u.waitAPIRetry(ctx, source, attempt) {
				return nil, failed
			}
			continue
		}
		if resp.Body == nil {
			failed = &apiFailure{status: resp.StatusCode, attempts: attempt, contentType: apiContentTypeName(resp.Header), reason: "response body missing"}
			u.warnAPIAttempt(source, failed)
			if !apiStatusOK(resp.StatusCode) || !u.waitAPIRetry(ctx, source, attempt) {
				return nil, failed
			}
			continue
		}
		b, readErr := readAPIBody(resp)
		_ = resp.Body.Close()
		failed = &apiFailure{status: resp.StatusCode, attempts: attempt, bytesRead: len(b), contentType: apiContentTypeName(resp.Header)}
		if len(b) > apiLimit() {
			failed.tooLarge = true
			failed.reason = fmt.Sprintf("response exceeds %d bytes", apiLimit())
			u.warnAPIAttempt(source, failed)
			return nil, failed
		}
		if readErr != nil {
			failed.reason, failed.message = "body: "+apiErrorTypes(readErr), apiNetworkMessage(readErr)
			// The status alone is enough to try the public release records.
			// Keep the diagnostic until we know whether the fallback worked.
			if source == apiSourceGitHub && githubQuotaStatus(resp.StatusCode) {
				return &apiReply{status: resp.StatusCode, attempts: attempt, bytesRead: len(b),
					contentType: failed.contentType, bodyError: failed.reason}, nil
			}
			u.warnAPIAttempt(source, failed)
			if !apiStatusOK(resp.StatusCode) || !u.waitAPIRetry(ctx, source, attempt) {
				return nil, failed
			}
			continue
		}
		return &apiReply{status: resp.StatusCode, attempts: attempt, bytesRead: len(b), contentType: failed.contentType, body: b}, nil
	}
	return nil, failed
}

// apiLimit is the most that is read of a reply. 100 releases, which a Linux check asks for, are more than 3 MiB.
func apiLimit() int {
	if linuxPackages {
		return 2 * maxAPIBytes
	}
	return maxAPIBytes
}

// readAPIBody reads at most apiLimit()+1 bytes of the reply, counted after decompression.
func readAPIBody(resp *http.Response) ([]byte, error) {
	body := io.Reader(resp.Body)
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		zr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		body = zr
	}
	return io.ReadAll(io.LimitReader(body, int64(apiLimit())+1))
}

func apiStatusOK(status int) bool { return status >= 200 && status <= 299 }

// waitAPIRetry announces and performs one backoff, unless it would outlive the request budget.
func (u *Updater) waitAPIRetry(ctx context.Context, source string, attempt int) bool {
	if attempt >= apiAttempts || ctx.Err() != nil {
		return false
	}
	delay := apiRetryDelays[attempt-1]
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
		return false
	}
	u.Log.Warnf(apiRetryMessage, source, delay.String(), attempt+1, apiAttempts)
	if u.apiWait != nil {
		return u.apiWait(ctx, delay) == nil && ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func (u *Updater) warnAPIAttempt(source string, failed *apiFailure) {
	u.Log.Warnf(apiAttemptFailedMessage, source, failed.attempts, apiAttempts, failed.status, failed.contentType, failed.bytesRead, failed.reason)
}

func (u *Updater) warnAPIReply(source string, reply *apiReply, reason string) {
	u.warnAPIAttempt(source, &apiFailure{status: reply.status, attempts: reply.attempts, bytesRead: reply.bytesRead, contentType: reply.contentType, reason: reason})
}

// apiContentTypeName keeps an arbitrary server header on one short line in a diagnostic message.
func apiContentTypeName(h http.Header) string {
	if h == nil {
		return "-"
	}
	return apiOneLine(h.Get("Content-Type"), apiContentType)
}

func apiOneLine(s string, limit int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				space = true
			}
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		return "-"
	}
	chars := []rune(b.String())
	if len(chars) > limit {
		return string(chars[:limit]) + "..."
	}
	return string(chars)
}

// apiErrorTypes names transport error types and includes only whitelisted, address-free network metadata.
// It never copies error text, addresses, URLs, tokens or a CDK.
func apiErrorTypes(err error) string {
	var types []string
	for depth := 0; err != nil && depth < 8; depth++ {
		types = append(types, apiErrorType(err))
		next, ok := err.(interface{ Unwrap() error })
		if !ok {
			break
		}
		err = next.Unwrap()
	}
	return strings.Join(types, " -> ")
}

func apiErrorType(err error) string {
	// Match only the sentinel node itself: wrapping errors keep their safe type metadata and unwrap to this label.
	switch err {
	case io.ErrUnexpectedEOF:
		return "unexpected EOF"
	case io.EOF:
		return "EOF"
	case context.DeadlineExceeded:
		return "context deadline exceeded"
	case context.Canceled:
		return "context canceled"
	}
	switch typed := err.(type) {
	case *net.OpError:
		if apiSafeNetOp(typed.Op) {
			return fmt.Sprintf("%T(op=%s)", typed, typed.Op)
		}
	case *os.SyscallError:
		if apiSafeSyscall(typed.Syscall) {
			return fmt.Sprintf("%T(syscall=%s)", typed, typed.Syscall)
		}
	case syscall.Errno:
		return fmt.Sprintf("%T(errno=%d)", err, uint64(typed))
	}
	return fmt.Sprintf("%T", err)
}

func apiSafeNetOp(op string) bool {
	switch op {
	case "dial", "read", "write":
		return true
	}
	return false
}

func apiSafeSyscall(name string) bool {
	switch name {
	case "connect", "connectex", "read", "recvfrom", "recvmsg", "write", "sendto", "sendmsg",
		"wsarecv", "wsarecvfrom", "wsarecvmsg", "wsasend", "wsasendto", "wsasendmsg":
		return true
	}
	return false
}

// jsonErrorSummary reports the type and position of a JSON decode error, never the response text in it.
func jsonErrorSummary(err error) string {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Sprintf("json.SyntaxError offset=%d", syntax.Offset)
	}
	var kind *json.UnmarshalTypeError
	if errors.As(err, &kind) {
		field := kind.Field
		if field == "" {
			field = "<root>"
		}
		return fmt.Sprintf("json.UnmarshalTypeError field=%s type=%s offset=%d", apiOneLine(field, apiContentType), kind.Type.String(), kind.Offset)
	}
	return fmt.Sprintf("%T", err)
}

func (u *Updater) client() *http.Client {
	if u.httpClient == nil {
		return download.NewHTTPClient(0)
	}
	return u.httpClient
}

// ---- GitHub

// GitHub's downloads can redirect to a CDN. Add the token only to the exact API request; the HTTP client never
// sees the Authorization header on the request that it uses as the basis for redirects.
type githubTransport struct {
	base                    http.RoundTripper
	endpoint, token, accept string
	rejected                *atomic.Bool
}

func (t githubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != t.endpoint {
		return t.base.RoundTrip(req)
	}
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+t.token)
	req.Header.Set("Accept", t.accept)
	resp, err := t.base.RoundTrip(req)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		t.rejected.Store(true)
	}
	return resp, err
}

func (u *Updater) githubClient(endpoint, token, accept string, rejected *atomic.Bool) *http.Client {
	c := u.client()
	if token == "" {
		return c
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client := *c
	client.Transport = githubTransport{base: base, endpoint: endpoint, token: token, accept: accept, rejected: rejected}
	return &client
}

func githubQuotaStatus(status int) bool {
	return status == http.StatusForbidden || status == http.StatusTooManyRequests
}

func githubStatusError(status int) *errs.Error {
	hint := ""
	if githubQuotaStatus(status) {
		hint = "，可能是查询次数超过了 GitHub 的限制，稍后再试"
	}
	return sourceError("GitHub 返回 HTTP %d%s", status, hint)
}

// githubList is the list of recent releases. Only some of them have a Linux package.
func githubList() string {
	if linuxPackages {
		return githubReleases + "?per_page=100"
	}
	return githubAPI
}

// Prefer the highest recent release with this platform's package. Only an anonymous
// rate limit can trigger the stricter single-tag fallback in publicGitHubRelease.
func (u *Updater) githubLatest(ctx context.Context) (*release, error) {
	api := u.githubAPI
	if api == "" {
		api = githubList()
	}
	token := u.settings().githubToken
	var rejected atomic.Bool
	client := u.githubClient(githubList(), token, "application/vnd.github+json", &rejected)
	reply, failed := u.apiGet(ctx, apiSourceGitHub, client, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", download.UserAgent())
		req.Header.Set("Accept-Encoding", "gzip") // the list is about five times smaller; readAPIBody unpacks it
		return req, nil
	})
	if rejected.Load() {
		if failed == nil {
			u.warnAPIReply(apiSourceGitHub, reply, "HTTP 401: saved token rejected")
		}
		return nil, errGitHubToken
	}
	if api == githubList() && token == "" && reply != nil && githubQuotaStatus(reply.status) && ctx.Err() == nil {
		// It knows releases only, so on the preview channel it cannot tell that there is nothing newer.
		if r := u.publicGitHubRelease(ctx); r != nil && (u.channel() == ChannelStable || u.Offers(r.version)) {
			return r, nil
		}
	}
	if failed != nil {
		if failed.tooLarge {
			return nil, sourceError(githubTooLargeResponse, apiLimit()>>20).WithAdvice(u.proxyAdvice())
		}
		if failed.httpError() {
			return nil, githubStatusError(failed.status)
		}
		return nil, sourceError("%s", failed.userMessage()).WithAdvice(u.proxyAdvice())
	}
	if reply.status != http.StatusOK {
		u.warnAPIReply(apiSourceGitHub, reply, cmp.Or(reply.bodyError, "unexpected HTTP status"))
		return nil, githubStatusError(reply.status)
	}
	type githubAsset struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	}
	type githubRelease struct {
		TagName    string        `json:"tag_name"`
		Body       string        `json:"body"`
		HTMLURL    string        `json:"html_url"`
		Draft      bool          `json:"draft"`
		Prerelease bool          `json:"prerelease"`
		Assets     []githubAsset `json:"assets"`
	}
	var list []githubRelease
	if err := json.Unmarshal(reply.body, &list); err != nil {
		u.warnAPIReply(apiSourceGitHub, reply, jsonErrorSummary(err))
		return nil, sourceError("GitHub 返回的内容不是 JSON")
	}
	var best *githubRelease
	var asset githubAsset
	var version Version
	for i := range list {
		item := &list[i]
		v, ok := ParseVersion(item.TagName)
		// Legacy v37.2.10-masN packages do not name their platform. A preview has to be one by its tag and on GitHub.
		if !ok || !requiresManifest(item.TagName) || item.Draft || item.Prerelease != v.Preview() || !u.onChannel(v) || best != nil && !version.Less(v) {
			continue
		}
		name := packageFileName(v)
		for _, a := range item.Assets {
			// A Linux package is identified by its digest (packageID); one without cannot be offered.
			if a.Name == name && (!linuxPackages || digestRe.MatchString(a.Digest)) {
				best, asset, version = item, a, v
				break
			}
		}
	}
	if best == nil {
		u.warnAPIReply(apiSourceGitHub, reply, "no release has a matching asset")
		err := sourceError("GitHub 最近的发布里没有本机（%s）能用的整包", platform)
		if len(list) > 0 {
			err.Cause = errNoPackage
		}
		return nil, err
	}
	if asset.URL == "" || asset.Size <= 0 {
		u.warnAPIReply(apiSourceGitHub, reply, "incomplete release asset")
		return nil, sourceError("GitHub 返回的附件信息不完整: %s", asset.Name)
	}
	mi := parseMachineLine(best.Body, u.Log)
	r := &release{source: SourceGitHub, tag: strings.TrimSpace(best.TagName), version: version,
		minAutoMAS: mi.minAutoMAS, minUpdater: mi.minUpdater, nextOnly: mi.nextOnly, pageURL: best.HTMLURL,
		assetName: asset.Name, url: asset.URL, size: asset.Size, githubAssetID: asset.ID, githubToken: token}
	if m := digestRe.FindStringSubmatch(asset.Digest); m != nil {
		r.sha256 = strings.ToLower(m[1])
	}
	return r, nil
}

var digestRe = regexp.MustCompile(`^sha256:([0-9a-fA-F]{64})$`)

// ---- MirrorChyan

// mirrorMessages are MirrorChyan's error codes (AUTO-MAS MIRROR_ERROR_INFO).
var mirrorMessages = map[int]string{
	1001: "获取版本信息的URL参数不正确", 7001: "填入的 CDK 已过期", 7002: "填入的 CDK 错误",
	7003: "填入的 CDK 今日下载次数已达上限", 7004: "填入的 CDK 类型和待下载的资源不匹配", 7005: "填入的 CDK 已被封禁",
	8001: "对应架构和系统下的资源不存在", 8002: "错误的系统参数", 8003: "错误的架构参数", 8004: "错误的更新通道参数",
	1: "未知错误类型",
}

// mirrorError is a MirrorChyan failure; Code is its business code (0 for transport problems).
type mirrorError struct {
	Code int
	Msg  string
}

func (e *mirrorError) Error() string { return e.Msg }

// mirrorLatest asks MirrorChyan for the latest version. cdk "" is the check (no URL, costs nothing); with a CDK it
// is the download request, which counts against the CDK. base, when set, asks for an incremental package from it.
func (u *Updater) mirrorLatest(ctx context.Context, cdk string, base *Version) (*release, error) {
	api := u.mirrorAPI
	if api == "" {
		api = mirrorAPI
	}
	q := url.Values{}
	q.Set("user_agent", userAgentApp)
	p := root.CurrentPlatform()
	q.Set("os", p.MirrorOS)
	q.Set("arch", p.MirrorArch)
	q.Set("channel", u.channel())
	if base != nil {
		q.Set("current_version", base.String())
	}
	if cdk != "" {
		q.Set("cdk", cdk)
	}
	endpoint := strings.TrimRight(api, "/") + "/" + mirrorRID + "/latest?" + q.Encode()
	reply, failed := u.apiGet(ctx, apiSourceMirror, u.client(), func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", download.UserAgent())
		req.Header.Set("Accept-Encoding", "identity")
		return req, nil
	})
	if failed != nil {
		if failed.tooLarge {
			return nil, &mirrorError{Msg: fmt.Sprintf(mirrorTooLargeResponse, maxAPIBytes>>20)}
		}
		if failed.httpError() {
			return nil, &mirrorError{Msg: fmt.Sprintf("Mirror 酱 HTTP 响应异常: %d", failed.status)}
		}
		return nil, &mirrorError{Msg: failed.userMessage()}
	}
	var payload struct {
		Code *json.RawMessage `json:"code"`
		Msg  string           `json:"msg"`
		Data json.RawMessage  `json:"data"`
	}
	if err := json.Unmarshal(reply.body, &payload); err != nil {
		u.warnAPIReply(apiSourceMirror, reply, jsonErrorSummary(err))
		return nil, &mirrorError{Msg: fmt.Sprintf("Mirror 酱的回答读不懂（HTTP %d）", reply.status)}
	}
	code := 0
	if payload.Code == nil {
		u.warnAPIReply(apiSourceMirror, reply, "missing business code")
		return nil, &mirrorError{Msg: "Mirror 酱响应 code 非整数"}
	}
	if err := json.Unmarshal(*payload.Code, &code); err != nil {
		u.warnAPIReply(apiSourceMirror, reply, jsonErrorSummary(err))
		return nil, &mirrorError{Msg: "Mirror 酱响应 code 非整数"}
	}
	if code != 0 {
		u.warnAPIReply(apiSourceMirror, reply, fmt.Sprintf("business code %d", code))
		msg, ok := mirrorMessages[code]
		if !ok {
			msg = fmt.Sprintf("错误码 %d", code)
		}
		return nil, &mirrorError{Code: code, Msg: msg}
	}
	if !apiStatusOK(reply.status) {
		u.warnAPIReply(apiSourceMirror, reply, "unexpected HTTP status")
		return nil, &mirrorError{Msg: fmt.Sprintf("Mirror 酱 HTTP 响应异常: %d", reply.status)}
	}
	var d struct {
		VersionName string  `json:"version_name"`
		ReleaseNote string  `json:"release_note"`
		URL         string  `json:"url"`
		Filesize    *int64  `json:"filesize"`
		UpdateType  string  `json:"update_type"`
		SHA256      *string `json:"sha256"`
	}
	if err := json.Unmarshal(payload.Data, &d); err != nil {
		u.warnAPIReply(apiSourceMirror, reply, jsonErrorSummary(err))
		return nil, &mirrorError{Msg: "Mirror 酱返回的数据不完整"}
	}
	v, ok := ParseVersion(d.VersionName)
	if !ok || !u.onChannel(v) {
		u.warnAPIReply(apiSourceMirror, reply, "invalid release version")
		return nil, &mirrorError{Msg: fmt.Sprintf("认不出 Mirror 酱上最新版本的版本号: %q", d.VersionName)}
	}
	mi := parseMachineLine(d.ReleaseNote, u.Log)
	r := &release{source: SourceMirrorChyan, tag: strings.TrimSpace(d.VersionName), version: v,
		minAutoMAS: mi.minAutoMAS, minUpdater: mi.minUpdater, nextOnly: mi.nextOnly}
	if d.URL == "" {
		return r, nil
	}
	if d.Filesize == nil || *d.Filesize <= 0 {
		u.warnAPIReply(apiSourceMirror, reply, "incomplete release asset")
		return nil, &mirrorError{Msg: "Mirror 酱给了下载地址，但没给包的大小"}
	}
	r.url, r.size = d.URL, *d.Filesize
	if d.SHA256 != nil && sha256Hex.MatchString(strings.ToLower(strings.TrimSpace(*d.SHA256))) {
		r.sha256 = strings.ToLower(strings.TrimSpace(*d.SHA256))
	}
	if d.UpdateType == "incremental" {
		if base == nil {
			u.warnAPIReply(apiSourceMirror, reply, "incremental update without base version")
			return nil, &mirrorError{Msg: "Mirror 酱给了增量包，但请求没带当前版本"}
		}
		r.incremental, r.base = true, *base
		r.assetName = fmt.Sprintf("ModAVD-%s-to-%s-%s-mirrorchyan.zip", base.Display(), v.Display(), platform)
	} else {
		r.assetName = fmt.Sprintf("ModAVD-%s-%s-mirrorchyan.zip", v.Display(), platform)
	}
	return r, nil
}

// ---- release notes

var machineLineRe = regexp.MustCompile(`^<!--\s*modavd:\s*(\{.*\})\s*-->$`)

// machineInfo is what the release note's machine line (its first line, `<!-- modavd: {...} -->`) declares about
// installing this release. A missing or malformed field is the zero value: the update behaves as it did before
// the field existed.
type machineInfo struct {
	minAutoMAS string // the AUTO-MAS version the caller must have, "" when none
	minUpdater string // the ModAVD version this updater must already run, "" when none
	nextOnly   bool   // the package carries only the Next engine
}

// parseMachineLine reads the machine line of a release note. min_updater counts only when it is a version;
// next_only only when it is a boolean.
func parseMachineLine(note string, log *logx.Logger) machineInfo {
	first, _, _ := strings.Cut(strings.ReplaceAll(note, "\r\n", "\n"), "\n")
	m := machineLineRe.FindStringSubmatch(strings.TrimSpace(first))
	if m == nil {
		return machineInfo{}
	}
	var line map[string]any
	if json.Unmarshal([]byte(m[1]), &line) != nil {
		return machineInfo{}
	}
	var info machineInfo
	info.minAutoMAS, _ = line["min_automas"].(string)
	info.minAutoMAS = strings.TrimSpace(info.minAutoMAS)
	if raw, present := line["min_updater"]; present {
		s, _ := raw.(string)
		if _, ok := parseRelease(s); ok {
			info.minUpdater = strings.TrimSpace(s)
		} else {
			log.Warnf("发布说明里的 min_updater 不是有效版本号，已忽略")
		}
	}
	info.nextOnly, _ = line["next_only"].(bool)
	return info
}

// ---- download

const downloadAttempts = 3

// download fetches r into .update\download\<asset> (resuming a GitHub .part; MirrorChyan links never resume), checks
// size and SHA-256, and returns the path. Every other file in download\ is removed first, as AUTO-MAS does: both
// programs use the same names, so neither ever keeps the other's.
func (u *Updater) download(ctx context.Context, r *release) (string, error) {
	return u.downloadChecked(ctx, r, func(p string) (bool, error) {
		if r.sha256 == "" {
			return true, nil
		}
		sum, err := hashFile(p)
		return sum == r.sha256, err
	})
}

// verify runs on the cache hit or the completed part, before publishing it.
// A mismatch discards the candidate. A verification error stops the download.
func (u *Updater) downloadChecked(ctx context.Context, r *release, verify func(string) (bool, error)) (string, error) {
	l := u.l
	if u.nativeUpdates() {
		if err := u.checkSpace(); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(l.download(), 0o755); err != nil {
		return "", err
	}
	final := l.downloadAt(r.assetName)
	part := final + ".part"
	if u.nativeUpdates() {
		for _, path := range []string{final, part} {
			if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
				return "", packageError("更新下载缓存不是普通文件")
			}
		}
	}
	entries, _ := os.ReadDir(l.download())
	for _, e := range entries {
		if p := l.downloadAt(e.Name()); p != final && p != part {
			removeTree(p)
		}
	}
	if st, err := os.Stat(final); err == nil {
		if st.Size() == r.size {
			if ok, err := verify(final); err != nil {
				return "", err
			} else if ok {
				return final, nil
			}
		}
		os.Remove(final)
	}
	// A process can stop after receiving every byte but before verification
	// and publication. Reuse a complete GitHub part only with a published digest.
	if r.source == SourceGitHub && r.sha256 != "" {
		if st, err := os.Stat(part); err == nil && st.Size() == r.size {
			if ctx.Err() != nil {
				return "", errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
			}
			ok, err := verify(part)
			if err != nil {
				return "", err
			}
			if ctx.Err() != nil {
				return "", errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
			}
			if ok {
				if err := os.Rename(part, final); err != nil {
					return "", err
				}
				return final, nil
			}
		}
	}
	mirror := r.source == SourceMirrorChyan
	label := "从 GitHub 下载 " + r.assetName
	if len(r.githubRoutes) > 0 {
		label = "正在下载更新包 " + r.assetName
	}
	if mirror {
		label = "从 Mirror 酱下载全量包 " + r.version.Display()
		if r.incremental {
			label = fmt.Sprintf("从 Mirror 酱下载增量包（%s → %s）", r.base.Display(), r.version.Display())
		}
	}
	// Allow cancellation even while waiting for the first response headers.
	u.progress("downloading", label, 0, 0, r.size)
	var lastErr error
	attempts := downloadAttempts
	if len(r.githubRoutes) > 0 {
		attempts = len(r.githubRoutes)
	}
	retriedFull := false
	for attempt := 1; attempt <= attempts; attempt++ {
		if ctx.Err() != nil {
			return "", errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		current := *r
		if len(r.githubRoutes) > 0 {
			current.githubRoutes = r.githubRoutes[attempt-1:]
		}
		var resumed bool
		resumed, lastErr = u.fetch(ctx, &current, part, label)
		if lastErr == nil {
			if mismatch, err := checkDownloadedPart(part, r, verify); err != nil {
				if !mismatch || len(r.githubRoutes) == 0 {
					return "", err
				}
				if attempt == attempts {
					// A broken prefix from a previous source can spoil even
					// a correct final response. The bad part is now gone.
					if !resumed || retriedFull {
						return "", err
					}
					retriedFull = true
					attempt--
				}
				continue
			}
			break
		}
		if errors.Is(lastErr, errGitHubToken) {
			return "", lastErr
		}
		if u.nativeUpdates() && errs.CodeOf(lastErr) == errs.PrecheckFailed {
			return "", lastErr
		}
		if ctx.Err() != nil {
			return "", errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		var transfer *download.Error
		if !errors.As(lastErr, &transfer) || transfer.Kind == download.LocalWrite {
			return "", lastErr
		}
		if len(r.githubRoutes) > 0 {
			continue
		}
		u.Log.Warnf("%s 第 %d 次下载未完成：%s", label, attempt, download.PublicReason(lastErr))
		u.Log.Infof("%s", errs.LogText(lastErr))
		if attempt < downloadAttempts {
			select {
			case <-time.After(time.Duration(attempt) * time.Second):
			case <-ctx.Done():
				return "", errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
			}
		}
	}
	if lastErr != nil {
		if mirror {
			os.Remove(part)
			return "", errs.Newf(errs.UpdateUnavailable, "从 Mirror 酱下载 %d 次仍未完成，再次更新时将重新下载：%s", downloadAttempts, download.PublicReason(lastErr)).WithOutput(errs.LogText(lastErr))
		}
		if len(r.githubRoutes) > 0 {
			return "", sourceError("GitHub 和下载镜像都未能提供更新包：%s", download.PublicReason(lastErr)).WithAdvice(u.proxyAdvice())
		}
		return "", errs.Newf(errs.UpdateUnavailable, "未能从 GitHub 下载更新包：%s", download.PublicReason(lastErr)).WithOutput(errs.LogText(lastErr)).WithAdvice(u.proxyAdvice())
	}
	if r.sha256 == "" {
		u.Log.Warnf("%s 没有给出 SHA-256，只能靠 zip 校验和清单核对", r.assetName)
	}
	if err := os.Rename(part, final); err != nil {
		return "", err
	}
	return final, nil
}

// Only a verified digest mismatch can be fixed by switching sources.
// Local errors, including a replaced archive, must stop immediately.
func checkDownloadedPart(part string, r *release, verify func(string) (bool, error)) (mismatch bool, err error) {
	st, err := os.Stat(part)
	if err != nil {
		return false, err
	}
	if got := st.Size(); got != r.size {
		return false, sourceError("更新包大小不符：已下载 %s，应为 %s", download.DisplaySize(got), download.DisplaySize(r.size)).WithOutput(fmt.Sprintf("%s: %d / %d bytes", r.assetName, got, r.size))
	}
	if ok, err := verify(part); err != nil {
		return false, err
	} else if !ok {
		os.Remove(part)
		// Another attempt must start with an empty slot. Check the path itself
		// in case removal failed or another file appeared in the meantime.
		if _, err := os.Lstat(part); !os.IsNotExist(err) {
			return false, packageError("更新包校验失败，无法确认损坏的文件已删除。请检查更新文件夹后重试")
		}
		from := "发布记录"
		if r.source == SourceMirrorChyan {
			from = "Mirror 酱给"
		}
		return true, packageError("下载的 %s 和%s的 SHA-256 对不上，已删除，没有安装。请重试", r.assetName, from)
	}
	return false, nil
}

func (u *Updater) assetClient(r *release, rejected *atomic.Bool) (download.Client, string) {
	d := download.Client{HTTP: u.client(), StallTimeout: u.stallTimeout, OmitNetworkDetails: u.manualProxy()}
	if mirror := r.mirrorURL(); mirror != "" {
		d.HTTP = mirrorClient(d.HTTP)
		d.OmitNetworkDetails = true
		return d, mirror
	}
	if r.source != SourceGitHub || r.githubAssetID <= 0 || r.githubToken == "" {
		return d, r.url
	}
	endpoint := fmt.Sprintf("%s/assets/%d", githubReleases, r.githubAssetID)
	d.HTTP = u.githubClient(endpoint, r.githubToken, "application/octet-stream", rejected)
	return d, endpoint
}

// fetch preserves MirrorChyan's fresh-download policy; GitHub can resume a verified range.
func (u *Updater) fetch(ctx context.Context, r *release, part, label string) (resumed bool, err error) {
	last := time.Time{}
	fresh := r.source == SourceMirrorChyan
	// A complete GitHub part with a matching published digest was already handled
	// by downloadChecked. Any remaining full part must be downloaded again.
	if st, err := os.Stat(part); err == nil && st.Size() >= r.size {
		fresh = true
	}
	var rejected atomic.Bool
	d, rawURL := u.assetClient(r, &rejected)
	var beforeWrite func() error
	if u.nativeUpdates() {
		beforeWrite = func() error {
			if st, err := os.Lstat(part); err == nil && !st.Mode().IsRegular() {
				return packageError("更新下载缓存不是普通文件")
			}
			return u.checkSpace()
		}
	}
	err = d.File(ctx, download.FileOptions{URL: rawURL, Path: part, Label: label, Size: r.size,
		Fresh:       fresh,
		BeforeWrite: beforeWrite,
		Start:       func(offset int64, _ bool) { resumed = offset > 0 },
		Progress: func(done int64) {
			if time.Since(last) >= 500*time.Millisecond || done == r.size {
				last = time.Now()
				u.progress("downloading", label, float64(done)*100/float64(r.size), done, r.size)
			}
		},
	})
	if rejected.Load() {
		return false, errGitHubToken
	}
	return resumed, err
}

// hashBytes is SHA-256 in lower hex.
func hashBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
