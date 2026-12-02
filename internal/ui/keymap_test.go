//go:build windows

package ui

import (
	"os"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
	"modavd/internal/keymap"
)

func TestKeymapProfileRoundTrip(t *testing.T) {
	h := newHarness(t, nil)
	if err := os.MkdirAll(avd.Dir(h.s.root, 1), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{avd.ConfigPath(h.s.root, 1), avd.IniPath(h.s.root, 1)} {
		if err := os.WriteFile(path, []byte("avd.ini.encoding=UTF-8\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const route = "/api/instances/1/keymap"
	data, err := os.ReadFile("../keymap/testdata/example.modavd-keymap.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc keymap.Document
	expect(t, h.do("POST", route+"/import?revision=0", data), 200, &doc)
	if doc.Revision != 1 || len(doc.Profiles) != 1 || doc.Enabled {
		t.Fatalf("import: %+v", doc)
	}
	expectError(t, h.do("POST", route+"/import?revision=0", data), 409, errs.Busy)
	doc.Enabled, doc.ActiveProfileID = true, doc.Profiles[0].ID
	expect(t, h.do("PUT", route+"?revision=1", doc), 200, nil)
	expect(t, h.do("GET", route, nil), 200, &doc)
	if !doc.Enabled || doc.Revision != 2 || doc.ActiveProfileID != doc.Profiles[0].ID {
		t.Fatalf("saved: %+v", doc)
	}
	var e keymap.Exchange
	expect(t, h.do("GET", route+"/export?profile="+doc.ActiveProfileID, nil), 200, &e)
	if len(e.Profiles) != 1 || e.Profiles[0].Name != doc.Profiles[0].Name || e.Format != keymap.ExchangeFormat {
		t.Fatalf("export: %+v", e)
	}
}
