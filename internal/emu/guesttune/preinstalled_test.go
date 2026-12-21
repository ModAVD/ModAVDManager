package guesttune

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"modavd/internal/adb"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Tests of the debloat step's platform-free pieces: the manifest, the package-list parsing, the readiness rule
// and the verification's missing list. The commands themselves go through the real entry in the windows-tagged
// tests (afterboot_next_test.go).

// TestNextDebloatManifest: nextDebloatPackages is the classic debloatPackages plus the two Google apps only the
// new engine's manifest carries (Gemini, Personal Safety); the classic list is unchanged.
func TestNextDebloatManifest(t *testing.T) {
	if !slices.Equal(nextDebloatPackages[:len(debloatPackages)], debloatPackages) {
		t.Errorf("nextDebloatPackages does not start with the classic list: %q", nextDebloatPackages)
	}
	for _, pkg := range []string{"com.google.android.apps.bard", "com.google.android.apps.safetyhub"} {
		if !slices.Contains(nextDebloatPackages, pkg) {
			t.Errorf("nextDebloatPackages lacks %s: %q", pkg, nextDebloatPackages)
		}
		if slices.Contains(debloatPackages, pkg) {
			t.Errorf("the classic debloatPackages gained %s: %q", pkg, debloatPackages)
		}
	}
}

// TestNextDebloatPackageSet: the "package:<name>" lines of `pm list packages` output, trimmed; anything else
// (other output, blank lines) is not a package.
func TestNextDebloatPackageSet(t *testing.T) {
	out := "package:com.android.settings\r\n  package:com.google.android.youtube  \r\nnot a package\r\n\r\npackage:com.example.x"
	set := nextDebloatPackageSet(out)
	if len(set) != 3 || !set["com.android.settings"] || !set["com.google.android.youtube"] || !set["com.example.x"] {
		t.Errorf("nextDebloatPackageSet = %v", set)
	}
	if set := nextDebloatPackageSet(""); len(set) != 0 {
		t.Errorf("empty output: %v", set)
	}
}

// fillerSet is a package list of n packages, Settings among them when withSettings.
func fillerSet(n int, withSettings bool) map[string]bool {
	set := map[string]bool{}
	if withSettings {
		set[SettingsPackage] = true
	}
	for k := len(set); k < n; k++ {
		set[fmt.Sprintf("com.modavd.filler%03d", k)] = true
	}
	return set
}

// TestNextDebloatListReady: the readiness rule of waitNextDebloatList — enough packages for the list to be the
// whole image's, Settings in it, and the previous read's set the same (two reads in a row).
func TestNextDebloatListReady(t *testing.T) {
	full := fillerSet(DefaultDebloatPolicy().MinLines+1, true)
	grown := fillerSet(DefaultDebloatPolicy().MinLines+2, true)
	noSettings := fillerSet(DefaultDebloatPolicy().MinLines+1, false)
	short := fillerSet(DefaultDebloatPolicy().MinLines-1, true)
	sameSizeDifferent := fillerSet(DefaultDebloatPolicy().MinLines+1, true)
	sameSizeDifferent["com.example.replace"] = true
	delete(sameSizeDifferent, "com.modavd.filler001")
	for _, tc := range []struct {
		name      string
		set, prev map[string]bool
		want      bool
	}{
		{"the first complete read is not the second yet", full, nil, false},
		{"two identical complete reads", full, full, true},
		{"too few packages", short, short, false},
		{"Settings missing", noSettings, noSettings, false},
		{"the list grew", grown, full, false},
		{"the list shrank", full, grown, false},
		{"same size, different packages", sameSizeDifferent, full, false},
		{"nothing read yet is not ready", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nextDebloatListReady(tc.set, tc.prev, DefaultDebloatPolicy().MinLines); got != tc.want {
				t.Errorf("nextDebloatListReady = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestNextDebloatMissing: the verification's missing list keeps the targets' order and leaves the disabled ones
// out.
func TestNextDebloatMissing(t *testing.T) {
	targets := []string{"b", "a", "c"}
	if got := nextDebloatMissing(targets, map[string]bool{"a": true}); !slices.Equal(got, []string{"b", "c"}) {
		t.Errorf("nextDebloatMissing = %q, want [b c]", got)
	}
	if got := nextDebloatMissing(targets, map[string]bool{"a": true, "b": true, "c": true}); len(got) != 0 {
		t.Errorf("nothing missing: %q", got)
	}
}

func TestNextDebloatUsesOnlyRemainingListInterval(t *testing.T) {
	for _, work := range []time.Duration{0, time.Second, 3 * time.Second} {
		t.Run(work.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				policy := DefaultDebloatPolicy()
				policy.MinLines = 1
				reads := 0
				svc := Service{Log: logx.Nop(), Shell: func(_ context.Context, _ int, cmd string, _ time.Duration) adb.Result {
					if cmd != listPackages {
						t.Fatalf("unexpected command: %q", cmd)
					}
					reads++
					return adb.Result{Out: "package:" + SettingsPackage}
				}}
				start := time.Now()
				finish, cancel := svc.BeginNextDebloat(t.Context(), 0, policy)
				defer cancel()
				if reads != 1 {
					t.Fatalf("initial reads = %d", reads)
				}
				time.Sleep(work) // Bluetooth setup
				if fail := finish(); fail != "" {
					t.Fatal(fail)
				}
				if got, want := time.Since(start), max(work, policy.ListInterval); reads != 2 || got != want {
					t.Fatalf("got %d reads in %v, want 2 in %v", reads, got, want)
				}
			})
		})
	}
}

func TestNextDebloatBatchTimeoutRetriesOnlyMissing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const first, second = "com.google.android.youtube", "com.google.android.gm"
		const disable = "pm disable-user --user 0 "
		const verify = "pm list packages -d --user 0"
		var calls []string
		var disabled string
		svc := Service{Log: logx.Nop(), Shell: func(ctx context.Context, _ int, cmd string, timeout time.Duration) adb.Result {
			calls = append(calls, cmd)
			switch cmd {
			case verify:
				return adb.Result{Out: disabled}
			case disable + first + " ; " + disable + second:
				disabled = "package:" + first
				if timeout == 0 {
					timeout = 30 * time.Second // Manager.shell default
				}
				select {
				case <-time.After(timeout):
				case <-ctx.Done():
				}
				return adb.Result{Code: -1, Out: "timeout"}
			case disable + second:
				disabled += "\npackage:" + second
			default:
				t.Fatalf("unexpected command: %q", cmd)
			}
			return adb.Result{}
		}}
		policy := DefaultDebloatPolicy()
		ctx, cancel := context.WithTimeout(t.Context(), policy.Timeout)
		defer cancel()
		if fail := svc.disableNextPreinstalled(ctx, 0, policy, map[string]bool{first: true, second: true}); fail != "" {
			t.Fatal(fail)
		}
		want := []string{verify, disable + first + " ; " + disable + second, verify, disable + second, verify}
		if !slices.Equal(calls, want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
	})
}

func TestClassicPreinstalledPackageSet(t *testing.T) {
	masDebloat := []string{
		"com.google.android.googlequicksearchbox", "com.google.android.youtube", "com.google.android.apps.youtube.music",
		"com.google.android.gm", "com.google.android.apps.messaging", "com.google.android.dialer",
		"com.google.android.contacts", "com.google.android.apps.photos", "com.google.android.apps.maps",
		"com.google.android.apps.docs", "com.google.android.calendar", "com.google.android.deskclock",
		"com.google.android.apps.wellbeing", "com.google.android.as", "com.google.android.as.oss",
		"com.google.android.projection.gearhead", "com.google.android.marvin.talkback",
		"com.google.android.apps.restore", "com.google.android.feedback",
		"com.google.android.printservice.recommendation", "com.google.android.markup",
	}
	if !reflect.DeepEqual(ClassicPreinstalled(), masDebloat) {
		t.Errorf("debloat list differs from AUTO-MAS DEBLOAT_PACKAGES: %q", ClassicPreinstalled())
	}
}

func TestPreinstalledVersionKeyPersistsLegacyName(t *testing.T) {
	if PreinstalledVersionKey != "nextDebloatVersion" {
		t.Fatalf("PreinstalledVersionKey = %q, want %q", PreinstalledVersionKey, "nextDebloatVersion")
	}
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatalf("root.New: %v", err)
	}
	if err := r.EditInstanceMeta(1, func(meta *jsonord.Obj) error {
		meta.Set("nextDebloatVersion", jsonord.NewInt(PreinstalledVersion))
		return nil
	}); err != nil {
		t.Fatalf("seed legacy metadata: %v", err)
	}
	shellCalls := 0
	svc := Service{
		Root: r,
		Log:  logx.Nop(),
		Shell: func(context.Context, int, string, time.Duration) adb.Result {
			shellCalls++
			return adb.Result{}
		},
	}
	svc.CatchUpPreinstalled(context.Background(), 1, DefaultDebloatPolicy())
	if shellCalls != 0 {
		t.Fatalf("CatchUpPreinstalled ran %d shell commands despite existing nextDebloatVersion record", shellCalls)
	}
	svc.RecordPreinstalledVersion(2)
	meta := r.InstanceMeta(2)
	if v, ok := meta.Get("nextDebloatVersion").Int(); !ok || v != PreinstalledVersion {
		t.Fatalf("recorded nextDebloatVersion = (%d, %v), want (%d, true)", v, ok, PreinstalledVersion)
	}
	if meta.Has("PreinstalledVersion") {
		t.Fatalf("unexpected PreinstalledVersion key written to metadata")
	}
}
