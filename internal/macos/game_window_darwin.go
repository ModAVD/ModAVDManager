//go:build darwin && arm64 && cgo

package macos

/*
#cgo LDFLAGS: -framework AppKit
#include <stdint.h>
int modavd_activate_game_window(uint32_t pid, uint64_t created);
*/
import "C"

// ActivateGameWindow asks macOS to bring back an existing Classic
// window. The system can decline activation. Never synthesize input,
// request Accessibility access, or launch another copy as a fallback.
func ActivateGameWindow(p Process) bool {
	if p.PID == 0 || p.Created == 0 {
		return false
	}
	return C.modavd_activate_game_window(C.uint32_t(p.PID), C.uint64_t(p.Created)) != 0
}
