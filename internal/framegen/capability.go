package framegen

import (
	"bytes"
	"encoding/json"
)

// Capability is what this computer can do with a runtime.
type Capability struct {
	Available     bool `json:"available"`
	MaxMultiplier int  `json:"max_multiplier"`
}

// ParseCapabilities reads what the window program says about the graphics cards. The runtimes print lines of their own;
// the answer is the last one.
func ParseCapabilities(out []byte) (map[string]Capability, error) {
	out = bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(out, '\n'); i >= 0 {
		out = out[i+1:]
	}
	var answer struct {
		DLSS, XeSS Capability
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		return nil, err
	}
	caps := map[string]Capability{XeSS: answer.XeSS, DLSS: answer.DLSS}
	for id, c := range caps {
		c.MaxMultiplier = min(c.MaxMultiplier, maxMultiplier[id])
		if !c.Available || c.MaxMultiplier < MinMultiplier {
			c = Capability{}
		}
		caps[id] = c
	}
	return caps, nil
}
