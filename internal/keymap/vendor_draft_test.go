package keymap

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func draftOptions() VendorOptions {
	return VendorOptions{
		Source: VendorLDPlayer, KeyboardLayout: VendorUSQWERTY, OfferDrafts: true,
		Capabilities: Capabilities{Protocol: 1, Execute: []string{"keymap.v1", guestKeyV1},
			Edit: []string{"keymap.v1", guestKeyV1}, GuestKeys: []string{guestKeyEscape}},
	}
}

func TestLDPlayerDraftKeepsCompatibleImportSeparate(t *testing.T) {
	data := escapeFixture(t, escapeCurve, escapeMacro)
	p, err := PreviewVendor(bytes.NewReader(data), draftOptions())
	if err != nil {
		t.Fatal(err)
	}
	p.DraftHash = "reviewed"
	before, _ := json.Marshal(p)
	for _, rows := range [][]int{nil, {4, 4}, {0}, {-1}, {12}, {1}, {4, 8}, {11}} {
		if _, err := p.DraftExchange(p.DraftHash, rows, true); err == nil {
			t.Fatalf("accepted %v", rows)
		}
	}
	if _, err := p.DraftExchange(p.DraftHash, []int{4}, false); err == nil {
		t.Fatal("omitted rows require separate consent")
	}
	for mask := 1; mask < 16; mask++ {
		var rows []int
		for i, n := range []int{4, 5, 6, 10} {
			if mask&(1<<i) != 0 {
				rows = append(rows, n)
			}
		}
		slices.Reverse(rows)
		x, err := p.DraftExchange(p.DraftHash, rows, true)
		if err != nil {
			t.Fatal(err)
		}
		profile := x.Profiles[0]
		if len(profile.Bindings) != 4+len(rows) || !reflect.DeepEqual(profile.Bindings[:4], p.Candidate.Profiles[0].Bindings) ||
			len(profile.VendorOrigin.Omitted) != 7-len(rows) {
			t.Fatalf("unexpected draft for %v: %+v", rows, profile)
		}
		for _, o := range profile.VendorOrigin.Omitted {
			if slices.Contains(rows, o.Row) {
				t.Fatalf("row %d still marked omitted", o.Row)
			}
		}
		data, _ := json.Marshal(x)
		if _, err := DecodeExchange(bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := json.Marshal(p)
	if !bytes.Equal(before, after) || p.Rows[3].Supported || p.Rows[9].Supported {
		t.Fatal("draft export changed the reviewed preview")
	}
	got := p.Rows[3].Rewrite
	want := []Step{{Type: "tap", Point: []float64{300.0 / 1279, 140.0 / 719}, DurationMS: 2},
		{Type: "wait", DurationMS: 10}, {Type: "tap", Point: []float64{400.0 / 1279, 210.0 / 719}, DurationMS: 2}}
	if got.Type != "sequence" || !reflect.DeepEqual(got.Steps, want) || p.Rows[9].Rewrite.Mode != "hold" {
		t.Fatalf("unexpected alternatives: %+v, %+v", got, p.Rows[9].Rewrite)
	}
}

func TestLDPlayerStandaloneMacroDraft(t *testing.T) {
	p, err := PreviewVendor(bytes.NewReader(escapeFixture(t, escapeCurve, escapeMacro)), draftOptions())
	if err != nil {
		t.Fatal(err)
	}
	p.DraftHash = "reviewed"
	if _, err := p.DraftMacros(p.DraftHash, []int{4}, true); err == nil {
		t.Fatal("missing v2 capability")
	}
	p.MacroDraft = true
	for _, bad := range [][]int{nil, {1}, {4, 4}, {4, 10}} {
		if _, err := p.DraftMacros(p.DraftHash, bad, true); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if _, err := p.DraftMacros(p.DraftHash, []int{4}, false); err == nil {
		t.Fatal("missing omission confirmation")
	}
	if _, err := p.DraftMacros("stale", []int{4}, true); err == nil {
		t.Fatal("accepted stale draft")
	}
	x, err := p.DraftMacros(p.DraftHash, []int{6, 4}, true)
	if err != nil || x.Format != MacroFormat || x.Profiles != nil || len(x.Macros) != 2 || x.Macros[0].ID != "ldplayer-4" {
		t.Fatalf("draft: %+v %v", x, err)
	}
	for i, n := range []int{4, 6} {
		for j, step := range x.Macros[i].OnPress {
			v1 := p.Rows[n-1].Rewrite.Steps[j]
			if step.Op != v1.Type || *step.DurationMS != v1.DurationMS || !slices.Equal(step.Point, v1.Point) {
				t.Fatalf("changed step %v vs %v", step, v1)
			}
		}
	}
	b, _ := json.Marshal(x)
	if _, err := DecodeExchange(bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
}

func TestLDPlayerDraftRequirements(t *testing.T) {
	input := escapeFixture(t, escapeCurve, escapeMacro)
	for _, test := range []struct{ from, to string }{
		{`,"hireslatency":0`, ""}, {`"hireslatency":0`, `"hireslatency":1`},
		{`"key":82`, `"key":68`}, {"wait 12", "wait 15"}, {"wait 12", "wait 12\\ronup"},
		{"touch 300 140", "touch 300 140 20"}, {"touch 300 140", "touch 1280 140"},
	} {
		data := bytes.Replace(input, []byte(test.from), []byte(test.to), 1)
		p, err := PreviewVendor(bytes.NewReader(data), draftOptions())
		if bytes.Equal(data, input) || err != nil || p.Rows[3].Rewrite != nil {
			t.Errorf("unexpected rewrite after replacing %q: %v", test.from, err)
		}
	}
	for _, change := range []func(*VendorOptions){
		func(o *VendorOptions) { o.OfferDrafts = false },
		func(o *VendorOptions) { o.KeyboardLayout = "" },
		func(o *VendorOptions) { o.Capabilities.Protocol++ },
		func(o *VendorOptions) { o.Capabilities.Execute = nil },
		func(o *VendorOptions) { o.Capabilities.Edit = nil },
	} {
		opts := draftOptions()
		change(&opts)
		p, err := PreviewVendor(bytes.NewReader(input), opts)
		if err != nil || slices.ContainsFunc(p.Rows, func(row VendorRow) bool { return row.Rewrite != nil }) {
			t.Fatalf("unexpected rewrite with %+v: %v", opts, err)
		}
	}
}

func TestDraftWithoutCompatibleBindings(t *testing.T) {
	data := macroFixture(t, []string{"size 1280 720\ntouch 0 0\nwait 30\ntouch 1279 719"}, false)
	var src map[string]json.RawMessage
	if err := json.Unmarshal(data, &src); err != nil {
		t.Fatal(err)
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(src["keyboardMappings"], &rows); err != nil {
		t.Fatal(err)
	}
	src["keyboardMappings"], _ = json.Marshal(rows[:1])
	src["configInfo"] = json.RawMessage(`{"version":0,"packageNameType":0,"packageNamePattern":"org.example.game","resolutionType":1,"resolutionPattern":{"width":1280,"height":720}}`)
	data, _ = json.Marshal(src)
	p, err := PreviewVendor(bytes.NewReader(data), draftOptions())
	if err != nil || p.Candidate != nil {
		t.Fatalf("unexpected compatible preview: %+v, %v", p, err)
	}
	p.DraftHash = "reviewed"
	x, err := p.DraftExchange(p.DraftHash, []int{1}, false)
	if err != nil {
		t.Fatal(err)
	}
	got := x.Profiles[0]
	if got.Application == nil || got.Application.PackageName != "org.example.game" || got.VendorOrigin != nil ||
		!slices.Equal(got.Bindings[0].Action.Steps[2].Point, []float64{1, 1}) {
		t.Fatalf("lost package or edge pixel: %+v", got)
	}
}
