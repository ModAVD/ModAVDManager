package avd

import (
	"encoding/base64"
	"strings"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

// DeviceNamesSupported: the engines whose guest takes the names. Their hooks run before zygote, like the ones of
// the device profile.
func DeviceNamesSupported(p engine.ProcessModel) bool {
	return p == engine.WindowsNextProcess || p == engine.LinuxNextProcess
}

// A nil field leaves its setting untouched. An empty string clears one name.
type DeviceNames struct {
	SoCManufacturer *string `json:"soc_manufacturer,omitempty"`
	SoCModel        *string `json:"soc_model,omitempty"`
	GLVendor        *string `json:"gl_vendor,omitempty"`
	GLRenderer      *string `json:"gl_renderer,omitempty"`
}

func (n DeviceNames) Changed() bool { return n != (DeviceNames{}) }

type DeviceName struct {
	Key, Property string
	Value         *string
}

// Only these four display names may reach the guest. Never use a caller's
// value as a property name, command-line token or shell expression.
func (n DeviceNames) Fields() []DeviceName {
	return []DeviceName{
		{"soc_manufacturer", "ro.soc.manufacturer", n.SoCManufacturer},
		{"soc_model", "ro.soc.model", n.SoCModel},
		{"gl_vendor", "debug.angle.gl_vendor", n.GLVendor},
		{"gl_renderer", "debug.angle.gl_renderer", n.GLRenderer},
	}
}

func (n DeviceNames) Validate() error {
	for _, f := range n.Fields() {
		if f.Value == nil || *f.Value == "" {
			continue
		}
		if !instsettings.ValidDeviceName(*f.Value) {
			return errs.New(errs.InvalidArgument, "CPU 或 GPU 名称须以英文字母或数字开头，最多 63 个字符，可含内部空格和 . _ ( ) + / -")
		}
	}
	return nil
}

func (n DeviceNames) HasValues() bool {
	for _, f := range n.Fields() {
		if f.Value != nil && *f.Value != "" {
			return true
		}
	}
	return false
}

// DeviceNames are the names in effect: of modavd.toml, or what a version before next_soc_* and next_gl_* left in
// config.ini.
func (in *Instance) DeviceNames(s instsettings.Settings) DeviceNames {
	read := func(value, key string) *string {
		if value == "" {
			value = in.Config.Value("modavd." + key)
		}
		if value == "" {
			return nil
		}
		return &value
	}
	return DeviceNames{read(s.NextSoCManufacturer, "soc_manufacturer"), read(s.NextSoCModel, "soc_model"),
		read(s.NextGLVendor, "gl_vendor"), read(s.NextGLRenderer, "gl_renderer")}
}

// BootDeviceNames are the names a boot gives the guest. ANGLE reports the GPU names, so with OpenGL they stay saved
// and are left out.
func (in *Instance) BootDeviceNames(s instsettings.Settings) DeviceNames {
	names := in.DeviceNames(s)
	if in.GraphicsChoice(s) == engine.GraphicsOpenGL {
		names.GLVendor, names.GLRenderer = nil, nil
	}
	return names
}

func (n DeviceNames) BootArgs() string {
	if n.Validate() != nil {
		return ""
	}
	var b strings.Builder
	for _, f := range n.Fields() {
		if f.Value != nil && *f.Value != "" {
			b.WriteString(" modavd." + f.Key + "=" + base64.StdEncoding.EncodeToString([]byte(*f.Value)))
		}
	}
	return b.String()
}

// Suggested names are copied into editable fields only on explicit request.
// Devices in the same family may have different SoCs in different regions.
func DeviceNamePresets() map[string]DeviceNames { return deviceNamePresets(linuxHost()) }

func deviceNamePresets(linux bool) map[string]DeviceNames {
	names := func(maker, soc, vendor, gpu string) DeviceNames { return DeviceNames{&maker, &soc, &vendor, &gpu} }
	elite := names("QTI", "SM8850", "Qualcomm", "Adreno (TM) 840")
	gen3 := names("QTI", "SM8650", "Qualcomm", "Adreno (TM) 750")
	mt := names("MediaTek", "MT6789", "ARM", "Mali-G57 MC2")
	presets := map[string]DeviceNames{
		"pixel-11-pro":     names("Google", "Tensor G6", "Imagination Technologies", "PowerVR C-Series CXTP-48-1536"),
		"galaxy-s26-ultra": elite,
		"xiaomi-18":        names("QTI", "SM8950", "Qualcomm", "Adreno (TM) 845"),
		"oneplus-15":       elite,
		"galaxy-a57-5g":    names("Samsung", "Exynos 1680", "Samsung", "Samsung Xclipse 550"),
		"redmi-note-17":    names("QTI", "SM4450", "Qualcomm", "Adreno (TM) 613"),
		"galaxy-a18":       mt,
		"galaxy-a08":       mt,
		"pixel-8":          names("Google", "Tensor G3", "ARM", "Mali-G715"),
		"pixel-9-pro":      names("Google", "Tensor G4", "ARM", "Mali-G715"),
		"galaxy-s24-ultra": gen3,
		"xiaomi-14":        gen3,
		"oneplus-12":       gen3,
	}
	if linux {
		presets["iqoo-13"] = names("QTI", "SM8750", "Qualcomm", "Adreno (TM) 830")
	}
	return presets
}
