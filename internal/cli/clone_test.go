//go:build windows

package cli

import (
	"strings"
	"testing"
)

func TestRunClone(t *testing.T) {
	h := newHarness()
	r := h.run(t, nil, "clone", "mas_1", "--title", "副本")
	if r.code != 0 || !strings.Contains(r.stdout, "已把实例 1 复制成") || !strings.Contains(r.stdout, "复制了 3.0 GB") {
		t.Fatalf("clone: %+v", r)
	}
	if len(h.fake.calls) != 1 || h.fake.calls[0] != "clone 1 副本" {
		t.Fatalf("calls %v", h.fake.calls)
	}
	if !strings.Contains(r.stderr, "复制中 50%") {
		t.Errorf("progress not logged: %q", r.stderr)
	}
	r = h.run(t, nil, "clone", "1", "--json")
	env := envelope(t, r.stdout)
	data, _ := env["data"].(map[string]any)
	if env["ok"] != true || data["source"] != float64(1) || data["copied_bytes"] != float64(3<<30) {
		t.Fatalf("json %v", env)
	}
	if r := h.run(t, nil, "clone"); r.code == 0 {
		t.Fatal("no index accepted")
	}
}

func TestRunSharedClone(t *testing.T) {
	h := newHarness()
	if r := h.run(t, nil, "clone", "1", "--shared", "--title", "copy"); r.code != 0 || len(h.fake.calls) != 2 || h.fake.calls[0] != "shared" || h.fake.calls[1] != "clone 1 copy" {
		t.Fatalf("shared clone: %+v %v", r, h.fake.calls)
	}
	for _, op := range []string{"share", "shared", "verify-shared", "detach"} {
		if r := h.run(t, nil, "disk", "3", op, "--json"); r.code != 0 || h.fake.calls[len(h.fake.calls)-1] != op+" 3" {
			t.Fatalf("disk %s: %+v", op, r)
		}
	}
}
