//go:build darwin && arm64 && cgo

package macos

/*
#include <dlfcn.h>
#include <stdlib.h>
#include <sys/stat.h>
#include "display_darwin.h"

// ModAVDExtras v5. The client never imports an SDK from the workspace.
typedef struct {
    uint32_t size;
    const char *address;
    int32_t port;
    const char *client;
    uint32_t flags;
    int32_t timeout;
    const char *producer;
    const char *token;
} mv_open_params;
typedef struct {
    uint32_t size;
    int32_t width, height, stride;
    uint32_t format, number;
    uint64_t timestamp;
} mv_frame;
_Static_assert(sizeof(mv_open_params) == 56 && sizeof(mv_frame) == 32, "invalid extras ABI");

typedef struct {
    void *library;
    int (*open)(const mv_open_params *, void **);
    void (*close)(void *);
    int (*capture)(void *, int, uint32_t, uint32_t, void *, size_t, mv_frame *);
} mv_extras;

static int mv_load_extras(const char *file, const char *manager, const char *library, mv_extras *out) {
    struct stat before, after;
    if (lstat(file, &before) || !S_ISREG(before.st_mode) || before.st_nlink != 1 ||
        before.st_mode & 0022 || !mv_extras_valid(file, manager, library) ||
        lstat(file, &after) || before.st_dev != after.st_dev || before.st_ino != after.st_ino ||
        before.st_ctimespec.tv_sec != after.st_ctimespec.tv_sec ||
        before.st_ctimespec.tv_nsec != after.st_ctimespec.tv_nsec) return 0;
    void *lib = dlopen(file, RTLD_LOCAL | RTLD_FIRST | RTLD_NOW);
    if (!lib) return 0;
    uint32_t (*api)(void) = dlsym(lib, "modavd_api_version");
    out->open = dlsym(lib, "modavd_open");
    out->close = dlsym(lib, "modavd_close");
    out->capture = dlsym(lib, "modavd_capture");
    if (!api || !out->open || !out->close || !out->capture || api() < 5) {
        dlclose(lib);
        return 0;
    }
    out->library = lib;
    return 1;
}

static void *mv_open_frame(mv_extras *lib, const char *producer, int port) {
    // NO_START | WATCH. No console access is needed for screenshots.
    mv_open_params p = {sizeof(p), NULL, port, "ModAVD Manager", 3, 0, producer, NULL};
    void *h = NULL;
    return lib->open(&p, &h) ? NULL : h;
}
static void mv_close_frame(mv_extras *lib, void *h) { lib->close(h); }
static int mv_read_frame(mv_extras *lib, void *h, uint32_t format, void *buf, size_t len, mv_frame *out) {
    out->size = sizeof(*out);
    return lib->capture(h, 0, format, 0, buf, len, out);
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"
	"unsafe"
)

// Resolve only beside the running program, never in a selected workspace or
// on the dynamic loader search path. Keep the verified image until exit.
// Registering another local build takes effect on the next Manager start.
type extrasLibrary struct {
	api          *C.mv_extras
	path, digest string
}

var installedExtras = sync.OnceValue(func() *extrasLibrary {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	d, manager, err := installedDisplay(exe)
	if err != nil || (manager != "" && d.extrasPin == "") {
		return nil
	}
	file := filepath.Join(filepath.Dir(d.bundle), "extras", "libmodavd_extras.dylib")
	if resolved, err := filepath.EvalSymlinks(file); err != nil || resolved != file {
		return nil
	}
	path, own, peer := C.CString(file), C.CString(manager), C.CString(d.extrasPin)
	defer C.free(unsafe.Pointer(path))
	defer C.free(unsafe.Pointer(own))
	defer C.free(unsafe.Pointer(peer))
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() > 16<<20 {
		return nil
	}
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(f, (16<<20)+1)); err != nil || n != before.Size() {
		return nil
	}
	// Keep the C table in its own allocation. The Go strings in its owner
	// must never be reachable through a pointer passed to the C frame API.
	lib := extrasLibrary{api: new(C.mv_extras), path: file, digest: hex.EncodeToString(h.Sum(nil))}
	if C.mv_load_extras(path, own, peer, lib.api) == 0 {
		return nil
	}
	if after, err := os.Lstat(file); err != nil || !os.SameFile(before, after) ||
		!before.ModTime().Equal(after.ModTime()) || before.Size() != after.Size() {
		return nil
	}
	return &lib
})

func ExtrasAvailable() bool { return installedExtras() != nil }

// The UI may export exactly the signed file already selected by Manager.
// Never publish the console token, discovery record or user configuration.
func ExtrasFile() (path, digest string) {
	if lib := installedExtras(); lib != nil {
		return lib.path, lib.digest
	}
	return "", ""
}

type ExtrasFrame struct {
	lib *C.mv_extras
	h   unsafe.Pointer
}

func OpenExtrasFrame(producer string, port int) *ExtrasFrame {
	lib := installedExtras()
	if lib == nil {
		return nil
	}
	path := C.CString(producer)
	defer C.free(unsafe.Pointer(path))
	h := C.mv_open_frame(lib.api, path, C.int(port))
	if h == nil {
		return nil
	}
	return &ExtrasFrame{lib.api, h}
}

func (f *ExtrasFrame) Close() {
	C.mv_close_frame(f.lib, f.h)
}

func (f *ExtrasFrame) Read(format uint32, buf []byte) (int32, int32, int32, uint32, uint64, int32) {
	var info C.mv_frame
	rc := C.mv_read_frame(f.lib, f.h, C.uint32_t(format), unsafe.Pointer(unsafe.SliceData(buf)), C.size_t(len(buf)), &info)
	return int32(info.width), int32(info.height), int32(info.stride), uint32(info.number), uint64(info.timestamp), int32(rc)
}
