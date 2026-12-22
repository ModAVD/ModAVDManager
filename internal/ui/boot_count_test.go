//go:build windows

package ui

import (
	"testing"

	"modavd/internal/errs"
	"modavd/internal/testutil"
)

func TestBootCountEndpoints(t *testing.T) {
	dir := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	h := newHarness(t, nil)
	var v bootCountView
	expect(t, h.do("GET", "/api/boot-count", nil), 200, &v)
	if !v.Enabled {
		t.Fatal("off before any choice")
	}
	expect(t, h.do("PUT", "/api/boot-count", `{"enabled":false}`), 200, &v)
	if v.Enabled {
		t.Fatal("PUT false: still on")
	}
	expectError(t, h.do("PUT", "/api/boot-count", `{}`), 400, errs.Usage)
	expect(t, h.do("GET", "/api/boot-count", nil), 200, &v)
	if v.Enabled {
		t.Fatal("the choice was not kept")
	}
}
