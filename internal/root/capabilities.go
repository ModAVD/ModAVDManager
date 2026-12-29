package root

// HostCapabilities is what this build of the manager can do on this computer, whatever the instance or its engine
// (RootInfo.capabilities). The code that refuses an operation reads the same values, so what is declared here and what
// is refused cannot differ. A missing file or a user setting is not a missing capability.
type HostCapabilities struct {
	Reports         bool `json:"reports"`          // collect-info and report-config
	ComponentsFetch bool `json:"components_fetch"` // the license and the download of the required components
	Update          bool `json:"update"`           // check for updates and save the update settings
	// UpdateCredentials: a MirrorChyan CDK and a GitHub token can be saved, which needs protected storage. Without it
	// the full package comes from GitHub only.
	UpdateCredentials bool `json:"update_credentials"`
	OpenFolders       bool `json:"open_folders"`     // open folders and web pages from the manager
	WindowsFeatures   bool `json:"windows_features"` // open 启用或关闭 Windows 功能, the firewall list and other places only Windows has
	FrameGeneration   bool `json:"frame_generation"` // added frames and super resolution of the window
}

// Capabilities must stay cheap: the instance list carries it and is polled.
func (p Platform) Capabilities() HostCapabilities { return p.capabilities(NativeDarwin) }

func (p Platform) capabilities(nativeDarwin bool) HostCapabilities {
	native := p.Windows() || p.AppleSilicon() && nativeDarwin
	return HostCapabilities{
		Reports:           native || p.Linux(),
		ComponentsFetch:   native,
		Update:            native || p.Linux(),
		UpdateCredentials: native,
		OpenFolders:       p.HomepageSupported(),
		WindowsFeatures:   p.Windows(),
		FrameGeneration:   p.Windows(),
	}
}
