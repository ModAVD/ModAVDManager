// Package bootcount is the only thing ModAVD reports by itself (ModAVD/ModAVD#722): after a boot, the package version,
// the Android version, whether the data disk is encrypted, the kind of host system and processor, the GPU's maker and
// how the boot ended. It decides when the Android 14 and encrypted data disk code can go.
//
// A random ID groups reports for one OS user within one environment. No account names, machine identifiers,
// instance names, paths, games or error messages are sent. Each combination of environment, Android version,
// encryption and outcome is reported at most once per UTC day. A send is tried once
// and its failure is silent. The user switches it off in the manager's settings.
//
// A new field also has to go into the privacy page of the documentation site, in both languages.
package bootcount

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/host"
)

const (
	settingsFile = "boot-count.json"
	sentDir      = "boot-count"
	sendTimeout  = 4 * time.Second

	// The key of a Sentry DSN is public: it can only add events.
	sentryKey = "42f65e082bd9484bdae39c7aaeb3b1fa"
)

// Variables for tests.
var (
	endpoint = "https://o4512610904309760.ingest.us.sentry.io/api/4512641570766848/envelope/"
	dir      = host.UserSettingsDir
	now      = time.Now
)

const (
	OK      = "ok"
	Other   = "other"
	Unknown = "unknown"
)

// failures are the error codes that say a boot went wrong. A refused request (busy, canceled, bad arguments) is not
// a boot and is not counted.
var failures = []string{errs.PrecheckFailed, errs.NotReady, errs.PortConflict, errs.Timeout, errs.LaunchFailed,
	errs.InsufficientMemory, errs.Internal}

// failureSubResults lists the fixed boot-count sub-codes allowed to refine each failure code (ModAVD/ModAVD#798).
var failureSubResults = map[string][]string{
	errs.LaunchFailed: {
		errs.HypervisorAccessDenied,
		errs.GraphicsDriverTooOld,
		errs.GraphicsCardTooOld,
		errs.BootResultLaunchSpawnFailed,
		errs.BootResultEmulatorCrashedBeforeBoot,
		errs.BootResultEmulatorExitedBeforeBoot,
		errs.BootResultEmulatorExitedDuringSetup,
		errs.BootResultKernelSUSetupFailed,
	},
	errs.PrecheckFailed: {
		errs.BootResultPrecheckPath,
		errs.BootResultPrecheckAcceleration,
		errs.BootResultPrecheckDisk,
		errs.BootResultPrecheckDataEncryption,
		errs.BootResultPrecheckDiskBacking,
	},
}

// Result is what to report for a boot that ended with err; "" means it is not counted.
func Result(err error) string {
	if err == nil {
		return OK
	}
	code := errs.CodeOf(err)
	if !slices.Contains(failures, code) {
		return ""
	}
	if (code == errs.LaunchFailed || code == errs.Timeout) &&
		errs.DetailsOf(err)[errs.Reason] == errs.HypervisorAccessDenied {
		return errs.HypervisorAccessDenied
	}
	if sub := errs.BootResultOf(err); sub != "" && slices.Contains(failureSubResults[code], sub) {
		return sub
	}
	return code
}

func validResult(r string) bool {
	if r == OK || slices.Contains(failures, r) {
		return true
	}
	for _, subs := range failureSubResults {
		if slices.Contains(subs, r) {
			return true
		}
	}
	return false
}

// Boot contains the inputs collected by the emulator manager.
type Boot struct {
	Version         string // the ModAVD package, X.Y.Z
	Android         string // "14" or "17"
	Encrypted       bool   // the instance's data disk
	GPU             string // GPUVendor
	Result          string // Result
	DevelopmentRoot bool   // non-default port plan; never send port numbers
}

// GPUVendor is the maker behind a PCI vendor ID.
func GPUVendor(id uint32) string {
	switch id {
	case 0:
		return Unknown
	case 0x10DE:
		return "nvidia"
	case 0x1002, 0x1022:
		return "amd"
	case 0x8086:
		return "intel"
	case 0x5143, 0x4D4F4351:
		return "qualcomm"
	case 0x106B:
		return "apple"
	}
	return Other
}

type settings struct {
	Enabled *bool `json:"enabled"`
}

// Enabled is the user's choice, on until it is switched off. A choice that cannot be read counts as off.
func Enabled() bool {
	d := dir()
	if d == "" {
		return false
	}
	b, err := os.ReadFile(filepath.Join(d, settingsFile))
	if os.IsNotExist(err) {
		return true
	}
	var s settings
	return err == nil && json.Unmarshal(b, &s) == nil && s.Enabled != nil && *s.Enabled
}

// SetEnabled saves the choice for this user of the computer.
func SetEnabled(on bool) error {
	d := dir()
	if d == "" {
		return os.ErrNotExist
	}
	lock, err := countLock(d)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	// If a previous reset failed, never resume with an old ID.
	if on && !Enabled() {
		if err := clearIDs(d); err != nil {
			return err
		}
	}
	b, _ := json.Marshal(settings{Enabled: &on})
	path := filepath.Join(d, settingsFile)
	if err := os.WriteFile(path+".tmp", append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	if !on {
		return clearIDs(d)
	}
	return nil
}

var (
	active  atomic.Bool
	pending sync.WaitGroup
)

// Activate lets this process report. The entry points of modavd and ModAVD call it. Some tests run a whole entry point,
// in the test program or as a child of it, against a made-up emulator: a program built by go test never reports.
func Activate() {
	if !testing.Testing() {
		active.Store(true)
	}
}

// Go reports the boot that collect describes, in the background. collect runs there too, and only when needed.
func Go(collect func() (Boot, bool)) {
	if !active.Load() || !Enabled() {
		return
	}
	pending.Go(func() {
		if b, ok := collect(); ok {
			report(b)
		}
	})
}

// Wait lets a process that is about to exit finish its report; it returns at once when there is none.
func Wait() {
	done := make(chan struct{})
	go func() { pending.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(sendTimeout + time.Second):
	}
}

var versionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func report(b Boot) {
	if !validResult(b.Result) || (b.Android != "14" && b.Android != "17") {
		return
	}
	if !versionRe.MatchString(b.Version) {
		b.Version = Unknown
	}
	env := environment(buildinfo.ReleaseBuild, b.DevelopmentRoot)
	userID, err := claim(b, env)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	_ = send(ctx, b, env, userID)
}

func encryption(on bool) string {
	if on {
		return "yes"
	}
	return "no"
}

// claim takes this day's one report of the combination before it is sent, so that neither a second process nor a
// failed send repeats it. The markers of other days are removed.
// The day is a UTC one, as in Sentry's charts: a computer then adds at most one to a combination's count for a day.
func claim(b Boot, env string) (string, error) {
	d := dir()
	if d == "" {
		return "", os.ErrNotExist
	}
	lock, err := countLock(d)
	if err != nil {
		return "", err
	}
	defer lock.Unlock()
	if !Enabled() {
		return "", os.ErrPermission
	}
	base, day := filepath.Join(d, sentDir), now().UTC().Format("2006-01-02")
	if err := os.MkdirAll(filepath.Join(base, day), 0o755); err != nil {
		return "", err
	}
	name := "android" + b.Android + "-encrypted-" + encryption(b.Encrypted) + "-" + b.Result
	// Preserve the production marker used by older daily builds.
	if env != production {
		name = env + "-" + name
	}
	f, err := os.OpenFile(filepath.Join(base, day, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_ = f.Close()
	if old, err := os.ReadDir(base); err == nil {
		for _, e := range old {
			if e.Name() != day {
				_ = os.RemoveAll(filepath.Join(base, e.Name()))
			}
		}
	}
	return userID(d, env)
}

// envelope is the report as a Sentry envelope. The event ID is random for every report. Sentry would add the sender's
// address, and the country and city it looks up from it, even with storing addresses switched off in the project:
// infer_ip stops the first, and a country of our own (ZZ, unknown) the second.
func envelope(b Boot, env, userID string) ([]byte, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	system, arch := hostSystem()
	eventID := hex.EncodeToString(id[:])
	event := map[string]any{
		"event_id":    eventID,
		"platform":    "other",
		"level":       "info",
		"message":     "boot",
		"fingerprint": []string{"boot"},
		"release":     "modavd@" + b.Version,
		"environment": env,
		"tags": map[string]string{
			"android": b.Android, "encrypted": encryption(b.Encrypted), "system": system, "arch": arch,
			"gpu": b.GPU, "result": b.Result,
		},
		"user": map[string]any{"id": userID, "geo": map[string]string{"country_code": "ZZ"}},
		"sdk":  map[string]any{"name": "modavd.bootcount", "version": "1", "settings": map[string]string{"infer_ip": "never"}},
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	for _, line := range []any{map[string]string{"event_id": eventID}, map[string]string{"type": "event"}, event} {
		if err := enc.Encode(line); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

func send(ctx context.Context, b Boot, env, userID string) error {
	body, err := envelope(b, env, userID)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-sentry-envelope")
	req.Header.Set("User-Agent", download.UserAgent())
	req.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_client=modavd.bootcount/1, sentry_key="+sentryKey)
	resp, err := download.NewHTTPClient(sendTimeout).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK {
		return errs.Newf(errs.Internal, "HTTP %d", resp.StatusCode)
	}
	return nil
}
