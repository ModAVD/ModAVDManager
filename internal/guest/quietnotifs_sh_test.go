package guest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// qnGuest is a fake guest for modavd-quietnotifs.sh under a POSIX sh (Git's on Windows). Its state is files in a
// temporary directory (MODAVD_QN_STATE). Stubs on PATH:
//   - cmd phone cc set-value -p <key> <value> writes cc.<key> (does nothing when cc.fail exists); get-value prints the
//     key, its type and the value the way the guest does, the stock value without an override;
//   - dumpsys netpolicy prints the inferred carrier policy, its warning and limit off once both thresholds are -2
//     (always the stock ones with policy.stuck), plus the line in user.policy when there is one;
//   - device_config put / get keep dc.<namespace>.<key> (put does nothing when dc.fail exists);
//   - cmd safety_center clear-data logs the call (fails when clear.fail exists);
//   - sleep does nothing.
type qnGuest struct {
	t          *testing.T
	sh, state  string
	scriptPath string
	env        []string
}

const qnStockPolicy = "  NetworkPolicy{template=NetworkTemplate: matchRule=CARRIER, matchSubscriberIds=[310260...], metered=YES " +
	"cycleRule=RecurrenceRule{start=2025-01-01T00:00Z end=null period=P1M} warningBytes=%W limitBytes=%L " +
	"lastWarningSnooze=-1 lastLimitSnooze=-1 lastRapidSnooze=-1 metered=true inferred=true}"

func newQNGuest(t *testing.T) *qnGuest {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, tool := range []string{"awk", "tr", "grep", "sed", "head", "cat", "rm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	base := testutil.TempDir(t)
	if strings.ContainsAny(base, " \t") {
		t.Skip("the temporary directory has a space in its path (the guest's never do)")
	}
	g := &qnGuest{t: t, sh: sh, state: filepath.Join(base, "state")}
	bin := filepath.Join(base, "bin")
	for _, d := range []string{bin, g.state} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nQ=$MODAVD_QN_STATE\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("cmd", `case "$1 $2 $3" in
"phone cc set-value")
	[ "$4" = -p ] || { echo "not persistent: $*" >> "$Q/errors"; exit 1; }
	[ -e "$Q/cc.fail" ] && { echo "Previous value:"; exit 0; }
	printf '%s\n' "$6" > "$Q/cc.$5"; echo "New value:"; exit 0 ;;
"phone cc get-value")
	case "$4" in
	data_rapid_notification_bool) type=BOOLEAN; v=true ;;
	*) type=LONG; v=-1 ;;
	esac
	[ -e "$Q/cc.$4" ] && v=$(cat "$Q/cc.$4")
	printf '%-70s %-15s %s\n' "$4" "$type" "$v"; exit 0 ;;
"safety_center clear-data ")
	[ -e "$Q/clear.fail" ] && exit 1
	echo clear >> "$Q/clear.log"; echo "Clearing all data…"; exit 0 ;;
esac
echo "cmd: unexpected $*" >> "$Q/errors"; exit 255`)
	stub("dumpsys", `[ "$1" = netpolicy ] || exit 1
w=2147483648; l=-1
if [ ! -e "$Q/policy.stuck" ] && [ "$(cat "$Q/cc.data_warning_threshold_bytes_long" 2>/dev/null)" = -2 ] &&
	[ "$(cat "$Q/cc.data_limit_threshold_bytes_long" 2>/dev/null)" = -2 ]; then w=-1; l=-1; fi
echo "Restrict background: false"
echo "Metered ifaces: {eth0}"
echo '`+qnStockPolicy+`' | sed "s/%W/$w/; s/%L/$l/"
[ -e "$Q/user.policy" ] && cat "$Q/user.policy"
exit 0`)
	stub("device_config", `case "$1" in
put) [ -e "$Q/dc.fail" ] && exit 1; printf '%s\n' "$4" > "$Q/dc.$2.$3" ;;
get) cat "$Q/dc.$2.$3" 2>/dev/null || echo null ;;
*) exit 1 ;;
esac`)
	stub("sleep", `echo s >> "$Q/sleeps"`)
	g.env = append(os.Environ(), "MODAVD_QN_STATE="+filepath.ToSlash(g.state), "MODAVD_PS_STUBS="+filepath.ToSlash(bin),
		"MODAVD_QUIET_WAIT=3")
	b, err := Script(QuietNotifs)
	if err != nil {
		t.Fatal(err)
	}
	g.scriptPath = filepath.Join(base, QuietNotifs)
	if err := os.WriteFile(g.scriptPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return g
}

func (g *qnGuest) touch(name, data string) {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(g.state, name), []byte(data), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *qnGuest) remove(name string) { os.Remove(filepath.Join(g.state, name)) }

func (g *qnGuest) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(g.state, name))
	return strings.TrimSpace(strings.ReplaceAll(string(b), "\r", ""))
}

// run runs the script and returns its output and exit code; the stubs must have seen no unexpected call.
func (g *qnGuest) run() (string, int) {
	g.t.Helper()
	cmd := exec.Command(g.sh, "-c", stubbedSh, "sh", filepath.ToSlash(g.scriptPath))
	cmd.Env = g.env
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		g.t.Fatal(err)
	}
	if e := g.read("errors"); e != "" {
		g.t.Fatalf("unexpected stub calls: %s", e)
	}
	return strings.ReplaceAll(string(out), "\r", ""), code
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return lines[len(lines)-1]
}

// A stock instance: the three carrier config overrides are written persistently, the policy follows, the Safety
// Center's notifications are off and its posted one is withdrawn. A second run (a retry) does the same and still
// succeeds.
func TestQuietNotifsStock(t *testing.T) {
	g := newQNGuest(t)
	for run := 1; run <= 2; run++ {
		out, code := g.run()
		if code != 0 || lastLine(out) != "result: ok" {
			t.Fatalf("run %d: exit %d\n%s", run, code, out)
		}
		for key, want := range map[string]string{
			"cc.data_warning_threshold_bytes_long":           "-2",
			"cc.data_limit_threshold_bytes_long":             "-2",
			"cc.data_rapid_notification_bool":                "false",
			"dc.privacy.safety_center_notifications_enabled": "false",
		} {
			if got := g.read(key); got != want {
				t.Errorf("run %d: %s = %q, want %q", run, key, got, want)
			}
		}
		if !strings.Contains(out, "policy: no data warning or limit") {
			t.Errorf("run %d: no policy line\n%s", run, out)
		}
		if got := strings.Count(g.read("clear.log"), "clear"); got != run {
			t.Errorf("run %d: clear-data ran %d times", run, got)
		}
	}
	if g.read("sleeps") != "" {
		t.Errorf("waited although the policy followed at once: %q", g.read("sleeps"))
	}
}

// A data warning the user set in Settings is a policy of its own (inferred=false): the system leaves it, and so does
// the check.
func TestQuietNotifsUserPolicyStays(t *testing.T) {
	g := newQNGuest(t)
	g.touch("user.policy", "  NetworkPolicy{template=NetworkTemplate: matchRule=CARRIER, warningBytes=5368709120 limitBytes=-1 metered=true inferred=false}\n")
	if out, code := g.run(); code != 0 || lastLine(out) != "result: ok" {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

// A policy that does not follow within MODAVD_QUIET_WAIT seconds is a failure, after waiting for it.
func TestQuietNotifsPolicyStuck(t *testing.T) {
	g := newQNGuest(t)
	g.touch("policy.stuck", "")
	out, code := g.run()
	if code != 1 || lastLine(out) != "result: failed" ||
		!strings.Contains(out, "policy failed: warningBytes=2147483648 limitBytes=-1") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if got := strings.Count(g.read("sleeps"), "s"); got != 3 {
		t.Errorf("slept %d times, want 3", got)
	}
	// the Safety Center part is still done
	if g.read("dc.privacy.safety_center_notifications_enabled") != "false" {
		t.Error("safety center not done after a policy failure")
	}
}

// set-value's own "New value" is not trusted: what get-value reads back is the check. Without the override the
// policy is not even looked at.
func TestQuietNotifsCarrierConfigNotSet(t *testing.T) {
	g := newQNGuest(t)
	g.touch("cc.fail", "")
	out, code := g.run()
	if code != 1 || lastLine(out) != "result: failed" ||
		!strings.Contains(out, "cc failed: data_warning_threshold_bytes_long=-1 (want -2)") ||
		!strings.Contains(out, "cc failed: data_rapid_notification_bool=true (want false)") ||
		strings.Contains(out, "policy") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	g.remove("cc.fail")
	if out, code := g.run(); code != 0 || lastLine(out) != "result: ok" {
		t.Fatalf("retry: exit %d\n%s", code, out)
	}
}

func TestQuietNotifsSafetyCenter(t *testing.T) {
	t.Run("flag not set", func(t *testing.T) {
		g := newQNGuest(t)
		g.touch("dc.fail", "")
		out, code := g.run()
		if code != 1 || lastLine(out) != "result: failed" ||
			!strings.Contains(out, "safety_center failed: notifications_enabled=null") || g.read("clear.log") != "" {
			t.Fatalf("exit %d, clear %q\n%s", code, g.read("clear.log"), out)
		}
	})
	// clear-data only withdraws a notification already shown: its failure is reported, not a failure
	t.Run("clear-data fails", func(t *testing.T) {
		g := newQNGuest(t)
		g.touch("clear.fail", "")
		out, code := g.run()
		if code != 0 || lastLine(out) != "result: ok" || !strings.Contains(out, "clear-data failed") {
			t.Fatalf("exit %d\n%s", code, out)
		}
	})
}
