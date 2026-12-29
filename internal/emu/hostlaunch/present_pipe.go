package hostlaunch

import "strings"

const presentPipeRead = "MODAVD_PRESENT_PIPE_READ"
const presentPipeWrite = "MODAVD_PRESENT_PIPE_WRITE"

// Reserved host-only capability handoff: never forward an inherited
// environment setting or instance-provided override. Only the freshly
// created private pair can reintroduce these two internal values.
func StripPresentPipeEnv(env []string) []string {
	if env == nil {
		return nil
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, presentPipeRead) ||
			strings.EqualFold(key, presentPipeWrite) ||
			strings.EqualFold(key, "MODAVD_PRESENT_PIPE_FDS") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
