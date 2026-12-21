package avd

import (
	"testing"

	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// TestListReadsEngine: List fills Instance.Engine from mas-avd.json; no key is
// classic, an unknown value is kept (For then refuses it), a key that is not a
// string is Unknown (never classic), and nothing is written.
func TestListReadsEngine(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(r, 3, CreateOptions{MemoryMB: 6144, CPU: 6, DataPartitionGB: AutoDataPartitionGB, FPS: 60}); err != nil {
		t.Fatal(err)
	}
	if err := r.EditInstanceMeta(3, func(meta *jsonord.Obj) error { meta.Delete(root.InstanceEngineKey); return nil }); err != nil {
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

	// A key that is there but not a string is "engine unclear", not classic:
	// the instance stays listed, with a value no entry point may act on.
	for _, bad := range []*jsonord.Value{jsonord.NewInt(1), jsonord.NewObject(), jsonord.NewNull()} {
		if err := r.UpdateInstanceMeta(3, map[string]*jsonord.Value{
			root.InstanceEngineKey: bad,
		}); err != nil {
			t.Fatal(err)
		}
		list, err = List(r)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 || list[0].Engine != engine.Unknown {
			t.Fatalf("List after a non-string engine = %+v, want the instance kept as Unknown", list)
		}
	}
}
