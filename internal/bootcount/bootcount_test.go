package bootcount

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/errs"
)

// fixture points the package at an own settings folder, a fixed day and a local server; it returns the bodies got.
func fixture(t *testing.T, status int) (string, *[][]byte) {
	t.Helper()
	t.Setenv("MODAVD_REGRESS_MANAGER", "")
	t.Setenv("MODAVD_E2E_INSTANCES", "")
	d := t.TempDir()
	var got [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, b)
		w.WriteHeader(status)
	}))
	oldEndpoint, oldDir, oldNow := endpoint, dir, now
	endpoint, dir = srv.URL, func() string { return d }
	now = func() time.Time { return time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC) }
	active.Store(true)
	t.Cleanup(func() {
		srv.Close()
		active.Store(false)
		endpoint, dir, now = oldEndpoint, oldDir, oldNow
	})
	return d, &got
}

func boot(b Boot) {
	Go(func() (Boot, bool) { return b, true })
	pending.Wait()
}

var sample = Boot{Version: "0.55.2", Android: "17", GPU: "nvidia", Result: OK}

func TestOnlyTheDocumentedFieldsAreSent(t *testing.T) {
	_, got := fixture(t, 200)
	boot(sample)
	if len(*got) != 1 {
		t.Fatalf("%d reports", len(*got))
	}
	lines := bytes.Split(bytes.TrimSpace((*got)[0]), []byte("\n"))
	if len(lines) != 3 {
		t.Fatalf("%d lines", len(lines))
	}
	var event map[string]any
	if err := json.Unmarshal(lines[2], &event); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(event))
	if want := []string{"environment", "event_id", "fingerprint", "level", "message", "platform", "release", "sdk", "tags", "user"}; !slices.Equal(keys, want) {
		t.Fatalf("event has %v", keys)
	}
	tags := event["tags"].(map[string]any)
	keys = slices.Sorted(maps.Keys(tags))
	if want := []string{"android", "arch", "encrypted", "gpu", "result", "system"}; !slices.Equal(keys, want) {
		t.Fatalf("tags are %v", keys)
	}
	user := event["user"].(map[string]any)
	id, err := hex.DecodeString(user["id"].(string))
	wantEnv := development
	if buildinfo.ReleaseBuild {
		wantEnv = production
	}
	if err != nil || len(id) != 16 || len(user) != 2 || user["id"] == event["event_id"] || event["environment"] != wantEnv {
		t.Fatalf("unexpected identity or environment: %v", event)
	}
	if !bytes.Contains(lines[2], []byte(`"geo":{"country_code":"ZZ"}`)) || !bytes.Contains(lines[2], []byte(`"infer_ip":"never"`)) {
		t.Fatalf("Sentry would look up the sender: %s", lines[2])
	}
	if event["release"] != "modavd@0.55.2" || tags["android"] != "17" || tags["encrypted"] != "no" || tags["gpu"] != "nvidia" || tags["result"] != "ok" {
		t.Fatalf("event %v", event)
	}
}

func TestIdentityAcrossVersionsAndOptOut(t *testing.T) {
	d, got := fixture(t, 200)
	next := sample
	next.DevelopmentRoot = true
	boot(next)
	next.Version = "1.0.0"
	now = func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }
	boot(next)
	t.Setenv("MODAVD_REGRESS_MANAGER", "private-path")
	boot(next)
	boot(next)
	if len(*got) != 3 {
		t.Fatalf("got %d reports", len(*got))
	}
	id := func(i int, env string) string {
		t.Helper()
		var event struct {
			Environment string
			User        struct{ ID string }
		}
		body := (*got)[i]
		if err := json.Unmarshal(bytes.Split(body, []byte("\n"))[2], &event); err != nil ||
			event.Environment != env || event.User.ID == "" || bytes.Contains(body, []byte("private-path")) {
			t.Fatalf("unexpected event: %s", body)
		}
		return event.User.ID
	}
	first := id(0, development)
	if id(1, development) != first || id(2, testEnvironment) == first {
		t.Fatal("IDs should persist within an environment only")
	}
	if err := SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{development, testEnvironment} {
		if _, err := os.Stat(idPath(d, env)); !os.IsNotExist(err) {
			t.Fatal("ID remained after opt-out", env, err)
		}
	}
	t.Setenv("MODAVD_REGRESS_MANAGER", "")
	next.Result = errs.Timeout
	boot(next)
	if _, err := os.Stat(idPath(d, development)); !os.IsNotExist(err) {
		t.Fatal("ID recreated while off")
	}
	if err := SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	boot(next)
	if len(*got) != 4 || id(3, development) == first {
		t.Fatal("expected a fresh ID after opt-in")
	}
}

func TestEnvironmentAndConcurrentClaims(t *testing.T) {
	d, _ := fixture(t, 200)
	if environment(true, false) != production || environment(false, false) != development || environment(true, true) != development {
		t.Fatal("wrong release or development environment")
	}
	t.Setenv("MODAVD_E2E_INSTANCES", "private-path")
	if environment(true, false) != testEnvironment || environment(false, true) != testEnvironment {
		t.Fatal("regression runs must take precedence")
	}
	ids := make(chan string, 2)
	for _, result := range []string{OK, errs.Timeout} {
		go func() {
			b := sample
			b.Result = result
			id, err := claim(b, production)
			if err != nil {
				t.Error(err)
			}
			ids <- id
		}()
	}
	first, second := <-ids, <-ids
	if first == "" || first != second {
		t.Fatal("concurrent first claims did not share an ID")
	}
	if _, err := os.Stat(filepath.Join(d, sentDir, "2026-12-21", "android17-encrypted-no-ok")); err != nil {
		t.Fatal("production must retain the old daily marker", err)
	}
	if other, err := claim(sample, development); err != nil || other == first {
		t.Fatal("development and production should be independent", err)
	}
}

func TestDamagedIDIsNeverSent(t *testing.T) {
	d, got := fixture(t, 200)
	if err := os.WriteFile(idPath(d, development), bytes.Repeat([]byte("X"), 32), 0o600); err != nil {
		t.Fatal(err)
	}
	b := sample
	b.DevelopmentRoot = true
	boot(b)
	if len(*got) != 0 {
		t.Fatal("reported with invalid stored identity")
	}
}

func TestOptOutDuringCollection(t *testing.T) {
	d, got := fixture(t, 200)
	Go(func() (Boot, bool) {
		if err := SetEnabled(false); err != nil {
			t.Error(err)
		}
		return sample, true
	})
	pending.Wait()
	if len(*got) != 0 {
		t.Fatal("reported after opt-out")
	}
	if ids, err := filepath.Glob(filepath.Join(d, "boot-count-*.id")); err != nil || len(ids) != 0 {
		t.Fatal("unexpected IDs after opt-out", ids, err)
	}
}

func TestOncePerCombinationAndDay(t *testing.T) {
	d, got := fixture(t, 200)
	// a marker of a version that reported once a month
	if err := os.MkdirAll(filepath.Join(d, sentDir, "2026-12"), 0o755); err != nil {
		t.Fatal(err)
	}
	boot(sample)
	boot(sample)
	newer := sample
	newer.Version = "0.56.0"
	boot(newer)
	if len(*got) != 1 {
		t.Fatalf("same combination: %d reports", len(*got))
	}
	for _, change := range []func(*Boot){
		func(b *Boot) { b.Android = "14" },
		func(b *Boot) { b.Encrypted = true },
		func(b *Boot) { b.Result = errs.Timeout },
		func(b *Boot) { b.Result = errs.HypervisorAccessDenied },
		func(b *Boot) { b.Result = errs.BootResultEmulatorExitedBeforeBoot },
		func(b *Boot) { b.Result = errs.BootResultKernelSUSetupFailed },
		func(b *Boot) { b.Result = errs.BootResultPrecheckDataEncryption },
	} {
		b := sample
		change(&b)
		boot(b)
		boot(b) // same sub-code on the same day is deduplicated
	}
	if len(*got) != 8 {
		t.Fatalf("other combinations: %d reports", len(*got))
	}
	// 07:59 on the 22nd at UTC+8 is still the 21st in UTC
	east := time.FixedZone("", 8*3600)
	now = func() time.Time { return time.Date(2026, 12, 22, 7, 59, 0, 0, east) }
	boot(sample)
	if len(*got) != 8 {
		t.Fatalf("same UTC day: %d reports", len(*got))
	}
	now = func() time.Time { return time.Date(2026, 12, 22, 8, 0, 0, 0, east) }
	boot(sample)
	if len(*got) != 9 {
		t.Fatalf("next day: %d reports", len(*got))
	}
	if days, _ := os.ReadDir(filepath.Join(d, sentDir)); len(days) != 1 || days[0].Name() != "2026-12-22" {
		t.Fatalf("markers left: %v", days)
	}
}

func TestFailedSendIsNotRepeated(t *testing.T) {
	_, got := fixture(t, 503)
	boot(sample)
	boot(sample)
	if len(*got) != 1 {
		t.Fatalf("%d attempts", len(*got))
	}
}

func TestSwitch(t *testing.T) {
	d, got := fixture(t, 200)
	if !Enabled() {
		t.Fatal("off before any choice")
	}
	if err := SetEnabled(false); err != nil || Enabled() {
		t.Fatalf("still on: %v", err)
	}
	boot(sample)
	if len(*got) != 0 {
		t.Fatal("reported while off")
	}
	if err := SetEnabled(true); err != nil || !Enabled() {
		t.Fatalf("still off: %v", err)
	}
	if err := os.WriteFile(filepath.Join(d, settingsFile), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Enabled() {
		t.Fatal("an unreadable choice counts as on")
	}
}

func TestInactiveProcessSendsNothing(t *testing.T) {
	_, got := fixture(t, 200)
	active.Store(false)
	boot(sample)
	if len(*got) != 0 {
		t.Fatal("reported")
	}
}

func TestActivateDoesNothingInATestProgram(t *testing.T) {
	_, got := fixture(t, 200)
	active.Store(false)
	Activate()
	boot(sample)
	if len(*got) != 0 {
		t.Fatal("reported")
	}
}

func TestUnexpectedValuesAreNotSent(t *testing.T) {
	_, got := fixture(t, 200)
	odd := sample
	odd.Android = "custom"
	boot(odd)
	if len(*got) != 0 {
		t.Fatal("reported an unknown Android version")
	}
	odd = sample
	odd.Result = "not_a_known_result"
	boot(odd)
	odd.Result = "../escape"
	boot(odd)
	if len(*got) != 0 {
		t.Fatal("reported an unknown result")
	}
	odd = sample
	odd.Version = "not a version: someone"
	boot(odd)
	if len(*got) != 1 || bytes.Contains((*got)[0], []byte("someone")) {
		t.Fatalf("reports: %s", *got)
	}
}

func TestResult(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, OK},
		{errs.New(errs.InsufficientMemory, "x"), errs.InsufficientMemory},
		{errs.New(errs.Timeout, "x"), errs.Timeout},
		{errs.WithDetail(errs.New(errs.Timeout, "whpx"), errs.Reason, errs.HypervisorAccessDenied), errs.HypervisorAccessDenied},
		{errs.WithDetail(errs.New(errs.LaunchFailed, "whpx"), errs.Reason, errs.HypervisorAccessDenied), errs.HypervisorAccessDenied},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "spawn"), errs.BootResultLaunchSpawnFailed), errs.BootResultLaunchSpawnFailed},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "before"), errs.BootResultEmulatorExitedBeforeBoot), errs.BootResultEmulatorExitedBeforeBoot},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "crash"), errs.BootResultEmulatorCrashedBeforeBoot), errs.BootResultEmulatorCrashedBeforeBoot},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "driver"), errs.GraphicsDriverTooOld), errs.GraphicsDriverTooOld},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "card"), errs.GraphicsCardTooOld), errs.GraphicsCardTooOld},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "setup"), errs.BootResultEmulatorExitedDuringSetup), errs.BootResultEmulatorExitedDuringSetup},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "ksu"), errs.BootResultKernelSUSetupFailed), errs.BootResultKernelSUSetupFailed},
		{errs.New(errs.LaunchFailed, "other"), errs.LaunchFailed},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "bad sub"), "arbitrary_text"), errs.LaunchFailed},
		{errs.WithBootResult(errs.New(errs.LaunchFailed, "cross code"), errs.BootResultPrecheckDisk), errs.LaunchFailed},
		{errs.WithBootResult(errs.New(errs.PrecheckFailed, "path"), errs.BootResultPrecheckPath), errs.BootResultPrecheckPath},
		{errs.WithBootResult(errs.New(errs.PrecheckFailed, "accel"), errs.BootResultPrecheckAcceleration), errs.BootResultPrecheckAcceleration},
		{errs.WithBootResult(errs.New(errs.PrecheckFailed, "disk"), errs.BootResultPrecheckDisk), errs.BootResultPrecheckDisk},
		{errs.WithBootResult(errs.New(errs.PrecheckFailed, "enc"), errs.BootResultPrecheckDataEncryption), errs.BootResultPrecheckDataEncryption},
		{errs.WithBootResult(errs.New(errs.PrecheckFailed, "backing"), errs.BootResultPrecheckDiskBacking), errs.BootResultPrecheckDiskBacking},
		{errs.New(errs.PrecheckFailed, "other"), errs.PrecheckFailed},
		{errs.WithBootResult(errs.New(errs.PrecheckFailed, "bad sub"), "arbitrary_text"), errs.PrecheckFailed},
		{errs.WithBootResult(errs.New(errs.PrecheckFailed, "cross code"), errs.BootResultKernelSUSetupFailed), errs.PrecheckFailed},
		{errors.New("x"), errs.Internal},
		{errs.New(errs.Busy, "x"), ""},
		{errs.New(errs.Canceled, "x"), ""},
		{errs.New(errs.NotFound, "x"), ""},
	} {
		if got := Result(c.err); got != c.want {
			t.Errorf("Result(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestGPUVendor(t *testing.T) {
	for id, want := range map[uint32]string{0x10DE: "nvidia", 0x1002: "amd", 0x8086: "intel", 0x5143: "qualcomm", 0x1234: Other, 0: Unknown} {
		if got := GPUVendor(id); got != want {
			t.Errorf("%#x: %s", id, got)
		}
	}
}
