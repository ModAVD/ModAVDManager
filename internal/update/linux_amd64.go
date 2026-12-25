//go:build linux && amd64

package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/hostproxy"
)

const linuxReleases = "https://github.com/ModAVD/ModAVD/releases/"

// CheckLinuxDesktop checks recent releases without invoking the ZIP updater or
// changing update state on disk. The GUI decides if this root allows downloads.
func (u *Updater) CheckLinuxDesktop(ctx context.Context) (*Status, error) {
	st := u.Status()
	st.Source, st.CDKSet, st.GitHubTokenSet = SourceGitHub, false, false
	st.Updatable, st.NotUpdatableReason, st.PreparedVersion = false, "", ""
	u.step("checking", "查最新版本")
	r, err := u.linuxDesktopRelease(ctx)
	if err != nil {
		st.CheckError = errs.As(err).Message
		return st, err
	}
	st.Checked = true
	if r == nil {
		st.Message = "暂无 Linux x64 整包发布"
		return st, nil
	}
	st.linuxAsset = r
	st.LatestVersion, st.LatestSource, st.LatestSize, st.ReleaseURL = r.tag, r.source, r.size, r.pageURL
	cur, known := ParseVersion(st.CurrentVersion)
	st.UpdateAvailable = !known || cur.Less(r.version)
	switch {
	case !known:
		st.Message = fmt.Sprintf("Linux x64 最新整包为 %s，当前整包版本未知", r.version.Display())
	case st.UpdateAvailable:
		st.Message = "有新版本 " + r.version.Display()
	default:
		st.Message = "已经是最新版本（" + cur.Display() + "）"
	}
	return st, nil
}

func (u *Updater) linuxDesktopRelease(ctx context.Context) (*release, error) {
	client := *u.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// The generic asset downloader forces identity encoding to support resuming.
	// Let net/http decompress this metadata page and bound its decoded size.
	if base, ok := client.Transport.(*http.Transport); ok {
		transport := base.Clone()
		transport.DisableCompression = false
		client.Transport = transport
	}
	client.Timeout = 45 * time.Second
	// /latest can be Windows-only. Compare versions numerically because
	// maintenance releases can be published out of order.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubReleases+"?per_page=30", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", download.UserAgent())
	networkError := func(err error) error {
		if ctx.Err() != nil {
			return errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		return sourceError("连不上 GitHub（%s）", download.NetError(err, "")).WithAdvice(hostproxy.Advice())
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, networkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, sourceError("GitHub 返回 HTTP %d%s", resp.StatusCode, "，可能是查询次数超过了 GitHub 的限制，稍后再试")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, sourceError("GitHub 返回 HTTP %d%s", resp.StatusCode, "")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBytes+1))
	if err != nil {
		return nil, networkError(err)
	}
	if len(b) > maxAPIBytes {
		return nil, sourceError("GitHub 返回的内容太大")
	}
	var releases []struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if json.Unmarshal(b, &releases) != nil || releases == nil {
		return nil, sourceError("GitHub 返回的内容不是 JSON")
	}
	var best *release
	for _, item := range releases {
		v, ok := ParseVersion(item.Tag)
		if item.Draft || item.Prerelease || !ok || item.Tag != v.String() || (best != nil && v.Less(best.version)) {
			continue
		}
		name := "ModAVD-" + v.Display() + "-linux-x64.tar.gz"
		for _, a := range item.Assets {
			if a.Name != name {
				continue
			}
			if best != nil && v == best.version {
				return nil, sourceError("GitHub 返回的附件信息不完整: %s", name)
			}
			best = &release{source: SourceGitHub, tag: item.Tag, version: v, assetName: name,
				url: a.URL, size: a.Size, pageURL: linuxReleases + "tag/" + item.Tag}
			if m := digestRe.FindStringSubmatch(a.Digest); m != nil {
				best.sha256 = strings.ToLower(m[1])
			}
		}
	}
	if best != nil && (best.url != linuxReleases+"download/"+best.tag+"/"+best.assetName ||
		best.size <= 0 || best.size >= 2<<30 || best.sha256 == "") {
		return nil, sourceError("GitHub 返回的附件信息不完整: %s", best.assetName)
	}
	return best, nil
}

// DownloadLinuxDesktop writes only to the caller's new, open temporary file.
// The caller closes it, discards failed attempts and publishes only on success.
func (u *Updater) DownloadLinuxDesktop(ctx context.Context, checked *Status, destination *os.File) (string, error) {
	if checked == nil || !checked.Checked || !checked.Updatable || !checked.UpdateAvailable ||
		checked.linuxAsset == nil || checked.Root != u.Root.Dir || checked.CurrentVersion != u.Status().CurrentVersion {
		return "", errs.New(errs.NotReady, "请先检查 Linux 整包更新")
	}
	r := checked.linuxAsset
	cur, known := ParseVersion(checked.CurrentVersion)
	if !known || !cur.Less(r.version) || checked.LatestVersion != r.tag {
		return "", errs.New(errs.NotReady, "请先检查 Linux 整包更新")
	}
	st, err := destination.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != 0 {
		return "", packageError("更新下载目标必须是空的普通文件")
	}
	if _, err := destination.Seek(0, io.SeekStart); err != nil {
		return "", err
	}

	client := *u.client()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= download.MaxRedirects || req.URL.Scheme != "https" || req.URL.User != nil ||
			(req.URL.Host != "release-assets.githubusercontent.com" && req.URL.Host != "objects.githubusercontent.com") {
			return http.ErrUseLastResponse
		}
		return nil
	}
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, r.url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", download.UserAgent())
	req.Header.Set("Accept-Encoding", "identity")
	label := "从 GitHub 下载 " + r.assetName
	u.progress("downloading", label, 0, 0, r.size)
	stall := u.stallTimeout
	if stall <= 0 {
		stall = download.DefaultStallTimeout
	}
	timer := time.AfterFunc(stall, cancel)
	networkError := func(err error) error {
		if ctx.Err() != nil {
			return errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		if requestCtx.Err() != nil {
			return errs.New(errs.Timeout, "下载超时，请重试")
		}
		return sourceError("下载 %s 失败: %v", r.assetName, download.NetError(err, ""))
	}
	resp, err := client.Do(req)
	timer.Stop()
	if err != nil {
		return "", networkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", sourceError("GitHub 返回 HTTP %d%s", resp.StatusCode, "")
	}
	if ce := resp.Header.Get("Content-Encoding"); ce != "" && !strings.EqualFold(ce, "identity") {
		return "", sourceError("服务器返回了压缩过的内容（Content-Encoding: %v），没法校验和续传", ce)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != r.size {
		return "", packageError("下载的 %s 大小不对（%d / %d 字节）", r.assetName, resp.ContentLength, r.size)
	}

	// Keep the exact descriptor supplied by the caller. The ZIP downloader
	// opens a pathname and handles resumable files, which is not suitable here.
	hash := sha256.New()
	out := io.MultiWriter(destination, hash)
	buf := make([]byte, 128<<10)
	var done int64
	last := time.Now()
	for {
		timer.Reset(stall)
		n, readErr := resp.Body.Read(buf)
		timer.Stop()
		if requestCtx.Err() != nil {
			return "", networkError(requestCtx.Err())
		}
		if done+int64(n) > r.size {
			return "", packageError("下载的 %s 大小不对（%d / %d 字节）", r.assetName, done+int64(n), r.size)
		}
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return "", err
			}
			done += int64(n)
			if time.Since(last) >= 500*time.Millisecond || done == r.size {
				last = time.Now()
				u.progress("downloading", label, float64(done)*100/float64(r.size), done, r.size)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", networkError(readErr)
		}
	}
	if done != r.size {
		return "", packageError("下载的 %s 大小不对（%d / %d 字节）", r.assetName, done, r.size)
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	if sum != r.sha256 {
		return "", packageError("下载的 %s 和发布记录的 SHA-256 对不上", r.assetName)
	}
	if err := destination.Sync(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", errs.Wrap(errs.Canceled, err, "已取消")
	}
	return sum, nil
}
