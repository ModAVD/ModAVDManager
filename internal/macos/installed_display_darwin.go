//go:build darwin && cgo

package macos

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"modavd/internal/displayproto"
)

// Resolve from the executable, never the user-selected workspace or cwd.
// A portable workspace cannot opt a separately installed Manager into running
// its own copy of the display.
func installedDisplay(exe string) (Display, string, error) {
	if !filepath.IsAbs(exe) || !utf8.ValidString(exe) || filepath.Clean(exe) != exe {
		return Display{}, "", ErrDisplayBinding
	}
	for role, suffix := range []string{"/tools/modavd", "", "/tools/modavd-manager", "/ModAVD.app/Contents/MacOS/ModAVD"} {
		if suffix == "" || !strings.HasSuffix(exe, suffix) {
			continue
		}
		root := strings.TrimSuffix(exe, suffix)
		bundle := filepath.Join(root, "NextDisplay.app")
		st, err := os.Lstat(bundle)
		if root == "" || err != nil || !st.IsDir() {
			break
		}
		for _, path := range []string{exe, bundle} {
			if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
				return Display{}, "", ErrDisplayBinding
			}
		}
		d := Display{bundle: bundle}
		base, err := os.UserConfigDir()
		if err != nil || !filepath.IsAbs(base) {
			break
		}
		dir := filepath.Join(base, "ModAVD", "NextDisplay")
		key := sha256.Sum256([]byte(root))
		name := hex.EncodeToString(key[:]) + ".pair"
		// Production does not require registration. Invalid or replaced
		// records may never select a different set of local pins.
		if _, err := os.Lstat(filepath.Join(dir, name)); os.IsNotExist(err) {
			return d, "", nil
		}
		parent, _, err := openDir(unix.AT_FDCWD, dir)
		if err != nil {
			break
		}
		data, err := ReadPrivateAt(parent, name, 5*41)
		unix.Close(parent)
		if err != nil {
			break
		}
		defer clear(data)
		pins := strings.Split(string(data), "\n")
		if (len(pins) != 5 && len(pins) != 6) || pins[len(pins)-1] != "" {
			break
		}
		seen := make(map[string]bool)
		for _, pin := range pins[:len(pins)-1] {
			if !displayproto.LowerHex(pin, 40) || seen[pin] {
				return Display{}, "", ErrDisplayBinding
			}
			seen[pin] = true
		}
		d.approved = string(data[:4*41])
		if len(pins) == 6 {
			d.extrasPin = pins[4]
		}
		d.pin = pins[1]
		return d, pins[role], nil
	}
	return Display{}, "", ErrDisplayBinding
}

// Materialize an approved installation only for this launch. Keep the
// issuing directory open until the authenticated handoff finishes.
func stageDisplayManifest(dir, data string) (string, func(), error) {
	parent, _, err := openDir(unix.AT_FDCWD, dir)
	if err != nil {
		return "", nil, ErrDisplayBinding
	}
	label := DisplayID()[:16]
	name := "mv.peer." + label
	fd, err := unix.Openat(parent, name, unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_CREAT|unix.O_EXCL, 0600)
	if err != nil {
		unix.Close(parent)
		return "", nil, ErrDisplayBinding
	}
	var st unix.Stat_t
	cleanup := func() {
		if st.Ino != 0 && checkNode(parent, name, &st) {
			_ = unix.Unlinkat(parent, name, 0)
		}
		unix.Close(parent)
	}
	f := os.NewFile(uintptr(fd), "display manifest")
	statErr := unix.Fstat(fd, &st)
	n, writeErr := f.WriteString(data)
	if f.Close() != nil || statErr != nil || writeErr != nil || n != len(data) ||
		st.Mode != unix.S_IFREG|0600 || st.Nlink != 1 || !checkNode(parent, name, &st) {
		cleanup()
		return "", nil, ErrDisplayBinding
	}
	return label, cleanup, nil
}
