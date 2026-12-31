package cli

import "testing"

func TestCCDAffinityFlag(t *testing.T) {
	for _, s := range []string{"off", "auto", "balanced", "0", "1", "01", "invalid", "65", "0-7"} {
		inv, err := parseArgs([]string{"set", "4", "--ccd-affinity", s})
		if err != nil {
			t.Fatal(err)
		}
		req, err := buildUpdateRequest(inv)
		switch s {
		case "off", "auto", "balanced", "0", "1":
			if err != nil || req.CCDAffinity == nil || *req.CCDAffinity != s || req.CPU != nil || req.FPS != nil {
				t.Fatal(s, err)
			}
		default:
			if err == nil {
				t.Fatal("accepted", s)
			}
		}
	}
}
