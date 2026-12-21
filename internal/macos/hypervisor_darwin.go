//go:build darwin && cgo

package macos

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

// Read the entitlement on the actual guest executable's ARM64 slice.
// A string "true", an integer, or a key on the outer bundle does not count.
static OSStatus qemu_hvf(const char *path, int64_t offset, int *enabled) {
    CFURLRef url = CFURLCreateFromFileSystemRepresentation(NULL,
        (const UInt8 *)path, strlen(path), false);
    if (!url) return errSecParam;
    // The Mach-O parser has already selected the slice. Do not let the
    // system choose a compatible architecture on our behalf.
    const void *key = kSecCodeAttributeUniversalFileOffset;
    CFNumberRef location = CFNumberCreate(NULL, kCFNumberSInt64Type, &offset);
    if (!location) { CFRelease(url); return errSecAllocate; }
    const void *value = location;
    CFDictionaryRef attrs = CFDictionaryCreate(NULL, &key, &value, 1,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFRelease(location);
    if (!attrs) { CFRelease(url); return errSecAllocate; }
    SecStaticCodeRef code;
    OSStatus status = SecStaticCodeCreateWithPathAndAttributes(url, kSecCSDefaultFlags, attrs, &code);
    CFRelease(attrs);
    CFRelease(url);
    if (status != errSecSuccess) return status;

    CFDictionaryRef info;
    status = SecCodeCopySigningInformation(code, kSecCSDefaultFlags, &info);
    CFRelease(code);
    if (status != errSecSuccess) return status;
    CFDictionaryRef dict = CFDictionaryGetValue(info, kSecCodeInfoEntitlementsDict);
    *enabled = dict && CFGetTypeID(dict) == CFDictionaryGetTypeID() &&
        CFDictionaryGetValue(dict, CFSTR("com.apple.security.hypervisor")) == kCFBooleanTrue;
    CFRelease(info);
    return errSecSuccess;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// HypervisorEntitledAt reads one slice of a verified executable. Use offset
// zero for a thin binary. This does not start a VM or validate the signature.
func HypervisorEntitledAt(path string, offset uint32) (bool, error) {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	var enabled C.int
	if status := C.qemu_hvf(name, C.int64_t(offset), &enabled); status != 0 {
		return false, fmt.Errorf("read ARM64 code entitlements: OSStatus %d", status)
	}
	return enabled != 0, nil
}
