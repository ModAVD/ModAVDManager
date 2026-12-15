package emu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guest"
	"modavd/internal/playstore"
)

// Replace just the two pins with hashes of tiny test files. The component
// deliberately has no source.properties or APKs for the three services.
func nextStoreFixture(t *testing.T, m *Manager) {
	t.Helper()
	saved := playstore.Files
	t.Cleanup(func() { playstore.Files = saved })
	playstore.Files = slices.Clone(saved)
	if err := os.MkdirAll(m.playStoreDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for k, f := range playstore.Files {
		if f.Name != "Phonesky.apk" && f.Name != "play_store_fsi_cert.der" {
			continue
		}
		data := []byte("fake " + f.Name)
		playstore.Files[k].SHA256 = sha256Hex(data)
		if err := os.WriteFile(filepath.Join(m.playStoreDir(), f.Name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNextPlayStoreLifecycle(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ps := playStoreHooks{results: map[string][]string{
		"install": {playStoreNotWritable, playStoreInstalled}, "status": {playStoreInstalled, playStoreAbsent},
		"uninstall": {playStoreReboot, playStoreGone}, "gsfid": {playStoreOK},
	}, lines: map[string][]string{"gsfid": {"decimal 1234"}}}
	ps.install(t)
	checkArgs := func(writable bool) {
		t.Helper()
		args, err := launchArgsFor(engine.Next, in, 21060, 6144, launchOptions{gpuMode: "host"})
		if err != nil || slices.Contains(args, "-writable-system") != writable || regularFile(bridgeMarker(m.Root, i)) {
			t.Fatalf("writable=%v: %v %v", writable, args, err)
		}
	}
	start := playStoreStart
	playStoreStart = func(m *Manager, ctx context.Context, i int, o StartOptions) (*StartResult, error) {
		checkArgs(true)
		return start(m, ctx, i, o)
	}
	if err := m.PlayStoreCheck(i, "install"); errs.DetailsOf(err)[errs.Reason] != PlayStoreReasonFiles {
		t.Fatalf("missing: %v", err)
	}
	nextStoreFixture(t, m)
	if err := m.PlayStoreCheck(i, "install"); err != nil {
		t.Fatal(err)
	}
	checkArgs(false)
	if len(ps.calls) != 0 {
		t.Fatal(ps.calls)
	}
	res, err := m.PlayStore(ctx, i, "install")
	if err != nil || !res.Installed || !res.Restarted || !res.Stopped || !playStoreInfo(t, m, i) {
		t.Fatalf("install: %+v %v", res, err)
	}
	if want := []string{"start", "script install", "stop", "start", "script install", "stop", "start", "script status", "stop"}; !slices.Equal(ps.calls, want) {
		t.Fatal(ps.calls)
	}
	checkArgs(true)
	if err := os.WriteFile(filepath.Join(m.playStoreDir(), "Phonesky.apk"), []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.PlayStoreCheck(i, "install"); errs.DetailsOf(err)[errs.Reason] != PlayStoreReasonFiles {
		t.Fatalf("damaged: %v", err)
	}
	ps.running = true
	id, err := m.PlayStoreGSFID(ctx, i)
	if err != nil || id.Hex != "4d2" {
		t.Fatalf("gsfid: %+v %v", id, err)
	}
	ps.calls = nil
	res, err = m.PlayStore(ctx, i, "uninstall")
	if err != nil || res.State != playStoreAbsent || !res.Restarted || res.Stopped || m.playStoreWanted(i) {
		t.Fatalf("uninstall: %+v %v", res, err)
	}
	if want := []string{"script uninstall", "stop", "start", "script uninstall", "script status"}; !slices.Equal(ps.calls, want) {
		t.Fatal(ps.calls)
	}
	checkArgs(false)
}

func TestNextPlayStoreRollback(t *testing.T) {
	for _, tc := range []struct {
		result, status   string
		running, partial bool
	}{
		{playStoreNotWritable, "", false, false},
		{playStoreFailure, "", true, false},
		{playStorePartial, "", false, true},
		{"?", "", false, true},
		{playStoreInstalled, playStorePartial, false, true},
	} {
		t.Run(tc.result, func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := nextInstance(t, m)
			nextStoreFixture(t, m)
			ps := playStoreHooks{running: tc.running, results: map[string][]string{"install": {tc.result}, "status": {tc.status}}}
			ps.install(t)
			res, err := m.PlayStore(context.Background(), i, "install")
			if err == nil || res.Stopped == tc.running || strings.Contains(err.Error(), "bridge") {
				t.Fatalf("%+v %v", res, err)
			}
			if tc.running && !slices.Equal(ps.calls, []string{"stop", "start", "script install"}) {
				t.Fatal(ps.calls)
			}
			if tc.result == playStoreNotWritable && len(ps.starts) != 2 {
				t.Fatal(ps.calls)
			}
			if installed, partial := playStoreRecorded(t, m, i); installed || partial != tc.partial || regularFile(nextWritableMarker(avd.Dir(m.Root, i))) != tc.partial {
				t.Fatalf("installed=%v partial=%v calls=%v", installed, partial, ps.calls)
			}
		})
	}
}

func TestNextPlayStoreUninstallInterrupted(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	marker := nextWritableMarker(avd.Dir(m.Root, i))
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.setPlayStoreWanted(i, true); err != nil {
		t.Fatal(err)
	}
	ps := playStoreHooks{results: map[string][]string{
		"uninstall": {playStoreReboot, playStoreNotWritable, playStoreGone},
		"status":    {playStoreAbsent},
	}}
	ps.install(t)
	ctx := context.Background()
	res, err := m.PlayStore(ctx, i, "uninstall")
	if errs.CodeOf(err) != errs.NotReady || errs.DetailsOf(err)[errs.Reason] == PlayStoreReasonNoBridge ||
		!res.Stopped || !regularFile(marker) || !m.playStoreWanted(i) {
		t.Fatalf("interrupted: %+v %v", res, err)
	}
	res, err = m.PlayStore(ctx, i, "uninstall")
	if err != nil || !res.Stopped || regularFile(marker) || m.playStoreWanted(i) {
		t.Fatalf("retry: %+v %v", res, err)
	}
}

func TestNextPlayStorePush(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := nextInstance(t, m)
	nextStoreFixture(t, m)
	var pushes []string
	m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		if j := slices.Index(args, "push"); j >= 0 {
			name := filepath.Base(args[j+1])
			pushes = append(pushes, name)
			if name == "files.txt" {
				b, err := os.ReadFile(args[j+1])
				if err != nil || string(b) != playstore.ManifestFor(playstore.NextFiles()) {
					t.Errorf("manifest %s %v", b, err)
				}
			}
			return 0
		}
		if strings.Contains(strings.Join(args, " "), "/playstore_next.sh install ") {
			fmt.Fprintln(out, "RESULT installed")
			return 0
		}
		return fakeAdbInProcess(ctx, args, out, stderr)
	}
	run, err := m.runPlayStoreScript(context.Background(), i, engine.Next, "install")
	if err != nil || run.Result != playStoreInstalled || !slices.Equal(pushes, []string{guest.PlayStoreNext, "files.txt", "Phonesky.apk", "play_store_fsi_cert.der"}) {
		t.Fatalf("%+v %v pushes=%v", run, err, pushes)
	}
}
