package avd

import (
	"testing"

	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// TestListReadsEngine: List fills Instance.Engine from mas-avd.json; no key is
// classic, an unknown value is kept (For then refuses it), and nothing is written.
func TestListReadsEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(r, 3, CreateOptions{MemoryMB: 6144, CPU: 6, DataPartitionGB: AutoDataPartitionGB, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	list, err := List(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Engine != engine.Classic {
		t.Fatalf("List = %+v, want one classic instance", list)
	}

	if err := r.UpdateInstanceMeta(3, map[string]*jsonord.Value{
		root.InstanceEngineKey: jsonord.NewString("next"),
	}); err != nil {
		t.Fatal(err)
	}
	list, err = List(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Engine != engine.Kind("next") {
		t.Fatalf("List after engine=next = %+v, want the raw kind kept", list)
	}
}
