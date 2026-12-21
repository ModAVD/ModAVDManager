package precheck

import (
	"testing"

	"modavd/internal/root"
)

// TestCheckComponentRows: the root check lists the new engine's rows (new
// instances are Android 17 only) and the Android 14 image only while a classic
// instance exists, under an id of its own.
func TestCheckComponentRows(t *testing.T) {
	classic := []root.ComponentStatus{
		{ID: "platform-tools", Name: root.PlatformToolsName},
		{ID: "system-image", Name: root.SystemImageName},
	}
	next := []root.ComponentStatus{
		{ID: "platform-tools", Name: root.PlatformToolsName},
		{ID: "system-image", Name: root.NextSystemImageName},
	}
	ids := func(rows []root.ComponentStatus) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			out[i] = r.ID
		}
		return out
	}
	if got := checkComponentRows(classic, next, true, false); len(got) != 2 || got[1].Name != root.NextSystemImageName {
		t.Errorf("no classic instance: %+v", got)
	}
	got := checkComponentRows(classic, next, true, true)
	if len(got) != 3 || got[2].ID != "classic-system-image" || got[2].Name != root.SystemImageName {
		t.Errorf("classic instance: %+v", got)
	}
	// a host without the new engine keeps its whole table whatever instances there are: an empty folder with the
	// image missing still lists it (and so still asks for it)
	if got := checkComponentRows(classic, next, false, false); len(got) != 2 || got[1].ID != "system-image" || got[1].Name != root.SystemImageName {
		t.Errorf("no next engine, no classic instance: %v", ids(got))
	}
	if got := checkComponentRows(classic, next, false, true); len(got) != 2 || got[1].ID != "system-image" {
		t.Errorf("no next engine, classic instance: %+v", got)
	}
	// the lists given are not changed
	if classic[1].ID != "system-image" {
		t.Errorf("the classic list was changed: %+v", classic)
	}
}
