package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/buildinfo"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func buildRealModavdBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	name := "modavd"
	if runtime.GOOS == "windows" {
		name = "modavd.exe"
	}
	outPath := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", outPath, "../..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ../.. failed: %v\n%s", err, out)
	}
	return outPath
}

func copyExecutable(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
	}
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close %s: %v", dst, err)
	}
}

func newRealCLIBackend(t *testing.T, prebuiltBin string) (*root.Root, cliBackend, *[]string) {
	t.Helper()
	rootDir := t.TempDir()
	cliPath := filepath.Join(rootDir, "modavd")
	if runtime.GOOS == "windows" {
		cliPath = filepath.Join(rootDir, "tools", "modavd.exe")
	}
	copyExecutable(t, prebuiltBin, cliPath)

	// Use an isolated portBase and private adb server ports so tests never touch
	// any real instance (including running instance 0 on default ports).
	metaBytes, err := json.MarshalIndent(map[string]any{
		root.MetadataPortBase: 21000,
		"adbServerPort":       21150,
		"scriptAdbServerPort": 21149,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, root.MetadataFile), metaBytes, 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}

	r, err := root.New(rootDir)
	if err != nil {
		t.Fatalf("root.New: %v", err)
	}

	var mu sync.Mutex
	var logs []string
	lg := logx.New(func(level logx.Level, msg string) {
		mu.Lock()
		logs = append(logs, level.String()+":"+msg)
		mu.Unlock()
	})

	b := newDefaultBackend(r, lg)
	cb, ok := b.(cliBackend)
	if !ok {
		t.Fatalf("newDefaultBackend returned %T, want cliBackend", b)
	}
	if cb.cliPath != cliPath {
		t.Fatalf("cliPath = %q, want %q", cb.cliPath, cliPath)
	}
	return r, cb, &logs
}

func seedOfflineInstance(t *testing.T, r *root.Root, index int, engineKind string) {
	t.Helper()
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	name := root.AvdName(index)
	dir := avd.Dir(r, index)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	targetAPI := avd.TargetAPI
	if engineKind == "next" {
		targetAPI = "android-37.0"
	}
	cfg := avd.NewIni()
	for _, kv := range [][2]string{
		{"PlayStore.enabled", "no"},
		{"abi.type", "x86_64"},
		{"avd.id", name},
		{"avd.ini.displayname", name},
		{"avd.ini.encoding", "UTF-8"},
		{"avd.name", name},
		{"disk.dataPartition.size", "32G"},
		{"hw.cpu.arch", "x86_64"},
		{"hw.cpu.ncore", "2"},
		{"hw.lcd.density", "280"},
		{"hw.lcd.height", "1080"},
		{"hw.lcd.vsync", "60"},
		{"hw.lcd.width", "1920"},
		{"hw.ramSize", "4096M"},
		{"target", targetAPI},
	} {
		cfg.Set(kv[0], kv[1])
	}
	if p := root.CurrentPlatform(); (p.Linux() || p.AppleSilicon()) && engineKind == "next" {
		// Next-only hosts expose their own Google Play image and guest ABI.
		cfg.Set("image.sysdir.1", p.SystemImageDir)
		cfg.Set("abi.type", p.GuestABI)
		cfg.Set("hw.cpu.arch", p.GuestArch)
		if p.AppleSilicon() {
			cfg.Set("PlayStore.enabled", "yes")
			cfg.Set("tag.id", "google_apis_playstore")
			cfg.Set("tag.display", "Google Play")
		}
	}
	if err := avd.WriteIni(avd.ConfigPath(r, index), cfg); err != nil {
		t.Fatal(err)
	}

	ini := avd.NewIni()
	ini.Set("avd.ini.encoding", "UTF-8")
	ini.Set("path", dir)
	ini.Set("path.rel", filepath.Join(root.AvdDir, name+".avd"))
	ini.Set("target", targetAPI)
	if err := avd.WriteIni(avd.IniPath(r, index), ini); err != nil {
		t.Fatal(err)
	}

	err := r.EditInstanceMeta(index, func(meta *jsonord.Obj) error {
		meta.Set("memoryMb", jsonord.NewInt(4096))
		meta.Set("initialized", jsonord.NewBool(true))
		if engineKind != "" {
			meta.Set(root.InstanceEngineKey, jsonord.NewString(engineKind))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func startLocalConnectProxy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var buf [256]byte
			_, _ = c.Read(buf[:])
			_, _ = c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			_ = c.Close()
		}
	}()
	return ln.Addr().String()
}

func ptrBool(v bool) *bool    { return &v }
func ptrInt(v int) *int       { return &v }
func ptrStr(v string) *string { return &v }

func TestCLIBackendRealCLIIntegration(t *testing.T) {
	prebuilt := buildRealModavdBinary(t)
	ctx := context.Background()
	lifecycleSupported := root.CurrentPlatform().Supported()

	t.Run("mismatched packaged CLI falls back in process", func(t *testing.T) {
		r, err := root.New(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		cliPath := filepath.Join(r.Dir, "modavd")
		if runtime.GOOS == "windows" {
			cliPath = filepath.Join(r.Dir, "tools", "modavd.exe")
		}
		copyExecutable(t, prebuilt, cliPath)
		old := buildinfo.Version
		buildinfo.Version = "0.0.0-test-manager-different"
		t.Cleanup(func() { buildinfo.Version = old })
		backend := newDefaultBackend(r, nil)
		if _, ok := backend.(managerBackend); !ok {
			t.Fatalf("newDefaultBackend returned %T for a mismatched CLI, want managerBackend", backend)
		}
	})

	t.Run("empty root queries", func(t *testing.T) {
		_, b, _ := newRealCLIBackend(t, prebuilt)

		idx, err := b.FreeIndex()
		if err != nil || idx != 0 {
			t.Fatalf("FreeIndex = (%d, %v), want (0, nil)", idx, err)
		}

		indexes, err := b.FreeIndexes(3)
		if err != nil || !slices.Equal(indexes, []int{0, 1, 2}) {
			t.Fatalf("FreeIndexes(3) = (%v, %v), want ([0 1 2], nil)", indexes, err)
		}

		if _, err := b.FreeIndexes(0); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("FreeIndexes(0) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.InvalidArgument)
		}

		if err := b.CreateSpaceError(); err != nil && errs.CodeOf(err) != errs.PrecheckFailed {
			t.Fatalf("CreateSpaceError unexpected err = %v (code=%s)", err, errs.CodeOf(err))
		}

		chk, err := b.Check(ctx, emu.CheckOptions{Refresh: true})
		if err != nil {
			t.Fatalf("Check failed: %v", err)
		}
		if chk.Ready || len(chk.Items) == 0 {
			t.Fatalf("Check = %+v, want Ready=false and non-empty Items", chk)
		}

		listRes, err := b.List(ctx)
		if lifecycleSupported {
			if err != nil || listRes == nil || listRes.Instances == nil || len(listRes.Instances) != 0 {
				t.Fatalf("List = (%+v, %v), want empty non-nil Instances", listRes, err)
			}
		} else if errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("List on unsupported host err = %v, want %s", err, errs.Unsupported)
		}

		targets, err := b.StopTargets(ctx)
		if lifecycleSupported {
			if err != nil || targets == nil || len(targets) != 0 {
				t.Fatalf("StopTargets = (%v, %v), want empty non-nil slice", targets, err)
			}
		} else if errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("StopTargets on unsupported host err = %v, want %s", err, errs.Unsupported)
		}

		if _, err := b.SourcePlayers(ctx, -1); runtime.GOOS == "windows" {
			if err != nil {
				t.Fatalf("SourcePlayers(-1) failed: %v", err)
			}
		} else if errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("SourcePlayers(-1) on %s err = %v (code=%s), want %s", runtime.GOOS, err, errs.CodeOf(err), errs.Unsupported)
		}

		if err := b.CheckBridgeRestart(0); err != nil {
			t.Fatalf("CheckBridgeRestart(0) failed: %v", err)
		}

		b.EndSourceBrowse(ctx, gamesource.Source{Kind: "modavd", Index: 0})

		bkTargets, err := b.BossKeyTargets(ctx)
		if runtime.GOOS == "windows" {
			if err != nil || bkTargets == nil || len(bkTargets) != 0 {
				t.Fatalf("BossKeyTargets = (%+v, %v), want empty slice", bkTargets, err)
			}
		} else if errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("BossKeyTargets err = %v, want %s", err, errs.Unsupported)
		}

		shown, err := b.ShowHiddenWindows(ctx)
		if runtime.GOOS == "windows" {
			if err != nil || shown == nil || len(shown) != 0 {
				t.Fatalf("ShowHiddenWindows = (%v, %v), want empty slice", shown, err)
			}
		} else if errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("ShowHiddenWindows err = %v, want %s", err, errs.Unsupported)
		}

		arranged, err := b.ArrangeWindows(ctx)
		if runtime.GOOS == "windows" {
			if err != nil || arranged != 0 {
				t.Fatalf("ArrangeWindows = (%d, %v), want (0, nil)", arranged, err)
			}
		} else if errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("ArrangeWindows err = %v, want %s", err, errs.Unsupported)
		}
	})

	t.Run("large import requests stay in process even with packaged CLI selected", func(t *testing.T) {
		r, b, _ := newRealCLIBackend(t, prebuilt)
		seedOfflineInstance(t, r, 0, "next")
		seedOfflineInstance(t, r, 2, "")
		source := gamesource.Source{Kind: "modavd", Index: 2}
		estimates := make([]emu.ImportEstimateGame, 900)
		games := make([]emu.ImportGame, len(estimates))
		for k := range estimates {
			pkg := fmt.Sprintf("fixture.game.validpackage%04d", k)
			estimates[k].ImportApp = emu.ImportApp{Package: pkg, APKBytes: 100, ResourceBytes: 200}
			games[k] = emu.ImportGame{Package: pkg}
		}
		// Estimate and import would each exceed the Windows command line
		// limit. A wrong CLI path makes accidental subprocess use fail
		// deterministically, without executing an emulator.
		for _, v := range []any{estimates, games} {
			raw, err := json.Marshal(v)
			if err != nil || len(raw) <= 32767 {
				t.Fatalf("payload too small: %d bytes, %v", len(raw), err)
			}
		}
		b.cliPath = filepath.Join(r.Dir, "not-the-cli")
		estimate, err := b.EstimateImportGames(ctx, 0, source, estimates)
		wantEstimate, wantErr := b.managerBackend.EstimateImportGames(ctx, 0, source, estimates)
		// Portable hosts can reject the legacy image before it starts. They
		// must return the in-process error, not a child-launch failure.
		if estimate != wantEstimate || (err == nil) != (wantErr == nil) || errs.CodeOf(err) != errs.CodeOf(wantErr) {
			t.Fatalf("large estimate = %+v, %v; want %+v, %v", estimate, err, wantEstimate, wantErr)
		}
		if runtime.GOOS == "windows" && (err != nil || estimate.Bytes != int64(len(estimates)*300)) {
			t.Fatalf("large estimate lost bytes: %+v, %v", estimate, err)
		}
		if _, err := b.ImportGames(ctx, 987, source, games, nil); errs.CodeOf(err) != errs.NotFound && errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("large import did not reach in-process target validation: %v", err)
		}
	})

	t.Run("proxy suggest and probe", func(t *testing.T) {
		_, b, _ := newRealCLIBackend(t, prebuilt)

		t.Setenv("ALL_PROXY", "socks5://127.0.0.1:17890")
		t.Setenv("HTTPS_PROXY", "")
		t.Setenv("HTTP_PROXY", "")
		sg, err := b.SuggestAppProxy(ctx)
		if err != nil {
			t.Fatalf("SuggestAppProxy failed: %v", err)
		}
		if sg.Server != "socks5://10.0.2.2:17890" || len(sg.Notes) == 0 {
			t.Fatalf("SuggestAppProxy = %+v", sg)
		}

		addr := startLocalConnectProxy(t)
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		wantGuestURL := "http://10.0.2.2:" + port
		probe, err := b.ProbeAppProxy(ctx, "http://"+addr, false)
		if err != nil {
			t.Fatalf("ProbeAppProxy failed: %v", err)
		}
		if probe.HostAddr != addr || probe.Kind != "http" || probe.Server != wantGuestURL {
			t.Fatalf("ProbeAppProxy = %+v, want addr=%s kind=http server=%s", probe, addr, wantGuestURL)
		}

		if _, err := b.ProbeAppProxy(ctx, "auto", false); errs.CodeOf(err) != errs.Usage {
			t.Fatalf("ProbeAppProxy(auto) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.Usage)
		}
	})

	t.Run("missing and invalid instance errors", func(t *testing.T) {
		_, b, _ := newRealCLIBackend(t, prebuilt)

		wantLifecycleOrNotFound := errs.NotFound
		if !lifecycleSupported {
			wantLifecycleOrNotFound = errs.Unsupported
		}

		if _, err := b.Info(ctx, 0); errs.CodeOf(err) != wantLifecycleOrNotFound {
			t.Fatalf("Info(0) err = %v (code=%s), want %s", err, errs.CodeOf(err), wantLifecycleOrNotFound)
		}

		if _, err := b.DeviceOptions(ctx, 0); errs.CodeOf(err) != errs.NotFound {
			t.Fatalf("DeviceOptions(0) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.NotFound)
		}

		if _, err := b.DiskDetails(ctx, 0); errs.CodeOf(err) != errs.NotFound {
			t.Fatalf("DiskDetails(0) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.NotFound)
		}

		if _, err := b.Start(ctx, 0, emu.StartOptions{Timeout: 500 * time.Millisecond}); errs.CodeOf(err) != wantLifecycleOrNotFound {
			t.Fatalf("Start(0) err = %v (code=%s), want %s", err, errs.CodeOf(err), wantLifecycleOrNotFound)
		} else {
			var e *errs.Error
			if !errors.As(err, &e) || e.Code != wantLifecycleOrNotFound || e.Message == "" {
				t.Fatalf("Start(0) did not preserve *errs.Error: %#v", err)
			}
		}

		if _, err := b.AppProxy(ctx, 0); errs.CodeOf(err) != errs.NotFound {
			t.Fatalf("AppProxy(0) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.NotFound)
		}
		if _, err := b.AppProxy(ctx, 5); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("AppProxy(5) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.InvalidArgument)
		}

		if _, err := b.SetAppProxy(ctx, 5, appproxy.Change{Enabled: ptrBool(true)}); errs.CodeOf(err) != errs.Unsupported && lifecycleSupported {
			if errs.CodeOf(err) != errs.InvalidArgument {
				t.Fatalf("SetAppProxy(5) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.InvalidArgument)
			}
		} else if !lifecycleSupported && errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("SetAppProxy(5) on unsupported host err = %v, want %s", err, errs.Unsupported)
		}

		if _, err := b.SetAppProxy(ctx, 0, appproxy.Change{Enabled: ptrBool(true)}); errs.CodeOf(err) != wantLifecycleOrNotFound {
			t.Fatalf("SetAppProxy(0) err = %v (code=%s), want %s", err, errs.CodeOf(err), wantLifecycleOrNotFound)
		}

		if err := b.PlayStoreCheck(0, "bogus"); errs.CodeOf(err) != errs.Usage && errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("PlayStoreCheck(0, bogus) err = %v (code=%s), want usage or unsupported", err, errs.CodeOf(err))
		}
		if err := b.KernelSUCheck(0, "bogus"); errs.CodeOf(err) != errs.Usage && errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("KernelSUCheck(0, bogus) err = %v (code=%s), want usage or unsupported", err, errs.CodeOf(err))
		}
		if err := b.GLES32Check(0, "bogus"); errs.CodeOf(err) != errs.Usage && errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("GLES32Check(0, bogus) err = %v (code=%s), want usage or unsupported", err, errs.CodeOf(err))
		}
	})

	t.Run("seeded instance schema flags update and details preservation", func(t *testing.T) {
		r, b, _ := newRealCLIBackend(t, prebuilt)
		seedOfflineInstance(t, r, 0, "next")
		seedOfflineInstance(t, r, 2, "")

		// Conflict validation in Update before/during CLI delegation.
		if _, err := b.Update(ctx, 0, emu.UpdateRequest{DataDiskAuto: true, DataPartitionGB: ptrInt(32)}); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("Update conflict err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.InvalidArgument)
		}

		idx, err := b.FreeIndex()
		if err != nil || idx != 3 {
			t.Fatalf("FreeIndex with 0,2 = (%d, %v), want (3, nil)", idx, err)
		}

		// Querying profiles does not require being able to boot this guest.
		devOpts, err := b.DeviceOptions(ctx, 0)
		if err != nil || devOpts == nil || len(devOpts.DeviceProfiles) == 0 {
			t.Fatalf("DeviceOptions(0) = (%+v, %v), want non-empty profiles", devOpts, err)
		}
		if _, err := b.DeviceOptions(ctx, 2); errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("DeviceOptions(2 classic) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.Unsupported)
		}

		if runtime.GOOS == "windows" {
			// PlayStoreCheck on Next instance 0 preserves code + details["reason"] across CLI.
			err := b.PlayStoreCheck(0, "install")
			if errs.CodeOf(err) != errs.Unsupported {
				t.Fatalf("PlayStoreCheck(0, install) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.Unsupported)
			}
			if reason := errs.DetailsOf(err)[errs.Reason]; reason != "unsupported_guest" {
				t.Fatalf("PlayStoreCheck details = %+v, want reason=unsupported_guest", errs.DetailsOf(err))
			}

			prev, err := b.PreviewDiagnostics(ctx, 0)
			if err != nil || prev.Index != 0 {
				t.Fatalf("PreviewDiagnostics(0) = (%+v, %v), want Index=0", prev, err)
			}
		} else {
			if _, err := b.PreviewDiagnostics(ctx, 0); errs.CodeOf(err) != errs.Unsupported {
				t.Fatalf("PreviewDiagnostics(0) on non-Windows err = %v, want %s", err, errs.Unsupported)
			}
		}

		if !lifecycleSupported {
			return
		}

		info, err := b.Info(ctx, 0)
		if err != nil {
			t.Fatalf("Info(0) failed: %v", err)
		}
		if info.Index != 0 || info.Name != "mas_0" || info.Status != emu.StatusOffline || info.Ports.Console != 21000 {
			t.Fatalf("Info(0) = %+v", info)
		}

		listRes, err := b.List(ctx)
		if err != nil || listRes == nil {
			t.Fatalf("List failed: %v", err)
		}
		wantIndexes := []int{0, 2}
		if p := root.CurrentPlatform(); p.Linux() || p.AppleSilicon() {
			wantIndexes = []int{0} // Classic is not visible on Next-only hosts.
		}
		var indexes []int
		for _, in := range listRes.Instances {
			indexes = append(indexes, in.Index)
		}
		if !slices.Equal(indexes, wantIndexes) {
			t.Fatalf("List indexes = %v, want %v", indexes, wantIndexes)
		}

		// A rejected start preserves structured *errs.Error (code, advice, details).
		startOpts := emu.StartOptions{Headless: true, Timeout: 500 * time.Millisecond}
		wantStartCode := errs.NotReady
		if root.CurrentPlatform().AppleSilicon() {
			// The valid Mac instance is headless-only: a window request is refused
			// independently of installed SDK components.
			startOpts.Headless, startOpts.Window = false, true
			wantStartCode = errs.Unsupported
		}
		_, startErr := b.Start(ctx, 0, startOpts)
		if errs.CodeOf(startErr) != wantStartCode {
			t.Fatalf("Start(0) with %+v err = %v (code=%s), want %s", startOpts, startErr, errs.CodeOf(startErr), wantStartCode)
		}
		var e *errs.Error
		if !errors.As(startErr, &e) || (runtime.GOOS != "darwin" && e.Advice == "") {
			t.Fatalf("Start(0) did not preserve *errs.Error advice: %#v", startErr)
		}
		if runtime.GOOS == "windows" {
			missing := errs.DetailsOf(startErr)[errs.MissingComponents]
			if !strings.Contains(missing, "emulator") || !strings.Contains(missing, "system-image") {
				t.Fatalf("Start(0) missing_components = %q, details = %+v", missing, errs.DetailsOf(startErr))
			}
		}

		// Flag-like title (--fps) verifies --flag=value encoding avoids isOwnFlag rejection.
		upRes, err := b.Update(ctx, 0, emu.UpdateRequest{Title: ptrStr("--fps")})
		if err != nil {
			t.Fatalf("Update(0, title=--fps) failed: %v", err)
		}
		if upRes.Instance.Title != "--fps" {
			t.Fatalf("Update Title = %q, want --fps", upRes.Instance.Title)
		}
		infoAfter, err := b.Info(ctx, 0)
		if err != nil || infoAfter.Title != "--fps" {
			t.Fatalf("Info(0) after Update = (%+v, %v), want Title=--fps", infoAfter, err)
		}

		// Update new flags (--show-window-fps, --device-profile, --smart-memory-optimization).
		if runtime.GOOS != "darwin" {
			upFlags, err := b.Update(ctx, 0, emu.UpdateRequest{
				ShowWindowFPS:           ptrBool(true),
				DeviceProfile:           ptrStr(avd.DefaultDeviceProfile),
				SmartMemoryOptimization: ptrBool(false),
			})
			if err != nil {
				t.Fatalf("Update(0, new flags) failed: %v", err)
			}
			if upFlags.Applied["show_window_fps"] != true || upFlags.Applied["smart_memory_optimization"] != false {
				t.Fatalf("Update(0, new flags) Applied = %+v", upFlags.Applied)
			}
			if _, err := b.Update(ctx, 0, emu.UpdateRequest{SmartMemoryOptimization: ptrBool(true)}); errs.CodeOf(err) != errs.Unsupported {
				t.Fatalf("Update(0, smart_memory=true without Play/KSU) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.Unsupported)
			}
		}

		// Game import is Windows-only.
		if runtime.GOOS == "windows" {
			// SourcePlayers(0) includes Classic instance 2 when target is Next instance 0, and EstimateImportGames estimates offline.
			players, err := b.SourcePlayers(ctx, 0)
			if err != nil {
				t.Fatalf("SourcePlayers(0) failed: %v", err)
			}
			hasClassic2 := slices.ContainsFunc(players, func(p gamesource.Player) bool {
				return p.Source.Kind == "modavd" && p.Source.Index == 2
			})
			if !hasClassic2 {
				t.Fatalf("SourcePlayers(0) = %+v, expected modavd:2", players)
			}
			est, err := b.EstimateImportGames(ctx, 0, gamesource.Source{Kind: "modavd", Index: 2}, []emu.ImportEstimateGame{
				{ImportApp: emu.ImportApp{Package: "com.example.game", APKBytes: 10 << 20, ResourceBytes: 20 << 20}},
			})
			if err != nil || est.Seconds <= 0 {
				t.Fatalf("EstimateImportGames = (%+v, %v), want Seconds > 0", est, err)
			}
		}

		// Next-only hosts expose their stock image, which does not support
		// changing per-app proxy rules. The read-only query still works.
		if p := root.CurrentPlatform(); p.Linux() || p.AppleSilicon() {
			if _, err := b.SetAppProxy(ctx, 0, appproxy.Change{Enabled: ptrBool(true)}); errs.CodeOf(err) != errs.Unsupported {
				t.Fatalf("SetAppProxy(0) on Next-only host err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.Unsupported)
			}
			proxy, err := b.AppProxy(ctx, 0)
			if err != nil || proxy == nil || proxy.Enabled {
				t.Fatalf("AppProxy(0) on Next-only host = (%+v, %v), want proxy off", proxy, err)
			}
			return
		}

		// SetAppProxy / AppProxy round-trip on the classic fixture.
		proxyIdx := 2
		proxyAddr := startLocalConnectProxy(t)
		_, proxyPort, err := net.SplitHostPort(proxyAddr)
		if err != nil {
			t.Fatal(err)
		}
		serverURL := "http://" + proxyAddr
		wantGuestProxyURL := "http://10.0.2.2:" + proxyPort
		setRes, err := b.SetAppProxy(ctx, proxyIdx, appproxy.Change{
			Enabled: ptrBool(true),
			Server:  ptrStr(serverURL),
			Apps:    &[]string{"com.example.game"},
		})
		if err != nil {
			t.Fatalf("SetAppProxy(%d) failed: %v", proxyIdx, err)
		}
		if !setRes.Enabled || setRes.Server != wantGuestProxyURL || !slices.Equal(setRes.Apps, []string{"com.example.game"}) || setRes.Applied != "next_boot" {
			t.Fatalf("SetAppProxy(%d) = %+v, want server=%s", proxyIdx, setRes, wantGuestProxyURL)
		}

		gotProxy, err := b.AppProxy(ctx, proxyIdx)
		if err != nil {
			t.Fatalf("AppProxy(%d) failed: %v", proxyIdx, err)
		}
		if !gotProxy.Enabled || gotProxy.Server != wantGuestProxyURL || !slices.Equal(gotProxy.Apps, []string{"com.example.game"}) {
			t.Fatalf("AppProxy(%d) = %+v, want server=%s", proxyIdx, gotProxy, wantGuestProxyURL)
		}

		added, err := b.SetAppProxy(ctx, proxyIdx, appproxy.Change{
			Add:    []string{"com.example.extra"},
			Remove: []string{"com.example.game"},
		})
		if err != nil {
			t.Fatalf("SetAppProxy(%d) add/remove failed: %v", proxyIdx, err)
		}
		if !slices.Equal(added.Apps, []string{"com.example.extra"}) {
			t.Fatalf("SetAppProxy(%d) add/remove Apps = %v, want [com.example.extra]", proxyIdx, added.Apps)
		}

		cleared, err := b.SetAppProxy(ctx, proxyIdx, appproxy.Change{
			Enabled: ptrBool(false),
			Server:  ptrStr(""),
			Apps:    &[]string{},
		})
		if err != nil {
			t.Fatalf("SetAppProxy(%d) clear failed: %v", proxyIdx, err)
		}
		if cleared.Enabled || cleared.Server != "" || len(cleared.Apps) != 0 || cleared.Applied != "off" {
			t.Fatalf("SetAppProxy(%d) clear = %+v", proxyIdx, cleared)
		}

		if _, err := b.SetAppProxy(ctx, proxyIdx, appproxy.Change{}); errs.CodeOf(err) != errs.Usage {
			t.Fatalf("SetAppProxy(%d, empty) err = %v (code=%s), want %s", proxyIdx, err, errs.CodeOf(err), errs.Usage)
		}
	})

	t.Run("canceled context returns canceled", func(t *testing.T) {
		_, b, _ := newRealCLIBackend(t, prebuilt)
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := b.Info(cctx, 0); errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("Info(canceled) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.Canceled)
		}
	})

	t.Run("real subprocess cancels cleanly on stdin EOF", func(t *testing.T) {
		_, b, _ := newRealCLIBackend(t, prebuilt)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		accepted := make(chan struct{}, 1)
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				select {
				case accepted <- struct{}{}:
				default:
				}
				time.Sleep(10 * time.Second)
				_ = c.Close()
			}
		}()

		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-accepted:
				cancel()
			case <-time.After(5 * time.Second):
			}
		}()
		_, err = b.ProbeAppProxy(cctx, "http://"+ln.Addr().String(), false)
		if errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("ProbeAppProxy(EOF-canceled) err = %v (code=%s), want %s", err, errs.CodeOf(err), errs.Canceled)
		}
	})

	t.Run("action flag injection regression", func(t *testing.T) {
		_, b, _ := newRealCLIBackend(t, prebuilt)
		checkErr := func(name string, err error) {
			t.Helper()
			if err == nil {
				t.Errorf("%s(\"--help\") succeeded with nil error; missing `--` allowed CLI help flag injection", name)
				return
			}
			if code := errs.CodeOf(err); code != errs.Usage && code != errs.Unsupported {
				t.Errorf("%s(\"--help\") code = %s (%v), want %s or %s", name, code, err, errs.Usage, errs.Unsupported)
			}
		}
		checkErr("PlayStoreCheck", b.PlayStoreCheck(0, "--help"))
		checkErr("KernelSUCheck", b.KernelSUCheck(0, "--help"))
		checkErr("GLES32Check", b.GLES32Check(0, "--help"))
		_, psErr := b.PlayStore(ctx, 0, "--help")
		checkErr("PlayStore", psErr)
		_, arErr := b.AppRoot(ctx, 0, "--help")
		checkErr("AppRoot", arErr)
		_, ksuErr := b.KernelSU(ctx, 0, "--help", false)
		checkErr("KernelSU", ksuErr)
		_, glErr := b.GLES32(ctx, 0, "--help")
		checkErr("GLES32", glErr)
	})
}
