package hostlaunch

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"strconv"

	"modavd/internal/keymap"
	"modavd/internal/root"
)

// NextKeymapEnv is separate from the legacy variables. Older Fishtank
// versions must not load a selection that requires a paired window via the legacy path.
func NextKeymapEnv(r *root.Root, index int, legacy bool) ([]string, string) {
	env := KeymapEnv(r, index, legacy)
	exe, err := os.Executable()
	if err != nil || !root.CurrentPlatform().Windows() {
		return env, ""
	}
	session := rand.Text()
	context, _ := json.Marshal(struct {
		Protocol         int      `json:"protocol"`
		Session          string   `json:"session"`
		Root             string   `json:"root"`
		Instance         int      `json:"instance"`
		Document         string   `json:"document"`
		CLI              string   `json:"cli"`
		MaxSchemaVersion int      `json:"maxSchemaVersion"`
		Features         []string `json:"features"`
	}{1, session, r.Dir, index, keymap.Path(r, index), exe, keymap.MacroVersion,
		[]string{keymap.PressReleaseFeature, keymap.MacroControlsFeature, keymap.SwipeToCursorFeature, keymap.ExtendedKeysFeature, keymap.WheelAimFeature, "recordings.v1"}})
	return append(env, "MODAVD_KEYMAP_NEXT="+string(context)), session
}

// KeymapEnv binds a verified managed window to its instance's keymap.
func KeymapEnv(r *root.Root, index int, attach bool) []string {
	if !attach || !root.CurrentPlatform().Windows() {
		return nil
	}
	// Both Manager and CLI can handle the editor callback. Use the binary
	// that launched this window so --root can point at an older package.
	exe, _ := os.Executable()
	document := keymap.Path(r, index)
	// Bind the writable instance to its document. A standalone launch can
	// override any of the individual variables inherited from a managed window.
	owner, _ := json.Marshal(struct {
		Root     string `json:"root"`
		Instance int    `json:"instance"`
		Document string `json:"document"`
	}{r.Dir, index, document})
	return []string{
		"MODAVD_KEYMAP_DOCUMENT=" + document,
		"MODAVD_KEYMAP_MANAGER_PROTOCOL=1",
		"MODAVD_KEYMAP_CAPABILITY_REPORT=" + document + ".capabilities.json",
		"MODAVD_KEYMAP_MANAGED_CONTEXT=" + string(owner),
		"MODAVD_KEYMAP_CLI=" + exe,
		"MODAVD_KEYMAP_INSTANCE=" + strconv.Itoa(index),
		"MODAVD_KEYMAP_ROOT=" + r.Dir,
	}
}
