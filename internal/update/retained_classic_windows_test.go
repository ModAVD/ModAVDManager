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
	"sync"
	"syscall"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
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
		current := releaseVersion(0, n, 0)
		previous := releaseVersion(0, n-1, 0)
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
		if err != nil || st.CurrentVersion != current.String() || st.LatestVersion != current.String() || !st.Checked || st.UpdateAvailable || remote.requests.Load() != 2 { // MirrorChyan, then GitHub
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
		t.Fatal("receipt bound to a different manifest verified")
	}
	if st := u.Status(); st.CurrentVersion != "v0.36.0" {
		t.Fatalf("stale receipt advertised %s", st.CurrentVersion)
	}
	if err := u.minUpdaterCheck(&release{minUpdater: "v0.37.0"}); errs.CodeOf(err) != errs.NotReady ||
		!strings.Contains(errs.As(err).Advice, "管理器内更新") || strings.Contains(errs.As(err).Advice, "先删掉") {
		t.Fatalf("foreign receipt satisfied min_updater or got unsafe repair advice: %v", err)
	}
	if err := nextRetentionStage(t, u, 38, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(context.Background()); errs.CodeOf(err) != errs.UpdateRejected || st.Updated || !isFile(u.Root.EmulatorExe()) ||
		!strings.Contains(errs.As(err).Advice, "管理器内更新") {
		t.Fatalf("foreign receipt was accepted, Classic lost, or repair advice missing: %+v %v", st, err)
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
	replacement := path + ".test-replacement"
	replace := func(contents []byte) {
		t.Helper()
		id := root.RetainedFileIdentity(path)
		if err := os.WriteFile(replacement, contents, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(replacement, before.ModTime(), before.ModTime()); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, path); err != nil {
			t.Fatal(err)
		}
		if newID := root.RetainedFileIdentity(path); newID == "" || newID == id {
			t.Fatalf("invalid replacement fixture identity %q -> %q", id, newID)
		}
	}
	replace(data)
	if !root.VerifyRetainedClassic(u.l.emulator(), u.Root.ManifestPath(), build) || u.Status().CurrentVersion != "v0.37.0" {
		t.Fatal("identical bytes with a new file ID lost the installed package version")
	}
	refreshed := read(t, u.Root, emulatorPrefix+retainedClassicFile)
	data[0] ^= 1
	replace(data)
	if root.VerifyRetainedClassic(u.l.emulator(), u.Root.ManifestPath(), build) {
		t.Fatal("accepted different bytes with the same size and timestamp")
	}
	if st := u.Status(); st.CurrentVersion != "v0.36.0" {
		t.Fatalf("replaced launcher advertised %s", st.CurrentVersion)
	}
	if read(t, u.Root, emulatorPrefix+retainedClassicFile) != refreshed {
		t.Fatal("a failed check changed the installed receipt")
	}
	if err := u.minUpdaterCheck(&release{minUpdater: "v0.37.0"}); errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("replaced launcher satisfied min_updater: %v", err)
	}
}

func TestClassicRetentionWholeRootCopy(t *testing.T) {
	const runtime = "sdk/emulator/lib64/LibImage_Converter.dll"
	base := writeRoot(t, 36, map[string]string{runtime: "owned Classic"})
	source := e33Updater(t)
	source.Root, source.l = base, layout{root: base.Dir}
	registerClassic(t, base)
	if err := nextRetentionStage(t, source, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := source.InstallHandoff(t.Context()); err != nil || !st.Updated {
		t.Fatalf("first: %+v %v", st, err)
	}

	dest := t.TempDir()
	if err := os.CopyFS(dest, os.DirFS(base.Dir)); err != nil {
		t.Fatal(err)
	}
	copied, err := root.New(dest)
	if err != nil {
		t.Fatal(err)
	}
	l := layout{root: dest}
	ledgerPath := filepath.Join(l.emulator(), retainedClassicFile)
	previousReceipt, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	previousIDs := copiedRetentionIDs(t, source.l, l)
	if copied.ReportVersionText() != "0.37.0" || read(t, copied, emulatorPrefix+retainedClassicFile) != string(previousReceipt) {
		t.Fatal("reading the package version for feedback changed a copied receipt")
	}

	// The production update lock and phase both independently bar writes.
	lock, ok, err := host.TryLock(root.UpdateLockPath(dest))
	if err != nil || !ok {
		t.Fatalf("fixture update lock: %v", err)
	}
	lockedVersion := copied.VersionText()
	lock.Unlock()
	if lockedVersion != "0.37.0" || read(t, copied, emulatorPrefix+retainedClassicFile) != string(previousReceipt) {
		t.Fatal("a version reader mutated the receipt while the updater held its lock")
	}
	state := l.readState()
	for _, phase := range []string{phasePreparing, phaseStaged, phaseSwapping, phaseIdle /* contradictory rolling_back marker */} {
		state.Set("phase", jsonord.NewString(phase))
		state.Set("swap", stepVal(stepRollback))
		if err := l.writeState(state); err != nil {
			t.Fatal(err)
		}
		if copied.VersionText() != "0.37.0" || read(t, copied, emulatorPrefix+retainedClassicFile) != string(previousReceipt) {
			t.Fatalf("an update reader changed the receipt in phase %s", phase)
		}
	}
	state.Set("phase", jsonord.NewString(phaseIdle))
	state.Set("swap", jsonord.NewNull())
	if err := l.writeState(state); err != nil {
		t.Fatal(err)
	}

	// Concurrency may refuse publication on Windows; use separate copies so
	// a failed optional write cannot suppress this uncontended refresh.
	t.Run("concurrent moved root", func(t *testing.T) {
		checkCopiedRetentionReaders(t, source.l, false)
	})
	t.Run("concurrent moved root with receipt open", func(t *testing.T) {
		checkCopiedRetentionReaders(t, source.l, true)
	})

	if copied.VersionText() != "0.37.0" {
		t.Fatal("could not read copied-root version")
	}
	refreshed, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	assertReceiptOnlyIDsChanged(t, l, previousReceipt, refreshed, previousIDs)
	mtime, err := os.Stat(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if copied.VersionText() != "0.37.0" {
			t.Fatal("refreshed receipt did not retain the version")
		}
	}
	later, err := os.Stat(ledgerPath)
	if err != nil || !os.SameFile(mtime, later) {
		t.Fatal("fast-path reads rewrote the refreshed receipt")
	}

	remote := newSources(t, 38, []byte("only checking release metadata"))
	remote.note = `<!-- modavd: {"next_only":true,"min_updater":"v0.37.0"} -->`
	u := remote.updater(copied)
	u.localOperation = true
	// Each Check is two requests: MirrorChyan, then GitHub.
	if st, err := u.Check(t.Context()); err != nil || st.CurrentVersion != "v0.37.0" || !st.UpdateAvailable || remote.requests.Load() != 2 {
		t.Fatalf("copied-root Check: %+v / %v / %d requests", st, err, remote.requests.Load())
	}
	if receipt := read(t, copied, emulatorPrefix+retainedClassicFile); receipt != string(refreshed) {
		t.Fatal("metadata-only Check rewrote an already refreshed receipt")
	}

	// A non-core edit does not affect the version query, but classicDonor's
	// pre-download Prepare guard must reject it even without beginning a swap.
	path := l.at(runtime)
	if err := os.WriteFile(path, []byte("alien Classic"), 0644); err != nil {
		t.Fatal(err)
	}
	if st, err := u.Check(t.Context()); err != nil || !st.UpdateAvailable || st.CurrentVersion != "v0.37.0" || remote.requests.Load() != 4 {
		t.Fatalf("cheap Check unexpectedly failed on a non-core file: %+v / %v", st, err)
	}
	if st, err := u.Prepare(t.Context()); errs.CodeOf(err) != errs.UpdateRejected || st.CurrentVersion != "v0.37.0" || remote.requests.Load() != 5 {
		t.Fatalf("copied root's damaged non-core file was not rejected before downloading: %+v / %v", st, err)
	}
	if err := os.WriteFile(path, []byte("owned Classic"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := nextRetentionStage(t, u, 38, nil, map[string]any{"min_updater": "v0.37.0"}); err != nil {
		t.Fatal(err)
	}
	r := swapSDKRename
	t.Cleanup(func() { swapSDKRename = r })
	swapSDKRename = func(from, to string) error {
		if from == l.stageEmulator() && to == l.emulator() {
			return errors.New("fixture refuses candidate publication")
		}
		return r(from, to)
	}
	if st, err := u.InstallHandoff(t.Context()); errs.CodeOf(err) != errs.Busy || st.Updated || st.CurrentVersion != "v0.37.0" {
		t.Fatalf("copied-root failed second rename: %+v %v", st, err)
	}
	if actual := read(t, copied, emulatorPrefix+retainedClassicFile); actual != string(refreshed) {
		t.Fatal("rollback rewrote previous installed receipt")
	}
	if err := l.checkStaged(l.readState()); err != nil {
		t.Fatal(err)
	}
	swapSDKRename = r
	if st, err := u.InstallHandoff(t.Context()); err != nil || !st.Updated || st.CurrentVersion != "v0.38.0" {
		t.Fatalf("copied-root update retry: %+v %v", st, err)
	}
	proof, ok, err := loadManifest(ledgerPath)
	if err != nil || !ok {
		t.Fatalf("new receipt missing: %v", err)
	}
	for path, previousID := range previousIDs {
		got := manifestString(proof.Get("files").Obj().Get(path).Obj(), "identity")
		if got == "" || got == previousID || got != root.RetainedFileIdentity(l.at(path)) {
			t.Fatalf("new receipt not bound to committed copies for %s", path)
		}
	}
	if read(t, copied, "avd/mas_6.avd/userdata-qemu.img") != "game data" ||
		read(t, base, emulatorPrefix+retainedClassicFile) != string(previousReceipt) {
		t.Fatal("fixture instance data or source root changed")
	}
}

func copiedRetentionIDs(t *testing.T, source, dest layout) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for path := range pkgFiles(36, nil) {
		if root.ClassicRetentionCore(path) {
			oldID := root.RetainedFileIdentity(source.at(path))
			newID := root.RetainedFileIdentity(dest.at(path))
			if oldID == "" || newID == "" || oldID == newID {
				t.Fatalf("copy fixture did not change file identity for %s", path)
			}
			ids[path] = newID
		}
	}
	if len(ids) != 4 {
		t.Fatal("copy fixture omitted required identities")
	}

	return ids
}

func checkCopiedRetentionReaders(t *testing.T, source layout, holdReceipt bool) {
	t.Helper()
	dest := t.TempDir()
	if err := os.CopyFS(dest, os.DirFS(source.root)); err != nil {
		t.Fatal(err)
	}
	copied, err := root.New(dest)
	if err != nil {
		t.Fatal(err)
	}
	l := layout{root: dest}
	ledgerPath := filepath.Join(l.emulator(), retainedClassicFile)
	previous, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	ids := copiedRetentionIDs(t, source, l)
	var handle *os.File
	if holdReceipt {
		// os.Open can read concurrently but prevents replacing the filename.
		// Model the read-side handle that can outlive a competing refresh.
		handle, err = os.Open(ledgerPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if handle != nil {
				handle.Close()
			}
		}()
	}

	// Concurrent readers must get the same verified version and complete JSON.
	// The receipt may remain unchanged, but any published refresh must have
	// exactly the cloned root's IDs and no other field changes.
	var wg sync.WaitGroup
	startReaders := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startReaders
			for i := 0; i < 3; i++ {
				if got := copied.VersionText(); got != "0.37.0" {
					t.Errorf("concurrent read reported %q", got)
				}
				raw, err := root.ReadFileShared(ledgerPath)
				if err != nil || !json.Valid(raw) {
					t.Errorf("concurrent receipt reader saw a partial/missing record: %v", err)
				}
			}
		}()
	}
	close(startReaders)
	wg.Wait()

	raw, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if holdReceipt {
		if string(raw) != string(previous) {
			t.Fatalf("refresh replaced %s while handle %#x was held", ledgerPath, handle.Fd())
		}
		if err := handle.Close(); err != nil {
			t.Fatal(err)
		}
		handle = nil
		if copied.VersionText() != "0.37.0" {
			t.Fatal("a failed refresh changed the verified version")
		}
		if got := read(t, copied, emulatorPrefix+retainedClassicFile); got != string(previous) {
			t.Fatal("a read retried after failing to publish under the held receipt handle")
		}
		return
	}
	if string(raw) != string(previous) {
		assertReceiptOnlyIDsChanged(t, l, previous, raw, ids)
	}
}

func assertReceiptOnlyIDsChanged(t *testing.T, l layout, old, updated []byte, ids map[string]string) {
	t.Helper()
	before, err := jsonord.Parse(old)
	if err != nil {
		t.Fatal(err)
	}
	after, err := jsonord.Parse(updated)
	if err != nil {
		t.Fatal(err)
	}
	oldFiles, newFiles := before.Obj().Get("files").Obj(), after.Obj().Get("files").Obj()
	for path, want := range ids {
		obj := newFiles.Get(path).Obj()
		if actual := manifestString(obj, "identity"); actual != want || manifestString(oldFiles.Get(path).Obj(), "identity") == actual {
			src := l.at(path)
			t.Fatalf("wrong refreshed ID: source=%s (OpenShared/FileIdInfo, helper-owned handle closed), receipt=%s (os.ReadFile, handle closed), expected=%q actual=%q previous=%q current_source=%q",
				src, filepath.Join(l.emulator(), retainedClassicFile), want, actual, manifestString(oldFiles.Get(path).Obj(), "identity"), root.RetainedFileIdentity(src))
		}
		obj.Set("identity", oldFiles.Get(path).Obj().Get("identity"))
	}
	if string(before.MarshalPython()) != string(after.MarshalPython()) {
		t.Fatal("refresh altered the manifest binding, build, hashes, or other receipt fields")
	}
}

func TestSwapAndRollbackFailureReportsUncertainState(t *testing.T) {
	u := e33Updater(t)
	registerClassic(t, u.Root)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	saved := swapSDKRename
	t.Cleanup(func() { swapSDKRename = saved })
	swapSDKRename = func(from, to string) error {
		if to == u.l.emulator() && (from == u.l.stageEmulator() || from == u.l.previousEmulator()) {
			return os.ErrPermission
		}
		return saved(from, to)
	}
	st, err := u.InstallHandoff(t.Context())
	if err == nil || st.Updated || !strings.Contains(err.Error(), "当前安装状态不确定") ||
		strings.Contains(err.Error(), "已恢复原版") || !strings.Contains(errs.OutputOf(err), os.ErrPermission.Error()) {
		t.Fatalf("failed swap and failed rollback: %+v, %v; output=%q", st, err, errs.OutputOf(err))
	}
	if isDir(u.l.emulator()) || !isDir(u.l.stageEmulator()) || !isDir(u.l.previousEmulator()) {
		t.Fatal("injected failures must leave both the old backup and new stage, with no live SDK")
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
				if name == "old rename fails" && (err == nil || !strings.Contains(err.Error(), "当前安装未改动")) ||
					name == "new rename fails" && (err == nil || !strings.Contains(err.Error(), "已恢复原版")) {
					t.Fatalf("incorrect installation status for %s: %v", name, err)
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

func TestClassicRetentionCorruptJournalAbandonsOnlyStage(t *testing.T) {
	for _, name := range []string{"malformed", "bad fingerprint", "unsafe directory", "copy differs", "after rollback"} {
		t.Run(name, func(t *testing.T) {
			u := e33Updater(t)
			registerClassic(t, u.Root)
			if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
				t.Fatal(err)
			}
			before := read(t, u.Root, manifestName)
			if err := os.MkdirAll(u.l.download(), 0755); err != nil {
				t.Fatal(err)
			}
			cached := u.l.downloadAt("fixture.zip")
			if err := os.WriteFile(cached, []byte("keep this download"), 0644); err != nil {
				t.Fatal(err)
			}
			state := u.l.readState()
			_, explicit, files, err := u.packageRetention(false, "")
			if err != nil {
				t.Fatal(err)
			}
			fp, _ := state.Get("staged").Obj().Get("fingerprint").Str()
			release, err := u.retainClassic(t.Context(), files, explicit, fp)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if name == "after rollback" {
				state.Set("phase", jsonord.NewString(phaseSwapping))
				state.Set("swap", stepVal(stepRollback))
				if err := u.l.writeState(state); err != nil {
					t.Fatal(err)
				}
			}
			meta := u.l.retainedJournal()
			switch name {
			case "malformed", "after rollback":
				if err := os.WriteFile(meta, []byte("{"), 0644); err != nil {
					t.Fatal(err)
				}
			case "copy differs":
				if err := os.WriteFile(filepath.Join(u.l.stageEmulator(), "emulator.exe"), []byte("does not match the journal"), 0644); err != nil {
					t.Fatal(err)
				}
			default:
				m, ok, err := loadManifest(meta)
				if err != nil || !ok {
					t.Fatalf("journal fixture: %v", err)
				}
				if name == "bad fingerprint" {
					m.Set("fingerprint", jsonord.NewString("does not match"))
				} else {
					m.Set("directories", strs([]string{"../not-inside-the-stage"}))
				}
				if err := u.l.writeJSON(meta, m); err != nil {
					t.Fatal(err)
				}
			}
			st, err := u.Recover(t.Context())
			if err != nil || st.Phase != phaseIdle || !strings.Contains(st.Recovered, "暂存记录已损坏") {
				t.Fatalf("corrupted journal was not discarded: %+v / %v", st, err)
			}
			data, err := os.ReadFile(cached)
			if err != nil || string(data) != "keep this download" ||
				lexists(u.l.stage()) || lexists(u.l.pkg()) || read(t, u.Root, manifestName) != before ||
				read(t, u.Root, "avd/mas_6.avd/userdata-qemu.img") != "game data" {
				t.Fatal("stage recovery changed installed or downloaded data")
			}
			if st, err := u.Recover(t.Context()); err != nil || st.Phase != phaseIdle || st.Recovered != "" {
				t.Fatalf("recover loops on broken journal: %+v / %v", st, err)
			}
		})
	}
}

func TestClassicRetentionRollbackPrunesOnlyNewDirectories(t *testing.T) {
	u := e33Updater(t)
	registerClassic(t, u.Root)
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	// The parent existed before the retention attempt, the child didn't.
	parent := filepath.Join(u.l.stageEmulator(), "qemu")
	child := filepath.Join(parent, "windows-x86_64")
	if err := os.MkdirAll(parent, 0755); err != nil {
		t.Fatal(err)
	}
	if lexists(child) {
		t.Fatal("invalid fixture: child already in publisher stage")
	}
	state := u.l.readState()
	_, explicit, files, err := u.packageRetention(false, "")
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := state.Get("staged").Obj().Get("fingerprint").Str()
	release, err := u.retainClassic(t.Context(), files, explicit, fp)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if !isDir(child) {
		t.Fatal("invalid fixture: no retained child")
	}
	if _, err := u.Recover(t.Context()); err != nil || lexists(child) || !isDir(parent) ||
		lexists(u.l.retainedJournal()) || lexists(u.l.retainedWork()) {
		t.Fatalf("rollback did not clean only its new directories: %v", err)
	}
	if err := u.l.checkStaged(u.l.readState()); err != nil {
		t.Fatal(err)
	}
}

func TestClassicRetentionFirstNonCoreDamageIsDetectedAtInstall(t *testing.T) {
	const runtime = "sdk/emulator/lib64/LibImage_Converter.dll"
	base := writeRoot(t, 36, map[string]string{runtime: "owned Classic"})
	u := e33Updater(t)
	u.Root, u.l = base, layout{root: base.Dir}
	registerClassic(t, base)
	// First dual-engine upgrade checks the known core without hashing the
	// rest. During Install no bad source bytes may become a retained file.
	if err := os.WriteFile(u.l.at(runtime), []byte("alien Classic"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []retainedSourceCheck{retainedCore, retainedFull} {
		if _, err := u.checkKnownClassicSource(t.Context(), mode); err != nil {
			t.Fatalf("first preflight unexpectedly fetched or hashed a non-core file: %v", err)
		}
	}
	if err := nextRetentionStage(t, u, 37, nil, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := u.InstallHandoff(t.Context()); errs.CodeOf(err) != errs.UpdateRejected || st.Updated || st.CurrentVersion != "v0.36.0" {
		t.Fatalf("first install accepted a damaged non-core Classic file: %+v / %v", st, err)
	}
	if lexists(filepath.Join(u.l.emulator(), retainedClassicFile)) || read(t, base, runtime) != "alien Classic" {
		t.Fatal("failed retention overwrote the old installation")
	}
	if err := u.l.checkStaged(u.l.readState()); err != nil {
		t.Fatal(err)
	}
}

func TestRetainClassicWithMovedNextRegistration(t *testing.T) {
	u := e33Updater(t)
	const i = 6
	nextInstance(t, u.Root, i)
	path := avd.IniPath(u.Root, i)
	oldDir := filepath.Join(t.TempDir(), "old", root.AvdDir, "mas_6.avd")
	reg, err := avd.ReadIni(path)
	if err != nil {
		t.Fatal(err)
	}
	reg.Set("path", oldDir)
	if err := avd.WriteIni(path, reg); err != nil {
		t.Fatal(err)
	}
	if u.needsRetainedClassic() {
		t.Fatal("an unambiguously relocated Next instance must not require Classic")
	}
	reg, err = avd.ReadIni(path)
	if err != nil || reg.Value("path") != oldDir {
		t.Fatalf("retention check must not rewrite a registration: %+v %v", reg, err)
	}
	if err := os.MkdirAll(oldDir, 0755); err != nil {
		t.Fatal(err)
	}
	if !u.needsRetainedClassic() {
		t.Fatal("an existing old path is ambiguous: preserve Classic")
	}
}
