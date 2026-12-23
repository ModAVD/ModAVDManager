//go:build darwin && cgo

package adb

import (
	"bytes"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"modavd/internal/macos"
	"modavd/internal/root"
)

// The configured workspace may be an alias. No component below it may be.
func discoveryDirectory(r *root.Root) (int, error) {
	fd, err := r.OpenNextDiscovery()
	if err != nil {
		return -1, nextIdentityError()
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
			if build || !bytes.Equal(value, []byte(root.StockPreviewBuild)) {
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
