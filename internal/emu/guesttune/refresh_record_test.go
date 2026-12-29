package guesttune

import (
	"context"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
)

func TestManagedRefresh(t *testing.T) {
	const getBackup = "settings --user 0 get secure modavd_refresh_rate_backup"
	const deleteBackup = "settings --user 0 delete secure modavd_refresh_rate_backup >/dev/null && " + getBackup
	const original = "90.0:null"
	const at120 = original + ",120.0:120.0"
	const at144 = original + ",144.0:144.0"
	const begin = original + "," + original + ",144.0:144.0"
	const undoBegin = `if [ "$(` + getBackup + `)" = "` + begin + `" ]; then settings --user 0 delete secure modavd_refresh_rate_backup; fi`
	const change = at120 + ",144.0:144.0"
	const restorePending = at144 + "," + original
	const old = "90.0\nnull"
	const high = "144.0\n144.0"
	store := func(record string) string {
		return "settings --user 0 put secure modavd_refresh_rate_backup " + record + " && " + getBackup
	}
	const raise = "{ settings --user 0 put system peak_refresh_rate 144.0 && settings --user 0 put system min_refresh_rate 144.0; } >/dev/null && " + readRefresh
	const restore = "{ settings --user 0 put system peak_refresh_rate 90.0 && settings --user 0 delete system min_refresh_rate; } >/dev/null && " + readRefresh
	type step struct{ command, result string }
	pending := func(record, values string) step {
		return step{store(record) + " && " + readRefresh, record + "\r\n" + values}
	}
	for _, tc := range []struct {
		name  string
		hz    int
		want  bool
		steps []step
	}{
		{"normal boot leaves settings alone", 60, true, []step{{getBackup, "null"}}},
		{"first high target", 144, true, []step{
			{getBackup, "null"}, {readRefresh, "90.0\r\nnull\r\n"}, pending(begin, old),
			{raise, high}, {store(at144), at144},
		}},
		{"changing target preserves backup", 144, true, []step{
			{getBackup, at120}, {readRefresh, "120.0\n120.0"}, pending(change, "120.0\n120.0"),
			{raise, high}, {store(at144), at144},
		}},
		{"repeat boot", 144, true, []step{{getBackup, at144}, {readRefresh, high}}},
		{"restore custom and unset", 30, true, []step{
			{getBackup, at144}, {readRefresh, high}, pending(restorePending, high),
			{restore, old}, {deleteBackup, "null"},
		}},
		{"failed backup leaves settings alone", 144, false, []step{
			{getBackup, "null"}, {readRefresh, old}, {store(begin) + " && " + readRefresh, "null\n" + old},
		}},
		{"failed restore retains backup", 60, false, []step{
			{getBackup, at144}, {readRefresh, high}, pending(restorePending, high),
			{restore, "90.0\n144.0"},
		}},
		{"retry after only peak was restored", 60, true, []step{
			{getBackup, restorePending}, {readRefresh, "90.0\n144.0"},
			pending(original+",90.0:144.0,"+original, "90.0\n144.0"),
			{restore, old}, {deleteBackup, "null"},
		}},
		{"retry after both were restored", 60, true, []step{
			{getBackup, restorePending}, {readRefresh, old}, {deleteBackup, "null"},
		}},
		{"retry after both were raised", 144, true, []step{
			{getBackup, begin}, {readRefresh, high}, {store(at144), at144},
		}},
		{"writer changed peak before restore", 60, false, []step{
			{getBackup, at144}, {readRefresh, "120.0\n144.0"},
		}},
		{"writer changed both before another high boot", 144, false, []step{
			{getBackup, at144}, {readRefresh, "120.0\n120.0"},
		}},
		{"writer changed both during backup", 144, false, []step{
			{getBackup, "null"}, {readRefresh, old}, pending(begin, "120.0\n120.0"), {undoBegin, ""},
		}},
		{"legacy unchanged high target upgrades the record", 144, true, []step{
			{getBackup, "null:null"}, {readRefresh, high}, {store("null:null,144.0:144.0"), "null:null,144.0:144.0"},
		}},
		{"legacy lower high target", 120, true, []step{
			{getBackup, "null:null"}, {readRefresh, high}, pending("null:null,144.0:144.0,120.0:120.0", high),
			{"{ settings --user 0 put system peak_refresh_rate 120.0 && settings --user 0 put system min_refresh_rate 120.0; } >/dev/null && " + readRefresh, "120.0\n120.0"},
			{store("null:null,120.0:120.0"), "null:null,120.0:120.0"},
		}},
		{"legacy restore unset", 60, true, []step{
			{getBackup, "null:null"}, {readRefresh, high}, pending("null:null,144.0:144.0,null:null", high),
			{"{ settings --user 0 delete system peak_refresh_rate && settings --user 0 delete system min_refresh_rate; } >/dev/null && " + readRefresh, "null\nnull"},
			{deleteBackup, "null"},
		}},
		{"legacy mismatched values", 60, false, []step{
			{getBackup, original}, {readRefresh, "144.0\n120.0"},
		}},
		{"legacy noncanonical values", 60, false, []step{
			{getBackup, original}, {readRefresh, "144\n144"},
		}},
		{"legacy saved pair already restored", 60, true, []step{
			{getBackup, original}, {readRefresh, old}, {deleteBackup, "null"},
		}},
		{"invalid managed pair", 60, false, []step{
			{getBackup, original + ",80.0:50.0"}, {readRefresh, "80.0\n50.0"},
		}},
		{"invalid pending pair", 60, false, []step{
			{getBackup, original + ",10.0:12.0," + original}, {readRefresh, "10.0\n12.0"},
		}},
		{"unexpected guest output", 144, false, []step{
			{getBackup, "null"}, {readRefresh, "90.0 null"},
		}},
		{"truncated pending check", 144, false, []step{
			{getBackup, "null"}, {readRefresh, old}, {store(begin) + " && " + readRefresh, begin + "\n90.0"}, {undoBegin, ""},
		}},
		{"unexpected output after writing", 144, false, []step{
			{getBackup, "null"}, {readRefresh, old}, pending(begin, old), {raise, "extra\n" + high},
		}},
		{"unverified final backup", 144, false, []step{
			{getBackup, "null"}, {readRefresh, old}, pending(begin, old),
			{raise, high}, {store(at144), begin},
		}},
		{"delete retained a stale backup", 60, false, []step{
			{getBackup, restorePending}, {readRefresh, old}, {deleteBackup, restorePending},
		}},
		{"invalid backup", 60, false, []step{{getBackup, "invalid:null"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := tc.steps
			service := Service{Shell: func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result {
				if i != 3 || len(steps) == 0 || steps[0].command != cmd {
					t.Fatalf("unexpected command on instance %d: %s", i, cmd)
				}
				deadline, set := ctx.Deadline()
				if !set || time.Until(deadline) > 10*time.Second || timeout != 5*time.Second {
					t.Fatalf("unbounded refresh: deadline=%v timeout=%v", deadline, timeout)
				}
				result := steps[0].result
				steps = steps[1:]
				return adb.Result{Out: result}
			}}
			if ok := service.syncRefresh(t.Context(), 3, tc.hz, true); ok != tc.want || len(steps) != 0 {
				t.Errorf("SyncRefresh = %v, want %v; %d missing steps", ok, tc.want, len(steps))
			}
		})
	}
}

func TestRefreshOwnershipAfterGuestRestart(t *testing.T) {
	for _, tc := range []struct {
		label, saved, current string
		want                  bool
	}{
		{"ours", "90.0:null,144.0:144.0", "144.0\n144.0", true},
		{"external change", "90.0:null,144.0:144.0", "120.0\n120.0", false},
		{"different target", "90.0:null,120.0:120.0", "144.0\n144.0", false},
		{"unknown", "null", "144.0\n144.0", false},
		{"no provenance", "144.0:144.0", "144.0\n144.0", false},
		{"invalid record", "null:null,144.0:144.0,0:0", "144.0\n144.0", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			m := Service{Shell: func(_ context.Context, _ int, cmd string, _ time.Duration) adb.Result {
				switch cmd {
				case readRefreshBackup:
					return adb.Result{Out: tc.saved}
				case readRefresh:
					return adb.Result{Out: tc.current}
				default:
					t.Fatalf("unexpected write during ownership check: %s", cmd)
					return adb.Result{}
				}
			}}
			if got := m.ownsRefresh(t.Context(), 0, 144); got != tc.want {
				t.Fatalf("ownsRefresh = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAbortRefreshLeavesExternalChangeOnNextBoot(t *testing.T) {
	const get = "settings --user 0 get secure modavd_refresh_rate_backup"
	const put = "settings --user 0 put secure modavd_refresh_rate_backup "
	for _, tc := range []struct{ name, before, initial, external, after string }{
		{"first boot", "null", "null:null", "144.0:144.0", "null"},
		{"only peak changed", "null:null,120.0:120.0", "120.0:120.0", "144.0:120.0", "null:null,120.0:120.0"},
		{"both changed", "null:null,120.0:120.0", "120.0:120.0", "144.0:144.0", "null:null,120.0:120.0"},
		{"upgrade", "null:null", "120.0:120.0", "144.0:144.0", "null:null,120.0:120.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current, saved := tc.initial, tc.before
			pending := "null:null," + current + ",144.0:144.0"
			undo := put + tc.after
			if tc.after == "null" {
				undo = "settings --user 0 delete secure modavd_refresh_rate_backup"
			}
			values := func() string { return strings.ReplaceAll(current, ":", "\n") }
			service := Service{Shell: func(_ context.Context, _ int, cmd string, _ time.Duration) adb.Result {
				switch cmd {
				case get:
					return adb.Result{Out: saved}
				case readRefresh:
					return adb.Result{Out: values()}
				case put + pending + " && " + get + " && " + readRefresh:
					saved, current = pending, tc.external
					return adb.Result{Out: saved + "\n" + values()}
				case `if [ "$(` + get + `)" = "` + pending + `" ]; then ` + undo + "; fi":
					if saved == pending {
						saved = tc.after
					}
					return adb.Result{}
				default:
					t.Fatalf("unexpected write %q", cmd)
					return adb.Result{}
				}
			}}
			if service.syncRefresh(t.Context(), 3, 144, true) {
				t.Fatal("accepted a concurrent change")
			}
			service.syncRefresh(t.Context(), 3, 60, true)
			if saved != tc.after || current != tc.external {
				t.Fatalf("after two boots: record %q, pair %q", saved, current)
			}
		})
	}
}
