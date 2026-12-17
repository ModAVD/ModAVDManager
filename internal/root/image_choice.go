package root

// The system image is the one required component with a choice (ModAVD/ModAVD#576): where the new engine is
// usable, Android 14 (the classic engine's image) or Android 17 (the new engine's) satisfies it. The check reads what
// is on disk and nothing else: it does not matter which entry put an image there (补全组件, the create form's
// download, a refused boot's download, components fetch --engine next).

// SystemImageChoiceName stands for the system image in the required-components line while neither image is installed
// and either would do.
const SystemImageChoiceName = "系统镜像（Android 14 或 Android 17）"

// FetchComponentsChoiceAdvice is FetchComponentsAdvice for a root that may use either image.
const FetchComponentsChoiceAdvice = "在管理器里点「补全组件」并选一种系统镜像，或运行 tools\\modavd.exe components fetch（默认 Android 17 Google Play，约 2.2 GB）" +
	"或 tools\\modavd.exe components fetch --engine classic（Android 14，约 1.5 GB）；它会先显示《Android 软件开发套件许可协议》，" +
	"输入 y 同意后从官方渠道下载 adb 和所选的系统镜像（中断了再运行会接着下），完成后再检查一次"

// ImageChoice is which of the two system images are installed and whether either may be used.
type ImageChoice struct {
	// Available: the new engine is usable on this root, so its image counts too. When false only Android 14 does.
	Available bool
	Classic   bool // the Android 14 image is installed
	Next      bool // the Android 17 image is installed
}

// Satisfied reports whether the system image item of the required check is met.
func (c ImageChoice) Satisfied() bool { return c.Classic || (c.Available && c.Next) }

// Differs reports whether the result is anything other than the classic-only check: the new engine may be used and
// Android 14 is not installed. A root that has Android 14 (every root made before this choice existed) never
// differs, so nothing it prints changes.
func (c ImageChoice) Differs() bool { return c.Available && !c.Classic }

// SatisfiedBy names the installed images that meet the item: "classic" (Android 14), "next" (Android 17). Never nil.
func (c ImageChoice) SatisfiedBy() []string {
	out := []string{}
	if c.Classic {
		out = append(out, ClassicEngineName)
	}
	if c.Available && c.Next {
		out = append(out, NextEngineName)
	}
	return out
}

// NextEngineAvailable reports whether the new engine is usable on this root: this host runs it, its programs are in
// the package, they are our own build (the marker) and new enough. It is the same condition that makes the new
// engine's emulator component installed.
func (r *Root) NextEngineAvailable() bool {
	if !CurrentPlatform().Windows() || !r.EmulatorPresentFor(NextEngineName) {
		return false
	}
	if ok, _ := r.EmulatorSelfBuiltFor(NextEngineName); !ok {
		return false
	}
	b, _ := r.EmulatorBuildFor(NextEngineName)
	return b.AtLeast(MinEmulatorBuild)
}

// ImageChoice reads both images from disk. available is the caller's judgement of the new engine (host, preview
// switch and NextEngineAvailable): this package cannot see the engine registry.
func (r *Root) ImageChoice(available bool) ImageChoice {
	sdk := r.RuntimeSDK()
	c := ImageChoice{Available: available}
	for _, comp := range SDKComponents() {
		if comp.ID == "system-image" {
			c.Classic = comp.Present(comp.Dir(sdk))
		}
	}
	if available {
		next := NextSystemImageComponent()
		c.Next = next.Present(next.Dir(sdk))
	}
	return c
}
