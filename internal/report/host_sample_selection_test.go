package report

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/root"
)

func TestBoundedHostSampleSelection(t *testing.T) {
	dir := t.TempDir()
	name := "host-samples-incident-0.json"
	src := filepath.Join(dir, name)
	data := `{"samples":[{"cpu":123}],"Events":[{"instance":0,"qemu_pid":100},{"instance":2,"qemu_pid":222},{"qemu_pid":777}]}`
	if err := os.WriteFile(src, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		indices []int
		events  int
	}{
		{"legacy", nil, 3}, {"selected zero", []int{0}, 1}, {"host only", []int{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := collector{opt: CollectOptions{Instances: tc.indices}, ctx: context.Background(), stage: t.TempDir()}
			dest := filepath.Join(c.stage, root.LogsDir, name)
			n, _, err := c.copyBounded(src, dest, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(dest)
			if err != nil {
				t.Fatal(err)
			}
			var w struct {
				Samples []struct{ CPU int }
				Events  []struct{ Instance int }
			}
			if err := json.Unmarshal(b, &w); err != nil {
				t.Fatal(err)
			}
			if len(w.Samples) != 1 || w.Samples[0].CPU != 123 || len(w.Events) != tc.events || int64(len(b)) != n {
				t.Fatalf("unexpected staged sample: %s", b)
			}
			if tc.indices != nil && (strings.Contains(string(b), "222") || strings.Contains(string(b), "777")) {
				t.Fatal("found excluded or unowned event")
			}
			if tc.indices == nil && string(b) != data {
				t.Fatal("changed default snapshot")
			}
		})
	}
}
