//go:build windows

package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/root"
)

// nextInstance marks instance i as one of the Next engine in mas-avd.json, as a root that
// can take a Next-only package has.
func nextInstance(t *testing.T, r *root.Root, i int) {
	t.Helper()
	b, err := os.ReadFile(r.MetadataPath())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	instances, _ := m["instances"].(map[string]any)
	if instances == nil {
		instances = map[string]any{}
		m["instances"] = instances
	}
	key := strconv.Itoa(i)
	entry, _ := instances[key].(map[string]any)
	if entry == nil {
		entry = map[string]any{}
		instances[key] = entry
	}
	entry["engine"] = "next"
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.MetadataPath(), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(avd.Dir(r, i), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.IniPath(r, i), []byte("path.rel=avd/"+root.AvdName(i)+".avd\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.ConfigPath(r, i), []byte("image.sysdir.1=system-images/android-37.0/google_apis_playstore/x86_64\n"), 0644); err != nil {
		t.Fatal(err)
	}
}

func e33Files(t *testing.T, n int, legacy, standalone bool) map[string]string {
	t.Helper()
	files := pkgFiles(n, nil)
	if !legacy {
		for name := range files {
			if root.WindowsClassicEmulatorFile(name) {
				delete(files, name)
			}
		}
	}
	dir := emulatorPrefix
	if standalone {
		dir += root.StandaloneWindowDir + "/"
	}
	for _, name := range (root.WindowLayout{Standalone: standalone}).RequiredFiles() {
		files[dir+name] = "fixture window " + name
	}
	if standalone {
		next := emulatorPrefix + root.NextEngineDir + "/"
		files[next+root.NextEngineLauncher] = "fixture next launcher"
		files[next+root.NextEngineQemuRel] = "fixture next qemu"
		files[next+root.NextEngineCheck] = "fixture accel probe"
		files[emulatorPrefix+"qemu-img.exe"] = "fixture disk tool"
		files[emulatorPrefix+"resources/modavd/modavd-prefetch"] = "fixture prefetch helper"
		marker, err := json.Marshal(root.EngineMarker{Version: fmt.Sprintf("0.%d.0", n), BaseCommit: strings.Repeat("a", 40), SHA256: map[string]string{
			root.NextEngineLauncher: hashBytes([]byte(files[next+root.NextEngineLauncher])),
			root.NextEngineQemuRel:  hashBytes([]byte(files[next+root.NextEngineQemuRel])),
		}})
		if err != nil {
			t.Fatal(err)
		}
		files[next+root.EngineMarkerFile] = string(marker)
	}
	return files
}

func e33Manifest(t *testing.T, n int, files map[string]string, legacy, standalone bool, edit func(map[string]any)) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(manifestFor(n, files), &m); err != nil {
		t.Fatal(err)
	}
	if !legacy {
		delete(m, "build") // do not invent a classic build for a Next-only package
	}
	rel := root.WindowProgramName
	if standalone {
		rel = root.StandaloneWindowExe
		m["engine_next"] = map[string]any{"version": fmt.Sprintf("0.%d.0", n), "base_commit": strings.Repeat("a", 40)}
	}
	body := []byte(files[emulatorPrefix+rel])
	m["window"] = map[string]any{"file": rel, "size": len(body), "sha256": hashBytes(body)}
	if edit != nil {
		edit(m)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func e33Updater(t *testing.T) *Updater {
	t.Helper()
	u := New(writeRoot(t, 36, nil), nil, Options{Source: SourceMirrorChyan})
	u.localOperation = true                                       // no saved credentials
	u.scan = func(bool) ([]processUse, error) { return nil, nil } // no real PID scan
	u.httpClient = &http.Client{Transport: sourceTransport(func(*http.Request) (*http.Response, error) {
		t.Error("the synthetic cached archive must not use a network source")
		return nil, errors.New("HTTP disabled for test")
	})}
	return u
}

func e33Stage(t *testing.T, u *Updater, n int, payload map[string]string, incremental bool, tag string) error {
	t.Helper()
	data := zipOf(t, n, payload, true)
	name := fmt.Sprintf("cached-%d.zip", n)
	archive := u.l.downloadAt(name)
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return u.stage(context.Background(), &release{
		source: SourceMirrorChyan, tag: tag, version: releaseVersion(0, n, 0), assetName: name,
		url: "https://unused.invalid/cached.zip", size: int64(len(data)), sha256: hashBytes(data),
		incremental: incremental, base: releaseVersion(0, n-1, 0),
	}, &Status{})
}

func e33Payload(t *testing.T, n int, files map[string]string, legacy, standalone, inc bool) map[string]string {
	t.Helper()
	payload := merged(files)
	payload[manifestName] = e33Manifest(t, n, files, legacy, standalone, nil)
	if inc {
		var deleted []string
		for rel := range pkgFiles(n-1, nil) {
			if root.WindowsClassicEmulatorFile(rel) {
				deleted = append(deleted, rel)
			}
		}
		sort.Strings(deleted)
		modified := make([]string, 0, len(payload))
		for rel := range payload {
			modified = append(modified, rel)
		}
		sort.Strings(modified)
		changes, err := json.Marshal(map[string][]string{"modified": modified, "deleted": deleted})
		if err != nil {
			t.Fatal(err)
		}
		payload["changes.json"] = string(changes)
	}
	return payload
}

func TestE33WindowLayoutsStageAndInstall(t *testing.T) {
	for _, tc := range []struct {
		name               string
		legacy, standalone bool
		incremental        bool
	}{
		{name: "legacy side-by-side window", legacy: true},
		{name: "both engines and standalone window", legacy: true, standalone: true},
		{name: "Next only full then Next only again", standalone: true},
		{name: "Next only incremental from legacy", standalone: true, incremental: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := e33Updater(t)
			if tc.standalone && !tc.legacy {
				nextInstance(t, u.Root, 6) // a root that can take a Next-only package
			}
			install := func(n int, inc bool) {
				t.Helper()
				files := e33Files(t, n, tc.legacy, tc.standalone)
				payload := e33Payload(t, n, files, tc.legacy, tc.standalone, inc)
				version := fmt.Sprintf("v0.%d.0", n)
				if err := e33Stage(t, u, n, payload, inc, version); err != nil {
					t.Fatalf("stage %s: %v", version, err)
				}
				st, err := u.InstallHandoff(context.Background())
				if err != nil || st == nil || !st.Updated || !st.Updatable || st.CurrentVersion != version || st.Phase != phaseIdle {
					t.Fatalf("install: %+v, %v", st, err)
				}
				w := u.Root.WindowProgramLayout()
				if w.Standalone != tc.standalone || len(w.MissingFiles()) != 0 || !isFile(w.Exe()) {
					t.Fatalf("installed window: %+v, missing %v", w, w.MissingFiles())
				}
				if got := u.Root.NextOnlyPackage(); got != !tc.legacy || isFile(u.Root.EmulatorExe()) != tc.legacy {
					t.Fatalf("Next-only declaration and actual classic presence: got %v, want %v", got, !tc.legacy)
				}
				if !tc.legacy && st.CurrentBuild != fmt.Sprintf("0.%d.0", n) {
					t.Fatalf("installed Next build: %q", st.CurrentBuild)
				}
				data, err := os.ReadFile(filepath.Join(u.Root.AvdHome(), "mas_6.avd", "userdata-qemu.img"))
				if err != nil || string(data) != "game data" {
					t.Fatalf("unrelated simulated instance file not preserved: %q, %v", data, err)
				}
			}
			install(37, tc.incremental)
			if !tc.legacy && !tc.incremental {
				install(38, false)
			}
		})
	}
}

func TestE33WindowRejectsIncompletePackage(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic string
		legacy           bool
		withoutManifest  bool
		files            func(map[string]string)
		metadata         func(map[string]any)
		tamper           func(map[string]string)
	}{
		{name: "bare directory", diagnostic: "必须在清单里声明", withoutManifest: true},
		{name: "missing declaration", diagnostic: "必须在清单里声明", metadata: func(m map[string]any) { delete(m, "window") }},
		{name: "window hash declaration wrong", diagnostic: "大小或校验值", metadata: func(m map[string]any) { m["window"].(map[string]any)["sha256"] = strings.Repeat("0", 64) }},
		{name: "window bytes differ from the main manifest", diagnostic: "和清单对不上", tamper: func(p map[string]string) {
			name := emulatorPrefix + root.StandaloneWindowExe
			p[name] = strings.Repeat("x", len(p[name]))
		}},
		{name: "indirect library missing", diagnostic: "Qt6QuickWidgetsAndroidEmu.dll", files: func(p map[string]string) { delete(p, emulatorPrefix+"window/Qt6QuickWidgetsAndroidEmu.dll") }},
		{name: "WebEngine child missing", diagnostic: "QtWebEngineProcess.exe", files: func(p map[string]string) { delete(p, emulatorPrefix+"window/lib64/qt/bin/QtWebEngineProcess.exe") }},
		{name: "platform plugin missing", diagnostic: "qwindowsAndroidEmu.dll", files: func(p map[string]string) {
			delete(p, emulatorPrefix+"window/lib64/qt/plugins/platforms/qwindowsAndroidEmu.dll")
		}},
		{name: "both executable locations", diagnostic: "不能同时放", files: func(p map[string]string) { p[emulatorPrefix+root.WindowProgramName] = "legacy window" }},
		{name: "next marker no longer matches qemu", diagnostic: "自编版", files: func(p map[string]string) {
			p[emulatorPrefix+root.NextEngineDir+"/"+root.NextEngineQemuRel] = "a different fake binary"
		}},
		{name: "next manifest and marker disagree", diagnostic: "新引擎构建与清单", metadata: func(m map[string]any) { m["engine_next"].(map[string]any)["version"] = "0.36.0" }},
		{name: "classic half missing cannot become Next only", diagnostic: "source.properties", legacy: true, files: func(p map[string]string) { delete(p, emulatorPrefix+"source.properties") }},
		{name: "missing shared disk tool", diagnostic: "qemu-img.exe", files: func(p map[string]string) { delete(p, emulatorPrefix+"qemu-img.exe") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := e33Updater(t)
			if !tc.legacy {
				nextInstance(t, u.Root, 6) // a root that can take a Next-only package
			}
			files := e33Files(t, 37, tc.legacy, true)
			if tc.files != nil {
				tc.files(files)
			}
			payload := merged(files)
			tag := "v0.37.0"
			if tc.withoutManifest {
				tag = "v37.2.10-mas37" // even a legacy tag cannot opt a new layout into CRC-only verification
			} else {
				payload[manifestName] = e33Manifest(t, 37, files, tc.legacy, true, tc.metadata)
			}
			if tc.tamper != nil {
				tc.tamper(payload)
			}
			err := e33Stage(t, u, 37, payload, false, tag)
			if errs.CodeOf(err) != errs.UpdateRejected || !strings.Contains(errs.LogText(err), tc.diagnostic) ||
				phaseOf(u.l.readState()) != phaseIdle || !isFile(u.Root.EmulatorExe()) {
				t.Fatalf("must reject the bad package without swapping: %v", err)
			}
		})
	}
}

func TestE33WindowStageFingerprintStillBlocksChangedFile(t *testing.T) {
	u := e33Updater(t)
	nextInstance(t, u.Root, 6)
	files := e33Files(t, 37, false, true)
	payload := merged(files)
	payload[manifestName] = e33Manifest(t, 37, files, false, true, nil)
	if err := e33Stage(t, u, 37, payload, false, "v0.37.0"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(u.l.stageEmulator(), filepath.FromSlash(root.StandaloneWindowExe))
	if err := os.WriteFile(path, []byte("changed fixture after verification"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(context.Background()); errs.CodeOf(err) != errs.UpdateRejected || st.Updated ||
		st.CurrentVersion != "v0.36.0" || !isFile(u.Root.EmulatorExe()) {
		t.Fatalf("changed stage was not rejected: %+v, %v", st, err)
	}
}
