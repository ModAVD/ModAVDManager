package emu

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/avd"
	"modavd/internal/bootcount"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/diag"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestStartCountsBootsOnly(t *testing.T) {
	oldBoot, oldCount := startBootedStep, startCountBoot
	t.Cleanup(func() { startBootedStep, startCountBoot = oldBoot, oldCount })
	for name, c := range map[string]struct {
		res  *StartResult
		err  error
		want int
	}{
		"booted":          {&StartResult{Launched: true}, nil, 1},
		"already running": {&StartResult{}, nil, 0},
		"canceled wait":   {nil, context.Canceled, 0},
		"attach failed":   {nil, gameWindowError(), 0},
		"launcher failed": {nil, errs.New(errs.LaunchFailed, "x"), 1},
		"boot failed":     {nil, errs.New(errs.Timeout, "x"), 1},
		"refused":         {nil, errs.New(errs.Busy, "x"), 0},
		"canceled":        {&StartResult{Launched: true}, errs.New(errs.Canceled, "x"), 0},
	} {
		counted := 0
		startCountBoot = func(func() (bootcount.Boot, bool)) { counted++ }
		startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) { return c.res, c.err }
		res, err := (&Manager{Log: logx.Nop()}).Start(t.Context(), 1, StartOptions{})
		if res != c.res || err != c.err {
			t.Errorf("%s: the start's own result changed: %v %v", name, res, err)
		}
		if counted != c.want {
			t.Errorf("%s: counted %d times, want %d", name, counted, c.want)
		}
	}
}

func TestStartReportsRefinedFailureAndKeepsPublicCode(t *testing.T) {
	oldBoot, oldCount := startBootedStep, startCountBoot
	t.Cleanup(func() { startBootedStep, startCountBoot = oldBoot, oldCount })

	dir := t.TempDir()
	whpxLog := filepath.Join(dir, "whpx.log")
	if err := os.WriteFile(whpxLog, []byte("WHPX: Failed to setup partition, hr=80070005\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	otherLog := filepath.Join(dir, "other.log")
	if err := os.WriteFile(otherLog, []byte("ERROR | crash\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := &Manager{Root: &root.Root{Dir: dir}, Log: logx.Nop()}
	spec, ok := engine.For(engine.DefaultForHost())
	if !ok {
		t.Fatal("missing default engine spec for host")
	}
	if err := os.MkdirAll(avd.Dir(m.Root, 1), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.IniPath(m.Root, 1), []byte("path="+avd.Dir(m.Root, 1)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgText := "target=" + spec.TargetAPI + "\nimage.sysdir.1=" + spec.ImageSysdir + "\n"
	if err := os.WriteFile(filepath.Join(avd.Dir(m.Root, 1), "config.ini"), []byte(cfgText), 0o644); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"instances":{"1":{"engine":"` + string(spec.Kind) + `"}}}` + "\n"
	if err := os.WriteFile(m.Root.MetadataPath(), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify real wrapping through startFailure, emuboot.WithAdvice and emubridge.RecoveryError preserves sub-codes.
	beforeBootWrapped := m.startFailure(t.Context(), 1, emuboot.WithAdvice(diag.EmulatorExitedError(1, "1", otherLog), "advice"), string(StatusStarting))
	whpxWrapped := emubridge.RecoveryError(1, diag.EmulatorExitedError(1, "1", whpxLog), "")
	ksuWrapped := m.startFailure(t.Context(), 1, errs.WithBootResult(errs.Wrap(errs.LaunchFailed, errs.New(errs.Internal, "ksud"), "新引擎 KernelSU 初始化失败"), errs.BootResultKernelSUSetupFailed), unknownState)
	setupExitWrapped := errs.WithBootResult(errs.New(errs.LaunchFailed, "开机后设置期间退出"), errs.BootResultEmulatorExitedDuringSetup)
	encWrapped := errs.WithBootResult(errs.New(errs.PrecheckFailed, "system.img 哈希不匹配"), errs.BootResultPrecheckDataEncryption)

	for _, c := range []struct {
		name       string
		err        error
		wantCode   string
		wantResult string
	}{
		{"whpx denied", whpxWrapped, errs.LaunchFailed, errs.HypervisorAccessDenied},
		{"exited before boot", beforeBootWrapped, errs.LaunchFailed, errs.BootResultEmulatorExitedBeforeBoot},
		{"exited during setup", setupExitWrapped, errs.LaunchFailed, errs.BootResultEmulatorExitedDuringSetup},
		{"kernelsu setup", ksuWrapped, errs.LaunchFailed, errs.BootResultKernelSUSetupFailed},
		{"data encryption precheck", encWrapped, errs.PrecheckFailed, errs.BootResultPrecheckDataEncryption},
	} {
		t.Run(c.name, func(t *testing.T) {
			var reported bootcount.Boot
			var ok bool
			startCountBoot = func(collect func() (bootcount.Boot, bool)) {
				reported, ok = collect()
			}
			startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
				return nil, c.err
			}
			_, err := m.Start(t.Context(), 1, StartOptions{})
			if errs.CodeOf(err) != c.wantCode {
				t.Fatalf("public error.code = %q, want %q", errs.CodeOf(err), c.wantCode)
			}
			if !ok || reported.Result != c.wantResult {
				t.Fatalf("reported = (%+v, %v), want result %q", reported, ok, c.wantResult)
			}
		})
	}
}

func TestDataEncryptionAndKeyBackingPrecheckBootResult(t *testing.T) {
	// Unsupported dataEncryption metadata value returns PrecheckFailed with precheck_data_encryption sub-code.
	r := &root.Root{Dir: t.TempDir()}
	m := New(r, logx.Nop())
	metaJSON := `{"instances":{"1":{"engine":"next","` + avd.DataEncryptionKey + `":"invalid-mode"}}}` + "\n"
	if err := os.WriteFile(r.MetadataPath(), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.dataEncryptionSystemImage(t.Context(), &avd.Instance{Index: 1, Engine: engine.Next, Dir: avd.Dir(r, 1)})
	if errs.CodeOf(err) != errs.PrecheckFailed || errs.BootResultOf(err) != errs.BootResultPrecheckDataEncryption || errs.DetailsOf(err) != nil {
		t.Fatalf("dataEncryptionSystemImage: code=%q sub=%q details=%v err=%v", errs.CodeOf(err), errs.BootResultOf(err), errs.DetailsOf(err), err)
	}

	// Missing Next key overlay on an initialized instance returns PrecheckFailed with precheck_disk_backing sub-code
	// on hosts that define the Next engine spec (Windows and Linux).
	if spec, ok := engine.For(engine.Next); ok {
		instDir := avd.Dir(r, 1)
		if err := os.MkdirAll(instDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(avd.IniPath(r, 1), []byte("path="+instDir+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfgText := "target=" + spec.TargetAPI + "\nimage.sysdir.1=" + spec.ImageSysdir + "\n"
		if err := os.WriteFile(filepath.Join(instDir, "config.ini"), []byte(cfgText), 0o644); err != nil {
			t.Fatal(err)
		}
		in, err := avd.Get(r, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(instDir, spec.DataDiskOverlay()), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		err = m.prepareNextKeyDisk(t.Context(), in, spec, false)
		if errs.CodeOf(err) != errs.PrecheckFailed || errs.BootResultOf(err) != errs.BootResultPrecheckDiskBacking || errs.DetailsOf(err) != nil {
			t.Fatalf("prepareNextKeyDisk: code=%q sub=%q details=%v err=%v", errs.CodeOf(err), errs.BootResultOf(err), errs.DetailsOf(err), err)
		}
	}
}

func TestStartBootedSecondRestartBootResult(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	m := New(r, logx.Nop())
	spec, ok := engine.For(engine.DefaultForHost())
	if !ok {
		t.Fatal("missing default engine spec for host")
	}
	instDir := avd.Dir(r, 1)
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avd.IniPath(r, 1), []byte("path="+instDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgText := "target=" + spec.TargetAPI + "\nimage.sysdir.1=" + spec.ImageSysdir + "\n"
	// The fixture must pass host profile validation before the stubbed restart.
	cfgText += "abi.type=" + spec.GuestABI + "\nhw.cpu.arch=" + spec.GuestArch + "\n"
	if tag := spec.ConfigKeys["tag.id"]; tag != "" {
		cfgText += "tag.id=" + tag + "\n"
	}
	if err := os.WriteFile(filepath.Join(instDir, "config.ini"), []byte(cfgText), 0o644); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"instances":{"1":{"engine":"` + string(spec.Kind) + `"}}}` + "\n"
	if err := os.WriteFile(r.MetadataPath(), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	oldStep := startInstanceStep
	t.Cleanup(func() { startInstanceStep = oldStep })
	startInstanceStep = func(*Manager, context.Context, *avd.Instance, StartOptions, time.Time) (*StartResult, error) {
		return &StartResult{Launched: true, nextRestart: true}, nil
	}
	_, err := m.startBooted(t.Context(), 1, StartOptions{nextRestarted: true})
	if errs.CodeOf(err) != errs.LaunchFailed || errs.BootResultOf(err) != errs.BootResultKernelSUSetupFailed || errs.DetailsOf(err) != nil {
		t.Fatalf("startBooted second restart: code=%q sub=%q details=%v err=%v", errs.CodeOf(err), errs.BootResultOf(err), errs.DetailsOf(err), err)
	}
}

func TestBootCountOf(t *testing.T) {
	plain := jsonord.NewObject().Obj()
	plain.Set(avd.DataEncryptionKey, jsonord.NewString(avd.DataEncryptionNone))
	for _, c := range []struct {
		kind engine.Kind
		meta *jsonord.Obj
		want bootcount.Boot
		ok   bool
	}{
		{engine.Classic, nil, bootcount.Boot{Android: "14", Encrypted: true, Result: "ok"}, true},
		{engine.Next, nil, bootcount.Boot{Android: "17", Encrypted: true, Result: "ok"}, true},
		{engine.Next, plain, bootcount.Boot{Android: "17", Result: "ok"}, true},
		{engine.Unknown, nil, bootcount.Boot{Encrypted: true, Result: "ok"}, false},
	} {
		if got, ok := bootCountOf(c.kind, c.meta, "ok"); got != c.want || ok != c.ok {
			t.Errorf("%s: %+v %v", c.kind, got, ok)
		}
	}
}
