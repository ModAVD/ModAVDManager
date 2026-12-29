package window

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"modavd/internal/framegen"
	"modavd/internal/root"
)

// capabilityTimeout: NVIDIA's runtime can take many seconds to start on a busy card.
const capabilityTimeout = 45 * time.Second

var askWindow = askWindowProgram // tests

var capabilities struct {
	sync.Mutex
	of   string
	caps map[string]framegen.Capability
}

// FrameGenCapabilities asks the window program what this computer's graphics cards can do with the XeSS and DLSS
// runtimes that have been downloaded. It can take seconds, so only the settings page asks, and the answer is kept until
// the window program or the downloaded runtimes change. FSR runs on every card.
func FrameGenCapabilities(ctx context.Context, r *root.Root) (map[string]framegen.Capability, error) {
	exe := Exe(r)
	st, err := os.Stat(exe)
	if err != nil || !framegen.Supported(exe) {
		return map[string]framegen.Capability{}, nil
	}
	of := ""
	for _, rt := range framegen.Runtimes() {
		if rt.ID == framegen.FSR || !rt.Ready(rt.Path(r.SDK())) {
			continue
		}
		if err := framegen.Place(r.SDK(), filepath.Dir(exe), rt.ID); err != nil {
			return nil, err
		}
		of += rt.ID + rt.Version + " "
	}
	if of == "" {
		return map[string]framegen.Capability{}, nil
	}
	of += exe + st.ModTime().String()
	capabilities.Lock()
	defer capabilities.Unlock()
	if capabilities.of == of {
		return capabilities.caps, nil
	}
	ctx, cancel := context.WithTimeout(ctx, capabilityTimeout)
	defer cancel()
	out, err := askWindow(ctx, exe)
	if err != nil {
		return nil, err
	}
	caps, err := framegen.ParseCapabilities(out)
	if err != nil {
		return nil, err
	}
	capabilities.of, capabilities.caps = of, caps
	return caps, nil
}
