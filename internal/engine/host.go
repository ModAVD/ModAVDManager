package engine

import (
	"os"
	"strings"

	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The process boundary for existing callers. Keep host discovery out of the
// registry and policy. Polling paths need only a definition, not a full Spec.
var hostPlatform = root.CurrentPlatform()

// PreviewEnv enables explicit entry points for preview-only engines.
const PreviewEnv = "MODAVD_PREVIEW_ENGINES"

func PreviewEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(PreviewEnv))) {
	case "", "0", "false", "off", "no":
		return false
	}
	return true
}

// HostPolicy snapshots the switch once for this operation.
func HostPolicy() Policy {
	p := PolicyFor(hostPlatform, PreviewEnabled())
	p.next.spec.Runtime = boundRuntime(p.next.spec.Runtime)
	return p
}

// Offered is the preview gate for existing boot and feature entry points.
// It does not decide host support, creation eligibility or the default.
func Offered(spec Spec) bool {
	return offered(spec, PreviewEnabled())
}

// DefaultForHost deliberately has no dependency on the preview switch.
func DefaultForHost() Kind { return PolicyFor(hostPlatform, false).Default() }

func boundRuntime(rt Runtime) Runtime {
	if rt.Process == DarwinNextProcess && displayAvailable() {
		rt.Window = WindowManager
	}
	return rt
}

func (k Kind) Runtime() Runtime { return boundRuntime(definitionFor(hostPlatform, k).Runtime) }

// InstanceLauncher returns no launcher for an unknown engine or one this
// host cannot run. Neither case may fall through to SDK process matching.
func InstanceLauncher(meta *jsonord.Obj) LaunchMode {
	k, known := Of(meta)
	if !known {
		return NoLauncher
	}
	d := definitionFor(hostPlatform, k)
	if !d.supported {
		return NoLauncher
	}
	return d.Launch
}

// NextOnlyHost distinguishes host support from the content of an installed package.
func NextOnlyHost() bool {
	p := hostPlatform
	return definitionFor(p, Next).supported && !definitionFor(p, Classic).supported
}

// For returns the description and whether this host can launch the engine.
func For(k Kind) (Spec, bool) {
	s, ok := specFor(hostPlatform, k)
	s.Runtime = boundRuntime(s.Runtime)
	return s, ok
}
