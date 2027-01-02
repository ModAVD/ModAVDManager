package avd

import (
	"modavd/internal/engine"
	"modavd/internal/instsettings"
)

// A custom size is emulator.resolution in the instance's modavd.toml, and config.ini, which the emulator reads, gets
// it from there: with every change and before every boot. The presets stay in config.ini alone, with the setting at
// auto, as before custom sizes existed.

// pinnedSize is the size modavd.toml of the instance folder dir sets; nil: config.ini decides.
func pinnedSize(dir string) *DisplaySize {
	s, _ := instsettings.Load(dir, nil)
	w, h, ok := instsettings.ParseResolution(s.Resolution)
	if !ok {
		return nil
	}
	return &DisplaySize{w, h}
}

// ResolutionSetting is what a change to a preset or a size writes as emulator.resolution of the instance folder dir.
// write is false when the file already leaves the resolution to config.ini and still should.
func ResolutionSetting(dir string, preset *int, size *DisplaySize) (value string, write bool) {
	if preset == nil && size == nil {
		return "", false
	}
	if size != nil && size.Preset() == 0 {
		return size.String(), true
	}
	s, _ := instsettings.Load(dir, nil)
	return instsettings.AutoValue, s.Source(instsettings.KeyResolution) == instsettings.File || s.Invalid(instsettings.KeyResolution)
}

// SaveNewSize writes the custom size of a new instance, whose folder is there and not listed yet.
func SaveNewSize(dir string, opt CreateOptions) error {
	if opt.Size == nil || opt.Size.Preset() != 0 {
		return nil
	}
	size, orientation := splitSize(opt.Size, opt.Orientation)
	return instsettings.Save(dir, opt.Engine, [][2]string{{instsettings.KeyResolution, storedSize(opt.Engine, *size, orientation).String()}})
}

// showBootDisplay puts the canvas of the next boot (bootDisplay) into the config.ini values in memory, so that an edit
// of modavd.toml and a turn show before the boot that applies them.
func showBootDisplay(cfg *Ini, dir string, kind engine.Kind) {
	if cfg.Len() == 0 {
		return
	}
	size := pinnedSize(dir)
	if size == nil && !UprightCanvas(kind) {
		return
	}
	changes, _ := bootDisplay(kind, cfg, size, 0)
	for _, kv := range changes {
		switch kv[0] {
		case "hw.lcd.width", "hw.lcd.height", "hw.initialOrientation":
			cfg.Set(kv[0], kv[1])
		}
	}
}
