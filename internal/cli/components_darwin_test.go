//go:build darwin && arm64

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestMacComponentOptions(t *testing.T) {
	for _, cmd := range []string{"components", "create"} {
		b, err := json.Marshal(entryOf(findCommand(cmd)))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"--play-store", "import-playstore", "KernelSU", "--data-encryption", "API35"} {
			if bytes.Contains(b, []byte(s)) {
				t.Errorf("%s advertises %s", cmd, s)
			}
		}
	}
	var out, diagnostics bytes.Buffer
	code := Main([]string{"--json", "components", "import-playstore", "absent.zip"}, strings.NewReader(""), &out, &diagnostics)
	if code != 4 || !strings.Contains(out.String(), "unsupported") {
		t.Fatalf("unexpected import response: %d %s %s", code, out.String(), diagnostics.String())
	}
}

func TestMacUnknownComponentAction(t *testing.T) {
	var out, diagnostics bytes.Buffer
	code := Main([]string{"--json", "components", "bad-action"}, strings.NewReader(""), &out, &diagnostics)
	text := out.String()
	if code == 0 || !strings.Contains(text, "bad-action") || !strings.Contains(text, "fetch") ||
		strings.Contains(text, "import-playstore") || strings.Contains(text, "import-ksu") || strings.Contains(text, "prune-legacy") {
		t.Fatalf("unexpected actions: %d %s %s", code, text, diagnostics.String())
	}
}
