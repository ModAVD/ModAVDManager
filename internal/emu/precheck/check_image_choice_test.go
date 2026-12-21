package precheck

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/root"
)

// TestSystemImageInfo: the field says which images are on disk. It is only for
// components status now: Check names its required rows directly (choice false).
func TestSystemImageInfo(t *testing.T) {
	for _, c := range []root.ImageChoice{
		{}, {Next: true}, {Classic: true}, {Available: true, Classic: true}, {Available: true, Classic: true, Next: true},
	} {
		if got := SystemImageInfoFor(c); got != nil {
			t.Errorf("%+v: %+v, want no field", c, got)
		}
	}
	none := SystemImageInfoFor(root.ImageChoice{Available: true})
	want := &SystemImageInfo{Choice: true, SatisfiedBy: []string{}, Images: []SystemImageState{
		{Kind: "classic", Name: root.SystemImageName, Installed: false},
		{Kind: "next", Name: root.NextSystemImageName, Installed: false},
	}}
	if !reflect.DeepEqual(none, want) {
		t.Errorf("neither: %+v", none)
	}
	next := SystemImageInfoFor(root.ImageChoice{Available: true, Next: true})
	if next == nil || !reflect.DeepEqual(next.SatisfiedBy, []string{"next"}) || next.Images[0].Installed || !next.Images[1].Installed {
		t.Errorf("Android 17 only: %+v", next)
	}
	b, _ := json.Marshal(none)
	if string(b) != `{"choice":true,"satisfied_by":[],"images":[{"kind":"classic","name":"系统镜像 Android 14 Google APIs x86_64","installed":false},`+
		`{"kind":"next","name":"系统镜像 Android 37.0 Google Play x86_64","installed":false}]}` {
		t.Errorf("json: %s", b)
	}
}

// TestCheckResultJSONUnchangedWithoutChoice: a result with no system_image field marshals as it did before the field
// existed, so what a root with Android 14 prints does not change.
func TestCheckResultJSONUnchangedWithoutChoice(t *testing.T) {
	res := CheckResult{Ready: true, Items: []CheckItem{}, Components: []ComponentStatus{}, EngineChecks: []EngineCheck{{Kind: "classic", Ready: true}}}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "system_image") {
		t.Fatalf("%s", b)
	}
	if !strings.Contains(string(b), `"engine_checks":[{"kind":"classic","ready":true}]`) {
		t.Fatalf("%s", b)
	}
}
