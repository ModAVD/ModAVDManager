// Package guestpatch lists guest library patches. PlayLibraries is for the next engine's pre-zygote module;
// the classic engine bind-mounts its own set after boot (internal/emu/guestfix.go,
// internal/guest/scripts/libfix.sh), and on an instance with a writable system image also writes into the instance's
// own overlay (internal/emu/guestbake.go): per library its path in the image, the hash it must have there, and the
// patched copy made from it on the user's machine (the patched files are never distributed).
package guestpatch

import (
	"crypto/sha256"
	"encoding/hex"

	"modavd/internal/hmfix"
	"modavd/internal/ndkfix"
	"modavd/internal/vkfix"
)

// SHA256Hex is the lower-case hex sha256 the profiles and libfix.sh compare.
func SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Image is the guest image a patch was verified against: its Android release, not only its ABI. The API 34 and API 37
// images are both x86_64 and have different libraries, so a patch of one must never be tried on the other; per library
// the original file's SHA-256 (Profile.OrigSHA256) still decides whether it is mounted.
type Image string

const (
	ImageUnknown Image = ""           // no target and no known engine: nothing applies
	ImageAPI34   Image = "android-34" // the classic engine's x86_64 image (Windows, Linux)
	ImageAPI35   Image = "android-35" // the classic engine's arm64 image (macOS): no guest library patches
	ImageAPI37   Image = "android-37" // the next engine's x86_64 image
)

// Profile keeps one verified guest library's byte contract together. An ABI alone does not make a different
// Android release compatible with a binary patch: the image's file has to have OrigSHA256.
type Profile struct {
	Name  string // the patch, in messages: "客体 Vulkan 驱动补丁"
	Lib   string // the library, in messages: "客体驱动库"
	Short string // the patch in the boot summary, which names the three together: "Vulkan 驱动"

	Image Image // the guest image it was verified against (ImageAPI34)

	GuestPath  string // the image's library, where the patched copy is mounted
	CachePath  string // the guest's cached patched copy (relabelled like GuestPath, so adb cannot write it)
	UploadPath string // where the host pushes the patched copy when the guest has no valid cache
	CacheName  string // file name of the host's cached patched copy in <root>\guest-patches

	OrigSHA256 string
	FixSHA256  string
	Patch      func([]byte) ([]byte, error)
}

// guestCacheDir holds the guest caches, next to the scripts.
const guestCacheDir = "/data/local/tmp/"

// Vulkan is the guest Vulkan encoder fix (khrfix + bindlock2 + template rollover, internal/vkfix). Its upload name is
// AUTO-MAS's vulkanfix.sh's; the cache name and hash are not (AUTO-MAS's library lacks the template fix), so a library
// AUTO-MAS mounted reads as ALREADY with another hash and is left alone until the next boot.
func Vulkan() Profile {
	return Profile{Name: "客体 Vulkan 驱动补丁", Lib: "客体驱动库", Short: "Vulkan 驱动", Image: ImageAPI34,
		GuestPath: vkfix.GuestPath, CachePath: guestCacheDir + vkfix.CacheName, UploadPath: vkfix.UploadPath,
		CacheName: vkfix.CacheName, OrigSHA256: vkfix.OrigSHA256, FixSHA256: vkfix.FixSHA256, Patch: vkfix.Patch}
}

// NDK is the ARM translation layer fix (WFE / WFI / SEV / SEVL as NOP, internal/ndkfix; ModAVD/ModAVD#131).
func NDK() Profile {
	return Profile{Name: "ARM 转译层补丁", Lib: "ARM 转译层库", Short: "ARM 转译层", Image: ImageAPI34,
		GuestPath: ndkfix.GuestPath, CachePath: guestCacheDir + ndkfix.CacheName, UploadPath: ndkfix.UploadPath,
		CacheName: ndkfix.CacheName, OrigSHA256: ndkfix.OrigSHA256, FixSHA256: ndkfix.FixSHA256, Patch: ndkfix.Patch}
}

// NDKTable is NDK with the translation table patch on top (internal/ndkfix table.go; modavd.toml
// guest.ndk_table_patch, on by default). The same image library, mounted at the same path in place of NDK (one file
// can only be mounted once), with its own cache name and hash: the switch picks the one or the other file, neither
// overwrites the other, and NDK's stays byte for byte what it was.
func NDKTable() Profile {
	return Profile{Name: "ARM 转译层补丁（含二级翻译表）", Lib: "ARM 转译层库", Short: "ARM 转译层", Image: ImageAPI34,
		GuestPath: ndkfix.GuestPath, CachePath: guestCacheDir + ndkfix.TableCacheName, UploadPath: ndkfix.UploadPath,
		CacheName: ndkfix.TableCacheName, OrigSHA256: ndkfix.OrigSHA256, FixSHA256: ndkfix.TableFixSHA256,
		Patch: ndkfix.PatchTable}
}

// HealthMonitor turns off the guest graphics library's watchdog thread (gfxstream HealthMonitor, internal/hmfix).
func HealthMonitor() Profile {
	return Profile{Name: "客体图形库看门狗补丁", Lib: "客体图形库", Short: "图形库", Image: ImageAPI34,
		GuestPath: hmfix.GuestPath, CachePath: guestCacheDir + hmfix.CacheName, UploadPath: hmfix.UploadPath,
		CacheName: hmfix.CacheName, OrigSHA256: hmfix.OrigSHA256, FixSHA256: hmfix.FixSHA256, Patch: hmfix.Patch}
}

// Options are the instance's switches of the patches that can be turned off or on (its modavd.toml, internal/
// instsettings); the zero value is not the defaults.
type Options struct {
	GfxWatchdog bool // HealthMonitor: guest.gfx_watchdog_patch, on by default
	NDKTable    bool // NDKTable in place of NDK: guest.ndk_table_patch, on by default
}

// ForImage selects the patches for the instance's guest image and ABI, independently of the manager's host
// architecture. These classic profiles cover only API 34 x86_64. API 37 x86_64 uses a separate module (PlayLibraries);
// an ARM64 guest runs ARM code natively (no
// translation layer), and the macOS API 35 image has no /vendor/lib64/libvulkan_enc.so. Its different Vulkan HAL
// must not inherit either the retired API34 ARM64 edits or the x86 patch. nil: nothing applies. o leaves out the
// patches switched off.
func ForImage(image Image, abi string, o Options) []Profile {
	if image != ImageAPI34 || abi != "x86_64" {
		return nil
	}
	ndk := NDK()
	if o.NDKTable {
		ndk = NDKTable()
	}
	ps := []Profile{Vulkan(), ndk}
	if o.GfxWatchdog {
		ps = append(ps, HealthMonitor())
	}
	return ps
}

// AllForImage is every patch ForImage may select for the image and ABI, whatever the switches (NDK and NDKTable both,
// one target): what a boot may have written into the instance's overlay earlier (internal/emu guestbake.go).
func AllForImage(image Image, abi string) []Profile {
	if abi == "" {
		abi = "x86_64"
	}
	if image != ImageAPI34 || abi != "x86_64" {
		return nil
	}
	return []Profile{Vulkan(), NDK(), NDKTable(), HealthMonitor()}
}
