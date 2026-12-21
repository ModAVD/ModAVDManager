// Package windowfps defines the per-instance Android primary-display FPS overlay preference.
package windowfps

import (
	"modavd/internal/jsonord"
	"strings"
)

const MetaKey = "showWindowFps"
const envKey = "MODAVD_SHOW_FPS"

func Enabled(meta *jsonord.Obj) bool {
	if meta == nil {
		return false
	}
	on, _ := meta.Get(MetaKey).BoolVal()
	return on
}

// Environment sets the instance preference explicitly, overriding any inherited
// value. Windows environment variable names are case insensitive.
func Environment(env []string, enabled bool) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(key, envKey) {
			out = append(out, entry)
		}
	}
	value := "0"
	if enabled {
		value = "1"
	}
	return append(out, envKey+"="+value)
}
