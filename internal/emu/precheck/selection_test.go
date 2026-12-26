package precheck

import (
	"slices"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
)

// The component check runs on the chosen engine. Even a complete installation
// of the other engine cannot change an omitted or explicit request.
func TestSelectionWithMissingComponents(t *testing.T) {
	for _, tc := range []struct {
		host          string
		request, want engine.Kind
	}{
		{"win", "", engine.Next},
		{"linux", "", engine.Next},
		{"macos", "", engine.Next},
		{"win", engine.Next, engine.Next},
		{"macos", engine.Next, engine.Next},
	} {
		t.Run(tc.host+"/"+string(tc.request), func(t *testing.T) {
			host := root.Platform{MirrorOS: tc.host, Emulator: "emulator"}
			if tc.host == "macos" {
				host = root.DarwinPlatform()
			}
			p := engine.PolicyFor(host, true)
			for _, missing := range []string{"", "platform-tools", "emulator", "system-image"} {
				spec, reason := p.Select(tc.request)
				if reason != engine.Allowed || spec.Kind != tc.want {
					t.Fatalf("selected %q, refusal %v, want %q", spec.Kind, reason, tc.want)
				}
				var rows []root.ComponentStatus
				for _, id := range []string{"platform-tools", "emulator", "system-image"} {
					rows = append(rows, root.ComponentStatus{ID: id, Name: id, Installed: id != missing})
				}
				item := CheckItem{ID: "emulator", Blocking: true, OK: checkOK(missing != "emulator")}
				got := engineCheck(spec.Kind, rows, item, nil, func([]string) string { return "" })
				var want []string
				if missing != "" {
					want = []string{missing}
				}
				if got.Kind != string(tc.want) || got.Ready != (missing == "") || !slices.Equal(got.Missing, want) {
					t.Errorf("missing %q: got %+v", missing, got)
				}
			}
		})
	}
}
