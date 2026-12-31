//go:build darwin && cgo

package macos

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/displayproto"
)

const displayLimit = 64 << 10

var (
	ErrDisplayControl = errors.New("window_control_failed")
	ErrStaleSession   = errors.New("stale_session")
)

type DisplayTarget struct {
	Session string `json:"window_session_id"`
	Launch  string `json:"launch_id"`
	Boot    string `json:"boot_id"`
}

type displayRequest struct {
	DisplayTarget
	Protocol    int    `json:"window_protocol"`
	Command     string `json:"command"`
	Request     string `json:"request_id"`
	ClientNonce string `json:"client_nonce"`
	Nonce       string `json:"nonce,omitempty"`
}

type displayReply struct {
	displayRequest
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// The caller owns Heartbeat through Active. Read the secret only after
// authenticating this connection, then erase both copies before waiting.
type DisplayOffer struct {
	QEMU       Process
	Heartbeat  *os.File
	IME        *os.File
	Credential func() (int, []byte, error)
	Sent       bool // true once the complete offer was sent, even when the reply was lost
}

func (o *DisplayOffer) CloseStreams() {
	o.Heartbeat.Close()
	if o.IME != nil {
		o.IME.Close()
	}
}

func DisplayID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func checkNode(dir int, name string, expected *unix.Stat_t) bool {
	var st unix.Stat_t
	return unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		st.Dev == expected.Dev && st.Ino == expected.Ino && st.Uid == expected.Uid && st.Mode == expected.Mode && st.Nlink == expected.Nlink
}

func dialDisplay(ctx context.Context, root, key string) (*net.UnixConn, error) {
	path, err := displayAddress(root, key)
	if err != nil {
		return nil, err
	}
	parent, _, err := openDir(unix.AT_FDCWD, root)
	if err != nil {
		return nil, ErrDisplayPath
	}
	defer unix.Close(parent)
	name := "mv." + key
	dir, d, err := openDir(parent, name)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	// Socket nodes cannot be opened as files. Pin the open directory and
	// check the socket inode relative to it on both sides of connect.
	var s unix.Stat_t
	err = unix.Fstatat(dir, "w", &s, unix.AT_SYMLINK_NOFOLLOW)
	if err == unix.ENOENT {
		return nil, errDisplayPending
	}
	if err != nil || s.Mode != unix.S_IFSOCK|0600 || s.Uid != d.Uid || s.Nlink != 1 || !checkNode(parent, name, &d) {
		return nil, ErrDisplayPath
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, errDisplayPending
	}
	c := conn.(*net.UnixConn)
	if !checkNode(parent, name, &d) || !checkNode(dir, "w", &s) {
		c.Close()
		return nil, ErrDisplayPath
	}
	return c, nil
}

func connectDisplay(ctx context.Context, p Process, key string, wait bool) (*net.UnixConn, error) {
	root, err := userTemp()
	if err != nil {
		return nil, err
	}
	for {
		if !p.Alive() {
			return nil, ErrDisplayPeer
		}
		c, err := dialDisplay(ctx, root, key)
		if !wait || err != errDisplayPending {
			return c, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}
}

func displayPacket(r displayRequest) []byte {
	body, err := json.Marshal(r)
	if err != nil || len(body) > displayLimit {
		return nil
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)
}

// A socket deadline may fire just before the context timer. Preserve
// the timeout without exposing an address or other transport details.
func displayIOError(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return ErrDisplayControl
}

func sendOffer(c *net.UnixConn, r displayRequest, offer *DisplayOffer, verify func() bool) error {
	if offer == nil || offer.Sent || offer.Heartbeat == nil || offer.Credential == nil || offer.QEMU.PID == 0 || offer.QEMU.Created == 0 {
		return ErrDisplayControl
	}
	port, secret, err := offer.Credential()
	defer clear(secret)
	if err != nil || port < 1024 || port > 65535 || !displayproto.ValidCredential(secret) {
		return ErrDisplayControl
	}
	base := displayPacket(r)
	if len(base) < 5 {
		return ErrDisplayControl
	}
	// Build exactly one mutable packet. Avoid marshaling the credential
	// through encoding/json's pooled buffers or converting it to a string.
	packet := make([]byte, 0, len(base)+128+len(secret))
	packet = append(packet, base[:len(base)-1]...)
	packet = append(packet, `,"qemu_pid":`...)
	packet = strconv.AppendUint(packet, uint64(offer.QEMU.PID), 10)
	packet = append(packet, `,"qemu_created":`...)
	packet = strconv.AppendUint(packet, offer.QEMU.Created, 10)
	packet = append(packet, `,"grpc_port":`...)
	packet = strconv.AppendInt(packet, int64(port), 10)
	fds := []int{int(offer.Heartbeat.Fd())}
	if offer.IME != nil {
		fds = append(fds, int(offer.IME.Fd()))
		packet = append(packet, `,"ime_stream":"commit-v1"`...)
	}
	packet = append(packet, `,"grpc_token":"`...)
	packet = append(packet, secret...)
	packet = append(packet, '"', '}')
	defer clear(packet)
	if len(packet)-4 > displayLimit || !verify() {
		return ErrDisplayPeer
	}
	binary.BigEndian.PutUint32(packet, uint32(len(packet)-4))
	rights := unix.UnixRights(fds...)
	n, oob, err := c.WriteMsgUnix(packet, rights, nil)
	if n == len(packet) && oob == len(rights) {
		offer.Sent = true
	}
	if err != nil || !offer.Sent {
		return displayIOError(err)
	}
	return nil
}

// Match each v1 field exactly once, including case. A normal decode into
// a struct accepts duplicate keys and an attacker-controlled final value.
func decodeReply(data []byte, reply *displayReply) bool {
	// The v1 peer uses a flat ASCII vocabulary without JSON escapes.
	// Rejected.error is an ASCII enum code, never a localized message.
	// DecodeFields alone normalizes escaped names and accepts null strings.
	for _, b := range data {
		if b == '\\' || b >= 0x7f {
			return false
		}
	}
	*reply = displayReply{}
	var issue json.RawMessage
	fields := map[string]any{
		"window_protocol": &reply.Protocol, "window_session_id": &reply.Session,
		"launch_id": &reply.Launch, "boot_id": &reply.Boot, "request_id": &reply.Request,
		"command": &reply.Command, "client_nonce": &reply.ClientNonce, "nonce": &reply.Nonce,
		"state": &reply.State, "error": &issue,
	}
	if !displayproto.DecodeFields(data, fields, "error") {
		return false
	}
	switch reply.State {
	case "Rejected":
		if len(issue) == 0 || json.Unmarshal(issue, &reply.Error) != nil || reply.Error == "" {
			return false
		}
		for _, c := range reply.Error {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
				return false
			}
		}
		return true
	case "Challenge", "Preparing", "Ready", "Active", "Paused", "Closing", "Closed":
		return len(issue) == 0
	}
	return false
}

func readDisplayReply(c io.Reader, r displayRequest, challenge bool) (displayReply, error) {
	var header [4]byte
	var reply displayReply
	if _, err := io.ReadFull(c, header[:]); err != nil {
		return reply, displayIOError(err)
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > displayLimit {
		return reply, ErrDisplayControl
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(c, data); err != nil {
		return reply, displayIOError(err)
	}
	if !decodeReply(data, &reply) {
		return displayReply{}, ErrDisplayControl
	}
	if challenge {
		if reply.State != "Challenge" || !displayproto.ValidID(reply.Nonce) {
			return displayReply{}, ErrDisplayPeer
		}
		r.Nonce = reply.Nonce
	} else if reply.State == "Challenge" {
		return displayReply{}, ErrDisplayControl
	}
	if reply.displayRequest != r {
		return displayReply{}, ErrStaleSession
	}
	switch reply.Error {
	case "stale_session":
		return displayReply{}, ErrStaleSession
	case "":
		return reply, nil
	default:
		return displayReply{}, ErrDisplayControl
	}
}

func (d Display) Call(ctx context.Context, p Process, key string, t DisplayTarget, request, command string, offer *DisplayOffer) (string, error) {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
	}
	c, err := connectDisplay(ctx, p, key, command == "Attach")
	if err != nil {
		return "", err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	// No reply waits for a first frame. The caller bounds the whole
	// transaction, including listener startup and any Status polling.
	deadline := time.Now().Add(3 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if c.SetDeadline(deadline) != nil {
		return "", ErrDisplayControl
	}
	var peer auditIdentity
	verify := func() bool { return ctx.Err() == nil && checkDisplayPeer(c, p, os.Geteuid(), d.pin, &peer, true) }
	if !checkDisplayPeer(c, p, os.Geteuid(), d.pin, &peer, false) {
		return "", ErrDisplayPeer
	}
	r := displayRequest{t, displayproto.Version, command, request, DisplayID(), ""}
	if _, err = c.Write(displayPacket(r)); err != nil {
		return "", displayIOError(err)
	}
	challenge, err := readDisplayReply(c, r, true)
	if err != nil {
		return "", err
	}
	r.Nonce = challenge.Nonce
	if !verify() {
		return "", ErrDisplayPeer
	}
	if command == "Attach" {
		if err = sendOffer(c, r, offer, verify); err != nil {
			return "", err
		}
	} else if _, err = c.Write(displayPacket(r)); err != nil {
		return "", displayIOError(err)
	}
	reply, err := readDisplayReply(c, r, false)
	if err != nil {
		return "", err
	}
	return reply.State, nil
}
