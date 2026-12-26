//go:build windows

package instancearchive

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsRawAllocationSkipsCoarseMapHoles(t *testing.T) {
	const size = 128 << 20
	p := filepath.Join(t.TempDir(), "sparse.img")
	f, e := newSparse(p, size)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	for _, at := range []int64{0, 90 << 20} {
		if _, e := f.WriteAt([]byte{7}, at); e != nil {
			t.Fatal(e)
		}
	}
	if e = f.Sync(); e != nil {
		t.Fatal(e)
	}
	c := Codec{Tool: func(_ context.Context, _ time.Duration, _ ...string) ([]byte, []byte, int, error) {
		return []byte(`[{"start":0,"length":134217728,"offset":0,"depth":0,"zero":false,"data":true}]`), nil, 0, nil
	}}
	plan, e := c.plan(t.Context(), p, "raw", size)
	if e != nil || len(plan.runs) != 2 || plan.runs[0].off != 0 || plan.runs[1].off != 90<<20 || plan.bytes > 1<<20 {
		t.Fatalf("coarse map was not intersected with real sparse ranges: %+v, %v", plan, e)
	}
}

func TestWindowsRawInputKeepsLocalPath(t *testing.T) {
	path := `D:\avd,cache.direct=off\temp dir\merge.raw`
	payload, ok := strings.CutPrefix(rawInput(path), "json:")
	var spec struct {
		Driver string
		File   struct {
			Driver, Filename string
			Cache            struct{ Direct bool }
		}
	}
	if !ok || json.Unmarshal([]byte(payload), &spec) != nil || spec.Driver != "raw" ||
		spec.File.Driver != "file" || spec.File.Filename != path || !spec.File.Cache.Direct {
		t.Fatalf("unexpected qemu-img raw input: %s", payload)
	}
}
