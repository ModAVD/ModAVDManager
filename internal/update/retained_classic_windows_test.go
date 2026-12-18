//go:build windows

package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"modavd/internal/jsonord"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	const runtimeDLL = "sdk/emulator/lib64/LibImage_Converter.dll"
	const sharedDLL = "sdk/emulator/msvcp140.dll"
	const abseil = "sdk/emulator/libabseil_dll.dll"
	const logging = "sdk/emulator/libandroid-emu-base-logging.dll"
	const unmanaged = "sdk/emulator/lib64/stale-user.dll"
	base := writeRoot(t, 36, map[string]string{runtimeDLL: "owned Classic", sharedDLL: "old shared", abseil: "old abseil", logging: "old logging"})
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
		current := Version{0, n, 0}
		previous := Version{0, n - 1, 0}
		if err := nextRetentionStage(t, u, n, func(files map[string]string) {
			files[sharedDLL] = "new shared"
			files[abseil] = "new abseil"
			files[logging] = "new logging"
		}, map[string]any{"min_updater": previous.String()}); err != nil {
			t.Fatal(err)
		}
		verifiedManifest, err := os.ReadFile(u.l.pkgAt(manifestName))
		if err != nil {
			t.Fatal(err)
		}
		if st, err := u.InstallHandoff(context.Background()); err != nil || !st.Updated || st.CurrentVersion != current.String() {
			t.Fatalf("update %d: %+v %v", n, st, err)
		}
		if got, ok := LocalVersion(base); !ok || got != current || base.VersionText() != current.Display() ||
			base.VersionTextFor(root.ClassicEngineName) != "0.36.0" || base.EngineComponents(root.ClassicEngineName)[1].Build != "0.36.0" {
			t.Fatalf("wrong package or Classic component version: %v / %q / %q", got, base.VersionText(), base.VersionTextFor(root.ClassicEngineName))
		}
		if err := u.minUpdaterCheck(&release{minUpdater: current.String()}); err != nil {
			t.Fatal(err)
		}
		remote := newSources(t, n, []byte("not downloaded by Check"))
		remote.note = fmt.Sprintf("<!-- modavd: {\"next_only\":true,\"min_updater\":%q} -->", current.String())
		checker := remote.updater(base)
		checker.localOperation = true
		st, err := checker.Check(context.Background())
		if err != nil || st.CurrentVersion != current.String() || st.LatestVersion != current.String() || !st.Checked || st.UpdateAvailable || remote.requests.Load() != 1 {
			t.Fatalf("same release must not be offered again: %+v / %v / %d requests", st, err, remote.requests.Load())
		}
		for path, want := range hashes {
			if got, err := hashFile(u.l.at(path)); err != nil || got != want {
				t.Errorf("classic %d %s: %v", n, path, err)
			}
		}
		if read(t, base, sharedDLL) != "new shared" || read(t, base, abseil) != "new abseil" ||
			read(t, base, logging) != "new logging" || lexists(u.l.at(unmanaged)) {
			t.Fatal("old SDK file overrode new content or unowned file was carried forward")
		}
		contents, err := os.ReadDir(filepath.Dir(u.l.at(runtimeDLL)))
		if err != nil {
			t.Fatal(err)
		}
		spellingOK := false
		for _, file := range contents {
			spellingOK = spellingOK || file.Name() == filepath.Base(runtimeDLL)
		}
		if !spellingOK {
			t.Fatal("retained runtime file lost the path spelling in the donor manifest")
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
			if phaseOf(u.l.readState()) != phaseStaged || u.l.checkStaged(u.l.readState()) != nil || lexists(u.l.retainedWork()) || lexists(u.l.retainedJournal()) {
				t.Fatal("original verified stage was lost or partial candidate remained")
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
	if st := u.Status(); st.CurrentVersion != "v0.36.0" {
		t.Fatalf("stale receipt advertised %s", st.CurrentVersion)
	}
	if err := u.minUpdaterCheck(&release{minUpdater: "v0.37.0"}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("foreign receipt satisfied min_updater: %v", err)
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
	if st := u.Status(); st.CurrentVersion != "v0.36.0" {
		t.Fatalf("replaced launcher advertised %s", st.CurrentVersion)
	}
	if err := u.minUpdaterCheck(&release{minUpdater: "v0.37.0"}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("replaced launcher satisfied min_updater: %v", err)
	}
}

func TestClassicRetentionRetriesKeepPublisherStage(t *testing.T) {
	for _, name := range []string{"old rename fails", "new rename fails", "new rename retries", "copy canceled", "copied image busy", "crash before old rename", "crash while prepared", "rollback crash after old rename"} {
		t.Run(name, func(t *testing.T) {
			u := e33Updater(t)
			registerClassic(t, u.Root)
			if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
				t.Fatal(err)
			}
			before, err := u.l.fingerprint()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			savedRename, savedGate := swapSDKRename, gateCopiedClassic
			t.Cleanup(func() { swapSDKRename, gateCopiedClassic = savedRename, savedGate })
			n := 0
			switch name {
			case "old rename fails", "new rename fails", "new rename retries":
				swapSDKRename = func(from, to string) error {
					if name == "old rename fails" && from == u.l.emulator() && to == u.l.previousEmulator() {
						return os.ErrPermission
					}
					if from == u.l.stageEmulator() && to == u.l.emulator() {
						n++
						if name == "new rename fails" {
							return os.ErrPermission
						}
						if name == "new rename retries" && n == 1 {
							return syscall.Errno(32)
						}
					}
					return savedRename(from, to)
				}
			case "copied image busy":
				gateCopiedClassic = func([]string) (func(), error) { return nil, swapBlocked("fixture occupied image") }
			case "copy canceled":
				u.Opt.Progress = func(p Progress) {
					if p.Done > 0 && p.Total > 0 && p.Stage == "installing" {
						cancel()
					}
				}
			default:
				st := u.l.readState()
				next, explicit, files, err := u.packageRetention(false, "")
				if !next || !explicit || err != nil {
					t.Fatalf("bad fixture %v", err)
				}
				release, err := u.retainClassic(t.Context(), files, explicit, before)
				if err != nil {
					t.Fatal(err)
				}
				release() // the process exited before writing/advancing swapping
				if name != "crash while prepared" {
					st.Set("phase", jsonord.NewString(phaseSwapping))
					st.Set("swap", stepVal(stepBegin))
					if name == "rollback crash after old rename" {
						if err := os.MkdirAll(u.l.previous(), 0755); err != nil {
							t.Fatal(err)
						}
						if err := rename(u.l.emulator(), u.l.previousEmulator()); err != nil {
							t.Fatal(err)
						}
						st.Set("swap", stepVal(stepRollback))
					}
					if err := u.l.writeState(st); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := u.Recover(t.Context()); err != nil {
					t.Fatalf("recover: %v", err)
				}
			}
			if name == "new rename retries" {
				st, err := u.InstallHandoff(ctx)
				if err != nil || !st.Updated || n != 2 {
					t.Fatalf("second rename was not retried: %+v %v %d", st, err, n)
				}
				return
			}
			if name == "old rename fails" || name == "new rename fails" || name == "copied image busy" || name == "copy canceled" {
				st, err := u.InstallHandoff(ctx)
				code := errs.Busy
				if name == "copy canceled" {
					code = errs.Canceled
				}
				if errs.CodeOf(err) != code || st.Updated {
					t.Fatalf("injected attempt: %+v %v", st, err)
				}
			}
			swapSDKRename, gateCopiedClassic = savedRename, savedGate
			u.Opt.Progress = nil
			after, err := u.l.fingerprint()
			if err != nil || after != before || u.l.checkStaged(u.l.readState()) != nil || lexists(u.l.retainedWork()) || lexists(u.l.retainedJournal()) ||
				read(t, u.Root, "说明.txt") != "ModAVD 0.36.0\n" || !isFile(u.Root.EmulatorExe()) {
				t.Fatalf("did not preserve publisher stage and old installation: %v", err)
			}
			if st, err := u.InstallHandoff(t.Context()); err != nil || !st.Updated || st.CurrentVersion != "v0.37.0" {
				t.Fatalf("cached retry did not install: %+v %v", st, err)
			}
		})
	}
}

func TestClassicRetentionRejectsUnprovedSharedDLL(t *testing.T) {
	const dll = "sdk/emulator/libabseil_dll.dll"
	u := e33Updater(t)
	registerClassic(t, u.Root)
	if err := nextRetentionStage(t, u, 37, func(files map[string]string) { files[dll] = "verified shared" }, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(u.l.stageEmulator(), "libabseil_dll.dll")
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b[0] ^= 1
	if err := os.WriteFile(path, b, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	got, err := u.InstallHandoff(t.Context())
	if errs.CodeOf(err) != errs.UpdateRejected || got.Updated || got.CurrentVersion != "v0.36.0" {
		t.Fatalf("bad staged DLL allowed: %+v %v", got, err)
	}
}

func TestClassicRetentionFastCheckDoesNotReplaceInstallHashes(t *testing.T) {
	u := e33Updater(t)
	registerClassic(t, u.Root)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(t.Context()); err != nil || !st.Updated {
		t.Fatalf("first: %+v %v", st, err)
	}
	path := u.Root.EmulatorExe()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt([]byte("X"), 0)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.CurrentVersion != "v0.37.0" {
		t.Fatalf("fast display unexpectedly did a full hash: %+v", st)
	}
	if err := nextRetentionStage(t, u, 38, nil, nil); err != nil {
		t.Fatal(err)
	}
	result, err := u.InstallHandoff(t.Context())
	if errs.CodeOf(err) != errs.UpdateRejected || result.Updated || !strings.Contains(errs.As(err).Message, "校验失败") {
		t.Fatalf("real install accepted same-file rewrite: %+v %v", result, err)
	}
	if err := u.l.checkStaged(u.l.readState()); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestClassicRetentionRejectsBadDonorBeforeDownload(t *testing.T) {
	base := writeRoot(t, 36, nil)
	registerClassic(t, base)
	// Simulate a known Classic package with one file quarantined; there must be
	// no ZIP request, and the repair advice must not tell users to delete data.
	if err := os.Remove(filepath.Join(base.Dir, "sdk", "emulator", "qemu", "windows-x86_64", "qemu-system-x86_64-headless.exe")); err != nil {
		t.Fatal(err)
	}
	remote := newSources(t, 37, []byte("must not be downloaded"))
	remote.note = `<!-- modavd: {"next_only":true,"min_updater":"v0.36.0"} -->`
	u := remote.updater(base)
	u.localOperation = true
	if _, err := u.Prepare(t.Context()); err == nil || !strings.Contains(fmt.Sprint(errs.As(err).Advice), "备份实例") || remote.requests.Load() != 1 {
		t.Fatalf("unexpected pre-download result: %v / %d requests", err, remote.requests.Load())
	}
	if read(t, base, "avd/mas_6.avd/userdata-qemu.img") != "game data" {
		t.Fatal("preflight modified the instance")
	}
}
