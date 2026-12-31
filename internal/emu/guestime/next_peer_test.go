package guestime

import (
	"strings"
	"testing"
)

func TestUnrootedPeer(t *testing.T) {
	digest := strings.Repeat("a", 64)
	answer := "APK " + digest + "\nPKG 10233\nPID 5034\nModAVDPeer 10233 5034 26723 24148\nSOCK 0001 03 24148\nSOCK 0001 01 26723\nEND\n"
	if err := checkPeer(answer, digest); err != nil {
		t.Fatal(err)
	}
	for desc, pair := range map[string][2]string{
		"unverified apk":       {digest, strings.Repeat("b", 64)},
		"pid changed":          {"PID 5034", "PID 5035"},
		"other uid":            {"PKG 10233", "PKG 10230"},
		"unrelated connection": {"03 24148", "03 24149"},
		"unrelated listener":   {"01 26723", "01 26724"},
		"second listener":      {"END", "SOCK 0001 01 40000\nEND"},
		"type":                 {"0001", "0002"},
		"overlapping":          {"26723 24148", "24148 24148"},
		"truncated":            {"END\n", ""},
	} {
		if checkPeer(strings.Replace(answer, pair[0], pair[1], 1), digest) == nil {
			t.Error(desc)
		}
	}
	if checkPeer(answer, "") == nil || checkPeer(strings.ReplaceAll(answer, "10233", "2000"), digest) == nil {
		t.Fatal("trusted an unpinned build or shell UID")
	}
}
