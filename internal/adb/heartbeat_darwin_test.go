//go:build darwin && cgo

package adb

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"modavd/internal/root"
)

const testHeartbeatBoot = "00112233-1234-4321-9abc-0123456789ab"

func TestW1Discovery(t *testing.T) {
	dir := t.TempDir()
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_RDONLY, 0)
	if err != nil {
		t.Fatal("directory")
	}
	defer unix.Close(fd)
	const row = "emulator.build=17204250\ngrpc.port=1024\ngrpc.token=synthetic\n"
	path := filepath.Join(dir, "one")
	if os.WriteFile(path, []byte(row), 0600) != nil {
		t.Fatal("file")
	}
	b, err := credentialData(fd, "one")
	if err != nil || len(credentialField(b)) == 0 {
		t.Fatal("private record")
	}
	clear(b)
	for _, extra := range []string{"gRpc.token=x", "grpc.token=", " GRPC.PORT =1234", "EMULATOR.BUILD=17204250"} {
		if _, ok := registrationMetadata([]byte(row + extra)); ok {
			t.Fatal("duplicate field")
		}
	}
	for _, bad := range []string{"grpc.token=missing-build", "emulator.build=17204250\ngrpc.token=a b", row + "grpc.token=b"} {
		if credentialField([]byte(bad)) != nil {
			t.Fatal("malformed record")
		}
	}
	if os.Symlink(path, filepath.Join(dir, "link")) != nil || os.Link(path, filepath.Join(dir, "alias")) != nil {
		t.Fatal("links")
	}
	for _, name := range []string{"one", "link", "alias", "."} {
		if _, err := credentialData(fd, name); err == nil {
			t.Fatal("unsafe record")
		}
	}
	if os.Remove(filepath.Join(dir, "alias")) != nil || os.Chmod(path, 0644) != nil {
		t.Fatal("mode")
	}
	if _, err := credentialData(fd, "one"); err == nil {
		t.Fatal("public file")
	}
	if os.Chmod(path, 0600) != nil || os.Truncate(path, 65537) != nil {
		t.Fatal("size")
	}
	if _, err := credentialData(fd, "one"); err == nil {
		t.Fatal("oversized file")
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal("root")
	}
	if os.Symlink(dir, filepath.Join(dir, "runtime")) != nil {
		t.Fatal("parent link")
	}
	if fd, err := discoveryDirectory(r); err == nil {
		unix.Close(fd)
		t.Fatal("followed parent")
	}
}

func TestW4TransportSelection(t *testing.T) {
	serial := "emulator-22500"
	good := serial + " device product:model transport_id:17"
	if transportID("emulator-22510 device transport_id:11\n"+good, serial) != "17" {
		t.Fatal("transport")
	}
	for _, bad := range []string{good + "\n" + good, good + " transport_id:19", good + "a", serial + " device", serial + " offline transport_id:17", serial + " device transport_id:0"} {
		if transportID(bad, serial) != "" {
			t.Fatal("ambiguous transport")
		}
	}
	// The invalid port must be rejected before even the ownership callback.
	if _, err := heartbeatDial(t.Context(), 5037, func() bool { t.Fatal("default server"); return true }); err == nil {
		t.Fatal("default service")
	}
	if _, err := heartbeatDial(t.Context(), 22550, func() bool { return false }); err == nil {
		t.Fatal("unowned service")
	}
}

func fakeHeartbeatServer(l net.Listener, boot string, done chan<- bool) {
	ok := false
	defer func() { done <- ok }()
	list, err := l.Accept()
	if err != nil {
		return
	}
	defer list.Close()
	list.SetDeadline(time.Now().Add(5 * time.Second))
	q, err := readHexPrefixed(list)
	if err != nil || q != "host:devices-l" {
		return
	}
	rows := "emulator-22500 device product:p transport_id:7\n"
	fmt.Fprintf(list, "OKAY%04x%s", len(rows), rows)
	stream, err := l.Accept()
	if err != nil {
		return
	}
	defer stream.Close()
	stream.SetDeadline(time.Now().Add(5 * time.Second))
	for _, want := range []string{"host:transport-id:7", heartbeatCommand} {
		request, err := readHexPrefixed(stream)
		if err != nil || request != want {
			return
		}
		io.WriteString(stream, "OKAY")
	}
	for i := 0; i < 150; i++ {
		if _, err := io.WriteString(stream, "\x01\x25\x00\x00\x00"+boot+"\n"); err != nil {
			ok = true
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestW4ReadOnlyHeartbeat(t *testing.T) {
	for _, match := range []bool{true, false} {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal("listen")
		}
		defer l.Close()
		done := make(chan bool, 1)
		go fakeHeartbeatServer(l, testHeartbeatBoot, done)
		want := testHeartbeatBoot
		if !match {
			want = strings.Repeat("0", 36)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		f, err := openHeartbeat(ctx, l.Addr().(*net.TCPAddr).Port, "emulator-22500", want, func() bool { return true })
		cancel() // The owner of the setup context can leave after handoff.
		if match {
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.Write([]byte("x")); err == nil {
				t.Fatal("writable data stream")
			}
			for range 3 {
				if !firstBeat(f, want) {
					t.Fatal("stream lost after cancellation")
				}
			}
			f.Close()
		} else if err == nil {
			f.Close()
			t.Fatal("wrong boot")
		}
		select {
		case ok := <-done:
			if !ok {
				t.Fatal("not the fixed target and service, or leaked relay")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("producer still connected")
		}
	}
}

func TestW4HeartbeatFraming(t *testing.T) {
	const full = "\x01\x25\x00\x00\x00" + testHeartbeatBoot + "\n"
	const split = "\x01\x24\x00\x00\x00" + testHeartbeatBoot + "\x01\x01\x00\x00\x00\n"
	for _, frame := range []string{full, split} {
		r := strings.NewReader(frame + full)
		if !firstBeat(r, testHeartbeatBoot) || r.Len() != len(full) {
			t.Fatal("did not preserve next frame")
		}
	}
	for _, frame := range []string{"", full[:40], "\x02" + full[1:], "\x01\xff\xff\xff\xff", "\x01\x00\x00\x00\x00", full[:41] + "x"} {
		if firstBeat(strings.NewReader(frame), testHeartbeatBoot) {
			t.Fatal("accepted invalid heartbeat")
		}
	}
}

func TestW1DiscoveryFromWorkspaceAlias(t *testing.T) {
	parent, workspace := t.TempDir(), t.TempDir()
	alias := filepath.Join(parent, "独立 根")
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(alias)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	if fd, err := discoveryDirectory(r); err != nil {
		t.Fatal(err)
	} else {
		unix.Close(fd)
	}
	dir := NextDiscoveryDir(r)
	for p := dir; p != r.NextHome(); p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
			t.Fatal("non-private discovery path")
		}
	}
	rejectRead := func() {
		t.Helper()
		if fd, err := discoveryDirectory(r); err == nil {
			unix.Close(fd)
			t.Fatal("accepted unsafe discovery")
		}
	}
	reject := func() {
		t.Helper()
		rejectRead()
		if r.PrepareNextHome() == nil {
			t.Fatal("created inside unsafe discovery")
		}
	}
	// Older emulators could create every component below HOME with a
	// 022 umask. Reads must fail without changing the tree.
	for p := dir; p != r.NextHome(); p = filepath.Dir(p) {
		if err := os.Chmod(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	rejectRead()
	checkModes := func(want os.FileMode) {
		t.Helper()
		for p := dir; p != r.NextHome(); p = filepath.Dir(p) {
			if st, err := os.Lstat(p); err != nil || st.Mode().Perm() != want {
				t.Fatalf("unexpected mode on %s, want %o", filepath.Base(p), want)
			}
		}
	}
	checkModes(0755)
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	checkModes(0700)
	if err := os.Chmod(dir, os.ModeSetgid|0700); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareNextHome(); err != nil {
		t.Fatal(err)
	}
	if fd, err := discoveryDirectory(r); err != nil {
		t.Fatal(err)
	} else {
		unix.Close(fd)
	}
	for _, mode := range []os.FileMode{0775, 0702, 0777} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		reject()
		if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != mode {
			t.Fatal("changed a writable directory")
		}
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.Chmod(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
	reject()
	if st, err := os.Stat(target); err != nil || st.Mode().Perm() != 0755 {
		t.Fatal("changed a symlink target")
	}
}
