package nextbridge

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

func nextBridgeTestSettings(t *testing.T, guest string, env map[string]string) *instsettings.Settings {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(instsettings.Path(dir), []byte("[guest]\n"+guest), 0600); err != nil {
		t.Fatal(err)
	}
	settings, warnings := instsettings.Load(dir, func(key string) string { return env[key] })
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	return &settings
}

func TestNextBridgeEmptyAndAuto(t *testing.T) {
	defaults := instsettings.Defaults()
	explicit := nextBridgeTestSettings(t, "bridge_games = []\nndk_fast_sigsegv = \"auto\"\nndk_direct_chain = [\"org.ignored\"]\n",
		map[string]string{instsettings.NDKDirectChainEnv: "0"})
	for _, s := range []*instsettings.Settings{&defaults, explicit} {
		got, err := BootArgs(s)
		games := "0"
		if s == &defaults {
			games = "com.hypergryph.arknights"
		}
		want := []string{
			"-append-userspace-opt", "androidboot.modavd.bridge.games=" + games,
			"-append-userspace-opt", "androidboot.modavd.bridge.nosigsegv=0",
			"-append-userspace-opt", "androidboot.modavd.bridge.chain=0",
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("empty or auto: %q, want %q, %v", got, want, err)
		}
	}
}

func TestNextBridgeInvalidTOMLListFallsBack(t *testing.T) {
	dir := t.TempDir()
	text := "[guest]\nbridge_games = [\"com.ok\"]\nndk_direct_chain = [\"not a package\"]\n"
	if err := os.WriteFile(instsettings.Path(dir), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	s, warnings := instsettings.Load(dir, func(string) string { return "" })
	if len(warnings) != 1 || s.Source(instsettings.KeyNDKDirectChain) != instsettings.Auto {
		t.Fatalf("invalid TOML list did not warn and fall back: %v", warnings)
	}
	args, err := BootArgs(&s)
	if err != nil || len(args) != 6 || args[1] != BootPrefix+"games=com.ok" || args[5] != BootPrefix+"chain=0" {
		t.Fatalf("fallback: %q, %v", args, err)
	}
}

func TestNextBridgeBootListLimits(t *testing.T) {
	var names []string
	for i := 0; i < 9; i++ {
		names = append(names, fmt.Sprintf("a%02d.", i)+strings.Repeat("x", 108))
	}
	names[8] += "abcdefgh"
	csv := strings.Join(names, ",")
	if len(csv) != ListBytes {
		t.Fatalf("test list has %d bytes", len(csv))
	}
	s := nextBridgeTestSettings(t, "", map[string]string{instsettings.NDKDirectChainEnv: csv})
	args, err := BootArgs(s)
	if err != nil || len(args) != 6 || args[5] != "androidboot.modavd.bridge.chain="+csv {
		t.Fatalf("limit: %q, %v", args, err)
	}
	// Corrupt the resolved list in memory, not the TOML input. Reject it as a unit without leaking its value.
	for _, bad := range []string{s.NDKDirectChain[8] + "x", "org.a,org.b", "org.a\nkey=1", "org.bad\"", "org.a b", "org.坏", "org.a=0"} {
		s.NDKDirectChain[8] = bad
		got, err := BootArgs(s)
		if got != nil || errs.CodeOf(err) != errs.InvalidArgument || strings.Contains(errs.LogText(err), bad) || !strings.Contains(errs.OutputOf(err), instsettings.KeyNDKDirectChain) {
			t.Fatalf("invalid list: %q, %v", got, err)
		}
	}
}

const b5ID = "01234567-89ab-cdef-0123-456789abcdef"

func b5FullList() string {
	var names []string
	for c := 'A'; c <= 'G'; c++ {
		names = append(names, "p"+string(c)+"."+strings.Repeat("x", 124))
	}
	return strings.Join(append(names, "o."+strings.Repeat("z", 122), "x.y"), ",")
}

func TestB5Wire(t *testing.T) {
	full := b5FullList()
	for _, tc := range []struct {
		values Lists
		word   string
	}{
		{Lists{"0", "0", "0"}, "1a0010010010d865a50ad523f0d"},
		{Lists{"org.example", "org.fast,org.example", "org.chain"}, "1a00b014009a78c147d280a3026"},
		{Lists{"o." + strings.Repeat("a", 88), "0", "0"}, "1a05a001001e369858a85685708"},
		{Lists{"o." + strings.Repeat("a", 89), "0", "0"}, "1a05b0010015d1d67b9e8ba4e71"},
		{Lists{"o." + strings.Repeat("a", 90), "0", "0"}, "1a05c001001ee3b6b8eb37d15ca"},
		{Lists{full, full, full}, "1b400400400fd554501484ae265"},
	} {
		if got := tc.values.Marker(tc.word[1]); got != tc.word || !ValidMarker(got) {
			t.Fatalf("marker %q, want %q", got, tc.word)
		}
		for _, old := range []string{"", tc.word, "1a00b014009a78c147d280a3026"} {
			if n := len(tc.values.Script(b5ID, old)); n > 4000 {
				t.Fatalf("oversized command: %d", n)
			}
		}
	}
	for _, v := range []string{"", "0", "1c00b014009a78c147d280a3026", "1a000014009a78c147d280a3026", "1a401014009a78c147d280a3026", "1a00b014009a78c147d280a302X", "1a00b014009a78c147d280a302;"} {
		if ValidMarker(v) {
			t.Fatal("accepted invalid marker", v)
		}
	}
}

var b5Pair = PinnedPair{
	Shim: PinnedFile{Name: "libmodavd_bridge.so", SHA256: "shim"},
	Gate: PinnedFile{Name: "libmodavd_gate_next.so", SHA256: "gate"},
}

func TestB5Guards(t *testing.T) {
	s := nextBridgeTestSettings(t, "", map[string]string{instsettings.BridgeGamesEnv: "org.example"})
	boot := func(marker string) string { return b5ID + "\norg.example\n0\n0\n" + marker + "\nok" }
	for _, out := range []string{"", boot("bad"), boot("'; exit 0; #"), boot("") + "\nextra", strings.Replace(boot(""), "org.example", "org.example,bad", 1), strings.Replace(boot(""), "org.example", "", 1), strings.Replace(boot(""), "org.example", b5FullList()+"a", 1), strings.Replace(boot(""), b5ID, "wrong", 1)} {
		calls := 0
		if SyncLists(s, b5ID, func(string) adb.Result { calls++; return adb.Result{Out: out} }, b5Pair) || calls != 1 {
			t.Fatalf("bad probe accepted or wrote: %q", out)
		}
	}
	if !SyncLists(s, b5ID, func(script string) adb.Result {
		if strings.Contains(script, "setprop") {
			t.Fatal("identical boot rewritten")
		}
		return adb.Result{Out: strings.ReplaceAll(boot(""), "\n", "\r\n")}
	}, b5Pair) {
		t.Fatal("matching baseline rejected")
	}
	noShell := func(string) adb.Result { t.Fatal("unexpected shell"); return adb.Result{} }
	if SyncLists(s, "bad; id", noShell, b5Pair) {
		t.Fatal("invalid ID")
	}
	for _, bad := range []string{"a.b;id", "a.b\nid", "a.b $(id)", "a.b'", "a.b,c.d", "*"} {
		s.BridgeGames = []string{bad}
		if SyncLists(s, b5ID, noShell, b5Pair) {
			t.Fatal("invalid package", bad)
		}
	}
	s.BridgeGames = strings.Split(b5FullList()+"a", ",")
	if SyncLists(s, b5ID, noShell, b5Pair) {
		t.Fatal("oversized list")
	}
}

func TestB5Verified(t *testing.T) {
	expected := Lists{"org.example", "0", "0"}
	out := b5ID + "\norg.example\n0\n0\n\nok"
	if !Verified(adb.Result{Out: out}, b5ID, &expected) {
		t.Fatal("complete reply rejected")
	}
	for _, bad := range []adb.Result{
		{Out: out, Code: 1}, {Out: strings.Replace(out, b5ID, "", 1)}, {Out: out + "\nextra"},
		{Out: strings.Replace(out, "org.example", "org.other", 1)},
		{Out: strings.Replace(out, "\n\n", "\n"+expected.Marker('a')+"\n", 1)},
	} {
		if Verified(bad, b5ID, &expected) {
			t.Fatal("stale, incomplete, or different trial accepted")
		}
	}
}
