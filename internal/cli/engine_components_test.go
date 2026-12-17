//go:build windows

package cli

import (
	"context"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/components"
	"modavd/internal/engine"
	"modavd/internal/root"
)

// TestComponentsFetchEngineNext: --engine next reaches the fetch without any
// preview variable (the new engine is open on Windows); --engine classic is
// retired, like every entry point that would download the Android 14 image.
func TestComponentsFetchEngineNext(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "")
	h := newHarness()
	h.useRoot(componentsRoot(t))
	calls := 0
	var got components.Options
	h.fetch = func(_ context.Context, _ *root.Root, o components.Options) (*components.Result, error) {
		calls++
		got = o
		res := &components.Result{}
		if o.EngineNext {
			res.Engine = root.NextEngineName
		}
		return res, nil
	}
	res := h.run(t, nil, "--quiet", "components", "fetch", "--engine", "next", "--accept-license")
	if res.code != 0 {
		t.Fatalf("no preview variable: exit %d %q", res.code, res.stderr)
	}
	if !got.EngineNext {
		t.Fatalf("--engine next did not reach the fetch: %+v", got)
	}
	if !strings.Contains(res.stdout, "完成，可以新建新类型实例了。") || strings.Contains(res.stdout, "完成，可以新建实例了") {
		t.Fatalf("next summary %q", res.stdout)
	}
	res = h.run(t, nil, "--quiet", "components", "fetch", "--engine", "classic", "--accept-license")
	if res.code != 2 || calls != 1 || !strings.Contains(res.stderr, avd.ClassicCreationRetired) {
		t.Fatalf("--engine classic: exit %d, %d fetches, %q", res.code, calls, res.stderr)
	}
	if opts := entryOf(findCommand("components")).Options; !helpHas(opts, "--engine") {
		t.Error("--engine is not in components help without the preview variable")
	}
	t.Setenv(engine.PreviewEnv, "1")
	if res = h.run(t, nil, "--quiet", "components", "fetch", "--engine", "next", "--accept-license"); res.code != 0 || !got.EngineNext {
		t.Fatalf("with the preview variable: exit %d, options %+v, %q", res.code, got, res.stderr)
	}
}

func helpHas(opts []HelpOption, flag string) bool {
	for _, o := range opts {
		if o.Flag == flag || strings.HasPrefix(o.Flag, flag+" ") {
			return true
		}
	}
	return false
}
