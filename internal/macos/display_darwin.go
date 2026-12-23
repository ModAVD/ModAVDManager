//go:build darwin && cgo

package macos

/*
#cgo LDFLAGS: -framework AppKit -lbsm
#include <stdlib.h>
#include <stdint.h>
#include <limits.h>
int mv_temporary_root(char *);
int mv_display_valid(const char *, const char *, const char *);
int mv_display_launch(const char *, const char *, const char *, uint64_t, int, uint64_t *);
int mv_display_peer(int, int, uint64_t, unsigned int, const char *, unsigned char *, int);
*/
import "C"

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"
)

var (
	ErrDisplayBinding = errors.New("display_unavailable")
	ErrDisplayPeer    = errors.New("untrusted_peer")
	ErrDisplayPath    = errors.New("unsafe_rendezvous")
	ErrDisplayLength  = errors.New("socket_path_too_long")
	errDisplayPending = errors.New("listener_pending")
)

// Display binds a verified local product pair. Only the random file label
// goes to Launch Services. Neither the pins nor a workspace path go there.
type Display struct {
	bundle, manifest, pin string
}

func lowerHex(s string, n int) bool {
	if len(s) != n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func userTemp() (string, error) {
	var path [C.PATH_MAX]C.char
	if C.mv_temporary_root(&path[0]) == 0 {
		return "", ErrDisplayPath
	}
	dir := C.GoString(&path[0])
	if !strings.HasPrefix(dir, "/private/var/folders/") || !utf8.ValidString(dir) {
		return "", ErrDisplayPath
	}
	return dir, nil
}

func openDir(parent int, name string) (int, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if err == unix.ENOENT {
			return -1, st, errDisplayPending
		}
		return -1, st, ErrDisplayPath
	}
	if unix.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode != unix.S_IFDIR|0700 {
		unix.Close(fd)
		return -1, st, ErrDisplayPath
	}
	return fd, st, nil
}

func pins(label string) (string, string, error) {
	if label == "" {
		return "", "", nil
	}
	if !lowerHex(label, 16) {
		return "", "", ErrDisplayBinding
	}
	root, err := userTemp()
	if err != nil {
		return "", "", err
	}
	parent, _, err := openDir(unix.AT_FDCWD, root)
	if err != nil {
		return "", "", ErrDisplayBinding
	}
	defer unix.Close(parent)
	b, err := ReadPrivateAt(parent, "mv.peer."+label, 82)
	if err != nil || len(b) != 82 || b[40] != '\n' || b[81] != '\n' {
		return "", "", ErrDisplayBinding
	}
	defer clear(b)
	manager, display := string(b[:40]), string(b[41:81])
	if !lowerHex(manager, 40) || !lowerHex(display, 40) || manager == display {
		return "", "", ErrDisplayBinding
	}
	return manager, display, nil
}

func displayValid(bundle, manager, display string) bool {
	a, b, c := C.CString(bundle), C.CString(manager), C.CString(display)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(b))
	defer C.free(unsafe.Pointer(c))
	return C.mv_display_valid(a, b, c) != 0
}

// Resolve the opt-in relative to the actual CLI, independent of cwd. Absent
// pins require Developer ID signatures for both roles on the same team.
func localDisplay() (Display, string, error) {
	name := os.Getenv("MODAVD_NEXT_DISPLAY")
	if !filepath.IsLocal(name) || filepath.Base(name) != "NextDisplay.app" || !utf8.ValidString(name) {
		return Display{}, "", ErrDisplayBinding
	}
	exe, err := os.Executable()
	if err != nil {
		return Display{}, "", ErrDisplayBinding
	}
	bundle := filepath.Join(filepath.Dir(exe), name)
	st, err := os.Lstat(bundle)
	if err != nil || !st.IsDir() {
		return Display{}, "", ErrDisplayBinding
	}
	label := os.Getenv("MODAVD_NEXT_PEER_MANIFEST")
	manager, display, err := pins(label)
	if err != nil {
		return Display{}, "", ErrDisplayBinding
	}
	return Display{bundle, label, display}, manager, nil
}

// ConfiguredDisplay revalidates the signed product when opening a session.
func ConfiguredDisplay() (Display, error) {
	d, manager, err := localDisplay()
	if err != nil || !displayValid(d.bundle, manager, d.pin) {
		return Display{}, ErrDisplayBinding
	}
	return d, nil
}

// Runtime is also used by process polling. Cache only the capability hint,
// keyed by the local pins and executable identity, never peer authentication.
var availability struct {
	sync.Mutex
	display Display
	manager string
	file    os.FileInfo
}

func DisplayAvailable() bool {
	d, manager, err := localDisplay()
	if err != nil {
		return false
	}
	st, err := os.Lstat(filepath.Join(d.bundle, "Contents", "MacOS", "NextDisplay"))
	if err != nil || !st.Mode().IsRegular() || st.Mode()&0111 == 0 {
		return false
	}
	a := &availability
	a.Lock()
	defer a.Unlock()
	if a.display == d && a.manager == manager && a.file != nil && os.SameFile(a.file, st) && a.file.ModTime() == st.ModTime() && a.file.Size() == st.Size() {
		return true
	}
	if !displayValid(d.bundle, manager, d.pin) {
		return false
	}
	a.display, a.manager, a.file = d, manager, st
	return true
}

func displayAddress(dir, key string) (string, error) {
	if !lowerHex(key, 16) || !utf8.ValidString(dir) || strings.IndexByte(dir, 0) >= 0 {
		return "", ErrDisplayPath
	}
	address := filepath.Join(dir, "mv."+key, "w")
	if len(address) >= 103 {
		return "", ErrDisplayLength
	}
	return address, nil
}

func (d Display) Launch(ctx context.Context, key string) (Process, error) {
	dir, err := userTemp()
	if err != nil {
		return Process{}, err
	}
	if _, err = displayAddress(dir, key); err != nil {
		return Process{}, err
	}
	parent, _, err := openDir(unix.AT_FDCWD, dir)
	if err != nil {
		return Process{}, ErrDisplayPath
	}
	defer unix.Close(parent)
	var st unix.Stat_t
	if unix.Fstatat(parent, "mv."+key, &st, unix.AT_SYMLINK_NOFOLLOW) != unix.ENOENT {
		return Process{}, ErrDisplayPath
	}
	timeout := 10 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(dl))
	}
	if ctx.Err() != nil || timeout < time.Millisecond {
		return Process{}, context.DeadlineExceeded
	}
	a, b, c := C.CString(d.bundle), C.CString(key), C.CString(d.manifest)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(b))
	defer C.free(unsafe.Pointer(c))
	var created C.uint64_t
	pid := C.mv_display_launch(a, b, c, C.uint64_t(time.Now().UnixMicro()), C.int(timeout.Milliseconds()), &created)
	if pid <= 0 || created == 0 {
		return Process{}, ErrDisplayBinding
	}
	return Process{PID: uint32(pid), Created: uint64(created)}, nil
}

type auditIdentity [32]byte

func checkDisplayPeer(c *net.UnixConn, p Process, uid int, pin string, token *auditIdentity, again bool) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	hash := C.CString(pin)
	defer C.free(unsafe.Pointer(hash))
	var repeat C.int
	if again {
		repeat = 1
	}
	ok := false
	err = raw.Control(func(fd uintptr) {
		ok = C.mv_display_peer(C.int(fd), C.int(p.PID), C.uint64_t(p.Created), C.uint(uid), hash, (*C.uchar)(&token[0]), repeat) != 0
	})
	return err == nil && ok
}
