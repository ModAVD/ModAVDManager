//go:build darwin && cgo

package adb

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"modavd/internal/macos"
	"modavd/internal/root"
)

// Walk downward from the selected workspace. Do not follow a replaced
// component of HOME or rely on permissions checked before openat.
func discoveryDirectory(r *root.Root) (int, error) {
	path, err := filepath.Rel(r.Dir, NextDiscoveryDir(r))
	if err != nil || !filepath.IsLocal(path) {
		return -1, nextIdentityError()
	}
	fd, err := unix.Open(r.Dir, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, nextIdentityError()
	}
	for part := range strings.SplitSeq(path, "/") {
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		if err != nil {
			return -1, nextIdentityError()
		}
		fd = next
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 ||
			(part != "runtime" && st.Mode&0077 != 0) {
			unix.Close(fd)
			return -1, nextIdentityError()
		}
	}
	return fd, nil
}

func credentialData(parent int, name string) ([]byte, error) {
	data, err := macos.ReadPrivateAt(parent, name, 64<<10)
	if err != nil {
		return nil, nextIdentityError()
	}
	return data, nil
}

// Return a view into the mutable input. No secret is converted to a Go
// string. This is also the build pin for the v1 display contract.
func credentialField(data []byte) []byte {
	var token []byte
	var build bool
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		key, value, ok := bytes.Cut(bytes.TrimSuffix(line, []byte("\r")), []byte("="))
		if !ok {
			continue
		}
		switch strings.ToLower(string(bytes.TrimSpace(key))) {
		case "emulator.build":
			if build || !bytes.Equal(value, []byte("17204250")) {
				return nil
			}
			build = true
		case "grpc.token":
			if token != nil || len(value) < 1 || len(value) > 8192 {
				return nil
			}
			for _, v := range value {
				if v < '!' || v > '~' || v == '"' || v == '\\' {
					return nil
				}
			}
			token = value
		}
	}
	if !build {
		return nil
	}
	return token
}

// DisplayCredential is called by a mutually authenticated Attach only.
// Ownership is checked on both sides of the read. The caller must erase
// the returned slice immediately after sendmsg.
func (s *NextSession) DisplayCredential() (int, []byte, error) {
	r := s.client.Root
	if !s.valid() {
		return 0, nil, nextIdentityError()
	}
	dir, err := discoveryDirectory(r)
	if err != nil {
		return 0, nil, err
	}
	defer unix.Close(dir)
	name := "pid_" + strconv.FormatUint(uint64(s.qemu.PID), 10) + ".ini"
	data, err := credentialData(dir, name)
	if err != nil {
		return 0, nil, err
	}
	defer clear(data)
	rt, ok := macRegistration(data, r, s.index)
	token := credentialField(data)
	if !ok || token == nil || rt.Grpc < 1024 || rt.Grpc > 65535 || !s.valid() {
		return 0, nil, nextIdentityError()
	}
	return rt.Grpc, bytes.Clone(token), nil
}
