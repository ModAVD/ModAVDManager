package contract

import (
	"encoding/json"
	"strings"
	"testing"

	"modavd/internal/root"
)

func TestRootInfoSetBuild(t *testing.T) {
	var info RootInfo
	info.SetBuild(root.LegacyEmuBuild(41))
	if info.BuildID != "mas-41" || info.Build != 41 {
		t.Fatalf("mas-41: %+v", info)
	}
	b, _ := root.ParseEmuBuild("0.42.0")
	info.SetBuild(b)
	if info.BuildID != "0.42.0" || info.Build != 0 {
		t.Fatalf("0.42.0: %+v", info)
	}
	info.SetBuild(root.EmuBuild{})
	if info.BuildID != "" || info.Build != 0 {
		t.Fatalf("unknown: %+v", info)
	}
	out, _ := json.Marshal(info)
	if strings.Contains(string(out), "build_id") || !strings.Contains(string(out), `"build":0`) {
		t.Fatalf("unknown JSON: %s", out)
	}
}
