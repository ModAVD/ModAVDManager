//go:build darwin && cgo

package macos

/*
#cgo LDFLAGS: -framework AppKit -lbsm
#include <stdlib.h>
#include "display_darwin.h"
*/
import "C"

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"

	"modavd/internal/displayproto"
	"modavd/internal/posix"
)

// These identifiers are also used in the Security framework requirements.
const (
	CLIIdentifier        = C.MV_CLI_IDENTIFIER
	ManagerCLIIdentifier = C.MV_MANAGER_CLI_IDENTIFIER
	ManagerIdentifier    = C.MV_MANAGER_IDENTIFIER
	DisplayIdentifier    = C.MV_DISPLAY_IDENTIFIER
)

var (
	ErrDisplayBinding = errors.New("display_unavailable")
	ErrDisplayPeer    = errors.New("untrusted_peer")
	ErrDisplayPath    = errors.New("unsafe_rendezvous")
	ErrDisplayLength  = errors.New("socket_path_too_long")
	errDisplayPending = errors.New("listener_pending")
)

// Display names a local product pair. Only the random file label
// goes to Launch Services. Neither the pins nor a workspace path go there.
type Display struct {
	bundle, manifest, pin string
	approved              string // exact four-role installation, never learned from the peer
	extrasPin             string // optional library approval, never sent to the display
	ShowFPS               bool   // per-instance preference for a new window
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
	fd, st, err := posix.OpenOwnedDirAt(parent, name)
	if err == unix.ENOENT {
		return -1, st, errDisplayPending
	}
	if err != nil {
		return -1, st, ErrDisplayPath
	}
	if st.Mode != unix.S_IFDIR|0700 {
		unix.Close(fd)
		return -1, st, ErrDisplayPath
	}
	return fd, st, nil
}

func pins(label string) (string, string, error) {
	if label == "" {
		return "", "", nil
	}
	if !displayproto.ValidRendezvous(label) {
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
	if !displayproto.LowerHex(manager, 40) || !displayproto.LowerHex(display, 40) || manager == display {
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

// An explicit opt-in remains relative to the actual executable. Otherwise
// only discover the fixed layout of a packaged installation.
func localDisplay() (Display, string, error) {
	exe, err := os.Executable()
	if err != nil {
		return Display{}, "", ErrDisplayBinding
	}
	name, explicit := os.LookupEnv("MODAVD_NEXT_DISPLAY")
	if !explicit {
		if _, present := os.LookupEnv("MODAVD_NEXT_PEER_MANIFEST"); present {
			return Display{}, "", ErrDisplayBinding
		}
		return installedDisplay(exe)
	}
	if !filepath.IsLocal(name) || filepath.Base(name) != "NextDisplay.app" || !utf8.ValidString(name) {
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
	return Display{bundle: bundle, manifest: label, pin: display}, manager, nil
}

// DisplayBinding resolves the local opt-in without scanning the bundle.
// Launch checks the signature itself. For an existing holder, use Valid
// before issuing a mutating command.
func DisplayBinding() (Display, error) {
	d, _, err := localDisplay()
	return d, err
}

// Valid rejects a changed binding as well as a failed signature check.
func (d Display) Valid() bool {
	current, err := ConfiguredDisplay()
	return err == nil && current == d
}

// ConfiguredDisplay revalidates the signed product when opening a session.
func ConfiguredDisplay() (Display, error) {
	d, manager, err := localDisplay()
	if err != nil || !displayValid(d.bundle, manager, d.pin) {
		return Display{}, ErrDisplayBinding
	}
	return d, nil
}

// DisplayStatus verifies the live holder in both directions. It does not
// launch a bundle or grant access, so do not rescan the static app here.
func DisplayStatus(ctx context.Context, p Process, key string, target DisplayTarget) (string, error) {
	d, err := DisplayBinding()
	if err != nil {
		return "", err
	}
	return d.Call(ctx, p, key, target, DisplayID(), "Status", nil)
}

func displayAddress(dir, key string) (string, error) {
	if !displayproto.ValidRendezvous(key) || !utf8.ValidString(dir) || strings.IndexByte(dir, 0) >= 0 {
		return "", ErrDisplayPath
	}
	address := filepath.Join(dir, "mv."+key, "w")
	if len(address) >= 103 {
		return "", ErrDisplayLength
	}
	return address, nil
}

// Some Launch Services versions add one process serial number before or
// after the application arguments. Never skip arbitrary flags or values.
func matchesDisplayArgs(args, want []string) bool {
	if len(args) == len(want)+1 {
		extra := args[len(args)-1]
		if strings.HasPrefix(args[0], "-psn_") {
			extra, args = args[0], args[1:]
		} else {
			args = args[:len(args)-1]
		}
		serial, ok := strings.CutPrefix(extra, "-psn_")
		high, low, split := strings.Cut(serial, "_")
		if !ok || !split {
			return false
		}
		if _, err := strconv.ParseUint(high, 10, 32); err != nil {
			return false
		}
		if _, err := strconv.ParseUint(low, 10, 32); err != nil {
			return false
		}
	}
	return slices.Equal(args, want)
}

// Launch returns a release function for the exact NSRunningApplication.
// Call it once, passing true only if the offer never reached the listener.
func (d Display) Launch(ctx context.Context, key string) (Process, func(bool), error) {
	dir, err := userTemp()
	if err != nil {
		return Process{}, nil, err
	}
	if _, err = displayAddress(dir, key); err != nil {
		return Process{}, nil, err
	}
	parent, _, err := openDir(unix.AT_FDCWD, dir)
	if err != nil {
		return Process{}, nil, ErrDisplayPath
	}
	defer unix.Close(parent)
	var st unix.Stat_t
	if unix.Fstatat(parent, "mv."+key, &st, unix.AT_SYMLINK_NOFOLLOW) != unix.ENOENT {
		return Process{}, nil, ErrDisplayPath
	}
	// Boot may have taken minutes since the initial capability check.
	// Revalidate immediately before executing a new bundle. Never change
	// to a different binding or repeat this check for an Active receipt.
	if !d.Valid() {
		return Process{}, nil, ErrDisplayBinding
	}
	timeout := 10 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(dl))
	}
	if err := ctx.Err(); err != nil {
		return Process{}, nil, err
	}
	if timeout < time.Millisecond {
		return Process{}, nil, context.DeadlineExceeded
	}
	label := d.manifest
	var remove func()
	if d.approved != "" {
		label, remove, err = stageDisplayManifest(dir, d.approved)
		if err != nil {
			return Process{}, nil, err
		}
		defer func() {
			if remove != nil {
				remove()
			}
		}()
	}
	a, b, c := C.CString(d.bundle), C.CString(key), C.CString(label)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(b))
	defer C.free(unsafe.Pointer(c))
	var created C.uint64_t
	var handle unsafe.Pointer
	var fps C.int
	if d.ShowFPS {
		fps = 1
	}
	pid := C.mv_display_launch(a, b, c, C.int(timeout.Milliseconds()), fps, &created, &handle)
	if pid < 0 {
		if err := ctx.Err(); err != nil {
			return Process{}, nil, err
		}
		return Process{}, nil, context.DeadlineExceeded
	}
	if pid <= 0 || created == 0 || handle == nil {
		return Process{}, nil, ErrDisplayBinding
	}
	p := Process{PID: uint32(pid), Created: uint64(created)}
	// The random rendezvous binds this launch even if the clock stepped
	// during NSWorkspace startup. Never abandon another application.
	args, err := p.CommandLine()
	want := []string{"--listen", "--rendezvous", key}
	if label != "" {
		want = append(want, "--peer-manifest", label)
	}
	if err != nil || len(args) == 0 || !matchesDisplayArgs(args[1:], want) {
		C.mv_display_finish(handle, created, 0)
		return Process{}, nil, ErrDisplayBinding
	}
	cleanup := remove
	remove = nil
	return p, func(abandon bool) {
		if cleanup != nil {
			cleanup()
		}
		var cancel C.int
		if abandon {
			cancel = 1
		}
		C.mv_display_finish(handle, created, cancel)
	}, nil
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
