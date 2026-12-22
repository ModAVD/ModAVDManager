package playstore

// Profile binds an optional Play component to one host's pinned guest image.
// Keeping the tables separate prevents accepting x86 files for an ARM64 SDK.
type Profile struct {
	API, ABI, Revision                string
	ImageURL, ImageSHA1, ImageSHA256  string
	ImageSize, ImageMemberSize        int64
	ImageMember, ArchiveRoot, ZipName string
	Files                             []File
}

func (p Profile) ExtractedBytes() int64 {
	var n int64
	for _, f := range p.Files {
		n += f.Size
	}
	return n
}

// WindowsProfile preserves the API34 x86_64 component and its existing pins.
func WindowsProfile() Profile {
	return Profile{API: "34", ABI: "x86_64", Revision: Revision,
		ImageURL: ImageURL, ImageSize: ImageSize, ImageSHA1: ImageSHA1,
		ImageMember: ImageMember, ImageMemberSize: ImageMemberSize,
		ArchiveRoot: "x86_64", ZipName: "google_apis_playstore-x86_64-34_r14.zip", Files: Files}
}

// NextProfile pins the Windows API 37 Play image. The r08 archive
// (CE2A.260420.051.A2) reports Pkg.Revision=7 in source.properties.
func NextProfile() Profile {
	return Profile{API: "37.0", ABI: "x86_64", Revision: "7",
		ImageURL:  "sys-img/google_apis_playstore/x86_64-37.0_r08.zip",
		ImageSize: 2233472201, ImageSHA1: "7ba53fe131fad2cfc3de2b88e32fde5c529fc9c7",
		ImageMember: "x86_64/system.img", ImageMemberSize: 2704277504,
		ArchiveRoot: "x86_64", ZipName: "google_apis_playstore-x86_64-37.0_r08.zip"}
}
