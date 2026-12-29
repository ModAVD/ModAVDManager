package update

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
)

// stageVersion stages a Next-only package of any version that carries engine 0.<engine>.0.
func stageVersion(t *testing.T, u *Updater, engine int, version string) error {
	t.Helper()
	v, ok := ParseVersion(version)
	if !ok {
		t.Fatal(version)
	}
	files := e33Files(t, engine, false, true)
	files["README.md"] = "package " + version
	payload := merged(files)
	payload[manifestName] = e33Manifest(t, engine, files, false, true, func(m map[string]any) { m["version"] = version })
	data := zipOf(t, engine, payload, true)
	name := "cached-" + version + ".zip"
	if err := os.MkdirAll(filepath.Dir(u.l.downloadAt(name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.l.downloadAt(name), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return u.stage(t.Context(), &release{source: SourceMirrorChyan, tag: v.String(), version: v, assetName: name,
		url: "https://unused.invalid/" + name, size: int64(len(data)), sha256: hashBytes(data)}, &Status{})
}

// A preview with the engine built for its release installs, its next preview and then the release follow, and nothing
// goes back.
func TestInstallPreviewThenRelease(t *testing.T) {
	u := e33Updater(t)
	nextInstance(t, u.Root, 6)
	if err := SaveChannel(u.Root, ChannelBeta); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"0.37.0-beta.1", "0.37.0-beta.2", "0.37.0"} {
		if err := stageVersion(t, u, 37, version); err != nil {
			t.Fatalf("stage %s: %v", version, err)
		}
		st, err := u.InstallHandoff(t.Context())
		if err != nil || !st.Updated || st.CurrentVersion != "v"+version || st.CurrentBuild != "0.37.0" || st.Phase != phaseIdle {
			t.Fatalf("install %s: %+v, %v", version, st, err)
		}
		if got := u.Root.VersionText(); got != version {
			t.Fatalf("installed %s reads %s", version, got)
		}
		if local, ok := LocalVersion(u.Root); !ok || !patchBaseOK(u.Root, local) {
			t.Fatalf("%s cannot be the base of an incremental package", version)
		}
	}
	for _, old := range []string{"0.37.0-beta.3", "0.37.0", "0.36.9"} {
		if v, _ := ParseVersion(old); u.Offers(v) {
			t.Errorf("0.37.0 is offered %s", old)
		}
	}
	if err := stageVersion(t, u, 38, "0.37.9-beta.1"); errs.CodeOf(err) != errs.UpdateRejected {
		t.Errorf("an engine of a later release: %v", err)
	}
}

// A preview that was prepared before the root went back to releases is neither offered nor installed.
func TestPreparedPreviewAfterLeavingChannel(t *testing.T) {
	u := e33Updater(t)
	nextInstance(t, u.Root, 6)
	if err := SaveChannel(u.Root, ChannelBeta); err != nil {
		t.Fatal(err)
	}
	if err := stageVersion(t, u, 37, "0.37.0-beta.1"); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.PreparedVersion != "v0.37.0-beta.1" || st.Channel != ChannelBeta {
		t.Fatalf("prepared: %+v", st)
	}
	if err := SaveChannel(u.Root, ChannelStable); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.PreparedVersion != "" || st.Channel != ChannelStable {
		t.Fatalf("on releases again: %+v", st)
	}
	u.httpClient = releasesOnly(t, "0.36.0")
	st, err := u.InstallHandoff(t.Context())
	if err != nil || st.Updated || st.CurrentVersion != "v0.36.0" || phaseOf(u.l.readState()) != phaseIdle {
		t.Fatalf("install: %+v, %v", st, err)
	}
}

// A root with a preview that follows releases again waits for a newer one and says so.
func TestCheckWithPreviewOnStable(t *testing.T) {
	u := e33Updater(t)
	nextInstance(t, u.Root, 6)
	u.Opt.Channel = ChannelBeta
	if err := stageVersion(t, u, 37, "0.37.0-beta.1"); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(t.Context()); err != nil || !st.Updated {
		t.Fatalf("install: %+v, %v", st, err)
	}
	u.Opt.Channel = ""
	for latest, available := range map[string]bool{"0.36.5": false, "0.37.0": true} {
		u.httpClient = releasesOnly(t, latest)
		st, err := u.Check(t.Context())
		if err != nil || st.UpdateAvailable != available || st.LatestVersion != "v"+latest ||
			!available && !strings.Contains(st.Message, "装着预览版 0.37.0-beta.1") {
			t.Fatalf("latest %s: %+v, %v", latest, st, err)
		}
	}
}

// releasesOnly answers for GitHub with one release; MirrorChyan has none.
func releasesOnly(t *testing.T, version string) *http.Client {
	t.Helper()
	list, err := json.Marshal([]any{listedRelease("v"+version, nil, fmt.Sprintf("ModAVD-%s-%s.zip", version, platform))})
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "mirrorchyan.com" {
			return retryTextResponse(req, 200, `{"code":8001,"msg":"resource not found"}`, "application/json"), nil
		}
		return retryTextResponse(req, 200, string(list), "application/json"), nil
	})}
}
