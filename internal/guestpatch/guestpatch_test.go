package guestpatch

import (
	"strings"
	"testing"

	"modavd/internal/hmfix"
	"modavd/internal/ndkfix"
	"modavd/internal/vkfix"
)

// TestForABI: only the verified x86_64 image gets patches, the Vulkan driver and the translation layer always, the
// graphics library's watchdog patch unless switched off; ARM64 (native ARM code, an unvalidated Vulkan HAL), an empty
// and an unknown ABI get none, whatever the switches say.
func TestForABI(t *testing.T) {
	ps := ForABI("x86_64", Options{GfxWatchdog: true})
	if len(ps) != 3 || ps[0].GuestPath != vkfix.GuestPath || ps[1].GuestPath != ndkfix.GuestPath ||
		ps[2].GuestPath != hmfix.GuestPath {
		t.Fatalf("x86_64: %+v", ps)
	}
	ps = ForABI("x86_64", Options{})
	if len(ps) != 2 || ps[0].GuestPath != vkfix.GuestPath || ps[1].GuestPath != ndkfix.GuestPath {
		t.Fatalf("x86_64, watchdog patch off: %+v", ps)
	}
	for _, abi := range []string{"arm64-v8a", "", "x86", "X86_64", "mips"} {
		for _, o := range []Options{{}, {GfxWatchdog: true}} {
			if ps := ForABI(abi, o); ps != nil {
				t.Errorf("%q %+v: %+v", abi, o, ps)
			}
		}
	}
}

// TestProfiles: each profile carries its own package's contract, and every guest path is one libfix.sh can take
// (absolute, no blanks: the script splits its arguments on them).
func TestProfiles(t *testing.T) {
	vk, ndk, hm := Vulkan(), NDK(), HealthMonitor()
	if vk.OrigSHA256 != vkfix.OrigSHA256 || vk.FixSHA256 != vkfix.FixSHA256 || vk.CacheName != vkfix.CacheName ||
		vk.UploadPath != vkfix.UploadPath || vk.Patch == nil {
		t.Errorf("vulkan: %+v", vk)
	}
	if ndk.OrigSHA256 != ndkfix.OrigSHA256 || ndk.FixSHA256 != ndkfix.FixSHA256 || ndk.CacheName != ndkfix.CacheName ||
		ndk.UploadPath != ndkfix.UploadPath || ndk.Patch == nil {
		t.Errorf("ndk: %+v", ndk)
	}
	if hm.OrigSHA256 != hmfix.OrigSHA256 || hm.FixSHA256 != hmfix.FixSHA256 || hm.CacheName != hmfix.CacheName ||
		hm.UploadPath != hmfix.UploadPath || hm.GuestPath != "/vendor/lib64/libandroidemu.so" ||
		hm.CachePath != "/data/local/tmp/libandroidemu.hmoff1.so" || hm.Patch == nil {
		t.Errorf("health monitor: %+v", hm)
	}
	seen := map[string]bool{}
	for _, p := range []Profile{vk, ndk, hm} {
		for _, s := range []string{p.GuestPath, p.CachePath, p.UploadPath} {
			if !strings.HasPrefix(s, "/") || strings.ContainsAny(s, " \t'\"") || seen[s] {
				t.Errorf("%s: path %q", p.Name, s)
			}
			seen[s] = true
		}
		if len(p.OrigSHA256) != 64 || len(p.FixSHA256) != 64 || p.Name == "" || p.Lib == "" {
			t.Errorf("%s: %+v", p.Name, p)
		}
	}
	// the patch refuses anything but its image's library
	if out, err := ndk.Patch([]byte("x")); out != nil || err == nil {
		t.Error("ndk patch accepted junk")
	}
	if out, err := hm.Patch([]byte("x")); out != nil || err == nil {
		t.Error("health monitor patch accepted junk")
	}
	if SHA256Hex(nil) != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Error("SHA256Hex")
	}
}
