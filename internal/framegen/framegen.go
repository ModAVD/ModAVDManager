// Package framegen is the test feature that lets the new engine's window program add frames (FSR, XeSS or DLSS) and
// enlarge the picture on this computer: the per-instance choice, the vendors' runtime files, and what the window
// program is told. Android and its screenshots are not touched.
package framegen

import (
	"slices"
	"strconv"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/jsonord"
)

// The choices of Settings.Backend; the vendors' names are also the IDs of their runtimes.
const (
	Off  = "off"
	FSR  = "fsr"
	XeSS = "xess"
	DLSS = "dlss"
)

// Keys of the instance's entry in mas-avd.json.
const (
	BackendKey    = "frameGeneration"
	MultiplierKey = "frameGenerationMultiplier"
	UpscaleKey    = "superResolution"
)

// MinMultiplier: one added frame for each frame of Android.
const MinMultiplier = 2

var (
	backends = []string{Off, FSR, XeSS, DLSS}
	upscales = []string{Off, "1080p", "1440p", "2160p"}
	// the most the vendors' runtimes can do; what the graphics card can do may be less (Capabilities)
	maxMultiplier = map[string]int{FSR: 2, XeSS: 4, DLSS: 6}
)

// Settings is what an instance has chosen. Upscale alone needs no runtime: FSR 1 is in the window program.
type Settings struct {
	Backend    string
	Multiplier int
	Upscale    string
}

// Change is a request to change some of Settings.
type Change struct {
	Backend    *string
	Multiplier *int
	Upscale    *string
}

func (c Change) Any() bool { return c.Backend != nil || c.Multiplier != nil || c.Upscale != nil }

// Validate refuses values no runtime has.
func (c Change) Validate() error {
	if c.Backend != nil && !slices.Contains(backends, *c.Backend) {
		return errs.New(errs.InvalidArgument, "补帧只能是 off、fsr、xess 或 dlss")
	}
	if c.Multiplier != nil && (*c.Multiplier < MinMultiplier || *c.Multiplier > maxMultiplier[DLSS]) {
		return errs.New(errs.InvalidArgument, "补帧倍率只能是 2 到 6")
	}
	if c.Upscale != nil && !slices.Contains(upscales, *c.Upscale) {
		return errs.New(errs.InvalidArgument, "超分辨率只能是 off、1080p、1440p 或 2160p")
	}
	return nil
}

// Write stores the change in the instance's metadata and names what was set in applied.
func (c Change) Write(meta *jsonord.Obj) {
	if c.Backend != nil {
		meta.Set(BackendKey, jsonord.NewString(*c.Backend))
	}
	if c.Multiplier != nil {
		meta.Set(MultiplierKey, jsonord.NewInt(int64(*c.Multiplier)))
	}
	if c.Upscale != nil {
		meta.Set(UpscaleKey, jsonord.NewString(*c.Upscale))
	}
}

// FromMeta reads the choice; what is missing or unknown is off. The multiplier is never more than the runtime has.
func FromMeta(meta *jsonord.Obj) Settings {
	s := Settings{Backend: Off, Multiplier: MinMultiplier, Upscale: Off}
	if meta == nil {
		return s
	}
	if v, ok := meta.Get(BackendKey).Str(); ok && slices.Contains(backends, v) {
		s.Backend = v
	}
	if v, ok := meta.Get(UpscaleKey).Str(); ok && slices.Contains(upscales, v) {
		s.Upscale = v
	}
	if n, ok := meta.Get(MultiplierKey).Int(); ok && n >= MinMultiplier {
		s.Multiplier = int(min(n, int64(max(maxMultiplier[s.Backend], MinMultiplier))))
	}
	return s
}

const (
	generationEnv = "MODAVD_HOST_FRAME_GENERATION"
	upscaleEnv    = "MODAVD_HOST_SUPER_RESOLUTION"
)

// Environment sets what the window program reads. Values inherited from the manager's own environment never count.
func Environment(env []string, s Settings) []string {
	out := make([]string, 0, len(env)+5)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, generationEnv) || strings.HasPrefix(key, upscaleEnv) {
			continue
		}
		out = append(out, entry)
	}
	if s.Backend != Off {
		out = append(out, generationEnv+"=1", generationEnv+"_"+strings.ToUpper(s.Backend)+"=1",
			generationEnv+"_MULTIPLIER="+strconv.Itoa(s.Multiplier))
	}
	if s.Upscale != Off {
		// NVIDIA's frames can only be enlarged by NVIDIA's own runtime; the other two use FSR 1.
		by := "fsr1"
		if s.Backend == DLSS {
			by = DLSS
		}
		out = append(out, upscaleEnv+"="+s.Upscale, upscaleEnv+"_BACKEND="+by)
	}
	return out
}
