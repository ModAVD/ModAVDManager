package cli

import (
	"context"
	"fmt"
	"io"
	"modavd/internal/emu/ksu"
	"modavd/internal/errs"
)

func runUnityRefresh(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	if c.inv.pos[1] != "apply" || !c.inv.boolOpt("yes") || !c.inv.boolOpt("authorized-app") {
		return nil, errs.New(errs.Usage, "Unity developer session requires apply, --yes and --authorized-app")
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	provider, ok := m.(interface {
		ApplyUnityRefresh(context.Context, int, ksu.UnitySessionOptions) (ksu.UnitySessionResult, error)
	})
	if !ok {
		return nil, errs.New(errs.Unsupported, "Unity refresh developer session unavailable")
	}
	return provider.ApplyUnityRefresh(c.ctx, i, ksu.UnitySessionOptions{
		Python: c.inv.strOpt("python"), LoaderDir: c.inv.strOpt("loader-dir"), NativeLibrary: c.inv.strOpt("native-library"), FridaServer: c.inv.strOpt("frida-server"),
		Package: c.inv.strOpt("package"), APKSHA: c.inv.strOpt("apk-sha256"), Activity: c.inv.strOpt("activity"), BoundaryModule: c.inv.strOpt("owned-boundary-module"), BoundarySymbol: c.inv.strOpt("owned-boundary-symbol"),
		FPS: c.inv.intOpt("fps"), Seconds: c.inv.intOpt("seconds"), ExperimentalAsync: c.inv.boolOpt("experimental-async-unity-main"), AuthorizedApp: c.inv.boolOpt("authorized-app"),
	})
}
func humanUnityRefresh(w io.Writer, data any) {
	if r, ok := data.(ksu.UnitySessionResult); ok && r.Applied != nil && r.Restored != nil {
		switch {
		case r.Applied.Code == 1:
			fmt.Fprintf(w, "Native target unchanged: %d (no mutation; not measured FPS); transport cleaned: %t\n", r.Applied.Before, r.Cleaned)
		case r.Restored.Code == 2:
			fmt.Fprintf(w, "Native target: %d -> %d; newer app-selected value %d preserved (not measured FPS); transport cleaned: %t\n", r.Applied.Before, r.Applied.After, r.Restored.After, r.Cleaned)
		default:
			fmt.Fprintf(w, "Native target: %d -> %d -> %d (not measured FPS); transport cleaned: %t\n", r.Applied.Before, r.Applied.After, r.Restored.After, r.Cleaned)
		}
	}
}
