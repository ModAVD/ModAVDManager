package avd

import "modavd/internal/root"

// DeviceProfile overrides only public Android Build identity fields.
type DeviceProfile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Manufacturer string `json:"manufacturer"`
	Brand        string `json:"brand"`
	Model        string `json:"model"`
}

const (
	deviceProfileKey     = "modavd.deviceProfile"
	DefaultDeviceProfile = "default"
	DeviceProfileBootArg = "modavd.model="
)

// Keep existing IDs readable when upgrading from a development build.
func DeviceProfiles() []DeviceProfile { return deviceProfiles(linuxHost()) }

func linuxHost() bool { return root.CurrentPlatform().Linux() }

func deviceProfiles(linux bool) []DeviceProfile {
	profiles := []DeviceProfile{
		{"pixel-11-pro", "Google Pixel 11 Pro", "Google", "google", "Pixel 11 Pro"},
		{"galaxy-s26-ultra", "Samsung Galaxy S26 Ultra", "samsung", "samsung", "SM-S948B"},
		{"xiaomi-18", "Xiaomi 18", "Xiaomi", "Xiaomi", "M261DB"},
		{"oneplus-15", "OnePlus 15", "OnePlus", "OnePlus", "CPH2747"},
		{"galaxy-a57-5g", "Samsung Galaxy A57 5G", "samsung", "samsung", "SM-A576B"},
		{"redmi-note-17", "REDMI Note 17", "Xiaomi", "Redmi", "26021RN18C"},
		{"galaxy-a18", "Samsung Galaxy A18", "samsung", "samsung", "SM-A185G"},
		{"galaxy-a08", "Samsung Galaxy A08", "samsung", "samsung", "SM-A085F"},
		{"pixel-8", "Google Pixel 8", "Google", "google", "Pixel 8"},
		{"pixel-9-pro", "Google Pixel 9 Pro", "Google", "google", "Pixel 9 Pro"},
		{"galaxy-s24-ultra", "Samsung Galaxy S24 Ultra", "samsung", "samsung", "SM-S928B"},
		{"xiaomi-14", "Xiaomi 14", "Xiaomi", "Xiaomi", "23127PN0CG"},
		{"oneplus-12", "OnePlus 12", "OnePlus", "OnePlus", "CPH2581"},
	}
	// The Windows module embeds this list too, so another entry there needs a new NextModuleVersion.
	if linux {
		profiles = append(profiles, DeviceProfile{"iqoo-13", "iQOO 13", "vivo", "vivo", "V2408A"})
	}
	return profiles
}

func LookupDeviceProfile(id string) (DeviceProfile, bool) {
	for _, p := range DeviceProfiles() {
		if p.ID == id {
			return p, true
		}
	}
	return DeviceProfile{}, false
}

func (in *Instance) DeviceProfile() string {
	if id := in.Config.Value(deviceProfileKey); id != "" {
		return id
	}
	return DefaultDeviceProfile
}
