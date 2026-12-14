package emu

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/root"
)

// The system image item of the required check (ModAVD/ModAVD#576): Android 14 or, where the new engine is usable,
// Android 17. These tests judge the item from component lists, so they run on every platform.

func choiceAdvice(missing []string) string { return "补:" + strings.Join(missing, ",") }

// imageTestComponents is the classic component list with adb, the emulator and the Android 14 image as given.
func imageTestComponents(adb, emulator, image bool) []root.ComponentStatus {
	return []root.ComponentStatus{
		{ID: "platform-tools", Name: "平台工具（adb）", Installed: adb},
		{ID: "emulator", Name: "Android 模拟器", Installed: emulator},
		{ID: "system-image", Name: "系统镜像 Android 14 Google APIs x86_64", Installed: image},
		{ID: "launcher", Name: "应用列表桌面", Optional: true},
		{ID: "ime", Name: "宿主输入法", Optional: true},
	}
}

// TestComponentsItemImageChoice: adb installed, the emulator has its own item.
func TestComponentsItemImageChoice(t *testing.T) {
	comps := imageTestComponents(true, true, false) // Android 14 not installed
	const (
		classicName = "系统镜像 Android 14 Google APIs x86_64"
		nextName    = root.NextSystemImageName
	)
	cases := []struct {
		name       string
		choice     root.ImageChoice
		ok         bool
		reason     string
		adviceHave string
	}{
		{"neither, new engine usable: the choice is the missing item", root.ImageChoice{Available: true}, false,
			"这个目录里缺少：" + root.SystemImageChoiceName, root.FetchComponentsChoiceAdvice},
		{"Android 17 only, new engine usable: passes and names Android 17", root.ImageChoice{Available: true, Next: true}, true,
			"平台工具（adb）、" + nextName, ""},
		{"neither, new engine unusable: the classic item as before", root.ImageChoice{}, false,
			"这个目录里缺少：" + classicName, "补:" + classicName},
		{"Android 17 only, new engine unusable: the classic item as before", root.ImageChoice{Next: true}, false,
			"这个目录里缺少：" + classicName, "补:" + classicName},
	}
	for _, c := range cases {
		it := componentsItemFor(comps, c.choice, choiceAdvice)
		if it.OK == nil || *it.OK != c.ok || !it.Blocking || it.Reason != c.reason {
			t.Errorf("%s: %+v", c.name, it)
		}
		if c.adviceHave != "" && it.Advice != c.adviceHave {
			t.Errorf("%s: advice %q, want %q", c.name, it.Advice, c.adviceHave)
		}
		if c.ok && it.Advice != "" {
			t.Errorf("%s: a passed item has advice %q", c.name, it.Advice)
		}
	}
	// adb missing as well: still one advice, the one that offers both images
	it := componentsItemFor(imageTestComponents(false, true, false), root.ImageChoice{Available: true}, choiceAdvice)
	if it.OK == nil || *it.OK || it.Reason != "这个目录里缺少：平台工具（adb）、"+root.SystemImageChoiceName || it.Advice != root.FetchComponentsChoiceAdvice {
		t.Errorf("no adb, no image: %+v", it)
	}
	// Android 17 does not stand in for a missing adb
	it = componentsItemFor(imageTestComponents(false, true, false), root.ImageChoice{Available: true, Next: true}, choiceAdvice)
	if it.OK == nil || *it.OK || it.Reason != "这个目录里缺少：平台工具（adb）" {
		t.Errorf("no adb, Android 17: %+v", it)
	}
	// the caller's list is not changed: check's own "components" stay the classic facts
	if comps[2].Installed || comps[2].Name != classicName {
		t.Errorf("the component list was changed: %+v", comps[2])
	}
}

// TestComponentsItemForKeepsRootsWithAndroid14: where Android 14 is installed (every root made before the choice) or
// the new engine is not usable, the item is the one componentsItem always gave.
func TestComponentsItemForKeepsRootsWithAndroid14(t *testing.T) {
	for _, comps := range [][]root.ComponentStatus{
		imageTestComponents(true, true, true), imageTestComponents(false, true, true), imageTestComponents(true, false, true),
		imageTestComponents(true, true, false), imageTestComponents(false, false, false),
	} {
		for _, choice := range []root.ImageChoice{
			{}, {Next: true}, // the new engine is not usable
			{Available: true, Classic: true, Next: false}, {Available: true, Classic: true, Next: true},
		} {
			if choice.Available && !comps[2].Installed {
				continue // the classic image is what the choice says: only consistent pairs
			}
			want := componentsItem(comps, choiceAdvice)
			if got := componentsItemFor(comps, choice, choiceAdvice); !reflect.DeepEqual(got, want) {
				t.Errorf("%+v %+v:\n got %+v\nwant %+v", comps, choice, got, want)
			}
		}
	}
}

// TestSystemImageInfo: the field is there only where the choice changes the answer, and says which image meets it.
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
		`{"kind":"next","name":"系统镜像 Android 37.0 Google APIs x86_64","installed":false}]}` {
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

// TestRootAccelerationItem: the acceleration item of the root's own check is the classic probe's, except where Android 17
// alone meets the image item: then it is the new engine's, with its reason (ModAVD/ModAVD#576).
func TestRootAccelerationItem(t *testing.T) {
	classic := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(true), Blocking: true, Reason: "classic probe"}
	next := CheckItem{ID: "acceleration", Title: "硬件虚拟化", OK: checkOK(false), Blocking: true, Reason: "new engine probe", Advice: "fix it"}
	for _, c := range []struct {
		name   string
		choice root.ImageChoice
		want   CheckItem
	}{
		{"Android 17 only, new engine usable: the new engine's probe", root.ImageChoice{Available: true, Next: true}, next},
		{"neither image: the classic probe, as before", root.ImageChoice{Available: true}, classic},
		{"Android 14: the classic probe", root.ImageChoice{Available: true, Classic: true}, classic},
		{"both images: the classic probe", root.ImageChoice{Available: true, Classic: true, Next: true}, classic},
		{"new engine not usable: the classic probe whatever is on disk", root.ImageChoice{Next: true}, classic},
		{"nothing", root.ImageChoice{}, classic},
	} {
		if got := rootAccelerationItem(c.choice, classic, next); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
