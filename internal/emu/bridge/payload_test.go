package bridge

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// TestPayloadHashes: the payload's SHA-256 by guest target, as the guest's sha256sum prints it; a missing file means
// no answer (the script would not install from that payload either).
func TestPayloadHashes(t *testing.T) {
	dir := testutil.TempDir(t)
	want := map[string]string{}
	for k, f := range bridgePayload {
		data := []byte(strings.Repeat(f.Name, k+1))
		if err := os.WriteFile(filepath.Join(dir, f.Name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		want[f.Target] = hex.EncodeToString(sum[:])
	}
	got, ok := HostHashes(dir)
	if !ok || len(got) != len(bridgePayload) {
		t.Fatalf("HostHashes = %v, %v", got, ok)
	}
	for target, sum := range want {
		if got[target] != sum {
			t.Errorf("%s: %s, want %s", target, got[target], sum)
		}
	}
	if err := os.Remove(filepath.Join(dir, bridgePayload[1].Name)); err != nil {
		t.Fatal(err)
	}
	if got, ok := HostHashes(dir); ok {
		t.Fatalf("a file missing: %v, %v", got, ok)
	}
}

func targetOf(k int) string { return bridgePayload[k].Target }

// TestPayloadStale: the guest's answer to bridgeGuestHashScript against the package's payload. A file that differs
// or is not there makes the bridge outdated; an answer without a hash or "-" for every file decides nothing.
func TestPayloadStale(t *testing.T) {
	want := map[string]string{}
	var lines []string
	for k, f := range bridgePayload {
		sum := strings.Repeat(string(rune('a'+k)), 64)
		want[f.Target] = sum
		lines = append(lines, sum+" "+f.Target)
	}
	current := strings.Join(lines, "\r\n") + "\r\n"
	for _, c := range []struct {
		name         string
		out          string
		stale, known bool
	}{
		{"current", current, false, true},
		{"LF", strings.ReplaceAll(current, "\r\n", "\n"), false, true},
		{"upper case", strings.ToUpper(lines[0][:64]) + lines[0][64:] + "\n" + lines[1] + "\n" + lines[2] + "\n",
			false, true},
		{"one differs", strings.Replace(current, strings.Repeat("b", 64), strings.Repeat("f", 64), 1), true, true},
		{"one not installed", strings.Replace(current, strings.Repeat("c", 64), "-", 1), true, true},
		{"none installed", "- " + targetOf(0) + "\n- " + targetOf(1) + "\n- " + targetOf(2) + "\n", true, true},
		{"one not hashable", strings.Replace(current, strings.Repeat("c", 64), "?", 1), false, false},
		{"empty hash", strings.Replace(current, strings.Repeat("c", 64), "", 1), false, false},
		{"not a hash", strings.Replace(current, strings.Repeat("c", 64), "sha256sum:", 1), false, false},
		{"short hex", strings.Replace(current, strings.Repeat("c", 64), "abcdef", 1), false, false},
		{"cut short", lines[0] + "\n" + lines[1] + "\n", false, false},
		{"last line cut", current[:len(current)-20], false, false},
		{"empty", "", false, false},
		{"adb error", "error: device offline\n", false, false},
	} {
		id := GuestID(c.out, false)
		full := GuestID(c.out, true)
		if strings.Contains(c.out, "- /") && full != "" || !strings.Contains(c.out, "- /") && full != id {
			t.Fatalf("%s: complete probe %q", c.name, full)
		}
		if stale, known := id != "" && id != PayloadID(want), id != ""; stale != c.stale || known != c.known {
			t.Errorf("%s: stale=%v known=%v, want %v %v", c.name, stale, known, c.stale, c.known)
		}
	}
}
