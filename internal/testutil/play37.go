package testutil

// Play37Properties is the pinned ARM64 image metadata used by preflight tests.
const Play37Properties = `Pkg.Desc=System Image arm64-v8a with Google Play.
Pkg.Revision=7
Pkg.Dependencies=emulator#37.2.11
AndroidVersion.ApiLevel=37.0
AndroidVersion.ExtensionLevel=22
AndroidVersion.IsBaseSdk=true
SystemImage.Abi=arm64-v8a
SystemImage.TagId=google_apis_playstore
SystemImage.TagDisplay=Google Play
SystemImage.GpuSupport=true
Addon.VendorId=google
Addon.VendorDisplay=Google Inc.
`
