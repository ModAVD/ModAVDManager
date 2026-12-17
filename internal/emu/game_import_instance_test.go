// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package emu

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func (g *scriptedGuest) ranAll(subs ...string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, s := range g.scripts {
		all := true
		for _, sub := range subs {
			if !strings.Contains(s, sub) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// The same answers the Windows-only flow tests use, kept here so this file
// builds and vets on every host.
const (
	instanceFlowSum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	instanceFlowDF  = "Filesystem 1K-blocks Used Available Use% Mounted on\n/dev/block 100000000 1 99999999 1% /data\n"
)

func TestImportDirection(t *testing.T) {
	classic := func(i int) *avd.Instance { return &avd.Instance{Index: i, Engine: engine.Classic} }
	next := func(i int) *avd.Instance { return &avd.Instance{Index: i, Engine: engine.Next} }
	for _, tc := range []struct {
		name          string
		source, want  *avd.Instance
		code          string
		messageSubstr string
	}{
		{"classic into next", classic(2), next(3), "", ""},
		{"next as source", next(2), next(3), errs.Unsupported, "只能从经典实例导入"},
		{"next as target", classic(2), classic(3), errs.Unsupported, "只能导入到新类型实例"},
		{"same instance", classic(2), classic(2), errs.InvalidArgument, "不能是同一台"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := importDirection(tc.source, tc.want)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if errs.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.messageSubstr) {
				t.Fatalf("got %v, want %s containing %q", err, tc.code, tc.messageSubstr)
			}
		})
	}
}

func TestPlanImportMemory(t *testing.T) {
	const mb = 1 << 20
	sys := host.SystemMemory{TotalPhys: 32 << 30, AvailPhys: 20 << 30, CommitLimit: 40 << 30, Committed: 10 << 30}
	if p := planImportMemory(6144, 6144, false, false, sys); p.NeedMB != 6144+6144+2*importMemoryMarginMB || p.check() != nil {
		t.Fatalf("enough memory: %+v %v", p, p.check())
	}
	// Both already run: nothing more to give them.
	if p := planImportMemory(6144, 6144, true, true, host.SystemMemory{AvailPhys: mb, CommitLimit: mb}); p.NeedMB != 0 || p.check() != nil {
		t.Fatalf("both running: %+v %v", p, p.check())
	}
	// Physical memory short.
	low := sys
	low.AvailPhys = 6 << 30
	err := planImportMemory(6144, 6144, false, false, low).check()
	if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), "14336") || !strings.Contains(err.Error(), "6144") || !strings.Contains(err.Error(), "差 8192") {
		t.Fatalf("physical: %v", err)
	}
	// Commit short (the page file is nearly used up).
	commit := sys
	commit.CommitLimit, commit.Committed = 12<<30, 4<<30
	err = planImportMemory(6144, 6144, false, false, commit).check()
	if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), "可用提交 8192") || !strings.Contains(err.Error(), "差 6144") {
		t.Fatalf("commit: %v", err)
	}
}

func TestImportSpaceError(t *testing.T) {
	if err := importSpaceError("目标实例的数据盘", 5<<30, 5<<30); err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"目标实例的数据盘", "宿主盘"} {
		err := importSpaceError(what, 5<<30, 3<<30)
		if errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), what) ||
			!strings.Contains(err.Error(), "5.0 GB") || !strings.Contains(err.Error(), "3.0 GB") || !strings.Contains(err.Error(), "2.0 GB") {
			t.Fatalf("%s: %v", what, err)
		}
	}
}

// precheckImportDisk reads the target's data space and the host volume and refuses each before a boot.
func TestPrecheckImportDisk(t *testing.T) {
	dir := t.TempDir()
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	avdDir := filepath.Join(r.AvdHome(), root.AvdName(0)+".avd")
	if err := os.MkdirAll(avdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.AvdHome(), root.AvdName(0)+".ini"), []byte("path="+avdDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(avdDir, "config.ini"), []byte("hw.ramSize=4096\ndisk.dataPartition.size=16G\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := avd.Get(r, 0)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: r, Log: logx.Nop()}
	saved := hostDiskFree
	t.Cleanup(func() { hostDiskFree = saved })
	hostDiskFree = func(string) (uint64, error) { return 10 << 30, nil }
	// The data partition is 16 GB (the estimate takes 1 GB off for the file system): 20 GB does not fit.
	if err := m.precheckImportDisk(context.Background(), in, nil, 20<<30, nil); errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), "目标实例的数据盘") {
		t.Fatalf("target disk: %v", err)
	}
	// The target has room, the host volume does not.
	hostDiskFree = func(string) (uint64, error) { return 3 << 30, nil }
	if err := m.precheckImportDisk(context.Background(), in, nil, 5<<30, nil); errs.CodeOf(err) != errs.PrecheckFailed || !strings.Contains(err.Error(), "宿主盘") {
		t.Fatalf("host disk: %v", err)
	}
	hostDiskFree = func(string) (uint64, error) { return 10 << 30, nil }
	if err := m.precheckImportDisk(context.Background(), in, nil, 5<<30, nil); err != nil {
		t.Fatal(err)
	}
}

func TestListImportApps(t *testing.T) {
	apk := "package:/data/app/~~x/com.a-1/base.apk\n"
	g := &scriptedGuest{reply: func(script string) (string, error) {
		switch {
		case strings.Contains(script, "pm list packages -3"):
			return "package:com.a\npackage:com.b\n", nil
		case strings.Contains(script, "nonLocalizedLabel="):
			return "\x1ecom.a\x1fnonLocalizedLabel=Alpha\n\x1ecom.b\x1fnonLocalizedLabel=null\n", nil
		case strings.Contains(script, "pm path --user 0 com.a"):
			return apk, nil
		case strings.Contains(script, "pm path --user 0 com.b"):
			return "package:/data/app/~~x/com.b-1/base.apk\n", nil
		case strings.Contains(script, "echo denied"):
			if strings.Contains(script, "data/com.b") {
				return "denied", nil
			}
			return "open", nil
		case strings.Contains(script, "-mindepth 1 -maxdepth 1") && strings.Contains(script, "data/com.a"):
			return "fresources\x00", nil
		case strings.Contains(script, "-printf '%s"):
			if strings.Contains(script, "/data/app/") {
				return "100", nil
			}
			return "200 0", nil
		case strings.Contains(script, "[ -r \"$p\" ]"):
			return "", nil
		}
		return "", nil
	}}
	apps, err := listImportApps(context.Background(), g.device())
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 2 {
		t.Fatalf("apps=%+v", apps)
	}
	if a := apps[0]; a.Package != "com.a" || a.Name != "Alpha" || a.APKBytes != 100 || a.ResourceBytes != 200 || a.DeniedDirs != 0 {
		t.Fatalf("com.a: %+v", a)
	}
	if a := apps[1]; a.Package != "com.b" || a.Name != "com.b" || a.ResourceBytes != 0 || a.DeniedDirs != 1 {
		t.Fatalf("com.b: %+v", a)
	}
}

func TestInstanceResourceDenialStopsBeforeDestination(t *testing.T) {
	transport := errors.New("offline transport")
	for _, tc := range []struct {
		name, probe  string
		transportErr error
		denied       int
	}{
		{"allowed", "714 0", nil, 0},
		{"pruned synthetic mode 0700 folders", "714 2", nil, 2},
		{"failed transport, not a permission exception", "", transport, 0},
		{"malformed reply is not a permission exception", "714 no", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &scriptedGuest{reply: func(script string) (string, error) {
				if strings.Contains(script, "exec su ") || strings.Contains(script, "chmod ") ||
					strings.Contains(script, "chown ") || strings.Contains(script, "tar ") {
					t.Fatalf("unexpected action in source preflight: %q", script)
				}
				switch {
				case strings.Contains(script, "pm path --user 0 example.game"):
					return "package:/data/app/test/base.apk\n", nil
				case strings.Contains(script, "find '/data/app/test/base.apk'"):
					return "100", nil
				case strings.Contains(script, "echo denied"):
					return "open", nil
				case strings.Contains(script, "-mindepth 1 -maxdepth 1"):
					if strings.Contains(script, "data/example.game") {
						return "dfiles\x00", nil
					}
					return "", nil
				case strings.Contains(script, "-prune"):
					if !strings.Contains(script, "-readable -executable") || !strings.Contains(script, "pipefail") {
						t.Fatalf("missing access and error checks: %q", script)
					}
					return tc.probe, tc.transportErr
				case strings.Contains(script, "[ -r \"$p\" ]"):
					return "", nil
				default:
					t.Fatalf("unexpected source command: %q", script)
					return "", nil
				}
			}}
			// Even a caller carrying a destination identity cannot use
			// that identity to expand source access.
			device := g.device().as(suIdentity{uid: 12345})
			plan, err := planInstanceGame(t.Context(), device, "example.game")
			switch {
			case tc.transportErr != nil:
				if !errors.Is(err, transport) || plan.DeniedDirs != 0 {
					t.Fatalf("transport misclassified: %+v %v", plan, err)
				}
			case tc.probe == "714 no":
				if err == nil || plan.DeniedDirs != 0 {
					t.Fatalf("malformed count misclassified: %+v %v", plan, err)
				}
			case tc.denied != 0:
				if err != nil || len(plan.Resources) != 0 || plan.DeniedDirs != tc.denied {
					t.Fatalf("inaccessible tree entered the archive plan: %+v %v", plan, err)
				}
				res, err := importInstanceGame(t.Context(), importDevice{}, importDevice{}, plan, nil)
				if errs.CodeOf(err) != errs.PrecheckFailed || errs.DetailsOf(err)[errs.Reason] != sourceResourcePermission ||
					res.APKHash != "" || len(res.ResourcesDone) != 0 {
					t.Fatalf("denied plan reached destination: %+v %v", res, err)
				}
			default:
				if err != nil || plan.APKBytes != 100 || plan.ResourceBytes != 714 || plan.DeniedDirs != 0 ||
					len(plan.Resources) != 1 || plan.Resources[0].Path != "/sdcard/Android/data/example.game/files" {
					t.Fatalf("normal plan changed: %+v %v", plan, err)
				}
			}
		})
	}
}

// Run the actual size walk against only files owned by t.TempDir. Windows
// mode bits are not an Android permission fixture; the fake transport test
// above still covers the denial classification and the no-write invariant.
func TestInstanceResourceAccessShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX directory access checks")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no Bash for the Android-compatible pipefail fixture")
	}
	root := t.TempDir()
	hostFind, err := exec.LookPath("gfind")
	if err != nil {
		hostFind, err = exec.LookPath("find")
	}
	if err != nil {
		t.Skip("no host find")
	}
	probe := exec.CommandContext(t.Context(), hostFind, ".", "-maxdepth", "0", "-printf", "")
	probe.Dir = root
	if err := probe.Run(); err != nil {
		t.Skip("host BSD find has no -printf; guest Toybox and GNU find do")
	}
	path := filepath.Join(root, "files")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "public.asset"), []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	deniedPath := filepath.Join(path, "blocked")
	if err := os.Mkdir(deniedPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deniedPath, "synthetic.asset"), []byte("not counted"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(deniedPath, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(deniedPath, 0700) })
	if f, err := os.Open(deniedPath); err == nil {
		_ = f.Close()
		t.Skip("test process can read its denied mode fixture")
	}
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback=%t", fallback), func(t *testing.T) {
			d := importDevice{exec: func(ctx context.Context, args ...string) (string, error) {
				script := strings.Replace(args[len(args)-1], importPublicCD("/sdcard/Android/data/example.game"), "cd .", 1)
				script = `find() {
  if [ "$MODAVD_TEST_FIND_FALLBACK" = true ] && [ "$2" = -maxdepth ]; then return 1; fi
  "$MODAVD_TEST_HOST_FIND" "$@"
}
` + script
				cmd := exec.CommandContext(ctx, bash, "-c", script)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "MODAVD_TEST_HOST_FIND="+hostFind,
					fmt.Sprintf("MODAVD_TEST_FIND_FALLBACK=%t", fallback))
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("read-only fixture: %v: %s", err, out)
				}
				return string(out), nil
			}}
			bytes, denied, err := instanceResourceSize(t.Context(), d, "/sdcard/Android/data/example.game/files")
			if err != nil || bytes != 4 || denied != 1 {
				t.Fatalf("got bytes=%d denied=%d err=%v", bytes, denied, err)
			}
		})
	}
}

// recordStream replaces the adb transfer and records each read/write pair.
func recordStream(t *testing.T, size func(read, write string) int) *[]string {
	t.Helper()
	saved := importStreamFunc
	t.Cleanup(func() { importStreamFunc = saved })
	var pairs []string
	importStreamFunc = func(_ context.Context, _, to importDevice, read, write string, copyData func(io.Writer, io.Reader) error) error {
		pairs = append(pairs, read+"\x00"+write+"\x00"+to.identity.args())
		n := size(read, write)
		if strings.HasPrefix(write, "cat > ") {
			return copyData(io.Discard, bytes.NewReader(make([]byte, n)))
		}
		name, _, _ := strings.Cut(read[strings.Index(read, "tar -cf - './")+len("tar -cf - './"):], "'")
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(n), Mode: 0660, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := w.Write(make([]byte, n)); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		return copyData(io.Discard, &buf)
	}
	return &pairs
}

func importInstanceGuests(t *testing.T) (src, dst *scriptedGuest, apk string) {
	t.Helper()
	apk = "/data/app/~~x/example.game-1/base.apk"
	common := func(script string) (string, bool) {
		switch {
		case strings.Contains(script, "ps -A -o NAME"):
			return "NAME\ninit\nexit:0\n", true
		case strings.Contains(script, "sha256sum"):
			return instanceFlowSum + "  " + apk + "\n", true
		}
		return "", false
	}
	src = &scriptedGuest{reply: func(script string) (string, error) {
		if out, ok := common(script); ok {
			return out, nil
		}
		return "", nil
	}}
	dst = &scriptedGuest{reply: func(script string) (string, error) {
		if out, ok := common(script); ok {
			return out, nil
		}
		switch {
		case strings.Contains(script, "pm list packages -u"):
			return "", nil
		case strings.Contains(script, "pm list packages -U"):
			return "package:example.game uid:10123\n", nil
		case strings.Contains(script, "pm path --user 0 example.game"):
			return "package:" + apk + "\n", nil
		case strings.Contains(script, "pm install-multiple"):
			// The guest's package manager has no adb client subcommand: this must never be sent.
			return "", fmt.Errorf("Unknown command: install-multiple")
		case strings.Contains(script, "pm install"):
			return "Success\n", nil
		case strings.Contains(script, "df -Pk") && !strings.Contains(script, "publish()"):
			return instanceFlowDF, nil
		}
		return "", nil
	}}
	return src, dst, apk
}

func instancePlan(apk string) instanceGamePlan {
	return instanceGamePlan{
		Package: "example.game", Name: "Example",
		APKs: []string{apk}, APKBytes: 100,
		Resources: []instanceResource{
			{Path: "/sdcard/Android/data/example.game/files", Size: 150, Unreadable: 2, UnreadableBytes: 40, Example: "/sdcard/Android/data/example.game/files/tombstone_00"},
			{Path: "/sdcard/Android/obb/example.game/main.obb", Size: 50},
		},
		ResourceBytes: 200, SkippedFiles: 2, SkippedBytes: 40,
		SkippedExample: "/sdcard/Android/data/example.game/files/tombstone_00",
		Overwrite:      true,
	}
}

func TestImportInstanceGameCommands(t *testing.T) {
	pairs := recordStream(t, func(read, write string) int {
		if strings.HasPrefix(write, "cat > ") {
			return 100
		}
		if strings.Contains(read, "/obb/") {
			return 50
		}
		return 150
	})
	src, dst, apk := importInstanceGuests(t)
	res, err := importInstanceGame(context.Background(), src.device(), dst.device(), instancePlan(apk), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.APKHash != "match" || res.APKBytes != 100 || res.ResourceBytes != 200 || res.SkippedFiles != 2 || res.Incomplete {
		t.Fatalf("result=%+v", res)
	}
	if dst.ran("pm install-multiple") {
		t.Fatalf("the guest has no install-multiple: %q", dst.scripts)
	}
	if !dst.ranAll("pm install -R --user 0 --pkg example.game", "/data/local/tmp/.modavd-import.AbCd1234/base.apk") {
		t.Fatalf("no guest install: %q", dst.scripts)
	}
	// The package directory is made as the app, with the shared-storage group, before anything is unpacked.
	if !dst.ranAll("su 10123,10123,9997,1078 sh -c", "mkdir -p", "/sdcard/Android/data/example.game") {
		t.Fatalf("data mkdir: %q", dst.scripts)
	}
	if !dst.ranAll("su 10123,10123,9997,1079 sh -c", "mkdir -p", "/sdcard/Android/obb/example.game") {
		t.Fatalf("obb mkdir: %q", dst.scripts)
	}
	var tarWrites []string
	for _, pair := range *pairs {
		read, rest, _ := strings.Cut(pair, "\x00")
		write, identity, _ := strings.Cut(rest, "\x00")
		if strings.HasPrefix(write, "tar -xomf") {
			tarWrites = append(tarWrites, write)
			if identity != "10123,10123,9997" {
				t.Fatalf("tar unpacked as %q, want the app uid: %s", identity, write)
			}
		}
		if strings.HasPrefix(write, "tar -xomf") && strings.Contains(read, "tombstone") {
			t.Fatalf("unreadable file in the read command: %s", read)
		}
	}
	if len(tarWrites) != 2 {
		t.Fatalf("tar writes=%q", tarWrites)
	}
}

func TestImportInstanceGameSplitAPKsUseOneGuestInstall(t *testing.T) {
	pairs := recordStream(t, func(read, write string) int {
		if strings.HasPrefix(write, "cat > ") {
			return 100
		}
		return 0
	})
	base := "/data/app/~~x/example.game-1/base.apk"
	split := "/data/app/~~x/example.game-1/split_config.arm64.apk"
	sums := map[string]string{
		"base.apk":               strings.Repeat("a", 64),
		"split_config.arm64.apk": strings.Repeat("b", 64),
	}
	hashReply := func(script string) string {
		var out strings.Builder
		for name, sum := range sums {
			if strings.Contains(script, name) {
				fmt.Fprintf(&out, "%s  %s\n", sum, name)
			}
		}
		return out.String()
	}
	common := func(script string) (string, bool) {
		switch {
		case strings.Contains(script, "ps -A -o NAME"):
			return "NAME\ninit\nexit:0\n", true
		case strings.Contains(script, "sha256sum"):
			return hashReply(script), true
		}
		return "", false
	}
	src := &scriptedGuest{reply: func(script string) (string, error) {
		if out, ok := common(script); ok {
			return out, nil
		}
		return "", nil
	}}
	dst := &scriptedGuest{reply: func(script string) (string, error) {
		if out, ok := common(script); ok {
			return out, nil
		}
		switch {
		case strings.Contains(script, "pm list packages -u"):
			return "", nil
		case strings.Contains(script, "pm list packages -U"):
			return "package:example.game uid:10123\n", nil
		case strings.Contains(script, "pm path --user 0 example.game"):
			return "package:" + base + "\npackage:" + split + "\n", nil
		case strings.Contains(script, "pm install-multiple"):
			return "", fmt.Errorf("Unknown command: install-multiple")
		case strings.Contains(script, "pm install"):
			return "Success\n", nil
		}
		return "", nil
	}}
	plan := instanceGamePlan{Package: "example.game", APKs: []string{base, split}, APKBytes: 200}
	res, err := importInstanceGame(context.Background(), src.device(), dst.device(), plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.APKHash != "match" || dst.ran("pm install-multiple") {
		t.Fatalf("result=%+v scripts=%q", res, dst.scripts)
	}
	var installs []string
	for _, pair := range *pairs {
		read, _, _ := strings.Cut(pair, "\x00")
		if strings.Contains(read, "cat ") && strings.Contains(read, "split_config") {
			installs = append(installs, read)
		}
	}
	if len(installs) != 1 {
		t.Fatalf("split APK transferred %d times: %q", len(installs), installs)
	}
	if !dst.ranAll("pm install -R --user 0 --pkg example.game", "/base.apk", "/split_config.arm64.apk") {
		t.Fatalf("not one install of both APKs: %q", dst.scripts)
	}
}

func TestImportInstanceGameCancelOnSecondResourceKeepsFirst(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	saved := importStreamFunc
	t.Cleanup(func() { importStreamFunc = saved })
	importStreamFunc = func(_ context.Context, _, _ importDevice, read, write string, copyData func(io.Writer, io.Reader) error) error {
		if strings.HasPrefix(write, "cat > ") {
			return copyData(io.Discard, bytes.NewReader(make([]byte, 100)))
		}
		if strings.Contains(read, "/obb/") {
			cancel()
			return context.Canceled
		}
		name, _, _ := strings.Cut(read[strings.Index(read, "tar -cf - './")+len("tar -cf - './"):], "'")
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		if err := w.WriteHeader(&tar.Header{Name: name, Size: 150, Mode: 0660, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := w.Write(make([]byte, 150)); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		return copyData(io.Discard, &buf)
	}
	src, dst, apk := importInstanceGuests(t)
	res, err := importInstanceGame(ctx, src.device(), dst.device(), instancePlan(apk), nil)
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("err=%v", err)
	}
	if !res.Incomplete || res.APKHash != "match" || res.Retry != "safe" {
		t.Fatalf("result=%+v", res)
	}
	if !slices.Equal(res.ResourcesDone, []string{"/sdcard/Android/data/example.game/files"}) ||
		!slices.Equal(res.ResourcesLeft, []string{"/sdcard/Android/obb/example.game/main.obb"}) {
		t.Fatalf("resources done=%q left=%q", res.ResourcesDone, res.ResourcesLeft)
	}
	if !dst.ranAll("publish()", "/sdcard/Android/data/example.game/files") || !dst.ran("unstage") {
		t.Fatalf("target state does not match the result: %q", dst.scripts)
	}
}

func TestImportInstanceGameRecordsUnreadable(t *testing.T) {
	pairs := recordStream(t, func(read, write string) int {
		if strings.HasPrefix(write, "cat > ") {
			return 100
		}
		if strings.Contains(read, "/obb/") {
			return 50
		}
		return 150
	})
	src, dst, apk := importInstanceGuests(t)
	res, err := importInstanceGame(context.Background(), src.device(), dst.device(), instancePlan(apk), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.SkippedFiles != 2 || res.SkippedBytes != 40 || !strings.Contains(res.SkippedExample, "tombstone_00") {
		t.Fatalf("result=%+v", res)
	}
	found := false
	for _, pair := range *pairs {
		read, _, _ := strings.Cut(pair, "\x00")
		if strings.Contains(read, "./Android/data/example.game") && strings.Contains(read, "tar -cf -") && strings.Contains(read, "|| [ $? = 1 ]") {
			found = true
		}
	}
	if !found {
		t.Fatalf("unreadable files are not tolerated by the read: %q", *pairs)
	}
}

func TestImportInstanceGameCancelCleansUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	saved := importStreamFunc
	t.Cleanup(func() { importStreamFunc = saved })
	importStreamFunc = func(_ context.Context, _, _ importDevice, _, write string, copyData func(io.Writer, io.Reader) error) error {
		if strings.HasPrefix(write, "cat > ") {
			return copyData(io.Discard, bytes.NewReader(make([]byte, 100)))
		}
		cancel()
		return context.Canceled
	}
	src, dst, apk := importInstanceGuests(t)
	res, err := importInstanceGame(ctx, src.device(), dst.device(), instancePlan(apk), nil)
	if errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("err=%v", err)
	}
	if !res.Incomplete || res.APKHash != "match" || res.Retry != "safe" {
		t.Fatalf("result=%+v", res)
	}
	if len(res.ResourcesDone) != 0 || !slices.Equal(res.ResourcesLeft, []string{"/sdcard/Android/data/example.game/files", "/sdcard/Android/obb/example.game/main.obb"}) {
		t.Fatalf("resources done=%q left=%q", res.ResourcesDone, res.ResourcesLeft)
	}
	if !dst.ran("unstage") || !dst.ran("/sdcard/Android/data/example.game/.modavd-import.AbCd1234") {
		t.Fatalf("resource staging was not cleaned up: %q", dst.scripts)
	}
	if dst.ran("publish()") {
		t.Fatalf("published after a cancel: %q", dst.scripts)
	}
}

// targetInstalled makes the target report the app as installed; reply is the guest's original answer.
func targetInstalled(dst *scriptedGuest) {
	reply := dst.reply
	dst.reply = func(script string) (string, error) {
		if strings.Contains(script, "pm list packages -u") {
			return "package:example.game\n", nil
		}
		return reply(script)
	}
}

// A cancel while the APK hashes are being compared did not establish that the target has a different APK:
// the result must not suggest overwrite, and nothing in the target may be touched.
func TestImportInstanceGameCancelDuringCompareDoesNotSuggestOverwrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, dst, apk := importInstanceGuests(t)
	targetInstalled(dst)
	reply := dst.reply
	dst.reply = func(script string) (string, error) {
		if strings.Contains(script, "sha256sum") {
			cancel()
			return "", context.Canceled
		}
		return reply(script)
	}
	plan := instancePlan(apk)
	plan.Overwrite = false
	res, err := importInstanceGame(ctx, src.device(), dst.device(), plan, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if res.Retry == "overwrite" || res.APKHash == "mismatch" {
		t.Fatalf("an unfinished comparison reads as different: %+v", res)
	}
	if dst.ran("pm install") || dst.ran("tar -") || dst.ran("publish()") || dst.ran("mkdir") || dst.ran("rm ") {
		t.Fatalf("the target was changed: %q", dst.scripts)
	}
}

// The target already has the same APK: it is reused, not installed again.
func TestImportInstanceGameReusesSameAPK(t *testing.T) {
	recordStream(t, func(read, write string) int {
		if strings.HasPrefix(write, "cat > ") {
			return 100
		}
		if strings.Contains(read, "/obb/") {
			return 50
		}
		return 150
	})
	src, dst, apk := importInstanceGuests(t)
	targetInstalled(dst)
	res, err := importInstanceGame(context.Background(), src.device(), dst.device(), instancePlan(apk), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.APKHash != "reused" || res.APKBytes != 0 {
		t.Fatalf("result=%+v", res)
	}
	if dst.ran("pm install") {
		t.Fatalf("the same APK was installed again: %q", dst.scripts)
	}
}

// The target has a different APK: only then does the result ask for overwrite.
func TestImportInstanceGameDifferentAPKSuggestsOverwrite(t *testing.T) {
	src, dst, apk := importInstanceGuests(t)
	targetInstalled(dst)
	reply := dst.reply
	dst.reply = func(script string) (string, error) {
		if strings.Contains(script, "sha256sum") {
			return strings.Repeat("b", 64) + "  " + apk + "\n", nil
		}
		return reply(script)
	}
	plan := instancePlan(apk)
	plan.Overwrite = false
	res, err := importInstanceGame(context.Background(), src.device(), dst.device(), plan, nil)
	if errs.CodeOf(err) != errs.AlreadyExists {
		t.Fatalf("err=%v", err)
	}
	if res.Retry != "overwrite" {
		t.Fatalf("a confirmed difference does not suggest overwrite: %+v", res)
	}
	if dst.ran("pm install") {
		t.Fatalf("the target was changed without overwrite: %q", dst.scripts)
	}
}

// A hash that fails (not a cancel) is not a difference either: the failure is returned and overwrite is not
// suggested.
func TestImportInstanceGameHashFailureDoesNotSuggestOverwrite(t *testing.T) {
	for _, side := range []string{"source", "target"} {
		t.Run(side, func(t *testing.T) {
			src, dst, apk := importInstanceGuests(t)
			targetInstalled(dst)
			hashErr := errors.New("sha256sum: I/O error")
			if side == "source" {
				reply := src.reply
				src.reply = func(script string) (string, error) {
					if strings.Contains(script, "sha256sum") {
						return "", hashErr
					}
					return reply(script)
				}
			} else {
				reply := dst.reply
				dst.reply = func(script string) (string, error) {
					if strings.Contains(script, "sha256sum") {
						return "", hashErr
					}
					return reply(script)
				}
			}
			plan := instancePlan(apk)
			plan.Overwrite = false
			res, err := importInstanceGame(context.Background(), src.device(), dst.device(), plan, nil)
			if !errors.Is(err, hashErr) {
				t.Fatalf("err=%v", err)
			}
			if res.Retry == "overwrite" {
				t.Fatalf("a failed hash suggests overwrite: %+v", res)
			}
			if dst.ran("pm install") || dst.ran("tar -") || dst.ran("publish()") {
				t.Fatalf("the target was changed: %q", dst.scripts)
			}
		})
	}
}

func TestImportInstanceEachContinues(t *testing.T) {
	saved := importInstanceGameFunc
	t.Cleanup(func() { importInstanceGameFunc = saved })
	var seen []string
	importInstanceGameFunc = func(_ context.Context, _, _ importDevice, plan instanceGamePlan, _ func(Progress)) (GameImportResult, error) {
		seen = append(seen, plan.Package)
		if plan.Package == "bad.app" {
			return GameImportResult{Package: plan.Package}, errors.New("boom")
		}
		return GameImportResult{Package: plan.Package}, nil
	}
	m := &Manager{Log: logx.Nop()}
	results := m.importInstanceEach(context.Background(), importDevice{}, importDevice{},
		[]instanceGamePlan{{Package: "bad.app"}, {Package: "good.app"}}, nil)
	if !slices.Equal(seen, []string{"bad.app", "good.app"}) || len(results) != 2 {
		t.Fatalf("seen=%q results=%+v", seen, results)
	}
	if results[0].Error != "boom" || results[1].Error != "" {
		t.Fatalf("results=%+v", results)
	}
	if results[len(results)-1].Notice != ImportInstanceNotice || !strings.Contains(ImportInstanceNotice, "登录") {
		t.Fatalf("notice=%q", results[len(results)-1].Notice)
	}
}
