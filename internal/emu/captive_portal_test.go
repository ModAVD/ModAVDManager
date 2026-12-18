package emu

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/instsettings"
)

func TestCaptivePortalHTTPSURLShellQuoting(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell on PATH")
	}
	url := "https://probe.example.com/a'b;$name()&x"
	cmdline := `settings() { printf '%s\n' "$#:$1:$2:$3:$4"; }; ` + captivePortalHTTPSCommand(url)
	got, err := exec.CommandContext(t.Context(), sh, "-c", cmdline).CombinedOutput()
	want := "4:put:global:captive_portal_https_url:" + url
	if err != nil || strings.TrimSpace(string(got)) != want {
		t.Fatalf("shell args = %q, %v; want %q", got, err, want)
	}
}

func TestSyncCaptivePortalHTTPSURL(t *testing.T) {
	const url = "https://probe.example.com/generate_204"
	read, put := readCaptivePortalHTTPS, captivePortalHTTPSCommand(url)
	reply := func(s string) adb.Result { return adb.Result{Stdout: []byte(s + "\r\n")} }
	for _, tc := range []struct {
		name, url string
		want      probeOutcome
		cmds      []string
		replies   []adb.Result
	}{
		{"unset leaves existing value alone", "", probeUnchanged, nil, nil},
		{"invalid leaves existing value alone", "http://probe.example.com", probeInvalid, nil, nil},
		{"already equal", url, probeUnchanged, []string{read}, []adb.Result{reply(url)}},
		{"unset in guest", url, probeSaved, []string{read, put, read}, []adb.Result{reply("null"), {}, reply(url)}},
		{"replace older pin", url, probeSaved, []string{read, put, read}, []adb.Result{reply("https://old.example.com/204"), {}, reply(url)}},
		{"read denied", url, probeReadFailed, []string{read}, []adb.Result{{Code: 1}}},
		{"read reported failure on stderr", url, probeReadFailed, []string{read}, []adb.Result{{Stderr: "unreadable"}}},
		{"write denied", url, probeWriteFailed, []string{read, put}, []adb.Result{reply("null"), {Code: 1}}},
		{"write reported failure on stderr", url, probeWriteFailed, []string{read, put}, []adb.Result{reply("null"), {Stderr: "not allowed"}}},
		{"write did not stick", url, probeUnconfirmed, []string{read, put, read}, []adb.Result{reply("null"), {}, reply("null")}},
		{"write could not be confirmed", url, probeUnconfirmed, []string{read, put, read}, []adb.Result{reply("null"), {}, {Code: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actual []string
			got := syncCaptivePortalHTTPSURL(t.Context(), tc.url, false, func(cmd string) adb.Result {
				actual = append(actual, cmd)
				if len(actual) > len(tc.replies) {
					t.Fatalf("unexpected extra adb command: %q", cmd)
				}
				return tc.replies[len(actual)-1]
			})
			if got != tc.want || !slices.Equal(actual, tc.cmds) {
				t.Fatalf("outcome %v, adb commands %q; want %v and %q", got, actual, tc.want, tc.cmds)
			}
		})
	}
}

func TestSyncCaptivePortalHTTPSURLHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got := syncCaptivePortalHTTPSURL(ctx, "https://probe.example.com/generate_204", false, func(cmd string) adb.Result {
		if cmd != readCaptivePortalHTTPS {
			t.Fatalf("called %q after cancellation", cmd)
		}
		cancel()
		return adb.Result{Stdout: []byte("null\n")}
	})
	if got != probeWriteFailed {
		t.Errorf("expected canceled write, got outcome %v", got)
	}
}

func TestNextCaptivePortalHTTPSURLDefaultScope(t *testing.T) {
	const pinned = "https://probe.example.com/generate_204"
	for _, tc := range []struct {
		name, config      string
		windows, nextPlay bool
		url               string
		seed              bool
	}{
		{"eligible on Windows", "", true, true, nextPlayDefaultHTTPSURL, true},
		{"classic or non-Play image", "", true, false, "", false},
		{"not Windows", "", false, true, "", false},
		{"explicit opt out", "[guest]\ncaptive_portal_https_url = \"auto\"", true, true, "", false},
		{"pinned", "[guest]\ncaptive_portal_https_url = \"" + pinned + "\"", true, true, pinned, false},
		{"invalid value", "[guest]\ncaptive_portal_https_url = false", true, true, "", false},
		{"invalid TOML", "[guest", true, true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, instsettings.FileName), []byte(tc.config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			settings, _ := instsettings.Load(dir, nil)
			if got, seed := nextCaptivePortalHTTPSURL(tc.windows, tc.nextPlay, settings); got != tc.url || seed != tc.seed {
				t.Fatalf("got %q/%v; want %q/%v", got, seed, tc.url, tc.seed)
			}
		})
	}
}

func TestCaptivePortalHTTPSDefaultDoesNotReplaceGuestURL(t *testing.T) {
	for _, tc := range []struct {
		current string
		calls   int
		want    probeOutcome
	}{
		{"null", 3, probeSaved},
		{nextPlayDefaultHTTPSURL, 1, probeUnchanged},
		{"https://existing.example.com/204", 1, probeUnchanged},
		{"", 1, probeUnchanged},
	} {
		count := 0
		got := syncCaptivePortalHTTPSURL(t.Context(), nextPlayDefaultHTTPSURL, true, func(cmd string) adb.Result {
			count++
			switch count {
			case 1:
				if cmd != readCaptivePortalHTTPS {
					t.Fatalf("unexpected probe: %s", cmd)
				}
				return adb.Result{Stdout: []byte(tc.current + "\n")}
			case 2:
				if cmd != captivePortalHTTPSCommand(nextPlayDefaultHTTPSURL) {
					t.Fatalf("unexpected write: %s", cmd)
				}
				return adb.Result{}
			case 3:
				if cmd != readCaptivePortalHTTPS {
					t.Fatalf("unexpected readback: %s", cmd)
				}
				return adb.Result{Stdout: []byte(nextPlayDefaultHTTPSURL)}
			default:
				t.Fatalf("unexpected probe call %d: %s", count, cmd)
				return adb.Result{}
			}
		})
		if count != tc.calls || got != tc.want {
			t.Fatalf("current %q: got %d/%v; want %d/%v", tc.current, count, got, tc.calls, tc.want)
		}
	}
}
