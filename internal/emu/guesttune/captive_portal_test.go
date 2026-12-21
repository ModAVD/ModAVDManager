package guesttune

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
	cmdline := `settings() { printf '%s\n' "$#:$1:$2:$3:$4"; }; ` + CaptivePortalHTTPSCommand(url)
	got, err := exec.CommandContext(t.Context(), sh, "-c", cmdline).CombinedOutput()
	want := "4:put:global:captive_portal_https_url:" + url
	if err != nil || strings.TrimSpace(string(got)) != want {
		t.Fatalf("shell args = %q, %v; want %q", got, err, want)
	}
}

func TestSyncCaptivePortalHTTPSURL(t *testing.T) {
	const url = "https://probe.example.com/generate_204"
	read, put := ReadCaptivePortalHTTPS, CaptivePortalHTTPSCommand(url)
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
			got := syncCaptivePortalHTTPSURL(t.Context(), tc.url, func(cmd string) adb.Result {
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
	got := syncCaptivePortalHTTPSURL(ctx, "https://probe.example.com/generate_204", func(cmd string) adb.Result {
		if cmd != ReadCaptivePortalHTTPS {
			t.Fatalf("called %q after cancellation", cmd)
		}
		cancel()
		return adb.Result{Stdout: []byte("null\n")}
	})
	if got != probeWriteFailed {
		t.Errorf("expected canceled write, got outcome %v", got)
	}
}

func TestCaptivePortalFallbackScope(t *testing.T) {
	const pinned = "https://probe.example.com/generate_204"
	for _, tc := range []struct {
		name, config      string
		windows, nextPlay bool
		want              bool
	}{
		{"left out on Windows", "", true, true, true},
		{"auto is the same as left out", "[guest]\ncaptive_portal_https_url = \"auto\"", true, true, true},
		{"an invalid value counts as auto", "[guest]\ncaptive_portal_https_url = false", true, true, true},
		{"classic or non-Play image", "", true, false, false},
		{"not Windows", "", false, true, false},
		{"pinned", "[guest]\ncaptive_portal_https_url = \"" + pinned + "\"", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, instsettings.FileName), []byte(tc.config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			settings, _ := instsettings.Load(dir, nil)
			if got := CaptivePortalFallback(tc.windows, tc.nextPlay, settings); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
