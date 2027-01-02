package keymap

import (
	"context"

	"modavd/internal/errs"
	"modavd/internal/root"
)

// turned is the same picture on a canvas of the given direction. The window takes a profile only while its rotation
// is the one of the screen, and that is counted from the canvas: an upright picture is at 90 on a wide canvas and at 0
// on a tall one. Points are fractions of the picture and stay. What already fits the canvas is left alone, so this can
// be repeated.
func (v Viewport) turned(portrait bool) Viewport {
	if v.Width == v.Height || (v.Rotation%180 != 0) == ((v.Height > v.Width) != portrait) {
		return v
	}
	if portrait {
		v.Rotation = (v.Rotation + 270) % 360
	} else {
		v.Rotation = (v.Rotation + 90) % 360
	}
	return v
}

// TurnCanvas fits the profiles, macros and recordings of a stopped instance to the direction of its canvas, and
// reports whether any changed. The features a profile uses are as they were, so no window has to confirm them.
func TurnCanvas(ctx context.Context, r *root.Root, index int, portrait bool) (bool, error) {
	profiles, err := turnProfiles(ctx, r, index, portrait)
	if err != nil {
		return false, err
	}
	lib, err := LoadRecordings(r, index)
	if err != nil {
		return profiles, err
	}
	changed := false
	for i := range lib.Recordings {
		changed = turn(&lib.Recordings[i].Viewport, portrait) || changed
	}
	if changed {
		if _, err := SaveRecordings(ctx, r, index, lib.Revision, lib); err != nil {
			return profiles, err
		}
	}
	return profiles || changed, nil
}

func turn(v *Viewport, portrait bool) bool {
	before := *v
	*v = v.turned(portrait)
	return *v != before
}

func turnProfiles(ctx context.Context, r *root.Root, index int, portrait bool) (bool, error) {
	lock, err := r.LockInstanceConfig(index)
	if err != nil {
		return false, err
	}
	defer lock.Unlock()
	doc, err := Load(r, index)
	if err != nil {
		return false, err
	}
	changed := false
	for i := range doc.Profiles {
		changed = turn(&doc.Profiles[i].Viewport, portrait) || changed
	}
	for i := range doc.Macros {
		changed = turn(&doc.Macros[i].Viewport, portrait) || changed
	}
	if doc.ReplacementBackup != nil {
		changed = turn(&doc.ReplacementBackup.Profile.Viewport, portrait) || changed
	}
	if !changed {
		return false, nil
	}
	if doc.Revision >= MaxRevision {
		return false, invalid("revision", "版本号超出范围")
	}
	doc.Revision++
	if err := doc.validate(); err != nil {
		return false, err
	}
	if err := write(ctx, Path(r, index), doc); err != nil {
		return false, errs.Wrap(errs.Internal, err, "保存实例的按键映射失败")
	}
	return true, nil
}
