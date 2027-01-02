package avd

import (
	"path/filepath"

	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The direction of an instance is the shape of its size: 720x1280 is portrait. hw.initialOrientation always names the
// same direction; it is what the title bar's rotation button and older clients change.
//
// On Windows' new engine the canvas itself has that shape. It used to be the wide canvas turned by Android, and the
// shared frame (-share-vid) is the canvas as it is, so that capture tools got a portrait instance lying on its side.
// The other engines keep the wide canvas.

// RotationResetKey is instances.<i>.rotationReset in mas-avd.json: true from the boot that changes the shape of the
// canvas until Android has forgotten the rotation it kept for the old one (guesttune.SetupOrientation).
const RotationResetKey = "rotationReset"

// UprightCanvas: the canvas of this engine has the shape of the direction.
func UprightCanvas(kind engine.Kind) bool {
	return kind == engine.Next && kind.Runtime().Process == engine.WindowsNextProcess
}

func (s DisplaySize) wide() DisplaySize {
	return DisplaySize{max(s.Width, s.Height), min(s.Width, s.Height)}
}

// turned is the size in the shape of orientation.
func (s DisplaySize) turned(orientation string) DisplaySize {
	s = s.wide()
	if orientation == OrientationPortrait {
		s.Width, s.Height = s.Height, s.Width
	}
	return s
}

// orientation is the direction the shape names; a square has none.
func (s DisplaySize) orientation() string {
	switch {
	case s.Height > s.Width:
		return OrientationPortrait
	case s.Width > s.Height:
		return OrientationLandscape
	}
	return ""
}

// splitSize takes a requested size apart into the wide canvas and the direction. An orientation that was asked for
// as well wins: clients from before tall sizes send the wide one with it.
func splitSize(size *DisplaySize, orientation string) (*DisplaySize, string) {
	if size == nil {
		return nil, orientation
	}
	if orientation == "" {
		orientation = size.orientation()
	}
	wide := size.wide()
	return &wide, orientation
}

// storedSize is the form of a custom size in modavd.toml.
func storedSize(kind engine.Kind, size DisplaySize, orientation string) DisplaySize {
	if UprightCanvas(kind) {
		return size.turned(orientation)
	}
	return size.wide()
}

// stand gives the canvas in changes (displayChanges) the shape of orientation.
func stand(changes [][2]string, orientation string) [][2]string {
	w, _ := intOrNone(changes[0][1])
	h, _ := intOrNone(changes[1][1])
	if (orientation == OrientationPortrait) != (h > w) {
		changes[0][1], changes[1][1] = changes[1][1], changes[0][1]
	}
	return changes
}

// turnPending: config.ini names another direction than its canvas has. That is a portrait instance from before the
// canvas took the shape, or a click on the rotation button since the last boot.
func turnPending(cfg *Ini) bool {
	w, _ := intOrNone(cfg.Value("hw.lcd.width"))
	h, _ := intOrNone(cfg.Value("hw.lcd.height"))
	shape := DisplaySize{w, h}.orientation()
	return shape != "" && shape != orientationFor(cfg)
}

// bootDisplay is what config.ini gets before a boot. pinned is the size in modavd.toml, if there is one. rewrite is
// the same size in the other shape when a pending turn has to reach that file too; otherwise the shape there decides.
func bootDisplay(kind engine.Kind, cfg *Ini, pinned *DisplaySize, dpi int) (changes [][2]string, rewrite *DisplaySize) {
	up := UprightCanvas(kind)
	if pinned == nil && !up {
		return DisplayChanges(cfg, dpi), nil
	}
	if !up && pinned.orientation() != OrientationPortrait {
		return displayChanges(cfg, pinned.Preset(), "", dpi, pinned), nil
	}
	orientation := orientationFor(cfg)
	preset := resolutionFor(cfg)
	var size *DisplaySize
	if pinned != nil {
		if shape := pinned.orientation(); shape != "" && (!up || !turnPending(cfg)) {
			orientation = shape
		}
		wide := pinned.wide()
		size, preset = &wide, wide.Preset()
	}
	changes = displayChanges(cfg, preset, orientation, dpi, size)
	if !up {
		return changes, nil
	}
	changes = stand(changes, orientation)
	if pinned != nil {
		if s := pinned.turned(orientation); s != *pinned {
			rewrite = &s
		}
	}
	return changes, rewrite
}

// needsRotationReset compares the canvas of the last boot (hardware-qemu.ini) with the next one. Android's data keeps
// the rotation of the old shape. Without that file, as after an import, a portrait instance may come from the wide canvas.
func needsRotationReset(dir string, cfg *Ini, meta *jsonord.Obj) bool {
	if done, _ := meta.Get("initialized").BoolVal(); !done {
		return false
	}
	w, _ := intOrNone(cfg.Value("hw.lcd.width"))
	h, _ := intOrNone(cfg.Value("hw.lcd.height"))
	hw, err := ReadIni(filepath.Join(dir, "hardware-qemu.ini"))
	if err != nil {
		return h > w
	}
	lastW, okW := intOrNone(hw.Value("hw.lcd.width"))
	lastH, okH := intOrNone(hw.Value("hw.lcd.height"))
	if !okW || !okH {
		return h > w
	}
	return (lastH > lastW) != (h > w)
}

// RotationResetPending reports RotationResetKey.
func RotationResetPending(r *root.Root, i int) bool {
	on, ok := r.InstanceMeta(i).Get(RotationResetKey).BoolVal()
	return ok && on
}

// RotationResetDone removes RotationResetKey.
func RotationResetDone(r *root.Root, i int) error {
	return r.EditInstanceMeta(i, func(meta *jsonord.Obj) error { meta.Delete(RotationResetKey); return nil })
}
