package keymap

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

// WindowRuntime is a point-in-time receipt, never part of a saved profile.
// A revision is applied only when the window actually routes game input.
type WindowRuntime struct {
	GuestEpoch      uint32 `json:"guestEpoch"`
	State           string `json:"state"`
	AppliedRevision *int64 `json:"appliedRevision,omitempty"`
	ActiveProfileID string `json:"activeProfileId,omitempty"`
}

func (w WindowRuntime) valid() bool {
	if w.GuestEpoch == 0 {
		return false
	}
	switch w.State {
	case "active":
		return w.AppliedRevision != nil && *w.AppliedRevision >= 0 && *w.AppliedRevision <= MaxRevision && idPattern.MatchString(w.ActiveProfileID)
	case "loading", "disabled", "paused", "guest_stopped", "editing", "text", "incompatible", "unsupported", "unavailable":
		return w.AppliedRevision == nil && w.ActiveProfileID == ""
	}
	return false
}

// A validated HWND alone cannot speak for the guest after a VM restart.
// Match the engine boot the launcher recorded, including the launcher-only
// identity used before QEMU has registered its PID.
func (c Capabilities) currentSession(r *root.Root, index int, kind engine.Kind, window host.Process, s keymapSnapshot) bool {
	if kind != engine.Next || s.nextQemu == nil || s.findProcess == nil {
		return false
	}
	rec, ok := windowrec.Read(r, index)
	if !ok || rec.PID != window.PID || rec.Created != window.Created || rec.Engine != string(kind) || rec.KeymapSession != c.target.Session {
		return false
	}
	for _, p := range s.processes {
		if !strings.HasPrefix(strings.ToLower(p.Name), "qemu-system") ||
			!windowrec.NamesBoot(rec.QemuPID, rec.QemuCreated, rec.EmulatorPID, rec.EmulatorCreated, p) {
			continue
		}
		if ours, _ := s.nextQemu(p); !ours {
			continue
		}
		now, alive := s.findProcess(p.PID)
		return alive && now.PID == p.PID && now.Created == p.Created
	}
	return false
}

// WindowSnapshot is the private callback for a managed Next window. It can
// run before ProcService.Start finishes its early-exit check and records the
// new window. Wait only for that record, never for an interactive action.
func WindowSnapshot(ctx context.Context, r *root.Root, index int, in io.Reader) (Document, error) {
	var req struct {
		Session    string `json:"session"`
		GuestEpoch uint32 `json:"guestEpoch"`
	}
	unverified := errs.New(errs.NotReady, nextWindowKeymapUnverified)
	if err := decode(in, &req); err != nil {
		return Document{}, err
	}
	if !root.CurrentPlatform().Windows() || !idPattern.MatchString(req.Session) || req.GuestEpoch == 0 {
		return Document{}, unverified
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for {
		if rec, ok := windowrec.Read(r, index); ok && rec.KeymapSession == req.Session {
			break
		}
		select {
		case <-ctx.Done():
			return Document{}, unverified
		case <-time.After(100 * time.Millisecond):
		}
	}
	doc, err := Load(r, index)
	if err != nil {
		return Document{}, err
	}
	c, err := CapabilitiesFor(r, index)
	if err != nil || c.Runtime == nil || c.Runtime.State != "loading" || c.target.Session != req.Session ||
		c.target.Epoch != req.GuestEpoch || !slices.Contains(c.Execute, "keymap.v1") ||
		doc.SchemaVersion == MacroVersion && (!supportsMacros(c.Execute) || !doc.supportsPhases(c.Execute)) {
		return Document{}, unverified
	}
	// Qt parses the selected profile even when disabled. Inactive profiles
	// must not prevent a compatible selection from loading after a downgrade.
	if i := findProfile(doc.Profiles, doc.ActiveProfileID); i >= 0 {
		p := doc.Profiles[i]
		if !slices.Contains(c.Execute, MacroControlsFeature) && !doc.supportsSelectedControls(p) {
			return Document{}, unverified
		}
		if p.usesWheelAim() && !supportsKeymapFeature(c.Execute, WheelAimFeature) ||
			p.usesCursorSwipe() && !supportsKeymapFeature(c.Execute, SwipeToCursorFeature) ||
			p.usesExtendedKeys() && !supportsKeymapFeature(c.Execute, ExtendedKeysFeature) {
			return Document{}, unverified
		}
	}
	return doc, nil
}

// Only the selected profile and its referenced macros are compiled by the
// window. Keep the full document intact for editing and validate writes separately.
func (d Document) supportsSelectedControls(p Profile) bool {
	refs := make(map[string]bool)
	for _, b := range p.Bindings {
		if b.Action.Type == "macroRef" {
			refs[b.Action.MacroID] = true
		}
	}
	selected := Document{Profiles: []Profile{p}}
	for _, macro := range d.Macros {
		if refs[macro.ID] {
			selected.Macros = append(selected.Macros, macro)
		}
	}
	return selected.supportsMacroControls(nil)
}
