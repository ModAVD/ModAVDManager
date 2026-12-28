package update

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/hostproxy"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	retryEndpointCanary = "CANARY_ENDPOINT_PRIVATE"
	retryCDKCanary      = "CANARY_CDK_VALUE"
	retryBodyCanary     = "CANARY_RESPONSE_BODY"
)

type retryLogEntry struct {
	level logx.Level
	msg   string
}

type retryLogCapture struct {
	mu      sync.Mutex // a check asks both sources at once
	entries []retryLogEntry
	waits   []time.Duration
}

func (c *retryLogCapture) sink(level logx.Level, msg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, retryLogEntry{level: level, msg: msg})
}

func (c *retryLogCapture) wait(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.waits = append(c.waits, delay)
	return nil
}

func (c *retryLogCapture) text() string {
	var b strings.Builder
	for _, entry := range c.entries {
		b.WriteString(entry.msg)
		b.WriteByte('\n')
	}
	return b.String()
}

func (c *retryLogCapture) count(level logx.Level) int {
	n := 0
	for _, entry := range c.entries {
		if entry.level == level {
			n++
		}
	}
	return n
}

type retryTestSource struct {
	name  string
	query func(*Updater, context.Context, string) (*release, error)
}

func retryTestSources() []retryTestSource {
	return []retryTestSource{
		{name: apiSourceGitHub, query: func(u *Updater, ctx context.Context, _ string) (*release, error) {
			return u.githubLatest(ctx)
		}},
		{name: apiSourceMirror, query: func(u *Updater, ctx context.Context, cdk string) (*release, error) {
			return u.mirrorLatest(ctx, cdk, nil)
		}},
	}
}

func isolateRetrySettings(t *testing.T) {
	t.Helper()
	previous := settingsPath
	path := filepath.Join(t.TempDir(), "update-settings.json")
	settingsPath = func() string { return path }
	t.Cleanup(func() { settingsPath = previous })
}

func newRetryUpdater(t *testing.T, transport http.RoundTripper) (*Updater, *retryLogCapture) {
	t.Helper()
	isolateRetrySettings(t)
	capture := &retryLogCapture{}
	u := &Updater{
		Root:       &root.Root{Dir: t.TempDir()},
		httpClient: &http.Client{Transport: transport},
		Log:        logx.New(capture.sink),
		githubAPI:  "https://api.github.invalid/" + retryEndpointCanary,
		mirrorAPI:  "https://mirror.invalid/" + retryEndpointCanary,
		apiWait:    capture.wait,
	}
	return u, capture
}

func retryGitHubOKBody() string {
	return fmt.Sprintf("[{\"tag_name\":\"v0.37.0\",\"assets\":[{\"id\":1,\"name\":\"ModAVD-0.37.0-%s.zip\",\"browser_download_url\":\"https://example.invalid/a.zip\",\"size\":1}]}]", platform)
}

const retryMirrorOKBody = "{\"code\":0,\"data\":{\"version_name\":\"v0.37.0\",\"release_note\":\"\"}}"

func retrySuccessBody(source string) string {
	if source == apiSourceGitHub {
		return retryGitHubOKBody()
	}
	return retryMirrorOKBody
}

func retryResponse(req *http.Request, status int, body io.ReadCloser, contentType string) *http.Response {
	header := make(http.Header)
	if contentType != "" {
		header["Content-Type"] = []string{contentType}
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     header,
		Body:       body,
		Request:    req,
	}
}

func retryTextResponse(req *http.Request, status int, body, contentType string) *http.Response {
	return retryResponse(req, status, io.NopCloser(strings.NewReader(body)), contentType)
}

type retryInterruptedBody struct {
	remaining []byte
	err       error
	closes    *int
}

func (b *retryInterruptedBody) Read(p []byte) (int, error) {
	if len(b.remaining) > 0 {
		n := copy(p, b.remaining)
		b.remaining = b.remaining[n:]
		return n, nil
	}
	return 0, b.err
}

func (b *retryInterruptedBody) Close() error {
	if b.closes != nil {
		*b.closes = *b.closes + 1
	}
	return nil
}

func retryErrorMessage(err error) string {
	if wrapped := errs.As(err); wrapped != nil {
		return wrapped.Message
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func requireRetryWaits(t *testing.T, got []time.Duration, want ...time.Duration) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("backoff waits = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff waits = %v, want %v", got, want)
		}
	}
}

func requireRetryLogs(t *testing.T, capture *retryLogCapture, info, warn int, secrets ...string) string {
	t.Helper()
	if got := capture.count(logx.Info); got != info {
		t.Errorf("Info logs = %d, want %d\n%s", got, info, capture.text())
	}
	if got := capture.count(logx.Warn); got != warn {
		t.Errorf("Warn logs = %d, want %d\n%s", got, warn, capture.text())
	}
	for _, entry := range capture.entries {
		if strings.ContainsAny(entry.msg, "\r\n") {
			t.Errorf("log entry has a line break: %q", entry.msg)
		}
		for _, secret := range secrets {
			if strings.Contains(entry.msg, secret) {
				t.Errorf("log entry contains %q: %q", secret, entry.msg)
			}
		}
	}
	return capture.text()
}

func requireRetryFixedError(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("query succeeded, want a connection error")
	}
	if got := retryErrorMessage(err); got != apiConnectionMessage {
		t.Fatalf("error message = %q, want %q", got, apiConnectionMessage)
	}
	for _, secret := range secrets {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error contains %q: %v", secret, err)
		}
	}
}

func TestAPIRetriesInterruptedConnectionsThenSucceeds(t *testing.T) {
	secrets := []string{retryCDKCanary, retryEndpointCanary, "proxy.invalid", "alice"}
	for _, source := range retryTestSources() {
		t.Run(source.name, func(t *testing.T) {
			attempts := 0
			var deadlines []time.Time
			u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
				attempts++
				if source.name == apiSourceMirror && req.URL.Query().Get("cdk") != retryCDKCanary {
					t.Errorf("Mirror attempt lost the CDK")
				}
				if deadline, ok := req.Context().Deadline(); ok {
					deadlines = append(deadlines, deadline)
				} else {
					t.Errorf("attempt %d has no deadline", attempts)
				}
				if attempts < apiAttempts {
					return nil, fmt.Errorf("dial via https://alice:pw@proxy.invalid:7890/%s?cdk=%s", retryEndpointCanary, retryCDKCanary)
				}
				return retryTextResponse(req, http.StatusOK, retrySuccessBody(source.name), "application/json"), nil
			}))
			r, err := source.query(u, context.Background(), retryCDKCanary)
			if err != nil || r == nil || r.tag != "v0.37.0" {
				t.Fatalf("release = %v, err = %v", r, err)
			}
			if attempts != apiAttempts {
				t.Fatalf("attempts = %d, want %d", attempts, apiAttempts)
			}
			requireRetryWaits(t, capture.waits, time.Second, 2*time.Second)
			if len(deadlines) != apiAttempts {
				t.Fatalf("deadlines = %d, want %d", len(deadlines), apiAttempts)
			}
			for i, deadline := range deadlines {
				if !deadline.Equal(deadlines[0]) {
					t.Errorf("attempt %d deadline %v differs from first %v", i+1, deadline, deadlines[0])
				}
			}
			if remaining := time.Until(deadlines[0]); remaining > apiTimeout || remaining <= apiTimeout/2 {
				t.Errorf("attempt deadline is %v away, want a shared %v budget", remaining, apiTimeout)
			}
			text := requireRetryLogs(t, capture, 1, 4, secrets...)
			wants := []string{
				fmt.Sprintf(apiQueryMessage, source.name, hostproxy.CurrentMode().Label()),
				fmt.Sprintf(apiAttemptFailedMessage, source.name, 1, apiAttempts, 0, "-", 0, "transport: *url.Error -> *errors.errorString"),
				fmt.Sprintf(apiAttemptFailedMessage, source.name, 2, apiAttempts, 0, "-", 0, "transport: *url.Error -> *errors.errorString"),
				fmt.Sprintf(apiRetryMessage, source.name, "1s", 2, apiAttempts),
				fmt.Sprintf(apiRetryMessage, source.name, "2s", 3, apiAttempts),
			}
			for _, want := range wants {
				if !strings.Contains(text, want) {
					t.Errorf("logs lack %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestAPIRetriesInterruptedBodiesThenSucceeds(t *testing.T) {
	partial := "{\"message\":\"" + retryBodyCanary + "\","
	dirtyContentType := "application/json; charset=utf-8\r\nX-Injected: yes\t"
	sanitizedContentType := "application/json; charset=utf-8 X-Injected: yes"
	for _, source := range retryTestSources() {
		t.Run(source.name, func(t *testing.T) {
			attempts, closes := 0, 0
			u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
				attempts++
				if attempts < apiAttempts {
					body := &retryInterruptedBody{
						remaining: []byte(partial),
						err:       errors.New("read interrupted " + retryEndpointCanary),
						closes:    &closes,
					}
					return retryResponse(req, http.StatusOK, body, dirtyContentType), nil
				}
				return retryTextResponse(req, http.StatusOK, retrySuccessBody(source.name), "application/json"), nil
			}))
			r, err := source.query(u, context.Background(), retryCDKCanary)
			if err != nil || r == nil || r.tag != "v0.37.0" {
				t.Fatalf("release = %v, err = %v", r, err)
			}
			if attempts != apiAttempts {
				t.Fatalf("attempts = %d, want %d", attempts, apiAttempts)
			}
			if closes != apiAttempts-1 {
				t.Errorf("interrupted bodies closed %d times, want %d", closes, apiAttempts-1)
			}
			requireRetryWaits(t, capture.waits, time.Second, 2*time.Second)
			text := requireRetryLogs(t, capture, 1, 4, retryBodyCanary, retryEndpointCanary, "read interrupted")
			for _, want := range []string{
				"Content-Type：" + sanitizedContentType,
				fmt.Sprintf("已读 %d 字节", len(partial)),
				"body: *errors.errorString",
				fmt.Sprintf(apiRetryMessage, source.name, "1s", 2, apiAttempts),
				fmt.Sprintf(apiRetryMessage, source.name, "2s", 3, apiAttempts),
			} {
				if !strings.Contains(text, want) {
					t.Errorf("logs lack %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestAPIReturnsFixedMessageAfterPersistentInterruptions(t *testing.T) {
	secrets := []string{retryCDKCanary, retryEndpointCanary, "proxy.invalid", "alice"}
	for _, source := range retryTestSources() {
		t.Run(source.name, func(t *testing.T) {
			attempts := 0
			u, capture := newRetryUpdater(t, sourceTransport(func(*http.Request) (*http.Response, error) {
				attempts++
				return nil, fmt.Errorf("dial via https://alice:pw@proxy.invalid:7890/%s?cdk=%s: connection reset", retryEndpointCanary, retryCDKCanary)
			}))
			r, err := source.query(u, context.Background(), retryCDKCanary)
			if r != nil {
				t.Errorf("release = %v, want nil", r)
			}
			requireRetryFixedError(t, err, secrets...)
			if source.name == apiSourceGitHub && errs.CodeOf(err) != errs.UpdateUnavailable {
				t.Errorf("GitHub error code = %q, want %q", errs.CodeOf(err), errs.UpdateUnavailable)
			}
			if attempts != apiAttempts {
				t.Fatalf("attempts = %d, want %d", attempts, apiAttempts)
			}
			requireRetryWaits(t, capture.waits, time.Second, 2*time.Second)
			text := requireRetryLogs(t, capture, 1, 5, secrets...)
			for _, want := range []string{
				fmt.Sprintf(apiAttemptFailedMessage, source.name, apiAttempts, apiAttempts, 0, "-", 0, "transport: *url.Error -> *errors.errorString"),
				fmt.Sprintf(apiRetryMessage, source.name, "1s", 2, apiAttempts),
				fmt.Sprintf(apiRetryMessage, source.name, "2s", 3, apiAttempts),
			} {
				if !strings.Contains(text, want) {
					t.Errorf("logs lack %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestAPIDoesNotRetryHTTPErrorStatuses(t *testing.T) {
	for _, source := range retryTestSources() {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s/%d", source.name, status), func(t *testing.T) {
				body := retryGitHubOKBody()
				if source.name == apiSourceMirror {
					body = strings.Replace(retryMirrorOKBody, "\"release_note\":\"\"", "\"release_note\":\""+retryBodyCanary+"\"", 1)
				} else {
					body = strings.Replace(body, "\"tag_name\"", "\"body\":\""+retryBodyCanary+"\",\"tag_name\"", 1)
				}
				attempts := 0
				u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
					attempts++
					return retryTextResponse(req, status, body, "application/json"), nil
				}))
				_, err := source.query(u, context.Background(), retryCDKCanary)
				if err == nil {
					t.Fatal("query succeeded, want an HTTP status error")
				}
				got := retryErrorMessage(err)
				if source.name == apiSourceGitHub {
					want := fmt.Sprintf("GitHub 返回 HTTP %d", status)
					if !strings.HasPrefix(got, want) || errs.CodeOf(err) != errs.UpdateUnavailable {
						t.Errorf("error = %q (code %q), want prefix %q", got, errs.CodeOf(err), want)
					}
				} else if want := fmt.Sprintf("Mirror 酱 HTTP 响应异常: %d", status); got != want {
					t.Errorf("error = %q, want %q", got, want)
				}
				for _, secret := range []string{retryBodyCanary, retryEndpointCanary} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("error contains %q: %v", secret, err)
					}
				}
				if attempts != 1 {
					t.Errorf("attempts = %d, want 1", attempts)
				}
				requireRetryWaits(t, capture.waits)
				text := requireRetryLogs(t, capture, 1, 1, retryBodyCanary, retryEndpointCanary, retryCDKCanary)
				for _, want := range []string{
					fmt.Sprintf("HTTP 状态码 %d", status),
					"Content-Type：application/json",
					"unexpected HTTP status",
				} {
					if !strings.Contains(text, want) {
						t.Errorf("logs lack %q:\n%s", want, text)
					}
				}
				if strings.Contains(text, "后重试") {
					t.Errorf("HTTP status error was retried:\n%s", text)
				}
			})
		}
	}
}

func TestAPIDoesNotRetryInterruptedHTTPErrorBodies(t *testing.T) {
	partial := "{\"message\":\"" + retryBodyCanary + "\","
	for _, source := range retryTestSources() {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s/%d", source.name, status), func(t *testing.T) {
				attempts, closes := 0, 0
				u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
					attempts++
					body := &retryInterruptedBody{
						remaining: []byte(partial),
						err:       errors.New("read interrupted " + retryEndpointCanary),
						closes:    &closes,
					}
					return retryResponse(req, status, body, "application/json"), nil
				}))
				_, err := source.query(u, context.Background(), retryCDKCanary)
				got := retryErrorMessage(err)
				if source.name == apiSourceGitHub {
					if want := fmt.Sprintf("GitHub 返回 HTTP %d", status); !strings.HasPrefix(got, want) {
						t.Errorf("error = %q, want prefix %q", got, want)
					}
				} else if want := fmt.Sprintf("Mirror 酱 HTTP 响应异常: %d", status); got != want {
					t.Errorf("error = %q, want %q", got, want)
				}
				for _, secret := range []string{retryBodyCanary, retryEndpointCanary, "read interrupted"} {
					if strings.Contains(got, secret) {
						t.Errorf("error contains %q: %q", secret, got)
					}
				}
				if source.name == apiSourceGitHub && errs.CodeOf(err) != errs.UpdateUnavailable {
					t.Errorf("GitHub error code = %q, want %q", errs.CodeOf(err), errs.UpdateUnavailable)
				}
				if attempts != 1 {
					t.Errorf("attempts = %d, want 1", attempts)
				}
				if closes != 1 {
					t.Errorf("interrupted body closed %d times, want 1", closes)
				}
				requireRetryWaits(t, capture.waits)
				text := requireRetryLogs(t, capture, 1, 1, retryBodyCanary, retryEndpointCanary, "read interrupted")
				for _, want := range []string{
					fmt.Sprintf("HTTP 状态码 %d", status),
					"Content-Type：application/json",
					fmt.Sprintf("已读 %d 字节", len(partial)),
					"body: *errors.errorString",
				} {
					if !strings.Contains(text, want) {
						t.Errorf("logs lack %q:\n%s", want, text)
					}
				}
				if strings.Contains(text, "后重试") {
					t.Errorf("HTTP status error was retried:\n%s", text)
				}
			})
		}
	}
}

func TestAPIRejectsOversizeResponsesWithoutRetry(t *testing.T) {
	oversized := retryBodyCanary + strings.Repeat("x", maxAPIBytes+1-len(retryBodyCanary))
	for _, source := range retryTestSources() {
		t.Run(source.name, func(t *testing.T) {
			attempts := 0
			u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
				attempts++
				return retryResponse(req, http.StatusOK, io.NopCloser(strings.NewReader(oversized)), "application/json"), nil
			}))
			_, err := source.query(u, context.Background(), retryCDKCanary)
			if err == nil {
				t.Fatal("oversize query succeeded")
			}
			format := githubTooLargeResponse
			if source.name == apiSourceMirror {
				format = mirrorTooLargeResponse
			}
			want := fmt.Sprintf(format, maxAPIBytes>>20)
			if got := retryErrorMessage(err); got != want {
				t.Errorf("error = %q, want %q", got, want)
			}
			if got := retryErrorMessage(err); strings.Contains(got, "JSON") || strings.Contains(got, "读不懂") {
				t.Errorf("oversize response misreported as invalid JSON: %q", got)
			}
			if strings.Contains(err.Error(), retryBodyCanary) {
				t.Errorf("error leaks response body: %v", err)
			}
			if attempts != 1 {
				t.Errorf("attempts = %d, want 1", attempts)
			}
			requireRetryWaits(t, capture.waits)
			text := requireRetryLogs(t, capture, 1, 1, retryBodyCanary, "read interrupted")
			for _, want := range []string{
				fmt.Sprintf("HTTP 状态码 %d", http.StatusOK),
				fmt.Sprintf("已读 %d 字节", maxAPIBytes+1),
				fmt.Sprintf("response exceeds %d bytes", maxAPIBytes),
			} {
				if !strings.Contains(text, want) {
					t.Errorf("logs lack %q:\n%s", want, text)
				}
			}
			if strings.Contains(text, "后重试") {
				t.Errorf("oversize response was retried:\n%s", text)
			}
		})
	}
}

func TestAPIAcceptsResponsesAtSizeLimit(t *testing.T) {
	for _, source := range retryTestSources() {
		t.Run(source.name, func(t *testing.T) {
			body := retrySuccessBody(source.name)
			if len(body) > maxAPIBytes {
				t.Fatalf("test JSON is %d bytes, exceeds limit %d", len(body), maxAPIBytes)
			}
			body += strings.Repeat(" ", maxAPIBytes-len(body))
			attempts := 0
			u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
				attempts++
				return retryTextResponse(req, http.StatusOK, body, "application/json"), nil
			}))
			r, err := source.query(u, context.Background(), retryCDKCanary)
			if err != nil || r == nil || r.tag != "v0.37.0" {
				t.Fatalf("release = %v, err = %v", r, err)
			}
			if attempts != 1 {
				t.Errorf("attempts = %d, want 1", attempts)
			}
			requireRetryWaits(t, capture.waits)
			requireRetryLogs(t, capture, 1, 0, retryBodyCanary)
		})
	}
}

func TestAPIJSONFailuresUseSafeDiagnostics(t *testing.T) {
	cases := []struct {
		name, body, wantMessage, wantReasonPrefix string
		mirror                                    bool
	}{
		{
			name:             "GitHub syntax error",
			body:             "[{\"tag_name\":" + retryBodyCanary + "}]",
			wantMessage:      "GitHub 返回的内容不是 JSON",
			wantReasonPrefix: "json.SyntaxError offset=",
		},
		{
			name:             "GitHub field type error",
			body:             "[{\"tag_name\":[\"" + retryBodyCanary + "\"],\"assets\":[]}]",
			wantMessage:      "GitHub 返回的内容不是 JSON",
			wantReasonPrefix: "json.UnmarshalTypeError field=tag_name type=string offset=",
		},
		{
			name:             "Mirror syntax error",
			body:             "{\"code\":0,\"data\":" + retryBodyCanary + "}",
			wantMessage:      "Mirror 酱的回答读不懂（HTTP 200）",
			wantReasonPrefix: "json.SyntaxError offset=",
			mirror:           true,
		},
		{
			name:             "Mirror code type error",
			body:             "{\"code\":\"" + retryBodyCanary + "\",\"data\":null}",
			wantMessage:      "Mirror 酱响应 code 非整数",
			wantReasonPrefix: "json.UnmarshalTypeError field=<root> type=int offset=",
			mirror:           true,
		},
		{
			name:             "Mirror data type error",
			body:             "{\"code\":0,\"data\":{\"version_name\":[\"" + retryBodyCanary + "\"]}}",
			wantMessage:      "Mirror 酱返回的数据不完整",
			wantReasonPrefix: "json.UnmarshalTypeError field=version_name type=string offset=",
			mirror:           true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
				attempts++
				return retryTextResponse(req, http.StatusOK, tc.body, "application/json"), nil
			}))
			var (
				err error
			)
			if tc.mirror {
				_, err = u.mirrorLatest(context.Background(), retryCDKCanary, nil)
			} else {
				_, err = u.githubLatest(context.Background())
			}
			if err == nil {
				t.Fatal("malformed JSON succeeded")
			}
			if got := retryErrorMessage(err); got != tc.wantMessage {
				t.Errorf("error = %q, want %q", got, tc.wantMessage)
			}
			if err != nil && strings.Contains(err.Error(), retryBodyCanary) {
				t.Errorf("error leaks response body: %v", err)
			}
			if attempts != 1 {
				t.Errorf("attempts = %d, want 1", attempts)
			}
			requireRetryWaits(t, capture.waits)
			text := requireRetryLogs(t, capture, 1, 1, retryBodyCanary, retryCDKCanary, "invalid character", "cannot unmarshal")
			if !strings.Contains(text, tc.wantReasonPrefix) {
				t.Errorf("logs lack safe JSON reason %q:\n%s", tc.wantReasonPrefix, text)
			}
		})
	}
}

func TestAPIContentTypeDiagnosticsStayOnOneLine(t *testing.T) {
	long := strings.Repeat("界", apiContentType+5)
	headerCases := []struct {
		name   string
		header http.Header
		want   string
	}{
		{name: "no header", header: nil, want: "-"},
		{name: "empty header", header: http.Header{}, want: "-"},
		{name: "blank value", header: http.Header{"Content-Type": []string{" \t\r\n"}}, want: "-"},
		{name: "ordinary value", header: http.Header{"Content-Type": []string{"application/json; charset=utf-8"}}, want: "application/json; charset=utf-8"},
		{
			name:   "line breaks and control characters",
			header: http.Header{"Content-Type": []string{" text/plain;\tcharset=utf-8\r\nX-Injected: yes\x00\u202e spoof "}},
			want:   "text/plain; charset=utf-8 X-Injected: yes spoof",
		},
		{name: "long value", header: http.Header{"Content-Type": []string{long}}, want: strings.Repeat("界", apiContentType) + "..."},
	}
	for _, tc := range headerCases {
		t.Run(tc.name, func(t *testing.T) {
			got := apiContentTypeName(tc.header)
			if got != tc.want {
				t.Fatalf("Content-Type diagnostic = %q, want %q", got, tc.want)
			}
			if strings.ContainsAny(got, "\r\n\t\x00") {
				t.Errorf("Content-Type diagnostic is not a clean single line: %q", got)
			}
		})
	}
	lineCases := []struct {
		name, input, want string
		limit             int
	}{
		{name: "empty", input: "", want: "-", limit: apiContentType},
		{name: "spaces collapse", input: " one\r\ntwo\tthree ", want: "one two three", limit: apiContentType},
		{name: "control characters removed", input: "a\tb\x00c\x1fd", want: "a bcd", limit: apiContentType},
		{name: "format characters removed", input: "a\u200bb\u202ec", want: "abc", limit: apiContentType},
		{name: "unicode spaces collapse", input: "a\u00a0\u2003b\u2028c", want: "a b c", limit: apiContentType},
		{name: "rune limit", input: "界界界", want: "界界...", limit: 2},
		{name: "exact limit", input: "abcde", want: "abcde", limit: 5},
	}
	for _, tc := range lineCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := apiOneLine(tc.input, tc.limit); got != tc.want {
				t.Errorf("apiOneLine(%q, %d) = %q, want %q", tc.input, tc.limit, got, tc.want)
			}
		})
	}
}

func TestAPIRetriesRespectCancellationAndBudget(t *testing.T) {
	sources := retryTestSources()
	t.Run("cancelled during request", func(t *testing.T) {
		for _, source := range sources {
			t.Run(source.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				attempts := 0
				u, capture := newRetryUpdater(t, sourceTransport(func(*http.Request) (*http.Response, error) {
					attempts++
					cancel()
					return nil, errors.New("dial " + retryEndpointCanary)
				}))
				_, err := source.query(u, ctx, retryCDKCanary)
				requireRetryFixedError(t, err, retryEndpointCanary, retryCDKCanary)
				if attempts != 1 {
					t.Errorf("attempts = %d, want 1", attempts)
				}
				requireRetryWaits(t, capture.waits)
				text := requireRetryLogs(t, capture, 1, 1, retryEndpointCanary, retryCDKCanary)
				if strings.Contains(text, "后重试") {
					t.Errorf("cancelled query was retried:\n%s", text)
				}
			})
		}
	})
	t.Run("cancelled during backoff", func(t *testing.T) {
		for _, source := range sources {
			t.Run(source.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				attempts := 0
				u, capture := newRetryUpdater(t, sourceTransport(func(*http.Request) (*http.Response, error) {
					attempts++
					return nil, errors.New("dial " + retryEndpointCanary)
				}))
				u.apiWait = func(waitCtx context.Context, delay time.Duration) error {
					capture.waits = append(capture.waits, delay)
					cancel()
					return waitCtx.Err()
				}
				_, err := source.query(u, ctx, retryCDKCanary)
				requireRetryFixedError(t, err, retryEndpointCanary, retryCDKCanary)
				if attempts != 1 {
					t.Errorf("attempts = %d, want 1", attempts)
				}
				requireRetryWaits(t, capture.waits, time.Second)
				text := requireRetryLogs(t, capture, 1, 2, retryEndpointCanary, retryCDKCanary)
				if want := fmt.Sprintf(apiRetryMessage, source.name, "1s", 2, apiAttempts); !strings.Contains(text, want) {
					t.Errorf("logs lack %q:\n%s", want, text)
				}
			})
		}
	})
	t.Run("budget stops second backoff", func(t *testing.T) {
		for _, source := range sources {
			t.Run(source.name, func(t *testing.T) {
				attempts := 0
				u, capture := newRetryUpdater(t, sourceTransport(func(*http.Request) (*http.Response, error) {
					attempts++
					return nil, errors.New("dial " + retryEndpointCanary)
				}))
				u.apiWait = func(waitCtx context.Context, delay time.Duration) error {
					capture.waits = append(capture.waits, delay)
					timer := time.NewTimer(delay)
					defer timer.Stop()
					select {
					case <-waitCtx.Done():
						return waitCtx.Err()
					case <-timer.C:
						return nil
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				start := time.Now()
				_, err := source.query(u, ctx, retryCDKCanary)
				elapsed := time.Since(start)
				requireRetryFixedError(t, err, retryEndpointCanary, retryCDKCanary)
				if attempts != 2 {
					t.Errorf("attempts = %d, want 2 (one retry inside the 3s budget)", attempts)
				}
				requireRetryWaits(t, capture.waits, time.Second)
				if elapsed < 900*time.Millisecond || elapsed >= 2500*time.Millisecond {
					t.Errorf("query took %v; second backoff should have been skipped instead of waiting for the deadline", elapsed)
				}
				text := requireRetryLogs(t, capture, 1, 3, retryEndpointCanary, retryCDKCanary)
				if strings.Contains(text, fmt.Sprintf(apiRetryMessage, source.name, "2s", 3, apiAttempts)) {
					t.Errorf("logs announce a retry outside the remaining budget:\n%s", text)
				}
			})
		}
	})
}

// The message names the kind of network failure, and never the host, address or error text.
func TestAPINamesNetworkFailureKind(t *testing.T) {
	const host = "private-host.invalid"
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"DNS", &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}}, apiDNSMessage},
		{"certificate", &tls.CertificateVerificationError{Err: x509.HostnameError{Certificate: &x509.Certificate{}, Host: host}}, apiCertificateMessage},
		{"timeout", &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, apiTimeoutMessage},
		{"budget", fmt.Errorf("get %s: %w", host, context.DeadlineExceeded), apiTimeoutMessage},
		{"refused", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("refused by " + host)}, apiConnectionMessage},
	} {
		for _, source := range retryTestSources() {
			t.Run(c.name+"/"+source.name, func(t *testing.T) {
				u, capture := newRetryUpdater(t, sourceTransport(func(*http.Request) (*http.Response, error) { return nil, c.err }))
				_, err := source.query(u, context.Background(), retryCDKCanary)
				if got := retryErrorMessage(err); got != c.want {
					t.Errorf("error = %q, want %q", got, c.want)
				}
				requireRetryLogs(t, capture, 1, 5, host, retryCDKCanary, retryEndpointCanary)
			})
		}
	}
}

// Canceling the MirrorChyan query must not go on to GitHub for an update. A check asks both at once: neither may retry.
func TestCancelDuringMirrorDoesNotFallBackToGitHub(t *testing.T) {
	for _, c := range []struct {
		name  string
		most  int32
		query func(*Updater, context.Context, *Status) (*release, error)
	}{
		{"check", 2, func(u *Updater, ctx context.Context, st *Status) (*release, error) {
			r, _, err := u.latest(ctx, st)
			return r, err
		}},
		{"update", 1, (*Updater).pick},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var attempts atomic.Int32
			u, capture := newRetryUpdater(t, sourceTransport(func(*http.Request) (*http.Response, error) {
				attempts.Add(1)
				cancel()
				return nil, errors.New("canceled")
			}))
			u.Root = &root.Root{Dir: t.TempDir()}
			cdk := retryCDKCanary
			u.Opt.Source, u.Opt.CDK = SourceMirrorChyan, &cdk
			st := &Status{Source: SourceMirrorChyan}
			_, err := c.query(u, ctx, st)
			if errs.CodeOf(err) != errs.Canceled {
				t.Errorf("error = %v, want canceled", err)
			}
			if n := attempts.Load(); n < 1 || n > c.most || len(st.Notices) != 0 || c.most == 1 && strings.Contains(capture.text(), "查询 "+apiSourceGitHub) {
				t.Errorf("attempts = %d, notices = %v, logs:\n%s", n, st.Notices, capture.text())
			}
		})
	}
}

func TestAPIErrorTypesKeepsOnlySafeSyscallMetadata(t *testing.T) {
	const (
		proxyPassword = "CANARY_PROXY_PASSWORD"
		proxyToken    = "CANARY_PROXY_TOKEN"
		unsafeOp      = "CANARY_UNTRUSTED_OP"
		unsafeSyscall = "CANARY_UNTRUSTED_SYSCALL"
	)
	endpoint := "http://alice:" + proxyPassword + "@proxy.invalid:7890/private?token=" + proxyToken
	networkError := func(op, syscallName string, errno syscall.Errno) *net.OpError {
		return &net.OpError{
			Op:     op,
			Net:    "tcp",
			Source: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 41001, Zone: "CANARY_SOURCE_ZONE"},
			Addr:   &net.TCPAddr{IP: net.IPv4(192, 0, 2, 20), Port: 7890, Zone: "CANARY_ADDRESS_ZONE"},
			Err:    &os.SyscallError{Syscall: syscallName, Err: errno},
		}
	}
	nestedDial := networkError("dial", "connectex", syscall.Errno(10061))
	nestedDial.Err = &net.OpError{
		Op:     "dial",
		Net:    "tcp",
		Source: nestedDial.Source,
		Addr:   nestedDial.Addr,
		Err:    nestedDial.Err,
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "dial refused with nested error",
			err:  &url.Error{Op: "Get", URL: endpoint, Err: nestedDial},
			want: "*url.Error -> *net.OpError(op=dial) -> *net.OpError(op=dial) -> *os.SyscallError(syscall=connectex) -> syscall.Errno(errno=10061)",
		},
		{
			name: "read reset",
			err:  &url.Error{Op: "Get", URL: endpoint, Err: networkError("read", "wsarecv", syscall.Errno(10054))},
			want: "*url.Error -> *net.OpError(op=read) -> *os.SyscallError(syscall=wsarecv) -> syscall.Errno(errno=10054)",
		},
		{
			name: "write abort",
			err:  &url.Error{Op: "Post", URL: endpoint, Err: networkError("write", "wsasend", syscall.Errno(10053))},
			want: "*url.Error -> *net.OpError(op=write) -> *os.SyscallError(syscall=wsasend) -> syscall.Errno(errno=10053)",
		},
		{
			name: "unix connect",
			err:  &url.Error{Op: "Get", URL: endpoint, Err: networkError("dial", "connect", syscall.Errno(111))},
			want: "*url.Error -> *net.OpError(op=dial) -> *os.SyscallError(syscall=connect) -> syscall.Errno(errno=111)",
		},
		{
			name: "unlisted op and syscall",
			err:  &url.Error{Op: "Get", URL: endpoint, Err: networkError(unsafeOp, unsafeSyscall, syscall.Errno(10061))},
			want: "*url.Error -> *net.OpError -> *os.SyscallError -> syscall.Errno(errno=10061)",
		},
		{
			name: "bare errno",
			err:  syscall.Errno(110),
			want: "syscall.Errno(errno=110)",
		},
	}
	forbidden := []string{"alice", proxyPassword, proxyToken, "proxy.invalid", "7890", "192.0.2.10", "192.0.2.20", "41001", "CANARY_SOURCE_ZONE", "CANARY_ADDRESS_ZONE", unsafeOp, unsafeSyscall}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := apiErrorTypes(tc.err)
			if got != tc.want {
				t.Errorf("apiErrorTypes() = %q, want %q", got, tc.want)
			}
			for _, secret := range forbidden {
				if strings.Contains(got, secret) {
					t.Errorf("apiErrorTypes() leaked %q: %q", secret, got)
				}
			}
		})
	}
}

func TestAPILogsSafeSyscallMetadataWithoutNetworkDetails(t *testing.T) {
	const (
		proxyPassword = "CANARY_PROXY_PASSWORD"
		freeText      = "CANARY_UNTRUSTED_PROXY_TEXT"
		unsafeNetwork = "CANARY_UNTRUSTED_NETWORK"
	)
	transportErr := &net.OpError{
		Op:     "dial",
		Net:    unsafeNetwork,
		Source: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 41001, Zone: "CANARY_SOURCE_ZONE"},
		Addr:   &net.TCPAddr{IP: net.IPv4(192, 0, 2, 20), Port: 7890, Zone: "CANARY_ADDRESS_ZONE"},
		Err: &net.OpError{
			Op:  "dial",
			Net: unsafeNetwork,
			Err: &os.SyscallError{Syscall: "connectex", Err: syscall.Errno(10061)},
		},
	}
	secrets := []string{"alice", proxyPassword, "proxy.invalid", "7890", freeText, unsafeNetwork, retryEndpointCanary, retryCDKCanary, "192.0.2.10", "192.0.2.20", "41001"}
	wrapped := fmt.Errorf("dial via http://alice:%s@proxy.invalid:7890/%s: %w", proxyPassword, freeText, transportErr)
	for _, source := range retryTestSources() {
		t.Run(source.name, func(t *testing.T) {
			attempts := 0
			u, capture := newRetryUpdater(t, sourceTransport(func(*http.Request) (*http.Response, error) {
				attempts++
				return nil, wrapped
			}))
			r, err := source.query(u, context.Background(), retryCDKCanary)
			if r != nil {
				t.Errorf("release = %v, want nil", r)
			}
			requireRetryFixedError(t, err, secrets...)
			if source.name == apiSourceGitHub && errs.CodeOf(err) != errs.UpdateUnavailable {
				t.Errorf("GitHub error code = %q, want %q", errs.CodeOf(err), errs.UpdateUnavailable)
			}
			if attempts != apiAttempts {
				t.Fatalf("attempts = %d, want %d", attempts, apiAttempts)
			}
			requireRetryWaits(t, capture.waits, time.Second, 2*time.Second)
			text := requireRetryLogs(t, capture, 1, 5, secrets...)
			reason := "transport: *url.Error -> *fmt.wrapError -> *net.OpError(op=dial) -> *net.OpError(op=dial) -> *os.SyscallError(syscall=connectex) -> syscall.Errno(errno=10061)"
			for _, want := range []string{
				fmt.Sprintf(apiAttemptFailedMessage, source.name, apiAttempts, apiAttempts, 0, "-", 0, reason),
				fmt.Sprintf(apiRetryMessage, source.name, "1s", 2, apiAttempts),
				fmt.Sprintf(apiRetryMessage, source.name, "2s", 3, apiAttempts),
			} {
				if !strings.Contains(text, want) {
					t.Errorf("logs lack %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestAPIErrorTypesLabelsStandardSentinelsSafely(t *testing.T) {
	const sensitive = "CANARY_SENTINEL_WRAPPER_TEXT"
	wrapped := func(sentinel error) error {
		return fmt.Errorf("read http://alice:pw@proxy.invalid:7890/%s: %w", sensitive, sentinel)
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"unexpected EOF", io.ErrUnexpectedEOF, "unexpected EOF"},
		{"EOF", io.EOF, "EOF"},
		{"deadline exceeded", context.DeadlineExceeded, "context deadline exceeded"},
		{"canceled", context.Canceled, "context canceled"},
		{"wrapped unexpected EOF", wrapped(io.ErrUnexpectedEOF), "*fmt.wrapError -> unexpected EOF"},
		{"wrapped EOF", wrapped(io.EOF), "*fmt.wrapError -> EOF"},
		{"wrapped deadline exceeded", wrapped(context.DeadlineExceeded), "*fmt.wrapError -> context deadline exceeded"},
		{"wrapped canceled", wrapped(context.Canceled), "*fmt.wrapError -> context canceled"},
		{"ordinary error text is hidden", errors.New("read interrupted " + sensitive), "*errors.errorString"},
		{
			"metadata before wrapped unexpected EOF",
			&net.OpError{Op: "read", Net: "tcp", Err: wrapped(io.ErrUnexpectedEOF)},
			"*net.OpError(op=read) -> *fmt.wrapError -> unexpected EOF",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := apiErrorTypes(tc.err)
			if got != tc.want {
				t.Errorf("apiErrorTypes() = %q, want %q", got, tc.want)
			}
			for _, secret := range []string{sensitive, "http://", "alice", "proxy.invalid", "7890"} {
				if strings.Contains(got, secret) {
					t.Errorf("apiErrorTypes() leaked %q: %q", secret, got)
				}
			}
		})
	}
}

func TestAPILogsUnexpectedEOFWithoutLeakingInterruptedResponse(t *testing.T) {
	partial := "{\"message\":\"" + retryBodyCanary + "\","
	secrets := []string{retryBodyCanary, retryEndpointCanary, retryCDKCanary, "proxy.invalid", "alice", "read interrupted"}
	for _, source := range retryTestSources() {
		t.Run(source.name, func(t *testing.T) {
			attempts, closes := 0, 0
			u, capture := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
				attempts++
				if attempts < apiAttempts {
					readErr := io.ErrUnexpectedEOF
					if attempts == 2 {
						// A wrapper may carry a URL, proxy or response text; only its type and the fixed sentinel label may appear.
						readErr = fmt.Errorf("read interrupted http://alice:pw@proxy.invalid:7890/%s: %w", retryEndpointCanary, io.ErrUnexpectedEOF)
					}
					body := &retryInterruptedBody{remaining: []byte(partial), err: readErr, closes: &closes}
					return retryResponse(req, http.StatusOK, body, "application/json"), nil
				}
				return retryTextResponse(req, http.StatusOK, retrySuccessBody(source.name), "application/json"), nil
			}))
			r, err := source.query(u, context.Background(), retryCDKCanary)
			if err != nil || r == nil || r.tag != "v0.37.0" {
				t.Fatalf("release = %v, err = %v", r, err)
			}
			if attempts != apiAttempts {
				t.Fatalf("attempts = %d, want %d", attempts, apiAttempts)
			}
			if closes != apiAttempts-1 {
				t.Errorf("interrupted bodies closed %d times, want %d", closes, apiAttempts-1)
			}
			requireRetryWaits(t, capture.waits, time.Second, 2*time.Second)
			text := requireRetryLogs(t, capture, 1, 4, secrets...)
			for _, want := range []string{
				fmt.Sprintf(apiAttemptFailedMessage, source.name, 1, apiAttempts, http.StatusOK, "application/json", len(partial), "body: unexpected EOF"),
				fmt.Sprintf(apiAttemptFailedMessage, source.name, 2, apiAttempts, http.StatusOK, "application/json", len(partial), "body: *fmt.wrapError -> unexpected EOF"),
				fmt.Sprintf(apiRetryMessage, source.name, "1s", 2, apiAttempts),
				fmt.Sprintf(apiRetryMessage, source.name, "2s", 3, apiAttempts),
			} {
				if !strings.Contains(text, want) {
					t.Errorf("logs lack %q:\n%s", want, text)
				}
			}
			if strings.Contains(text, "body: *errors.errorString") {
				t.Errorf("interrupted body lost its unexpected EOF label:\n%s", text)
			}
		})
	}
}
