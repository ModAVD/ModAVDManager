package ui

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The page's status line writes how much memory is in use: the list carries it, and so does the instances event, which is
// the JSON kept by storeList. Where it cannot be read the field is left out.
func TestListCarriesHostMemory(t *testing.T) {
	old := readHostMemory
	t.Cleanup(func() { readHostMemory = old })
	h := newHarness(t, nil)
	read := func() *hostMemory {
		t.Helper()
		var list, event struct {
			HostMemory *hostMemory `json:"host_memory"`
		}
		expect(t, h.do("GET", "/api/instances", nil), http.StatusOK, &list)
		if err := json.Unmarshal(h.s.hub.storeList(h.s.hub.latest()), &event); err != nil {
			t.Fatal(err)
		}
		if (list.HostMemory == nil) != (event.HostMemory == nil) || list.HostMemory != nil && *list.HostMemory != *event.HostMemory {
			t.Fatalf("list %+v, event %+v", list.HostMemory, event.HostMemory)
		}
		return list.HostMemory
	}
	readHostMemory = func() (uint64, uint64) { return 32 << 30, 20 << 30 }
	if got := read(); got == nil || got.Total != 32<<30 || got.Available != 20<<30 {
		t.Errorf("host_memory = %+v", got)
	}
	readHostMemory = func() (uint64, uint64) { return 0, 0 }
	if got := read(); got != nil {
		t.Errorf("host_memory = %+v where it cannot be read", got)
	}
}
