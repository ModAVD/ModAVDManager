package ui

import (
	"net/http"
	"testing"
)

func TestClassicMigrationHintEndpoint(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	browser := newHarness(t, nil)
	// Ordinary start (including ModAVD.exe --start relayed to an existing manager) never consumes the hint.
	var j jobView
	expect(t, browser.do("POST", "/api/instances/3/start", `{}`), http.StatusAccepted, &j)
	browser.waitJob(j.ID, stateIs(stateDone))
	for _, want := range []bool{true, false} {
		var v struct{ Show bool }
		expect(t, browser.do("POST", "/api/classic-migration-hint", `{}`), http.StatusOK, &v)
		if v.Show != want {
			t.Fatalf("show=%v, want %v", v.Show, want)
		}
		// A new manager with the same user settings is equivalent to a relaunch or package update.
		browser = newHarness(t, nil)
	}
}
