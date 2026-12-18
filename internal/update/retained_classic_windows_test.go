//go:build windows

package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

func nextRetentionStage(t *testing.T, u *Updater, n int, makeFiles func(map[string]string), fields map[string]any) error {
	t.Helper()
	files := e33Files(t, n, false, true)
	if makeFiles != nil {
		makeFiles(files)
	}
	payload := e33Payload(t, n, files, false, true, false)
	var manifest map[string]any
	if err := json.Unmarshal([]byte(payload[manifestName]), &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["next_only"] = true
	manifest["min_updater"] = "v0.36.0"
	for k, v := range fields {
		manifest[k] = v
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	payload[manifestName] = string(b)
	if n == 37 {
		return e33Stage(t, u, n, payload, false, "v0.37.0")
	}
	return e33Stage(t, u, n, payload, false, "v0.38.0")
}

func TestRetainClassicThroughWholePackageUpdates(t *testing.T) {
	const runtimeDLL = "sdk/emulator/lib64/libimage_converter.dll"
	const sharedDLL = "sdk/emulator/msvcp140.dll"
	const unmanaged = "sdk/emulator/lib64/stale-user.dll"
	base := writeRoot(t, 36, map[string]string{runtimeDLL: "owned Classic", sharedDLL: "old shared"})
	u := e33Updater(t)
	u.Root = base
	u.l = layout{root: base.Dir}
	registerClassic(t, base)
	if err := os.MkdirAll(filepath.Dir(u.l.at(unmanaged)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.l.at(unmanaged), []byte("not managed"), 0644); err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for rel := range pkgFiles(36, map[string]string{runtimeDLL: "owned Classic"}) {
		if strings.HasPrefix(rel, emulatorPrefix) {
			var err error
			hashes[rel], err = hashFile(u.l.at(rel))
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, n := range []int{37, 38} {
		if err := nextRetentionStage(t, u, n, func(files map[string]string) { files[sharedDLL] = "new shared" }, nil); err != nil {
			t.Fatal(err)
		}
		verifiedManifest, err := os.ReadFile(u.l.pkgAt(manifestName))
		if err != nil {
			t.Fatal(err)
		}
		if st, err := u.InstallHandoff(context.Background()); err != nil || !st.Updated {
			t.Fatalf("update %d: %+v %v", n, st, err)
		}
		for path, want := range hashes {
			if got, err := hashFile(u.l.at(path)); err != nil || got != want {
				t.Errorf("classic %d %s: %v", n, path, err)
			}
		}
		if read(t, base, sharedDLL) != "new shared" || lexists(u.l.at(unmanaged)) {
			t.Fatal("old SDK file overrode new content or unowned file was carried forward")
		}
		build, found := base.EmulatorBuild()
		if !found || !root.VerifyRetainedClassic(u.l.emulator(), base.ManifestPath(), build) {
			t.Fatal("official manifest and actual Classic payload did not verify as one transaction")
		}
		if read(t, base, manifestName) != string(verifiedManifest) || !base.NextOnlyPackage() {
			t.Fatal("official manifest was changed")
		}
		in, err := avd.Get(base, 6)
		if err != nil || in.Engine != engine.Classic || !base.EmulatorPresentFor(root.ClassicEngineName) || !base.EngineComponents(root.ClassicEngineName)[1].Installed {
			t.Fatalf("Classic instance/boot prerequisites not recognized: %v", err)
		}
		if read(t, base, "avd/mas_6.avd/userdata-qemu.img") != "game data" {
			t.Fatal("instance data changed")
		}
	}
}

func TestRetainClassicConservativeDetection(t *testing.T) {
	for _, name := range []string{"registered next", "unreadable config", "orphan instance", "creating metadata", "no instance"} {
		t.Run(name, func(t *testing.T) {
			u := e33Updater(t)
			switch name {
			case "registered next", "unreadable config":
				nextInstance(t, u.Root, 6)
				if name == "unreadable config" {
					if err := os.Remove(avd.ConfigPath(u.Root, 6)); err != nil {
						t.Fatal(err)
					}
				}
			case "creating metadata", "no instance":
				if err := os.Remove(filepath.Join(avd.Dir(u.Root, 6), "userdata-qemu.img")); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(avd.Dir(u.Root, 6)); err != nil {
					t.Fatal(err)
				}
				if name == "creating metadata" {
					if err := os.WriteFile(u.Root.MetadataPath(), []byte("{\"instances\":{\"6\":{\"creationState\":\"creating\",\"engine\":\"next\"}}}"), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			keep := name != "registered next" && name != "no instance"
			if got := u.needsRetainedClassic(); got != keep {
				t.Fatalf("retention decision: %t want %t", got, keep)
			}
			if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
				t.Fatal(err)
			}
			st, err := u.InstallHandoff(context.Background())
			if err != nil || !st.Updated {
				t.Fatalf("install: %+v %v", st, err)
			}
			if lexists(u.Root.EmulatorExe()) != keep || lexists(filepath.Join(u.l.emulator(), retainedClassicFile)) != keep {
				t.Fatal("unexpected installed Classic or provenance")
			}
		})
	}
}

func TestRetainClassicFailureLeavesOldRoot(t *testing.T) {
	for _, name := range []string{"late donor hash", "unknown donor", "runtime collision"} {
		t.Run(name, func(t *testing.T) {
			u := e33Updater(t)
			registerClassic(t, u.Root)
			before := read(t, u.Root, "sdk/emulator/emulator.exe")
			props := u.l.at("sdk/emulator/source.properties")
			switch name {
			case "late donor hash":
				// The properties path sorts after the launcher and both QEMUs.
				b, err := os.ReadFile(props)
				if err != nil {
					t.Fatal(err)
				}
				b[0] = 'Z'
				if err := os.WriteFile(props, b, 0644); err != nil {
					t.Fatal(err)
				}
			case "unknown donor":
				if err := os.Remove(u.l.at(manifestName)); err != nil {
					t.Fatal(err)
				}
			case "runtime collision":
				rel := "sdk/emulator/lib64/libimage_converter.dll"
				path := u.l.at(rel)
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(u.l.at(manifestName), manifestFor(36, pkgFiles(36, map[string]string{rel: "old"})), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if name == "runtime collision" {
				files := e33Files(t, 37, false, true)
				files["sdk/emulator/lib64/libimage_converter.dll"] = "incoming"
				// The historical structurally Next-only fixture lacks the explicit new flag;
				// a collision still fails safe instead of overwriting either side.
				if err := e33Stage(t, u, 37, e33Payload(t, 37, files, false, true, false), false, "v0.37.0"); err != nil {
					t.Fatal(err)
				}
			} else if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
				t.Fatal(err)
			}
			st, err := u.InstallHandoff(context.Background())
			if err == nil || st.Updated || read(t, u.Root, "sdk/emulator/emulator.exe") != before || lexists(filepath.Join(u.l.emulator(), retainedClassicFile)) ||
				lexists(filepath.Join(u.l.emulator(), root.NextEngineDir)) || read(t, u.Root, "说明.txt") != "ModAVD 0.36.0\n" {
				t.Fatalf("changed old root on failure: %+v %v", st, err)
			}
			if phaseOf(u.l.readState()) == phaseSwapping || lexists(u.l.stageEmulator()) {
				t.Fatal("partial candidate remained swappable")
			}
		})
	}
}

func TestRetainClassicDeclaredPackageChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields map[string]any
		want   string
	}{
		{"bad next_only", map[string]any{"next_only": "true"}, errs.UpdateRejected},
		{"mismatched flag", map[string]any{"next_only": false}, errs.UpdateRejected},
		{"minimum", map[string]any{"min_updater": "v0.37.0"}, errs.NotReady},
		{"bad minimum", map[string]any{"min_updater": "future"}, errs.UpdateRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := e33Updater(t)
			if err := nextRetentionStage(t, u, 37, nil, tc.fields); errs.CodeOf(err) != tc.want || phaseOf(u.l.readState()) != phaseIdle {
				t.Fatalf("guard: %v", err)
			}
		})
	}
}

func TestRetainClassicPackageCannotSupplyLocalReceiptOrClassicRuntime(t *testing.T) {
	for _, rel := range []string{emulatorPrefix + retainedClassicFile, "sdk/emulator/lib64/libimage_converter.dll"} {
		t.Run(rel, func(t *testing.T) {
			u := e33Updater(t)
			err := nextRetentionStage(t, u, 37, func(files map[string]string) { files[rel] = "not published in a Next-only archive" }, nil)
			if errs.CodeOf(err) != errs.UpdateRejected || phaseOf(u.l.readState()) != phaseIdle {
				t.Fatalf("unowned or Classic path accepted: %v", err)
			}
		})
	}
}

func TestRetainClassicRejectsForeignReceipt(t *testing.T) {
	u := e33Updater(t)
	registerClassic(t, u.Root)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(context.Background()); err != nil || !st.Updated {
		t.Fatalf("first: %+v %v", st, err)
	}
	path := filepath.Join(u.l.emulator(), retainedClassicFile)
	build, _ := u.Root.EmulatorBuild()
	if !root.VerifyRetainedClassic(u.l.emulator(), u.Root.ManifestPath(), build) {
		t.Fatal("unmodified receipt failed")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ledger map[string]any
	if err := json.Unmarshal(b, &ledger); err != nil {
		t.Fatal(err)
	}
	ledger["installed_manifest_sha256"] = strings.Repeat("0", 64)
	b, err = json.Marshal(ledger)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if root.VerifyRetainedClassic(u.l.emulator(), u.Root.ManifestPath(), build) {
		t.Fatal("foreign receipt verified after a legitimate one was cached")
	}
	if err := nextRetentionStage(t, u, 38, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(context.Background()); errs.CodeOf(err) != errs.UpdateRejected || st.Updated || !isFile(u.Root.EmulatorExe()) {
		t.Fatalf("foreign receipt was accepted or Classic lost: %+v %v", st, err)
	}
}

func TestRetainedClassicVerificationRejectsReplacedPayload(t *testing.T) {
	u := e33Updater(t)
	registerClassic(t, u.Root)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(context.Background()); err != nil || !st.Updated {
		t.Fatalf("first: %+v %v", st, err)
	}
	build, _ := u.Root.EmulatorBuild()
	if !root.VerifyRetainedClassic(u.l.emulator(), u.Root.ManifestPath(), build) {
		t.Fatal("initial")
	}
	path := u.Root.EmulatorExe()
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 1
	replacement := path + ".test-replacement"
	if err := os.WriteFile(replacement, data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if root.VerifyRetainedClassic(u.l.emulator(), u.Root.ManifestPath(), build) {
		t.Fatal("accepted different file with same size and timestamp after positive cached check")
	}
}
