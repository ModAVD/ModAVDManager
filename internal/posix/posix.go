// Package posix contains host primitives shared by macOS and Linux.
// Guest operations live in separate packages so the host layer can
// depend on these helpers without pulling in adb or the emulator.
package posix

// GameGateEnv carries a one-use path. It never contains an app ID or credentials.
const GameGateEnv = "MODAVD_GAME_WINDOW_GATE"
