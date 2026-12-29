// Copyright 2026 qyac

package update

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"modavd/internal/download"
)

// An anonymous API request can be rate limited even when the public release
// pages work. Use only the project's own tagged records. If either is missing
// or incomplete, keep the original API error. Never ask a download mirror for
// a version, prerequisite or digest.
func (u *Updater) publicGitHubRelease(ctx context.Context) *release {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	client := *u.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request := func(method, endpoint string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", download.UserAgent())
		req.Header.Set("Accept-Encoding", "identity")
		return client.Do(req)
	}
	const releases = "https://github.com/ModAVD/ModAVD/releases/"
	resp, err := request(http.MethodHead, releases+"latest")
	if err != nil {
		return nil
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusMovedPermanently {
		return nil
	}
	location, err := resp.Location()
	if err != nil {
		return nil
	}
	tag, ok := strings.CutPrefix(location.String(), releases+"tag/")
	version, valid := ParseVersion(tag)
	if !ok || !valid || tag != version.String() {
		return nil
	}
	base := "https://raw.githubusercontent.com/ModAVD/ModAVD/" + tag + "/release/" + version.Display()
	read := func(suffix string) []byte {
		resp, err := request(http.MethodGet, base+suffix)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil
		}
		body, err := readAPIBody(resp)
		if err != nil || len(body) > maxAPIBytes {
			return nil
		}
		return body
	}
	var assets map[string]struct {
		Size     int64  `json:"bytes"`
		SHA256   string `json:"sha256"`
		Platform string `json:"platform"`
		Full     *bool  `json:"full"`
	}
	if json.Unmarshal(read(".assets.json"), &assets) != nil {
		return nil
	}
	name := "ModAVD-" + version.Display() + "-" + platform + ".zip"
	asset := assets[name]
	if asset.Size <= 0 || asset.Platform != platform || asset.Full == nil || *asset.Full || !sha256Hex.MatchString(asset.SHA256) {
		return nil
	}
	first, _, _ := strings.Cut(string(read(".md")), "\n")
	match := machineLineRe.FindStringSubmatch(strings.TrimSpace(first))
	var note struct {
		Version    string  `json:"version"`
		MinAutoMAS *string `json:"min_automas"`
		MinUpdater string  `json:"min_updater"`
		NextOnly   *bool   `json:"next_only"`
	}
	if match == nil || json.Unmarshal([]byte(match[1]), &note) != nil || note.Version != tag || note.MinAutoMAS == nil || note.NextOnly == nil {
		return nil
	}
	minimum, ok := ParseVersion(note.MinUpdater)
	autoMAS, _, _ := strings.Cut(strings.TrimSpace(*note.MinAutoMAS), "-")
	if _, valid := ParseVersion(autoMAS); !ok || !valid {
		return nil
	}
	// The tag can predate an edit to the release notes. A fallback must
	// not lower a prerequisite already seen for this exact release.
	if saved, valid := ParseVersion(u.savedMinUpdater(version)); valid && minimum.Less(saved) {
		note.MinUpdater = saved.Display()
	}
	return &release{
		source: SourceGitHub, tag: tag, version: version, pageURL: location.String(),
		assetName: name, size: asset.Size, sha256: asset.SHA256, url: releases + "download/" + tag + "/" + name,
		minAutoMAS: strings.TrimSpace(*note.MinAutoMAS), minUpdater: strings.TrimSpace(note.MinUpdater), nextOnly: *note.NextOnly,
	}
}
