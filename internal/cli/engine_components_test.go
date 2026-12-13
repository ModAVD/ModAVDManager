//go:build windows

package cli

import (
	"context"
	"strings"
	"testing"

	"modavd/internal/components"
	"modavd/internal/engine"
	"modavd/internal/root"
)

// TestComponentsFetchEngineNextPreview: --engine next is refused while the
// preview switch is off (before the root is looked up), and reaches the fetch
// when it is on. --engine classic is the default either way.
func TestComponentsFetchEngineNextPreview(t *testing.T) {
	t.Setenv(engine.PreviewEnv, "")
	h := newHarness()
	calls := new(int)
	h.resolve = func(string) (*root.Root, error) {
		*calls++
		return nil, nil
	}
	res := h.run(t, nil, "--json", "components", "fetch", "--engine", "next", "--accept-license")
	e := envelope(t, res.stdout)["error"].(map[string]any)
	if res.code != 4 || e["code"] != "unsupported" || !strings.Contains(e["message"].(string), "预览") || *calls != 0 {
		t.Fatalf("preview off: exit %d %v, root looked up %d times", res.code, e, *calls)
	}
	if opts := entryOf(findCommand("components")).Options; helpHas(opts, "--engine") {
		t.Error("--engine is in components help while the preview switch is off")
	}

	t.Setenv(engine.PreviewEnv, "1")
	h = newHarness()
	h.useRoot(componentsRoot(t))
	var got components.Options
	h.fetch = func(_ context.Context, _ *root.Root, o components.Options) (*components.Result, error) {
		got = o
		res := &components.Result{}
		if o.EngineNext {
			res.Engine = root.NextEngineName
		}
		return res, nil
	}
	res = h.run(t, nil, "--quiet", "components", "fetch", "--engine", "next", "--accept-license")
	if res.code != 0 {
		t.Fatalf("preview on: exit %d %q", res.code, res.stderr)
	}
	if !got.EngineNext {
		t.Fatalf("--engine next did not reach the fetch: %+v", got)
	}
	if !strings.Contains(res.stdout, "完成，可以新建新类型实例了。") || strings.Contains(res.stdout, "完成，可以新建实例了") {
		t.Fatalf("next summary %q", res.stdout)
	}
	res = h.run(t, nil, "--quiet", "components", "fetch", "--engine", "classic", "--accept-license")
	if res.code != 0 || got.EngineNext {
		t.Fatalf("--engine classic: exit %d, options %+v", res.code, got)
	}
	if !strings.Contains(res.stdout, "完成，可以新建实例了；") || strings.Contains(res.stdout, "新类型") {
		t.Fatalf("classic summary %q", res.stdout)
	}
	if opts := entryOf(findCommand("components")).Options; !helpHas(opts, "--engine") {
		t.Error("--engine is not in components help while the preview switch is on")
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
