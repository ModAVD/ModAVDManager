package ui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/update"
)

func TestCLIBackendHelperProcess(t *testing.T) {
	if os.Getenv("MODAVD_TEST_CLI_HELPER") != "1" {
		return
	}
	args := os.Args
	idx := -1
	for i, a := range args {
		if a == "--" {
			idx = i + 1
			break
		}
	}
	if idx < 0 {
		os.Exit(2)
	}
	cliArgs := args[idx:]
	joined := strings.Join(cliArgs, " ")

	if mode := os.Getenv("MODAVD_TEST_CLI_MODE"); mode != "" {
		runCLITestMode(mode, cliArgs)
		return
	}

	if strings.Contains(joined, "fail-busy") {
		fmt.Fprintln(os.Stdout, `{"ok":false,"error":{"code":"busy","message":"instance busy","advice":"wait"}}`)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "新建中 35%：正在准备")
	switch {
	case strings.Contains(joined, " create "):
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true,
			"data": emu.InstanceInfo{
				Index: 2,
				Name:  "mas_2",
				Title: joined,
			},
		})
	case strings.Contains(joined, " start "):
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true,
			"data": emu.StartResult{
				Launched: true,
				Instance: emu.InstanceInfo{Index: 2, Name: "mas_2"},
			},
		})
	case strings.Contains(joined, " stop "):
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true,
			"data": emu.StopResult{
				Index:  2,
				Method: "graceful",
			},
		})
	case strings.Contains(joined, " delete "):
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true,
			"data": emu.DeleteResult{
				Index: 2,
				Name:  "mas_2",
			},
		})
	default:
		fmt.Fprintln(os.Stdout, `{"ok":false,"error":{"code":"usage","message":"unexpected args"}}`)
		os.Exit(2)
	}
	os.Exit(0)
}

func runCLITestMode(mode string, cliArgs []string) {
	if recFile := os.Getenv("MODAVD_TEST_CLI_RECORD"); recFile != "" {
		b, _ := json.Marshal(cliArgs)
		f, err := os.OpenFile(recFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}

	switch mode {
	case "dispatch":
		cmd, subArgs := parseRecordedCmd(cliArgs)
		joined := strings.Join(cliArgs, " ")
		switch cmd {
		case "list":
			writeHelperOK(emu.ListResult{
				RootInfo:  emu.RootInfo{Root: "/tmp/root"},
				Instances: []emu.InstanceInfo{{Index: 2, Name: "mas_2", Status: emu.StatusOnline}},
			})
		case "info":
			writeHelperOK(emu.InstanceInfo{Index: 2, Name: "mas_2", Title: joined})
		case "check":
			writeHelperOK(emu.CheckResult{Ready: true})
		case "shell":
			writeHelperOK(emu.ShellResult{ExitCode: 0, Output: joined})
		case "install":
			writeHelperOK(emu.InstallResult{Index: 2, APK: subArgs[len(subArgs)-1], Package: "com.example"})
		case "clone":
			writeHelperOK(emu.CloneResult{Source: 2, Instance: emu.InstanceInfo{Index: 3, Title: joined}, CopiedBytes: 123})
		case "set":
			writeHelperOK(emu.UpdateResult{Instance: emu.InstanceInfo{Index: 2, Title: joined}, Applied: map[string]any{"title": "ok"}})
		case "device-options":
			writeHelperOK(emu.DeviceOptions{ProfileAvailable: true})
		case "diagnostics-preview":
			writeHelperOK(emu.DiagnosticsPreview{Index: 2, DiagnosticsCleanup: emu.DiagnosticsCleanup{Files: 3, Bytes: 4096}})
		case "free-index":
			if slices.Contains(subArgs, "--count=3") {
				writeHelperOK(map[string]any{"indexes": []int{1, 2, 3}})
			} else {
				writeHelperOK(map[string]any{"index": 4})
			}
		case "create-space-check":
			writeHelperOK(map[string]any{})
		case "start":
			writeHelperOK(emu.StartResult{Launched: true, Instance: emu.InstanceInfo{Index: 2, Title: joined}})
		case "bridge":
			if slices.Contains(subArgs, "check-restart") {
				if os.Getenv("MODAVD_TEST_BRIDGE_BUSY") == "1" {
					fmt.Fprintln(os.Stdout, `{"ok":false,"error":{"code":"busy","message":"bridge restarting","details":{"reason":"starting"}}}`)
					os.Exit(5)
				}
				writeHelperOK(map[string]any{})
			} else {
				writeHelperOK(emu.StartResult{Launched: true, Instance: emu.InstanceInfo{Index: 2}})
			}
		case "stop":
			if slices.Contains(subArgs, "--targets") {
				writeHelperOK(map[string]any{"targets": []int{2, 4}})
			} else {
				writeHelperOK(emu.StopResult{Index: 2, Method: "graceful"})
			}
		case "disk":
			switch subArgs[1] {
			case "details":
				writeHelperOK(emu.DiskDetailsResult{Index: 2, LogicalBytes: 64 << 30})
			case "compact":
				writeHelperOK(emu.DiskCompactResult{Index: 2, FreedBytes: 1024})
			case "reclaim":
				writeHelperOK(emu.DiskReclaimResult{Index: 2, TrimConfirmed: true})
			}
		case "playstore":
			if len(subArgs) >= 3 && subArgs[1] == "check" {
				writeHelperOK(map[string]any{})
			} else if len(subArgs) >= 2 && subArgs[1] == "gsfid" {
				writeHelperOK(emu.PlayStoreGSFIDResult{Index: 2, Decimal: "123456", Hex: "1e240"})
			} else {
				writeHelperOK(emu.PlayStoreResult{Index: 2, Action: subArgs[len(subArgs)-1], Installed: true})
			}
		case "app-root":
			writeHelperOK(emu.AppRootStatus{Index: 2, Setting: "on", Enabled: true})
		case "ksu":
			switch subArgs[1] {
			case "check":
				writeHelperOK(map[string]any{})
			case "modules":
				writeHelperOK(map[string]any{"index": 2, "modules": []emu.KernelSUModule{{ID: "mod1", Name: "Mod 1", Enabled: true}}})
			case "module":
				if subArgs[2] == "install" {
					writeHelperOK(emu.KernelSUModuleInstallResult{Index: 2, Restarted: !slices.Contains(subArgs, "--no-reboot")})
				} else {
					writeHelperOK(emu.KernelSUModuleRemoveResult{Index: 2, ID: subArgs[len(subArgs)-1], Restarted: !slices.Contains(subArgs, "--no-reboot")})
				}
			default:
				writeHelperOK(emu.KernelSUResult{Index: 2, Action: subArgs[len(subArgs)-1], Installed: true})
			}
		case "gles32":
			if subArgs[1] == "check" {
				writeHelperOK(map[string]any{})
			} else {
				writeHelperOK(emu.GLES32Result{Index: 2, Action: subArgs[len(subArgs)-1], State: "on"})
			}
		case "proxy":
			writeHelperOK(emu.AppProxyResult{Index: 2, Enabled: true, Server: "socks5://10.0.2.2:7890", Apps: []string{"a.b"}})
		case "proxy-suggest":
			writeHelperOK(emu.AppProxySuggestion{Server: "socks5://10.0.2.2:7890"})
		case "proxy-probe":
			writeHelperOK(emu.AppProxyProbe{Server: subArgs[len(subArgs)-1], HostAddr: "127.0.0.1:7890"})
		case "bosskey":
			if subArgs[0] == "targets" {
				writeHelperOK(map[string]any{"targets": []emu.BossKeyTarget{{Index: 2, BossKey: "Ctrl+Alt+Shift+2", Windowed: true, PID: 99}}})
			} else {
				writeHelperOK(emu.BossKeyToggle{Key: subArgs[len(subArgs)-1], Visible: true, Instances: []int{2}})
			}
		case "window":
			if subArgs[0] == "show-hidden" {
				writeHelperOK(map[string]any{"instances": []int{2, 3}})
			} else {
				writeHelperOK(map[string]any{"count": 2})
			}
		case "game-sources":
			writeHelperOK([]gamesource.Player{{Source: gamesource.Source{Kind: "mumu", Index: 0}, Name: "MuMu"}})
		case "game-apps":
			if slices.Contains(subArgs, "--names") || slices.Contains(subArgs, "--keep-browse") {
				writeHelperOK([]emu.ImportApp{{Package: "com.game", Name: "Game"}})
			} else {
				writeHelperOK([]string{"com.game"})
			}
		case "game-files":
			writeHelperOK([]emu.ResourceEntry{{Name: "files", Directory: true}})
		case "game-browse-end":
			writeHelperOK(map[string]any{})
		case "game-estimate":
			writeHelperOK(emu.ImportEstimate{Seconds: 42, SpeedFrom: "default"})
		case "import-game":
			writeHelperOK([]emu.GameImportResult{{Package: "com.game", APKBytes: 100}})
		default:
			fmt.Fprintf(os.Stdout, `{"ok":false,"error":{"code":"usage","message":"unexpected cmd: %s"}}`+"\n", cmd)
			os.Exit(2)
		}
	case "details-and-partial":
		cmd, _ := parseRecordedCmd(cliArgs)
		switch cmd {
		case "start":
			fmt.Fprintln(os.Stdout, `{"ok":false,"error":{"code":"launch_failed","message":"boot failed","advice":"check logs","details":{"boot_diag_dir":"C:\\logs\\diag","missing_components":"system-image","reason":"hypervisor_access_denied","instance_status":"starting","qemu_running":"false","instance_exists":"true"}}}`)
			os.Exit(7)
		case "import-game":
			fmt.Fprintln(os.Stdout, `{"ok":false,"data":[{"package":"com.done","apk_bytes":100},{"package":"com.fail","error":"disk full"}],"error":{"code":"internal","message":"import failed"}}`)
			os.Exit(1)
		case "disk":
			fmt.Fprintln(os.Stdout, `{"ok":false,"data":{"index":2,"was_running":true,"trim_confirmed":true},"error":{"code":"canceled","message":"已取消"}}`)
			os.Exit(8)
		case "delete":
			fmt.Fprintln(os.Stdout, `{"ok":false,"data":null,"error":{"code":"busy","message":"locked","details":{"reason":"locked","lock":"delete"}}}`)
			os.Exit(5)
		}
	case "ndjson":
		fmt.Fprintln(os.Stderr, `{"time":"2026-01-01T00:00:00Z","level":"debug","msg":"dbg-line"}`)
		fmt.Fprintln(os.Stderr, `{"time":"2026-01-01T00:00:01Z","level":"info","msg":"info-line","progress":{"step":"boot","done":350,"total":1000,"create_eta":{"end_ms":2000,"total_ms":5000}}}`)
		fmt.Fprintln(os.Stderr, `{"time":"2026-01-01T00:00:02Z","level":"warn","msg":"warn-fallback-msg","progress":{"stage":"copy","percent":62.5,"done_bytes":500,"total_bytes":800,"speed":100,"remaining_seconds":3,"estimate_seconds":10}}`)
		fmt.Fprintln(os.Stderr, `{"time":"2026-01-01T00:00:03Z","level":"error","msg":"err-line"}`)
		fmt.Fprintln(os.Stderr, `复制中 85%：fallback-text`)
		writeHelperOK(emu.StartResult{Launched: true, Instance: emu.InstanceInfo{Index: 2}})
	case "cancel-eof":
		if os.Getenv("MODAVD_CANCEL_ON_EOF") != "1" {
			fmt.Fprintln(os.Stdout, `{"ok":false,"error":{"code":"internal","message":"missing MODAVD_CANCEL_ON_EOF"}}`)
			os.Exit(1)
		}
		_, _ = io.ReadAll(os.Stdin)
		fmt.Fprintln(os.Stdout, `{"ok":false,"error":{"code":"canceled","message":"child canceled on eof"}}`)
		os.Exit(8)
	case "cancel-ignore-eof":
		if runtime.GOOS == "windows" {
			// Under cmd.exe (.cmd test wrapper), killing cmd.Process only terminates cmd.exe;
			// closing inherited pipe FDs in the grandchild ensures Wait unblocks as soon as cmd.exe dies,
			// while cmd.exe itself keeps pipes open until killed by cliCancelKillGrace.
			_ = os.Stdout.Close()
			_ = os.Stderr.Close()
		}
		time.Sleep(600 * time.Millisecond)
		os.Exit(0)
	}
	os.Exit(0)
}

func parseRecordedCmd(cliArgs []string) (string, []string) {
	for i := 0; i < len(cliArgs); i++ {
		a := cliArgs[i]
		if a == "--json" {
			continue
		}
		if a == "--root" {
			i++
			continue
		}
		if strings.HasPrefix(a, "--root=") {
			continue
		}
		return a, cliArgs[i+1:]
	}
	return "", nil
}

func writeHelperOK(data any) {
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"ok":   true,
		"data": data,
	})
}

func makeFakeCLI(t *testing.T, rootDir string) string {
	t.Helper()
	t.Setenv("MODAVD_TEST_CLI_HELPER", "1")
	dir := filepath.Join(rootDir, "tools")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var path string
	var body string
	if runtime.GOOS == "windows" {
		path = filepath.Join(dir, "modavd.cmd")
		body = fmt.Sprintf("@echo off\r\n\"%s\" -test.run=^TestCLIBackendHelperProcess$ -- %%*\r\n", os.Args[0])
	} else {
		path = filepath.Join(dir, "modavd")
		body = fmt.Sprintf("#!/bin/sh\nexec \"%s\" -test.run='^TestCLIBackendHelperProcess$' -- \"$@\"\n", os.Args[0])
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func readRecordedCalls(t *testing.T, recFile string) [][]string {
	t.Helper()
	f, err := os.Open(recFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out [][]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var row []string
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func clearTestBrowseTimers() {
	browseTimersMu.Lock()
	for k, e := range browseTimers {
		if e != nil && e.timer != nil {
			e.timer.Stop()
		}
		delete(browseTimers, k)
	}
	browseTimersMu.Unlock()
}

func TestCLIBackendDelegatesLifecycle(t *testing.T) {
	rootDir := t.TempDir()
	cliPath := makeFakeCLI(t, rootDir)
	b := cliBackend{
		managerBackend: managerBackend{emu.New(&root.Root{Dir: rootDir}, nil)},
		cliPath:        cliPath,
	}

	enc := "none"
	mem := 2048
	cpu := 2
	var gotPct int
	info, err := b.Create(context.Background(), emu.CreateRequest{
		Title:          "demo",
		MemoryMB:       &mem,
		CPU:            &cpu,
		DataEncryption: &enc,
		Progress: func(p emu.Progress) {
			gotPct = p.Percent()
		},
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if info.Index != 2 || !strings.Contains(info.Title, "--data-encryption=none") || !strings.Contains(info.Title, "--memory=2048") {
		t.Fatalf("unexpected Create result: %+v", info)
	}
	if gotPct != 35 {
		t.Fatalf("progress percent = %d; want 35", gotPct)
	}

	sr, err := b.Start(context.Background(), 2, emu.StartOptions{Window: true})
	if err != nil || !sr.Launched {
		t.Fatalf("Start = %+v, %v", sr, err)
	}

	st, err := b.Stop(context.Background(), 2, emu.StopOptions{Force: true})
	if err != nil || st.Method != "graceful" {
		t.Fatalf("Stop = %+v, %v", st, err)
	}

	dr, err := b.Delete(context.Background(), 2)
	if err != nil || dr.Index != 2 {
		t.Fatalf("Delete = %+v, %v", dr, err)
	}

	_, err = b.Create(context.Background(), emu.CreateRequest{Title: "fail-busy"})
	if errs.CodeOf(err) != errs.Busy {
		t.Fatalf("expected errs.Busy, got %v", err)
	}
}

func TestCLIBackendDelegatesAllSubcommands(t *testing.T) {
	t.Cleanup(clearTestBrowseTimers)
	rootDir := t.TempDir()
	cliPath := makeFakeCLI(t, rootDir)
	recFile := filepath.Join(t.TempDir(), "calls.jsonl")
	t.Setenv("MODAVD_TEST_CLI_MODE", "dispatch")
	t.Setenv("MODAVD_TEST_CLI_RECORD", recFile)

	r := &root.Root{Dir: rootDir}
	b := cliBackend{
		managerBackend: managerBackend{emu.New(r, nil)},
		cliPath:        cliPath,
	}
	ctx := context.Background()

	// Kept on managerBackend: Serial & RootInfo must not spawn CLI.
	if s := b.Serial(2); s == "" {
		t.Fatal("expected non-empty Serial")
	}
	if ri := b.RootInfo(); ri.Root != rootDir {
		t.Fatalf("RootInfo().Root = %q, want %q", ri.Root, rootDir)
	}

	// Kept in-process on managerBackend so 3s background pollers do not spawn CLI processes.
	if list, err := b.List(ctx); err != nil || list.Instances == nil || len(list.Instances) != 0 {
		t.Fatalf("List (in-process) = %+v, %v", list, err)
	}
	if info, err := b.Info(ctx, 2); err != nil || info.Index != 2 {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	if ck, err := b.Check(ctx, emu.CheckOptions{MemoryMB: 4096, Refresh: true}); err != nil || !ck.Ready {
		t.Fatalf("Check = %+v, %v", ck, err)
	}
	if sh, err := b.Shell(ctx, 2, "-la", 1500*time.Millisecond); err != nil || !strings.Contains(sh.Output, "--timeout=2 -- -la") {
		t.Fatalf("Shell = %+v, %v", sh, err)
	}
	if ins, err := b.InstallAPK(ctx, 2, "/tmp/-app.apk"); err != nil || ins.APK != "/tmp/-app.apk" {
		t.Fatalf("InstallAPK = %+v, %v", ins, err)
	}
	if cl, err := b.Clone(ctx, 2, emu.CloneRequest{Title: "--fps"}); err != nil || !strings.Contains(cl.Instance.Title, "--title=--fps") {
		t.Fatalf("Clone = %+v, %v", cl, err)
	}
	if _, err := b.Start(ctx, 2, emu.StartOptions{Headless: true, Timeout: 1500 * time.Millisecond, NoBridge: true, Launch: &emu.AppTarget{Package: "a.b", Activity: ".Main"}}); err != nil {
		t.Fatalf("Start = %v", err)
	}
	if rb, err := b.RestoreBridge(ctx, 2); err != nil || !rb.Launched {
		t.Fatalf("RestoreBridge = %+v, %v", rb, err)
	}
	if err := b.CheckBridgeRestart(2); err != nil {
		t.Fatalf("CheckBridgeRestart = %v", err)
	}
	if targets, err := b.StopTargets(ctx); err != nil || !slices.Equal(targets, []int{2, 4}) {
		t.Fatalf("StopTargets = %v, %v", targets, err)
	}
	if idx, err := b.FreeIndex(); err != nil || idx != 4 {
		t.Fatalf("FreeIndex = %d, %v", idx, err)
	}
	if idxs, err := b.FreeIndexes(3); err != nil || !slices.Equal(idxs, []int{1, 2, 3}) {
		t.Fatalf("FreeIndexes = %v, %v", idxs, err)
	}
	if err := b.CreateSpaceError(); err != nil {
		t.Fatalf("CreateSpaceError = %v", err)
	}
	if opts, err := b.DeviceOptions(ctx, 2); err != nil || !opts.ProfileAvailable {
		t.Fatalf("DeviceOptions = %+v, %v", opts, err)
	}
	if prev, err := b.PreviewDiagnostics(ctx, 2); err != nil || prev.Files != 3 {
		t.Fatalf("PreviewDiagnostics = %+v, %v", prev, err)
	}

	// Update validation + all flags.
	gb := 32
	if _, err := b.Update(ctx, 2, emu.UpdateRequest{DataDiskAuto: true, DataPartitionGB: &gb}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("expected InvalidArgument on conflicting DataDiskAuto + DataPartitionGB, got %v", err)
	}
	dpi := 0
	showFPS := true
	smartMem := false
	prof := "pixel"
	sound := avd.SoundWindow
	bossKey := "--fps"
	if up, err := b.Update(ctx, 2, emu.UpdateRequest{
		DPI:                     &dpi,
		DataDiskAuto:            true,
		ShowWindowFPS:           &showFPS,
		DeviceProfile:           &prof,
		SmartMemoryOptimization: &smartMem,
		Sound:                   &sound,
		BossKey:                 &bossKey,
	}); err != nil {
		t.Fatalf("Update = %v", err)
	} else {
		for _, want := range []string{"--dpi=auto", "--data-gb=auto", "--show-window-fps=on", "--device-profile=pixel", "--smart-memory-optimization=off", "--sound=window", "--boss-key=--fps"} {
			if !strings.Contains(up.Instance.Title, want) {
				t.Fatalf("Update args %q missing %q", up.Instance.Title, want)
			}
		}
	}

	if dd, err := b.DiskDetails(ctx, 2); err != nil || dd.LogicalBytes != 64<<30 {
		t.Fatalf("DiskDetails = %+v, %v", dd, err)
	}
	if dc, err := b.DiskCompact(ctx, 2); err != nil || dc.FreedBytes != 1024 {
		t.Fatalf("DiskCompact = %+v, %v", dc, err)
	}
	if dr, err := b.DiskReclaim(ctx, 2, emu.DiskReclaimOptions{Yes: true}); err != nil || !dr.TrimConfirmed {
		t.Fatalf("DiskReclaim = %+v, %v", dr, err)
	}

	if ps, err := b.PlayStore(ctx, 2, "install"); err != nil || !ps.Installed {
		t.Fatalf("PlayStore = %+v, %v", ps, err)
	}
	if err := b.PlayStoreCheck(2, "install"); err != nil {
		t.Fatalf("PlayStoreCheck = %v", err)
	}
	if gsf, err := b.PlayStoreGSFID(ctx, 2); err != nil || gsf.Decimal != "123456" {
		t.Fatalf("PlayStoreGSFID = %+v, %v", gsf, err)
	}
	if ar, err := b.AppRoot(ctx, 2, "status"); err != nil || ar.Setting != "on" || !ar.Enabled {
		t.Fatalf("AppRoot = %+v, %v", ar, err)
	}

	if kr, err := b.KernelSU(ctx, 2, "uninstall", true); err != nil || !kr.Installed {
		t.Fatalf("KernelSU = %+v, %v", kr, err)
	}
	if err := b.KernelSUCheck(2, "modules"); err != nil {
		t.Fatalf("KernelSUCheck = %v", err)
	}
	if mods, err := b.KernelSUModules(ctx, 2); err != nil || len(mods) != 1 || mods[0].ID != "mod1" {
		t.Fatalf("KernelSUModules = %+v, %v", mods, err)
	}
	if ki, err := b.KernelSUInstallModules(ctx, 2, []string{"-a.zip", "b.zip"}, false); err != nil || ki.Restarted {
		t.Fatalf("KernelSUInstallModules = %+v, %v", ki, err)
	}
	if krm, err := b.KernelSURemoveModule(ctx, 2, "-mod", false); err != nil || krm.ID != "-mod" || krm.Restarted {
		t.Fatalf("KernelSURemoveModule = %+v, %v", krm, err)
	}

	if gl, err := b.GLES32(ctx, 2, "on"); err != nil || gl.State != "on" {
		t.Fatalf("GLES32 = %+v, %v", gl, err)
	}
	if err := b.GLES32Check(2, "on"); err != nil {
		t.Fatalf("GLES32Check = %v", err)
	}

	// AppProxy stays in-process on managerBackend so background polling never spawns CLI.
	if _, err := b.AppProxy(ctx, 2); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("AppProxy (in-process) = %v, want not_found", err)
	}
	if _, err := b.SetAppProxy(ctx, 2, appproxy.Change{}); errs.CodeOf(err) != errs.Usage {
		t.Fatalf("expected errs.Usage on empty SetAppProxy, got %v", err)
	}
	enTrue := true
	emptySrv := ""
	emptyApps := []string{}
	if _, err := b.SetAppProxy(ctx, 2, appproxy.Change{
		Enabled: &enTrue,
		Server:  &emptySrv,
		Apps:    &emptyApps,
		Add:     []string{"x.y"},
		Remove:  []string{"z.w"},
	}); err != nil {
		t.Fatalf("SetAppProxy = %v", err)
	}
	// SuggestAppProxy and ProbeAppProxy also work without a Root.
	noRoot := cliBackend{cliPath: cliPath}
	if sg, err := noRoot.SuggestAppProxy(ctx); err != nil || sg.Server == "" {
		t.Fatalf("SuggestAppProxy = %+v, %v", sg, err)
	}
	if pr, err := noRoot.ProbeAppProxy(ctx, "-bad:1080", true); err != nil || pr.Server != "-bad:1080" {
		t.Fatalf("ProbeAppProxy = %+v, %v", pr, err)
	}

	// BossKeyTargets stays in-process on managerBackend so 3s bossLoop never spawns CLI.
	if bkts, err := b.BossKeyTargets(ctx); runtime.GOOS == "windows" {
		if err != nil || bkts == nil || len(bkts) != 0 {
			t.Fatalf("BossKeyTargets (in-process) = %+v, %v", bkts, err)
		}
	} else if errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("BossKeyTargets (in-process) on %s = %v, want unsupported", runtime.GOOS, err)
	}
	if tog, err := b.ToggleBossKey(ctx, "--help"); err != nil || tog.Key != "--help" || !tog.Visible {
		t.Fatalf("ToggleBossKey = %+v, %v", tog, err)
	}
	if shown, err := b.ShowHiddenWindows(ctx); err != nil || !slices.Equal(shown, []int{2, 3}) {
		t.Fatalf("ShowHiddenWindows = %v, %v", shown, err)
	}
	if cnt, err := b.ArrangeWindows(ctx); err != nil || cnt != 2 {
		t.Fatalf("ArrangeWindows = %d, %v", cnt, err)
	}

	// Game import & browsing.
	src := gamesource.Source{Kind: "modavd", Index: 2}
	if pl, err := b.SourcePlayers(ctx, -1); err != nil || len(pl) != 1 {
		t.Fatalf("SourcePlayers = %+v, %v", pl, err)
	}
	if pkgs, err := b.SourcePackages(ctx, gamesource.Source{Kind: "mumu", Index: 0, Install: "main"}); err != nil || !slices.Equal(pkgs, []string{"com.game"}) {
		t.Fatalf("SourcePackages = %v, %v", pkgs, err)
	}
	if apps, err := b.SourceApps(ctx, src, 4); err != nil || len(apps) != 1 {
		t.Fatalf("SourceApps = %+v, %v", apps, err)
	}
	if apps, err := b.BrowseSourceApps(ctx, src, 4); err != nil || len(apps) != 1 {
		t.Fatalf("BrowseSourceApps = %+v, %v", apps, err)
	}
	if files, err := b.SourceFiles(ctx, src, "com.game", "sub", 4); err != nil || len(files) != 1 {
		t.Fatalf("SourceFiles = %+v, %v", files, err)
	}
	if est, err := b.EstimateImportGames(ctx, 4, src, []emu.ImportEstimateGame{{ImportApp: emu.ImportApp{Package: "com.game", APKBytes: 100}}}); err != nil || est.Seconds != 42 {
		t.Fatalf("EstimateImportGames = %+v, %v", est, err)
	}
	if imp, err := b.ImportGames(ctx, 4, src, []emu.ImportGame{{Package: "com.game", Overwrite: true}}, nil); err != nil || len(imp) != 1 {
		t.Fatalf("ImportGames = %+v, %v", imp, err)
	}
	b.EndSourceBrowse(ctx, src)

	calls := readRecordedCalls(t, recFile)
	findCall := func(cmd string) []string {
		for _, c := range calls {
			if got, _ := parseRecordedCmd(c); got == cmd {
				return c
			}
		}
		return nil
	}
	findCallWith := func(cmd, arg string) []string {
		for _, c := range calls {
			if got, _ := parseRecordedCmd(c); got == cmd && slices.Contains(c, arg) {
				return c
			}
		}
		return nil
	}
	if c := findCall("start"); !slices.Contains(c, "--timeout=2") || !slices.Contains(c, "--launch=a.b/.Main") {
		t.Fatalf("unexpected start args: %v", c)
	}
	if c := findCall("ksu"); c == nil {
		t.Fatal("missing ksu call")
	}
	if c := findCallWith("proxy", "--clear"); c == nil || !slices.Contains(c, "on") || !slices.Contains(c, "--apps=") || !slices.Contains(c, "--add=x.y") || !slices.Contains(c, "--remove=z.w") {
		t.Fatalf("unexpected proxy args: %v", c)
	}
	if c := findCall("proxy-probe"); slices.Contains(c, "--root="+rootDir) || !slices.Contains(c, "--udp") {
		t.Fatalf("unexpected proxy-probe args: %v", c)
	}
	if c := findCall("import-game"); c == nil || !slices.Contains(c, "modavd") || !slices.Contains(c, "4") {
		t.Fatalf("unexpected import-game args: %v", c)
	}
}

func TestCLIBackendErrorDetailsAndPartialData(t *testing.T) {
	rootDir := t.TempDir()
	cliPath := makeFakeCLI(t, rootDir)
	t.Setenv("MODAVD_TEST_CLI_MODE", "details-and-partial")
	b := cliBackend{
		managerBackend: managerBackend{emu.New(&root.Root{Dir: rootDir}, nil)},
		cliPath:        cliPath,
	}
	ctx := context.Background()

	_, err := b.Start(ctx, 2, emu.StartOptions{})
	if errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("Start err = %v", err)
	}
	details := errs.DetailsOf(err)
	if details[errs.BootDiagDir] != `C:\logs\diag` ||
		details[errs.MissingComponents] != "system-image" ||
		details[errs.Reason] != errs.HypervisorAccessDenied ||
		details[errs.InstanceStatus] != "starting" ||
		details[errs.QemuRunning] != "false" ||
		details[errs.InstanceExists] != "true" {
		t.Fatalf("unexpected error details: %+v", details)
	}

	partialImp, err := b.ImportGames(ctx, 4, gamesource.Source{Kind: "mumu", Index: 0}, []emu.ImportGame{{Package: "com.done"}}, nil)
	if errs.CodeOf(err) != errs.Internal || len(partialImp) != 2 || partialImp[0].Package != "com.done" || partialImp[1].Error != "disk full" {
		t.Fatalf("ImportGames partial = %+v, err = %v", partialImp, err)
	}

	partialDisk, err := b.DiskReclaim(ctx, 2, emu.DiskReclaimOptions{Yes: true})
	if errs.CodeOf(err) != errs.Canceled || partialDisk == nil || !partialDisk.WasRunning || !partialDisk.TrimConfirmed {
		t.Fatalf("DiskReclaim partial = %+v, err = %v", partialDisk, err)
	}

	// Null data on error keeps result nil for DiskReclaim and preserves lock details.
	_, err = b.Delete(ctx, 2)
	if errs.CodeOf(err) != errs.Busy || errs.DetailsOf(err)[errs.Lock] != "delete" {
		t.Fatalf("Delete err = %v, details = %+v", err, errs.DetailsOf(err))
	}
}

func TestCLIBackendNDJSONStderrLogsAndProgress(t *testing.T) {
	rootDir := t.TempDir()
	cliPath := makeFakeCLI(t, rootDir)
	t.Setenv("MODAVD_TEST_CLI_MODE", "ndjson")

	var mu sync.Mutex
	var logs []string
	lg := logx.New(func(level logx.Level, msg string) {
		mu.Lock()
		logs = append(logs, level.String()+":"+msg)
		mu.Unlock()
	})
	b := cliBackend{
		managerBackend: managerBackend{emu.New(&root.Root{Dir: rootDir}, lg)},
		cliPath:        cliPath,
		log:            lg,
	}

	var progresses []emu.Progress
	_, err := b.Start(context.Background(), 2, emu.StartOptions{
		Progress: func(p emu.Progress) {
			progresses = append(progresses, p)
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	wantLogs := []string{
		"debug:dbg-line",
		"info:info-line",
		"warn:warn-fallback-msg",
		"error:err-line",
		"info:复制中 85%：fallback-text",
	}
	if !slices.Equal(logs, wantLogs) {
		t.Fatalf("logs = %v, want %v", logs, wantLogs)
	}
	if len(progresses) != 3 {
		t.Fatalf("progresses = %+v, want 3 entries", progresses)
	}
	if progresses[0].Step != "boot" || progresses[0].Done != 350 || progresses[0].Total != 1000 ||
		progresses[0].Message != "info-line" || progresses[0].CreateETA.EndMS != 2000 || progresses[0].CreateETA.TotalMS != 5000 {
		t.Fatalf("progresses[0] = %+v", progresses[0])
	}
	if progresses[1].Step != "copy" || progresses[1].Done != 625 || progresses[1].Total != 1000 ||
		progresses[1].Message != "warn-fallback-msg" || progresses[1].DoneBytes != 500 ||
		progresses[1].TotalBytes != 800 || progresses[1].Speed != 100 ||
		progresses[1].Remaining != 3 || progresses[1].Estimate != 10 {
		t.Fatalf("progresses[1] = %+v", progresses[1])
	}
	if progresses[2].Done != 850 || progresses[2].Total != 1000 || progresses[2].Message != "fallback-text" {
		t.Fatalf("progresses[2] = %+v", progresses[2])
	}
}

func TestCLIBackendStopBeforeShutdown(t *testing.T) {
	rootDir := t.TempDir()
	cliPath := makeFakeCLI(t, rootDir)
	recFile := filepath.Join(t.TempDir(), "calls.jsonl")
	t.Setenv("MODAVD_TEST_CLI_MODE", "dispatch")
	t.Setenv("MODAVD_TEST_CLI_RECORD", recFile)

	b := cliBackend{
		managerBackend: managerBackend{emu.New(&root.Root{Dir: rootDir}, nil)},
		cliPath:        cliPath,
	}

	// With BeforeShutdown set, Stop stays in-process so the callback cannot run before locks are held.
	called := false
	_, err := b.Stop(context.Background(), 2, emu.StopOptions{
		BeforeShutdown: func() { called = true },
	})
	if errs.CodeOf(err) != errs.NotFound || called {
		t.Fatalf("Stop with BeforeShutdown on missing instance = %v (code=%s), called=%v; want not_found and called=false", err, errs.CodeOf(err), called)
	}

	// Without BeforeShutdown, Stop still delegates to the CLI.
	res, err := b.Stop(context.Background(), 2, emu.StopOptions{})
	if err != nil || res.Method != "graceful" {
		t.Fatalf("Stop via CLI = %+v, %v", res, err)
	}
}

func TestCLIBackendGracefulCancellationAndKillFallback(t *testing.T) {
	rootDir := t.TempDir()
	cliPath := makeFakeCLI(t, rootDir)
	b := cliBackend{
		managerBackend: managerBackend{emu.New(&root.Root{Dir: rootDir}, nil)},
		cliPath:        cliPath,
	}

	t.Run("pre-canceled context before Start", func(t *testing.T) {
		t.Setenv("MODAVD_TEST_CLI_MODE", "dispatch")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := b.Info(ctx, 2)
		if errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("expected errs.Canceled for pre-canceled ctx, got %v", err)
		}
	})

	t.Run("stdin EOF graceful cancel", func(t *testing.T) {
		t.Setenv("MODAVD_TEST_CLI_MODE", "cancel-eof")
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		_, err := b.Info(ctx, 2)
		if errs.CodeOf(err) != errs.Canceled || !strings.Contains(err.Error(), "child canceled on eof") {
			t.Fatalf("expected child canceled envelope, got %v", err)
		}
	})

	t.Run("kill timer fallback when child ignores EOF", func(t *testing.T) {
		t.Setenv("MODAVD_TEST_CLI_MODE", "cancel-ignore-eof")
		oldGrace := cliCancelKillGrace
		cliCancelKillGrace = 50 * time.Millisecond
		t.Cleanup(func() {
			cliCancelKillGrace = oldGrace
			if runtime.GOOS == "windows" {
				// Let the orphaned cmd.exe grandchild finish its 600ms sleep before go test unlinks ui.test.exe.
				time.Sleep(700 * time.Millisecond)
			}
		})

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := b.Info(ctx, 2)
		if errs.CodeOf(err) != errs.Canceled {
			t.Fatalf("expected errs.Canceled, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
			t.Fatalf("kill fallback took too long: %v", elapsed)
		}
	})
}

func TestCLIBackendBrowseTimers(t *testing.T) {
	t.Cleanup(clearTestBrowseTimers)
	rootDir := t.TempDir()
	cliPath := makeFakeCLI(t, rootDir)
	recFile := filepath.Join(t.TempDir(), "calls.jsonl")
	t.Setenv("MODAVD_TEST_CLI_MODE", "dispatch")
	t.Setenv("MODAVD_TEST_CLI_RECORD", recFile)

	oldDur := browseTimerDuration
	browseTimerDuration = 120 * time.Millisecond
	t.Cleanup(func() { browseTimerDuration = oldDur })

	b1 := cliBackend{managerBackend: managerBackend{emu.New(&root.Root{Dir: rootDir}, nil)}, cliPath: cliPath}
	b2 := cliBackend{managerBackend: managerBackend{emu.New(&root.Root{Dir: rootDir}, nil)}, cliPath: cliPath}

	src2 := gamesource.Source{Kind: "modavd", Index: 2}
	src4 := gamesource.Source{Kind: "modavd", Index: 4}
	ctx := context.Background()

	// Refresh via b1, cancel via b2 (proves shared package-level registry across value instances).
	if _, err := b1.SourceApps(ctx, src2, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.SourceFiles(ctx, src2, "com.game", "", 4); err != nil {
		t.Fatal(err)
	}
	browseTimersMu.Lock()
	has2 := browseTimers[b1.browseKey(src2)] != nil
	browseTimersMu.Unlock()
	if !has2 {
		t.Fatal("expected browse timer for src2")
	}

	b2.EndSourceBrowse(ctx, src2)
	browseTimersMu.Lock()
	still2 := browseTimers[b1.browseKey(src2)] != nil
	browseTimersMu.Unlock()
	if still2 {
		t.Fatal("EndSourceBrowse did not cancel timer")
	}

	// ImportGames cancels timers for BOTH source and modavd:<target>.
	if _, err := b1.BrowseSourceApps(ctx, src2, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := b1.BrowseSourceApps(ctx, src4, -1); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.ImportGames(ctx, 4, src2, []emu.ImportGame{{Package: "com.game"}}, nil); err != nil {
		t.Fatal(err)
	}
	browseTimersMu.Lock()
	nTimers := len(browseTimers)
	browseTimersMu.Unlock()
	if nTimers != 0 {
		t.Fatalf("expected ImportGames to cancel both source and target timers, got %d remaining", nTimers)
	}

	// Timer expiry triggers game-browse-end.
	if _, err := b1.SourceApps(ctx, src2, 4); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		calls := readRecordedCalls(t, recFile)
		endCount := 0
		for _, c := range calls {
			if cmd, _ := parseRecordedCmd(c); cmd == "game-browse-end" {
				endCount++
			}
		}
		if endCount >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for browse timer expiry game-browse-end (count=%d)", endCount)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type blockingPollBackend struct {
	managerBackend
	started  chan struct{}
	canceled chan struct{}
	calls    atomic.Int32
}

func (b *blockingPollBackend) List(ctx context.Context) (*emu.ListResult, error) {
	b.calls.Add(1)
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	close(b.canceled)
	return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
}

func (b *blockingPollBackend) BossKeyTargets(ctx context.Context) ([]emu.BossKeyTarget, error) {
	b.calls.Add(1)
	<-ctx.Done()
	return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
}

func (b *blockingPollBackend) AppProxy(ctx context.Context, i int) (*emu.AppProxyResult, error) {
	b.calls.Add(1)
	<-ctx.Done()
	return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
}

func TestPollerQuiescingAndUpdatePause(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bp := &blockingPollBackend{
		managerBackend: managerBackend{emu.New(r, nil)},
		started:        make(chan struct{}, 1),
		canceled:       make(chan struct{}),
	}
	var inUseDuringUpdate []bool
	s, err := newServer(Options{
		Root:       r,
		token:      "tok",
		newBackend: func(*logx.Logger) backend { return bp },
		Reopen:     &Reopen{Exe: filepath.Join(r.Dir, "ModAVD.exe")},
		prepareUpdate: func(context.Context, *logx.Logger, func(update.Progress)) (*update.Status, error) {
			return &update.Status{
				Updatable:       true,
				CurrentVersion:  "v0.39.0",
				Checked:         true,
				LatestVersion:   "v0.40.0",
				PreparedVersion: "v0.40.0",
			}, nil
		},
		programsInUse: func() ([]string, error) {
			inUseDuringUpdate = append(inUseDuringUpdate, sPollBusy(bp))
			return nil, errors.New("stop before handoff")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.cancel()
		s.hub.closeAll()
		s.jobCancel()
	})

	// Launch refreshInstances in background, wait until inside bp.List.
	done := make(chan struct{})
	go func() {
		s.refreshInstances()
		close(done)
	}()
	<-bp.started

	s.pausePolling()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pausePolling returned before refreshInstances drained")
	}
	select {
	case <-bp.canceled:
	default:
		t.Fatal("pausePolling did not cancel active poll context")
	}

	// While paused, poll methods must not invoke s.poll.
	callsBefore := bp.calls.Load()
	s.refreshInstances()
	s.syncBossKeys()
	s.hub.storeList(&emu.ListResult{Instances: []emu.InstanceInfo{{
		Index:    2,
		Status:   emu.StatusOnline,
		AppProxy: &emu.AppProxySummary{Enabled: true, Apps: 1},
	}}})
	s.checkProxies()
	if bp.calls.Load() != callsBefore {
		t.Fatalf("poller called %d times while paused", bp.calls.Load()-callsBefore)
	}
	s.resumePolling()

	// Verify updateJob pauses polling before beforeStopping/programsInUse and resumes on failure.
	bp2 := &blockingPollBackend{
		managerBackend: managerBackend{emu.New(r, nil)},
		started:        make(chan struct{}, 1),
		canceled:       make(chan struct{}),
	}
	s.poll = bp2
	done2 := make(chan struct{})
	go func() {
		s.refreshInstances()
		close(done2)
	}()
	<-bp2.started

	_, err = s.updateJob(context.Background(), &job{view: jobView{ID: "j1", Kind: kindUpdate, State: stateRunning}}, bp2, nil)
	if err == nil {
		t.Fatal("expected updateJob failure from programsInUse")
	}
	<-done2
	if len(inUseDuringUpdate) != 1 {
		t.Fatalf("expected programsInUse to be called once, got %v", inUseDuringUpdate)
	}
	if s.pollPause.Load() {
		t.Fatal("polling should resume after failed updateJob before handoff")
	}

	// Once handingOff is committed, pausePolling stays active.
	s.handingOff.Store(true)
	s.pausePolling()
	if !s.pollPause.Load() {
		t.Fatal("expected polling to remain paused once handingOff is true")
	}
}

func sPollBusy(bp *blockingPollBackend) bool {
	select {
	case <-bp.canceled:
		return false
	default:
		return true
	}
}

func TestRunDrainsLoopsAndCancelsHTTPBaseContext(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()

	readyCh := make(chan string, 1)
	reqStarted := make(chan struct{})
	reqCanceled := make(chan struct{})
	doneCh := make(chan error, 1)

	go func() {
		doneCh <- Run(runCtx, Options{
			Root:       r,
			IdleExit:   -1,
			OpenWindow: false,
			newBackend: func(*logx.Logger) backend {
				return managerBackend{emu.New(r, nil)}
			},
			Ready: func(baseURL, token string) {
				readyCh <- baseURL + "|" + token
			},
		})
	}()

	var baseURL, tok string
	select {
	case v := <-readyCh:
		parts := strings.SplitN(v, "|", 2)
		baseURL, tok = parts[0], parts[1]
	case <-time.After(5 * time.Second):
		t.Fatal("server did not become ready")
	}

	// Verify SSE / request using BaseContext cancels promptly when Run exits.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", "modavd_ui_0="+tok)
	// Connect using any valid cookie name from token? Let's fetch cookie-free /api/events? No, /api/* checks cookieName().
	// Instead just hit /api/events with the cookie or skip auth? Let's compute cookieName or read it from /?t=tok.
	client := &http.Client{Timeout: 5 * time.Second}
	loginResp, err := client.Get(baseURL + "?t=" + tok)
	if err != nil {
		t.Fatal(err)
	}
	cookies := loginResp.Cookies()
	_ = loginResp.Body.Close()

	go func() {
		evReq, _ := http.NewRequest(http.MethodGet, baseURL+"api/events", nil)
		for _, c := range cookies {
			evReq.AddCookie(c)
		}
		resp, err := (&http.Client{}).Do(evReq)
		if err != nil {
			close(reqCanceled)
			return
		}
		close(reqStarted)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		close(reqCanceled)
	}()

	select {
	case <-reqStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("SSE stream did not start")
	}

	runCancel()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not drain and return promptly")
	}
	select {
	case <-reqCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not close on Run exit")
	}
}
