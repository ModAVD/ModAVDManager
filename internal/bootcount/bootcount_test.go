package bootcount

import (
	"bytes"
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

	"modavd/internal/errs"
)

// fixture points the package at an own settings folder, a fixed month and a local server; it returns the bodies got.
func fixture(t *testing.T, status int) (string, *[][]byte) {
	t.Helper()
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
	if want := []string{"event_id", "fingerprint", "level", "message", "platform", "release", "sdk", "tags", "user"}; !slices.Equal(keys, want) {
		t.Fatalf("event has %v", keys)
	}
	tags := event["tags"].(map[string]any)
	keys = slices.Sorted(maps.Keys(tags))
	if want := []string{"android", "arch", "encrypted", "gpu", "result", "system"}; !slices.Equal(keys, want) {
		t.Fatalf("tags are %v", keys)
	}
	if !bytes.Contains(lines[2], []byte(`"user":{"geo":{"country_code":"ZZ"}}`)) || !bytes.Contains(lines[2], []byte(`"infer_ip":"never"`)) {
		t.Fatalf("Sentry would look up the sender: %s", lines[2])
	}
	if event["release"] != "modavd@0.55.2" || tags["android"] != "17" || tags["encrypted"] != "no" || tags["gpu"] != "nvidia" || tags["result"] != "ok" {
		t.Fatalf("event %v", event)
	}
}

func TestOncePerCombinationAndMonth(t *testing.T) {
	d, got := fixture(t, 200)
	boot(sample)
	boot(sample)
	newer := sample
	newer.Version = "0.56.0"
	boot(newer)
	if len(*got) != 1 {
		t.Fatalf("same combination: %d reports", len(*got))
	}
	for _, change := range []func(*Boot){
		func(b *Boot) { b.Android = "14" }, func(b *Boot) { b.Encrypted = true }, func(b *Boot) { b.Result = errs.Timeout },
	} {
		b := sample
		change(&b)
		boot(b)
	}
	if len(*got) != 4 {
		t.Fatalf("other combinations: %d reports", len(*got))
	}
	now = func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }
	boot(sample)
	if len(*got) != 5 {
		t.Fatalf("next month: %d reports", len(*got))
	}
	if months, _ := os.ReadDir(filepath.Join(d, sentDir)); len(months) != 1 || months[0].Name() != "2027-01" {
		t.Fatalf("markers left: %v", months)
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
