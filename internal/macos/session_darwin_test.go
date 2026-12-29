//go:build darwin && cgo

package macos

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/displayproto"
)

type testHolder struct {
	Process Process
	Key     string
	Target  DisplayTarget
}

func testRequest(t *testing.T, c *net.UnixConn) displayRequest {
	t.Helper()
	var n uint32
	if binary.Read(c, binary.BigEndian, &n) != nil || n == 0 || n > displayLimit {
		t.Fatal("invalid length")
	}
	body := make([]byte, n)
	var r displayRequest
	if _, err := io.ReadFull(c, body); err != nil || json.Unmarshal(body, &r) != nil {
		t.Fatal("invalid request")
	}
	return r
}

func testHandshake(t *testing.T, c *net.UnixConn) displayRequest {
	t.Helper()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	hello := testRequest(t, c)
	if hello.Protocol != 1 || hello.Nonce != "" || !displayproto.ValidID(hello.ClientNonce) {
		t.Fatal("bad hello")
	}
	hello.Nonce = DisplayID()
	if _, err := io.Copy(c, replyPacket(displayReply{hello, "Challenge", ""})); err != nil {
		t.Fatal("challenge")
	}
	if testRequest(t, c) != hello {
		t.Fatal("binding lost")
	}
	return hello
}

func testAnswer(t *testing.T, hello displayRequest, holder DisplayTarget) displayReply {
	t.Helper()
	response := displayReply{hello, "Active", ""}
	switch {
	case hello.DisplayTarget != holder:
		response.State, response.Error = "Rejected", "stale_session"
	case hello.Command == "Revoke" || hello.Command == "Detach":
		response.State = "Closed"
	case hello.Command != "Activate" && hello.Command != "Status":
		t.Fatal("unexpected command")
	}
	return response
}

func testExchange(t *testing.T, c *net.UnixConn, h testHolder) bool {
	defer c.Close()
	response := testAnswer(t, testHandshake(t, c), h.Target)
	if _, err := io.Copy(c, replyPacket(response)); err != nil {
		t.Fatal("response")
	}
	return response.State == "Closed"
}

// Test helpers are separate instances of the signed test executable. Each
// reads just its working directory's instance 0. No pins go in arguments.
func TestDisplayProcess(t *testing.T) {
	role := os.Getenv("MODAVD_DISPLAY_TEST_ROLE")
	if role == "" {
		return
	}
	var h testHolder
	if role == "controller" {
		b, err := os.ReadFile(".mas_0.window")
		if err != nil || json.Unmarshal(b, &h) != nil {
			t.Fatal("journal")
		}
		d := Display{pin: testCodePin(t)}
		if state, err := d.Call(t.Context(), h.Process, h.Key, h.Target, DisplayID(), "Activate", nil); err != nil || state != "Active" {
			t.Fatal("activate")
		}
		return
	}
	if role != "holder" {
		t.Fatal("role")
	}
	l, key, _ := testDisplayEndpoint(t)
	p, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("holder")
	}
	h = testHolder{p, key, DisplayTarget{DisplayID(), DisplayID(), "74caa9ef-62bc-4405-b278-38fa9f92c4d6"}}
	b, _ := json.Marshal(h)
	if os.WriteFile(".mas_0.window", b, 0600) != nil || json.NewEncoder(os.Stdout).Encode(h) != nil {
		t.Fatal("register")
	}
	for {
		l.SetDeadline(time.Now().Add(12 * time.Second))
		c, err := l.AcceptUnix()
		if err != nil {
			t.Fatal("no controller")
		}
		if testExchange(t, c, h) {
			return
		}
	}
}

func testProgram(t *testing.T, dir, role string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("executable")
	}
	cmd := exec.Command(exe, "-test.run=^TestDisplayProcess$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "MODAVD_DISPLAY_TEST_ROLE="+role)
	return cmd
}

func startTestDisplay(t *testing.T, name string) (testHolder, *exec.Cmd) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name, "avd")
	if os.MkdirAll(dir, 0700) != nil {
		t.Fatal("test root")
	}
	cmd := testProgram(t, dir, "holder")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		t.Fatal("launch")
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	})
	var h testHolder
	if json.NewDecoder(out).Decode(&h) != nil || h.Process.PID != uint32(cmd.Process.Pid) {
		t.Fatal("start holder")
	}
	if testProgram(t, dir, "controller").Run() != nil || !h.Process.Alive() {
		t.Fatal("did not survive controller exit")
	}
	return h, cmd
}

func TestW4W5IndependentControllersAndRoots(t *testing.T) {
	a, first := startTestDisplay(t, "根 A")
	b, second := startTestDisplay(t, "根 B")
	if a.Process.PID == b.Process.PID || a.Key == b.Key || a.Target.Session == b.Target.Session {
		t.Fatal("shared identity")
	}
	d := Display{pin: testCodePin(t)}
	call := func(h testHolder, target DisplayTarget, op string) (string, error) {
		return d.Call(t.Context(), h.Process, h.Key, target, DisplayID(), op, nil)
	}
	if _, err := call(b, a.Target, "Revoke"); err != ErrStaleSession {
		t.Fatal("wrong target")
	}
	if state, err := call(a, a.Target, "Detach"); err != nil || state != "Closed" || first.Wait() != nil {
		t.Fatal("detach")
	}
	if state, err := call(b, b.Target, "Status"); err != nil || state != "Active" {
		t.Fatal("other root disturbed")
	}
	if state, err := call(b, b.Target, "Revoke"); err != nil || state != "Closed" || second.Wait() != nil {
		t.Fatal("revoke")
	}
}

func TestW4OfferOneReadOnlyRight(t *testing.T) {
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
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal("pair")
	}
	f := os.NewFile(uintptr(pair[0]), "read")
	defer f.Close()
	defer unix.Close(pair[1])
	if unix.Shutdown(pair[0], unix.SHUT_WR) != nil {
		t.Fatal("read-only")
	}
	value := []byte("synthetic")
	offer := &DisplayOffer{QEMU: Process{PID: 3, Created: 1}, Heartbeat: f, Credential: func() (int, []byte, error) { return 65535, value, nil }}
	r := displayRequest{Protocol: 1, Command: "Attach"}
	if sendOffer(c, r, offer, func() bool { return true }) != nil || !offer.Sent || !bytes.Equal(value, make([]byte, len(value))) {
		t.Fatal("credential lifetime")
	}
	offer.Credential = func() (int, []byte, error) {
		t.Fatal("read credential twice")
		return 0, nil, ErrDisplayControl
	}
	if sendOffer(c, r, offer, func() bool { return true }) != ErrDisplayControl {
		t.Fatal("repeated offer")
	}
	dst, oob := make([]byte, 1024), make([]byte, unix.CmsgSpace(8))
	peer.SetReadDeadline(time.Now().Add(time.Second))
	n, m, flags, _, err := peer.ReadMsgUnix(dst, oob)
	if err != nil || n < 5 || int(binary.BigEndian.Uint32(dst)) != n-4 || flags&unix.MSG_CTRUNC != 0 {
		t.Fatal("packet")
	}
	headers, err := unix.ParseSocketControlMessage(oob[:m])
	if err != nil || len(headers) != 1 {
		t.Fatal("control messages")
	}
	rights, err := unix.ParseUnixRights(&headers[0])
	if err != nil || len(rights) != 1 {
		t.Fatal("fd count")
	}
	defer unix.Close(rights[0])
	f.Close()
	if unix.SetsockoptInt(rights[0], unix.SOL_SOCKET, unix.SO_NOSIGPIPE, 1) != nil {
		t.Fatal("socket")
	}
	if _, err := unix.Write(rights[0], []byte("x")); err != unix.EPIPE {
		t.Fatal("write access")
	}
	if _, err := unix.Write(pair[1], []byte("x")); err != nil {
		t.Fatal("source closed")
	}
	if n, err := unix.Read(rights[0], dst); err != nil || n != 1 || dst[0] != 'x' {
		t.Fatal("lost handoff")
	}
}

type ReplayFault int

const (
	NormalReply ReplayFault = iota
	LostReply
	OtherSessionReply
)

// ReplayPeer runs the real client against a signed Unix socket peer. The
// peer owns its grant and reads the actual command after the challenge.
type ReplayPeer func(sent DisplayTarget, command string, fault ReplayFault) (string, error)

func NewReplayPeer(t *testing.T, active DisplayTarget, request string) ReplayPeer {
	t.Helper()
	listener, key, _ := testDisplayEndpoint(t)
	self, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("process identity unavailable")
	}
	d := Display{pin: testCodePin(t)}
	return func(sent DisplayTarget, command string, fault ReplayFault) (string, error) {
		t.Helper()
		var state string
		var callErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			state, callErr = d.Call(t.Context(), self, key, sent, request, command, nil)
		}()
		listener.SetDeadline(time.Now().Add(4 * time.Second))
		c, err := listener.AcceptUnix()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		r := testHandshake(t, c)
		if r.DisplayTarget != sent || r.Request != request || r.Command != command {
			t.Fatal("unexpected control request on wire")
		}
		if fault == OtherSessionReply {
			// A success from the current holder is not an acknowledgement
			// of the old request. Leave the nonce and request ID intact.
			r.DisplayTarget = active
		}
		packet := replyPacket(testAnswer(t, r, active))
		if fault == LostReply {
			// Send only the length, then close before the reply body.
			if _, err := io.CopyN(c, packet, 4); err != nil {
				t.Fatal(err)
			}
		} else if _, err := io.Copy(c, packet); err != nil {
			t.Fatal(err)
		}
		c.Close()
		<-done
		return state, callErr
	}
}
