package update

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// releaseVersion is the release major.minor.patch.
func releaseVersion(major, minor, patch int) Version {
	return Version{Major: major, Minor: minor, Patch: patch}
}

// setSupported makes this computer one where the package can, or cannot, be updated.
func setSupported(t *testing.T, can bool) {
	t.Helper()
	previous := supported
	supported = func() bool { return can }
	t.Cleanup(func() { supported = previous })
}

// The channel is one of the update settings: refused with them, and nothing is written.
func TestSaveChannelUnsupported(t *testing.T) {
	setSupported(t, false)
	r := &root.Root{Dir: t.TempDir()}
	for _, channel := range []string{ChannelBeta, ChannelStable} {
		if err := SaveChannel(r, channel); errs.CodeOf(err) != errs.Unsupported || isFile(r.MetadataPath()) {
			t.Errorf("%s: %v", channel, err)
		}
	}
}

func TestSavedChannel(t *testing.T) {
	setSupported(t, true)
	r := &root.Root{Dir: t.TempDir()}
	if got := SavedChannel(r); got != ChannelStable {
		t.Fatalf("no metadata: %q", got)
	}
	if err := SaveChannel(r, ChannelStable); err != nil || isFile(r.MetadataPath()) {
		t.Fatalf("the default was written: %v", err)
	}
	if err := SaveChannel(r, "nightly"); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("unknown channel: %v", err)
	}
	// keys this version does not know stay
	if err := os.WriteFile(r.MetadataPath(), []byte(`{"later":{"a":1},"instances":{"0":{"engine":"next"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, channel := range []string{ChannelBeta, ChannelStable} {
		if err := SaveChannel(r, channel); err != nil || SavedChannel(r) != channel {
			t.Fatalf("save %s: %v, read %s", channel, err, SavedChannel(r))
		}
		b, err := os.ReadFile(r.MetadataPath())
		if err != nil || !strings.Contains(string(b), `"later"`) || !strings.Contains(string(b), `"engine": "next"`) ||
			strings.Contains(string(b), channelKey) != (channel == ChannelBeta) {
			t.Fatalf("after %s: %s, %v", channel, b, err)
		}
	}
	for _, text := range []string{`{"updateChannel":"nightly"}`, `{"updateChannel":1}`, `not JSON`} {
		if err := os.WriteFile(r.MetadataPath(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := SavedChannel(r); got != ChannelStable {
			t.Errorf("%s: %q", text, got)
		}
	}
	if err := SaveChannel(r, ChannelBeta); err == nil {
		t.Error("metadata that cannot be read was replaced")
	}
}

// This run's channel counts before the root's; a calling program that names none gets releases.
func TestChannelInEffect(t *testing.T) {
	setSupported(t, true)
	r := &root.Root{Dir: t.TempDir()}
	if err := SaveChannel(r, ChannelBeta); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		opt  Options
		want string
	}{
		{Options{}, ChannelBeta},
		{Options{Channel: ChannelStable}, ChannelStable},
		{Options{AutoMASVersion: "5.9.0"}, ChannelStable},
		{Options{AutoMASVersion: "5.9.0", Channel: ChannelBeta}, ChannelBeta},
	} {
		if got := New(r, nil, tc.opt).channel(); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.opt, got, tc.want)
		}
	}
}

// Previews are offered on the preview channel only, and only when both the tag and GitHub call the release one.
func TestGitHubLatestByChannel(t *testing.T) {
	isolateRetrySettings(t)
	item := func(version string, prerelease bool) any {
		return listedRelease("v"+version, map[string]any{"prerelease": prerelease}, "ModAVD-"+version+"-"+platform+".zip")
	}
	for _, tc := range []struct {
		name         string
		releases     []any
		stable, beta string
	}{
		{"preview of the next release", []any{item("0.62.0-beta.2", true), item("0.62.0-beta.10", true), item("0.61.1", false)}, "v0.61.1", "v0.62.0-beta.10"},
		{"the release follows its previews", []any{item("0.62.0", false), item("0.62.0-beta.10", true)}, "v0.62.0", "v0.62.0"},
		{"a patch release while a preview is out", []any{item("0.61.2", false), item("0.62.0-beta.1", true)}, "v0.61.2", "v0.62.0-beta.1"},
		{"only the tag or only GitHub says preview", []any{item("0.64.0-beta.1", false), item("0.63.0", true), item("0.61.1", false)}, "v0.61.1", "v0.61.1"},
		{"another suffix", []any{item("0.64.0-rc.1", true), item("0.61.1", false)}, "v0.61.1", "v0.61.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for channel, want := range map[string]string{"": tc.stable, ChannelStable: tc.stable, ChannelBeta: tc.beta} {
				u := (&platformSources{releases: tc.releases}).updater(t)
				u.Opt.Channel = channel
				if r, err := u.githubLatest(t.Context()); err != nil || r.tag != want {
					t.Errorf("channel %q: %+v, %v, want %s", channel, r, err, want)
				}
			}
		})
	}
}

func TestMirrorAsksForTheChannel(t *testing.T) {
	isolateRetrySettings(t)
	for channel, want := range map[string]string{"": ChannelStable, ChannelStable: ChannelStable, ChannelBeta: ChannelBeta} {
		u := New(&root.Root{Dir: t.TempDir()}, nil, Options{Channel: channel})
		u.httpClient = &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
			if got := req.URL.Query().Get("channel"); got != want {
				t.Errorf("channel %q asked for %q", channel, got)
			}
			return retryTextResponse(req, 200, `{"code":0,"data":{"version_name":"v0.62.0-beta.1"}}`, "application/json"), nil
		})}
		// a preview that the stable channel should not have is not taken either
		if r, err := u.mirrorLatest(t.Context(), "", nil); (err == nil) != (want == ChannelBeta) || err == nil && r.version.Display() != "0.62.0-beta.1" {
			t.Errorf("channel %q: %+v, %v", channel, r, err)
		}
	}
}

// A preview has the updater of its release, and min_updater itself is always a release.
func TestMinUpdaterOfPreview(t *testing.T) {
	preview, _ := ParseVersion("0.62.0-beta.1")
	for min, blocked := range map[string]bool{"0.61.0": false, "0.62.0": false, "0.62.1": true, "0.63.0-beta.1": false} {
		if _, got := minUpdaterBlocked(preview, true, min); got != blocked {
			t.Errorf("min_updater %s: blocked %v", min, got)
		}
	}
	if mi := parseMachineLine(`<!-- modavd: {"min_updater":"0.62.0-beta.1"} -->`, New(&root.Root{}, nil, Options{}).Log); mi.minUpdater != "" {
		t.Errorf("a preview as min_updater: %q", mi.minUpdater)
	}
}
