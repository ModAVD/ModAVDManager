package kernelsu

import "testing"

func TestComponentDownloadURLs(t *testing.T) {
	const project = "https://github.com/ModAVD/ModAVDKernelSU/releases/download/"
	const custom = project + "v1.0.0/"
	const mirror = project + "upstream-v3.3.2/"
	const classic = "https://github.com/tiann/KernelSU/releases/download/v3.3.1/"
	for _, tc := range []struct {
		name    string
		profile Profile
		want    map[string]string
	}{
		{"Classic", CurrentProfile(), map[string]string{
			"kernelsu.ko":        custom + "a14-api34-6.1_kernelsu-v3.3.1_kernelsu.ko",
			"ksuinit":            classic + "ksuinit-x86_64",
			"ksud":               classic + "ksud-x86_64-linux-android",
			"KernelSU.apk":       classic + "KernelSU_v3.3.1_32680-release.apk",
			"meta-overlayfs.zip": "https://github.com/KernelSU-Modules-Repo/meta-overlayfs/releases/download/v1.3.1/meta-overlayfs-13100-1.3.1.zip",
		}},
		{"Next", WindowsX64API37Profile, map[string]string{
			"kernelsu.ko": custom + "a17-api37-6.12_kernelsu-v3.3.2_kernelsu.ko",
			"ksuinit":     mirror + "ksuinit-x86_64",
			"ksud":        mirror + "ksud-x86_64-linux-android",
			"manager.apk": mirror + "KernelSU_v3.3.2_32767-release.apk",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.profile.Files) != len(tc.want) {
				t.Fatalf("profile has %d files, want %d", len(tc.profile.Files), len(tc.want))
			}
			for _, f := range tc.profile.Files {
				if want := tc.want[f.Name]; want == "" || f.DownloadURL != want {
					t.Errorf("%s URL = %q, want %q", f.Name, f.DownloadURL, want)
				}
				delete(tc.want, f.Name)
			}
			if len(tc.want) != 0 {
				t.Fatalf("missing profile entries: %v", tc.want)
			}
		})
	}
}
