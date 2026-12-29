//go:build darwin && cgo

package macos

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func testCodePin(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("no test executable")
	}
	b, err := exec.Command("/usr/bin/codesign", "-d", "--verbose=4", exe).CombinedOutput()
	m := regexp.MustCompile(`(?m)^CDHash=([a-f0-9]{40})$`).FindSubmatch(b)
	if err != nil || len(m) != 2 {
		t.Fatal("test code is unsigned")
	}
	return string(m[1])
}

func TestW3DisplayIOError(t *testing.T) {
	if !errors.Is(displayIOError(&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}), context.DeadlineExceeded) {
		t.Fatal("lost socket deadline")
	}
	if displayIOError(io.ErrUnexpectedEOF) != ErrDisplayControl {
		t.Fatal("unexpected EOF is not a timeout")
	}
}

func TestW3DisplayLaunchArguments(t *testing.T) {
	const serial = "-psn_0_1234"
	want := []string{"--listen", "--rendezvous", "0123456789abcdef", "--peer-manifest", "fedcba9876543210"}
	for _, args := range [][]string{want, append([]string{serial}, want...), append(want, serial)} {
		if !matchesDisplayArgs(args, want) {
			t.Fatalf("rejected valid launch %v", args)
		}
	}
	for _, args := range [][]string{
		nil, want[:3], append(want, "--lab"), append(want, "-psn_1_x"), append(want, "-psn__1"),
		append(want, "-psn_0_4294967296"), append(append([]string{serial}, want...), serial),
		{"--listen", "--rendezvous", want[2], serial, "--peer-manifest", want[4]},
		{serial, "--listen", "--rendezvous", want[4], "--peer-manifest", want[2]},
	} {
		if matchesDisplayArgs(args, want) {
			t.Fatalf("accepted changed launch %v", args)
		}
	}
}

func testDisplayEndpoint(t *testing.T) (*net.UnixListener, string, string) {
	t.Helper()
	root, err := userTemp()
	if err != nil {
		t.Fatal(err)
	}
	key := DisplayID()[:16]
	path, err := displayAddress(root, key)
	if err != nil {
		t.Fatal(err)
	}
	if os.Mkdir(filepath.Dir(path), 0700) != nil {
		t.Fatal("mkdir")
	}
	t.Cleanup(func() { os.Remove(filepath.Dir(path)) })
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal("listen")
	}
	listener.SetUnlinkOnClose(false)
	t.Cleanup(func() { listener.Close(); os.Remove(path) })
	if os.Chmod(path, 0600) != nil {
		t.Fatal("chmod")
	}
	return listener, key, root
}

func TestW1AuditAndIdentity(t *testing.T) {
	l, key, root := testDisplayEndpoint(t)
	c, err := dialDisplay(t.Context(), root, key)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := l.AcceptUnix()
	if err != nil {
		t.Fatal("accept")
	}
	defer peer.Close()
	self, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("process identity unavailable")
	}
	pin := testCodePin(t)
	for _, fd := range []*net.UnixConn{c, peer} {
		var token auditIdentity
		if !checkDisplayPeer(fd, self, os.Geteuid(), pin, &token, false) ||
			!checkDisplayPeer(fd, self, os.Geteuid(), pin, &token, true) {
			t.Fatal("valid pinned audit token refused")
		}
		reused := self
		reused.Created++
		if checkDisplayPeer(fd, reused, os.Geteuid(), pin, &token, false) ||
			checkDisplayPeer(fd, self, os.Geteuid()+1, pin, &token, false) ||
			checkDisplayPeer(fd, self, os.Geteuid(), strings.Repeat("0", 40), &token, false) ||
			checkDisplayPeer(fd, self, os.Geteuid(), "", &token, false) {
			t.Fatal("accepted wrong birth, uid, cdhash or role")
		}
		token[0] ^= 1
		if checkDisplayPeer(fd, self, os.Geteuid(), pin, &token, true) {
			t.Fatal("peer changed during exchange")
		}
	}
}

func TestW1RejectBeforeCredential(t *testing.T) {
	l, key, _ := testDisplayEndpoint(t)
	p, _ := FindProcess(uint32(os.Getpid()))
	d := Display{pin: strings.Repeat("0", 40)}
	called := false
	offer := &DisplayOffer{QEMU: p, Heartbeat: os.Stdin, Credential: func() (int, []byte, error) { called = true; return 0, nil, ErrDisplayPeer }}
	accepted := make(chan bool, 1)
	go func() {
		c, err := l.AcceptUnix()
		if err != nil {
			accepted <- false
			return
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		var b [1]byte
		n, err := c.Read(b[:])
		accepted <- n == 0 && err == io.EOF
	}()
	_, err := d.Call(t.Context(), p, key, DisplayTarget{}, DisplayID(), "Attach", offer)
	if !errors.Is(err, ErrDisplayPeer) || called || !<-accepted {
		t.Fatal("sent data to untrusted code")
	}
}

func replyPacket(r displayReply) *bytes.Reader {
	data, _ := json.Marshal(r)
	return bytes.NewReader(append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data...))
}

func TestW1ChallengeBindsRequest(t *testing.T) {
	r := displayRequest{DisplayTarget{DisplayID(), DisplayID(), "boot"}, 1, "Status", DisplayID(), DisplayID(), DisplayID()}
	correct := displayReply{r, "Active", ""}
	if _, err := readDisplayReply(replyPacket(correct), r, false); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(correct)
	for _, prefix := range []string{`"state":"Rejected",`, `"Command":"Revoke",`, `"window_protocol":2,`, `"grpc_token":"synthetic",`} {
		data := append([]byte("{"+prefix), body[1:]...)
		if decodeReply(data, new(displayReply)) {
			t.Fatal("ambiguous reply")
		}
	}
	for _, change := range []func(*displayReply){
		func(x *displayReply) { x.Nonce = DisplayID() },
		func(x *displayReply) { x.ClientNonce = DisplayID() },
		func(x *displayReply) { x.Request = DisplayID() },
		func(x *displayReply) { x.Session = DisplayID() },
		func(x *displayReply) { x.Boot = "other" },
		func(x *displayReply) { x.Launch = DisplayID() },
		func(x *displayReply) { x.Protocol++ },
		func(x *displayReply) { x.Command = "Revoke" },
	} {
		stale := correct
		change(&stale)
		if _, err := readDisplayReply(replyPacket(stale), r, false); err != ErrStaleSession {
			t.Fatal("accepted replay")
		}
	}
	if _, err := readDisplayReply(bytes.NewReader([]byte{0, 1, 0, 1}), r, false); err == nil {
		t.Fatal("unbounded reply")
	}
}

func TestW3CanonicalSocket(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	label := DisplayID()[:16]
	for _, n := range []int{102, 103, 104} {
		root := "/中文 目录/"
		root += strings.Repeat("d", n-len(root)-len("/mv."+label+"/w"))
		address, err := displayAddress(root, label)
		if n == 102 && (err != nil || len(address) != n) || n > 102 && err != ErrDisplayLength {
			t.Fatalf("length %d", n)
		}
	}
	l, key, root := testDisplayEndpoint(t)
	if strings.HasPrefix(root, os.Getenv("TMPDIR")) {
		t.Fatal("trusted TMPDIR")
	}
	for _, invalid := range []string{root, "../" + key, "", key + "\x00"} {
		if _, err := displayAddress(root, invalid); err == nil {
			t.Fatal("unsafe id")
		}
	}
	real, _ := displayAddress(root, key)
	alias := DisplayID()[:16]
	link, _ := displayAddress(root, alias)
	if os.Symlink(filepath.Dir(real), filepath.Dir(link)) != nil {
		t.Fatal("symlink")
	}
	defer os.Remove(filepath.Dir(link))
	if c, err := dialDisplay(t.Context(), root, alias); err == nil {
		c.Close()
		t.Fatal("followed alias")
	}
	if os.Chmod(real, 0666) != nil {
		t.Fatal("chmod")
	}
	if c, err := dialDisplay(t.Context(), root, key); err == nil {
		c.Close()
		t.Fatal("accepted public node")
	}
	if os.Chmod(real, 0600) != nil {
		t.Fatal("restore")
	}
	c, err := dialDisplay(t.Context(), root, key)
	if err != nil {
		t.Fatal("holder was damaged")
	}
	c.Close()
	peer, err := l.AcceptUnix()
	if err != nil {
		t.Fatal("not live")
	}
	peer.Close()
}

func TestW3PrivateManifest(t *testing.T) {
	root, _ := userTemp()
	key := DisplayID()[:16]
	name := filepath.Join(root, "mv.peer."+key)
	pair := strings.Repeat("a", 40) + "\n" + strings.Repeat("b", 40) + "\n"
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal("manifest create")
	}
	defer os.Remove(name)
	if _, err = f.WriteString(pair); err != nil {
		t.Fatal("manifest write")
	}
	f.Close()
	if _, _, err = pins(key); err != nil {
		t.Fatal("valid manifest")
	}
	if os.Chmod(name, 0644) != nil {
		t.Fatal("chmod")
	}
	if _, _, err = pins(key); err == nil {
		t.Fatal("public manifest")
	}
}

func TestW3RetireOnlyDeadDisplay(t *testing.T) {
	l, key, dir := testDisplayEndpoint(t)
	socket := filepath.Join(dir, "mv."+key, "w")
	live, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("self")
	}
	old := live
	old.Created++
	name := filepath.Join(dir, fmt.Sprintf("mv.input.%d.%d", live.PID, live.Created))
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal("private fixture")
	}
	defer os.Remove(name)
	defer f.Close()
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	RetireDisplay(old, live, key)
	if !exists(socket) || !exists(name) {
		t.Fatal("removed live listener")
	}
	l.Close()
	RetireDisplay(live, live, key)
	if !exists(socket) || !exists(name) {
		t.Fatal("removed live process")
	}
	if unix.Flock(int(f.Fd()), unix.LOCK_EX) != nil {
		t.Fatal("lock")
	}
	RetireDisplay(old, live, key)
	if exists(filepath.Dir(socket)) || !exists(name) {
		t.Fatalf("after ownership check: directory=%t socket=%t input lock=%t", exists(filepath.Dir(socket)), exists(socket), exists(name))
	}
	if unix.Flock(int(f.Fd()), unix.LOCK_UN) != nil {
		t.Fatal("unlock")
	}
	RetireDisplay(old, live, key)
	if exists(name) {
		t.Fatal("orphan lock")
	}
}

func TestW3RetireRejectsReplacedSocket(t *testing.T) {
	l, key, dir := testDisplayEndpoint(t)
	socket := filepath.Join(dir, "mv."+key, "w")
	live, _ := FindProcess(uint32(os.Getpid()))
	old := live
	old.Created++
	l.Close()
	if os.Remove(socket) != nil || os.Symlink(dir, socket) != nil {
		t.Fatal("swap")
	}
	RetireDisplay(old, live, key)
	if st, err := os.Lstat(socket); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("removed replacement")
	}
}

func TestWindowV1ReplyStates(t *testing.T) {
	r := displayRequest{DisplayTarget{DisplayID(), DisplayID(), "boot"}, 1, "Status", DisplayID(), DisplayID(), DisplayID()}
	for _, state := range []string{"Preparing", "Ready", "Active", "Paused", "Closing", "Closed", "Challenge"} {
		got, err := readDisplayReply(replyPacket(displayReply{r, state, ""}), r, state == "Challenge")
		if err != nil || got.State != state {
			t.Fatalf("%s: got %q, %v", state, got.State, err)
		}
	}
	for _, tc := range []struct {
		state, issue string
		want         error
	}{
		{"Rejected", "stale_session", ErrStaleSession},
		{"Rejected", "attach_failed", ErrDisplayControl},
		{"Rejected", "", ErrDisplayControl},
		{"Active", "stale_session", ErrDisplayControl},
		{"Challenge", "", ErrDisplayControl},
		{"Unknown", "", ErrDisplayControl},
	} {
		if _, err := readDisplayReply(replyPacket(displayReply{r, tc.state, tc.issue}), r, false); err != tc.want {
			t.Errorf("state %q error %q: got %v, want %v", tc.state, tc.issue, err, tc.want)
		}
	}
	body, _ := json.Marshal(displayReply{r, "Active", ""})
	for _, fields := range []string{`"st\u0061te":"Active"`, `"state":"A\u0063tive"`, `"state":"Active","error":null`, `"state":"Active","error":""`, `"state":"Rejected","error":"错误"`} {
		data := bytes.Replace(body, []byte(`"state":"Active"`), []byte(fields), 1)
		if decodeReply(data, new(displayReply)) {
			t.Errorf("accepted %s", fields)
		}
	}
}

// ReplayDisplayReply is a test-only peer. Run real length framing, field
// decoding and session checks from the external integration test, without
// exporting the transport or importing the window package in production.
func ReplayDisplayReply(target DisplayTarget, request, command, state, issue string) (string, error) {
	r := displayRequest{target, 1, command, request, DisplayID(), DisplayID()}
	reply, err := readDisplayReply(replyPacket(displayReply{r, state, issue}), r, false)
	return reply.State, err
}
