package guestime

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"modavd/internal/adb"
	"modavd/internal/errs"
)

// Typing without an emulator window: the host IME listens on a socket in the new engine's guest, and a C frame is text
// it puts into the field that has the focus, in any language (ModAVDHostIME docs/protocol-v1.md). It takes one
// connection at a time. The emulator's window holds it as long as there is a window, so this is for instances without.

var (
	// ErrNoField: no text field in Android has the focus, the text would be lost.
	ErrNoField = errors.New("请先在实例中选中可以输入文字的位置")
	// ErrInUse: the IME talks to somebody else, which is the instance's window.
	ErrInUse = errors.New("实例输入法已有连接正在使用")
)

const (
	socketName = "modavd_ime"
	imeStep    = 5 * time.Second // the IME gives a handshake as long
	// imeSettle: the IME hands a frame to its main thread and drops it when the connection is gone by then, and it
	// confirms nothing. So the connection stays for a moment after the text.
	imeSettle  = 500 * time.Millisecond
	maxPayload = 1 << 16
	maxOwners  = 1 << 16 // bytes of the owner check's answer
)

// ownerCommand prints who holds the socket: the IME's UID by the package list (PKG), every socket of that name, listening
// or connected (SOCK state inode), and the processes that have them (OWNER inode pid ruid euid suid fsuid command), then
// END. It needs root, which adb has or su gives. A socket's name proves nothing: any app could have taken it first and
// would get what is typed.
//
// An app chooses the names of the files it has open, also with line breaks in them, so ls may print lines an app has made
// up. That is why every fd is listed with its own path: a line of ls belongs to the process it names, whatever comes
// before it, and an app cannot get rid of its own. A line it has added is found out by asking for that one link again.
const ownerCommand = `if [ "$(id -u)" = 0 ]; then sh -c '` + ownerScript + `'; else su 0 sh -c '` + ownerScript + `'; fi`

const ownerScript = `echo /proc/[0-9]*/fd/* | xargs ls -ld 2>/dev/null | ` +
	`awk -v pkg=org.modavd.ime -v sock=@modavd_ime "` +
	`FILENAME==\"/data/system/packages.list\" { if (\$1==pkg) print \"PKG \" \$2; next } ` +
	`FILENAME==\"/proc/net/unix\" { if (NF==8 && \$5==\"0001\" && \$8==sock) { print \"SOCK \" \$6 \" \" \$7; want[\$7]=1 } next } ` +
	`NF>=3 && \$(NF-1)==\"->\" && \$NF ~ /^socket:\\[[0-9]+\\]\$/ { ` +
	`ino=\$NF; sub(/^socket:\\[/,\"\",ino); sub(/\\]\$/,\"\",ino); n=split(\$(NF-2),p,\"/\"); ` +
	`if (ino in want && n>2 && p[n-2] ~ /^[0-9]+\$/ && p[n-1]==\"fd\" && p[n] ~ /^[0-9]+\$/) print \"FD \" ino \" \" p[n-2] \" \" p[n] }" ` +
	`/data/system/packages.list /proc/net/unix - | ` +
	`while read kind a b c; do ` +
	`if [ "$kind" = "FD" ]; then ` +
	`[ "$(readlink /proc/$b/fd/$c 2>/dev/null)" = "socket:[$a]" ] || continue; ` +
	`uid=$(awk "/^Uid:/{print \$2 \" \" \$3 \" \" \$4 \" \" \$5}" /proc/$b/status 2>/dev/null); ` +
	`cmd=$(tr "\0" "\n" < /proc/$b/cmdline 2>/dev/null | head -n 1); ` +
	`printf "OWNER %s %s %s %s\n" "$a" "$b" "$uid" "$cmd"; ` +
	`elif [ "$kind" = "PKG" ]; then printf "PKG %s\n" "$a"; ` +
	`elif [ "$kind" = "SOCK" ]; then printf "SOCK %s %s\n" "$a" "$b"; fi; ` +
	`done; echo END`

// checkOwners is nil when every socket of that name, and at least one that is connected, belongs to the host IME.
func checkOwners(out string) error {
	const minAppUID, perUser = 10000, 100000
	bad := func(format string, args ...any) error {
		return errs.New(errs.Internal, "无法确认实例输入法连接的归属，本次不发送文字").WithOutput(fmt.Sprintf("host IME socket: "+format, args...))
	}
	uid := uint64(0)
	sockets := map[uint64]bool{} // inode -> connected
	type owner struct {
		inode uint64
		uids  []uint64
		cmd   string
	}
	var owners []owner
	ended := false
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		if ended {
			return bad("text after the end")
		}
		if line == "END" {
			ended = true
			continue
		}
		kind, rest, _ := strings.Cut(line, " ")
		switch kind {
		case "PKG":
			n, err := strconv.ParseUint(rest, 10, 64)
			if err != nil || n < minAppUID || n >= perUser || uid != 0 && uid != n {
				return bad("bad package UID")
			}
			uid = n
		case "SOCK":
			state, number, _ := strings.Cut(rest, " ")
			inode, err := strconv.ParseUint(number, 10, 64)
			if err != nil || inode == 0 || len(state) != 2 {
				return bad("bad socket line")
			}
			sockets[inode] = sockets[inode] || state == "03"
		case "OWNER":
			fields := strings.SplitN(rest, " ", 7)
			if len(fields) != 7 {
				return bad("bad owner line")
			}
			var n [6]uint64
			for k := range n {
				var err error
				if n[k], err = strconv.ParseUint(fields[k], 10, 64); err != nil {
					return bad("bad owner line")
				}
			}
			owners = append(owners, owner{n[0], n[2:], fields[6]})
		default:
			return bad("unexpected output (no root?)")
		}
	}
	switch {
	case !ended:
		return bad("the check did not finish (no root?)")
	case uid == 0:
		return bad("the IME is not installed")
	}
	connected := false
	for _, c := range sockets {
		connected = connected || c
	}
	if !connected {
		return bad("no connected socket")
	}
	owned := map[uint64]bool{}
	for _, o := range owners {
		if _, ok := sockets[o.inode]; !ok {
			return bad("owner of an unknown socket")
		}
		same := !slices.ContainsFunc(o.uids, func(u uint64) bool { return u != o.uids[0] })
		if !same || o.uids[0] < minAppUID || o.uids[0]%perUser != uid || o.cmd != Package {
			return bad("held by another program (uid %d)", o.uids[0])
		}
		owned[o.inode] = true
	}
	for inode := range sockets {
		if !owned[inode] {
			return bad("a socket without a known owner")
		}
	}
	return nil
}

func imeFrame(kind byte, body []byte) []byte {
	out := binary.LittleEndian.AppendUint32(nil, uint32(1+len(body)))
	return append(append(out, kind), body...)
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.LittleEndian.Uint32(head[:])
	if n < 1 || n > maxPayload {
		return 0, nil, errs.New(errs.Internal, "实例输入法返回的数据长度无效").WithOutput(fmt.Sprintf("frame length %d", n))
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return body[0], body[1:], nil
}

// open connects to the host IME of the instance behind serial and answers its greeting and the focus it reports. The
// connection ends with ctx. Nothing is sent before the other end is known to be the host IME.
func open(ctx context.Context, port int, serial string, verify func() bool) (c net.Conn, focused bool, err error) {
	if verify != nil && (!validDigest(DarwinIMESHA256) || !verify()) {
		return nil, false, errPeer
	}
	c, err = adb.OpenLocalSocket(ctx, port, serial, socketName)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if err != nil {
			c.Close()
			c = nil
		}
	}()
	c.SetDeadline(time.Now().Add(imeStep))
	kind, body, err := readFrame(c)
	switch {
	case hungUp(err):
		return c, false, ErrInUse
	case err != nil:
		return c, false, err
	case kind != 'V' || len(body) < 4 || binary.LittleEndian.Uint32(body) == 0:
		return c, false, errors.New("实例输入法未能建立连接")
	}
	command, check := ownerCommand, checkOwners
	if verify != nil {
		command = peerCommand
		check = func(text string) error { return checkPeer(text, DarwinIMESHA256) }
	}
	owners, err := readOwners(ctx, port, serial, command)
	if err != nil {
		return c, false, err
	}
	if err := check(owners); err != nil {
		return c, false, err
	}
	c.SetDeadline(time.Now().Add(imeStep))
	if verify != nil && !verify() {
		return c, false, errPeer
	}
	if _, err := c.Write(imeFrame('V', []byte{1, 0, 0, 0})); err != nil {
		return c, false, err
	}
	for { // its first frame after the greeting is F, the focus
		if kind, body, err = readFrame(c); err != nil {
			return c, false, err
		}
		if kind == 'F' && len(body) >= 9 {
			return c, body[0] == 1, nil
		}
	}
}

// hungUp: the other end closed the connection without a word.
func hungUp(err error) bool {
	const wsaeconnreset = syscall.Errno(10054)
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, wsaeconnreset)
}

func readOwners(ctx context.Context, port int, serial, command string) (string, error) {
	shell, err := adb.OpenBinaryShell(ctx, port, serial, command)
	if err != nil {
		return "", err
	}
	defer shell.Close()
	out, err := io.ReadAll(io.LimitReader(shell, maxOwners+1))
	if err != nil {
		return "", err
	}
	if len(out) > maxOwners {
		return "", errors.New("实例输入法的连接检查结果过长，本次不发送文字")
	}
	return string(out), nil
}
