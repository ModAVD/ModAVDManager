package guestime

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/typing"
)

const goodOwners = "PKG 10235\n" +
	"SOCK 01 12698\n" +
	"SOCK 03 12699\n" +
	"OWNER 12698 1343 10235 10235 10235 10235 org.modavd.ime\n" +
	"OWNER 12699 1343 10235 10235 10235 10235 org.modavd.ime\n" +
	"END\n"

// The cases of the emulator window's own check (ModAVD patch 0192).
func TestCheckOwners(t *testing.T) {
	const owner = "OWNER 12699 1343 10235 10235 10235 10235 org.modavd.ime\n"
	for name, tc := range map[string]struct {
		out string
		ok  bool
	}{
		"the IME":            {goodOwners, true},
		"with CR LF":         {strings.ReplaceAll(goodOwners, "\n", "\r\n"), true},
		"another user":       {strings.ReplaceAll(goodOwners, "10235 10235 10235 10235", "110235 110235 110235 110235"), true},
		"another app":        {strings.ReplaceAll(goodOwners, "10235 10235 10235 10235 org.modavd.ime", "10299 10299 10299 10299 com.evil.ime"), false},
		"its name, not UID":  {strings.ReplaceAll(goodOwners, "10235 10235 10235 10235", "10299 10299 10299 10299"), false},
		"its UID, not name":  {strings.ReplaceAll(goodOwners, "org.modavd.ime", "org.modavd.other"), false},
		"UIDs differ":        {strings.ReplaceAll(goodOwners, "10235 10235 10235 10235", "10235 0 10235 10235"), false},
		"shell":              {strings.ReplaceAll(goodOwners, "10235 10235 10235 10235 org.modavd.ime", "2000 2000 2000 2000 sh"), false},
		"took it over later": {strings.Replace(goodOwners, owner, "OWNER 12699 4040 10299 10299 10299 10299 com.evil.ime\n", 1), false},
		"one without owner":  {strings.Replace(goodOwners, owner, "", 1), false},
		"not connected":      {strings.Replace(goodOwners, "SOCK 03", "SOCK 01", 1), false},
		"unknown socket":     {strings.Replace(goodOwners, owner, owner+strings.Replace(owner, "12699", "7", 1), 1), false},
		"not installed":      {strings.Replace(goodOwners, "PKG 10235\n", "", 1), false},
		"two UIDs":           {"PKG 10236\n" + goodOwners, false},
		"system UID":         {strings.ReplaceAll(goodOwners, "10235", "1000"), false},
		"no end":             {strings.TrimSuffix(goodOwners, "END\n"), false},
		"more after the end": {goodOwners + "x\n", false},
		"no root":            {"su: not found\n", false},
		"nothing":            {"", false},
	} {
		if err := checkOwners(tc.out); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// guest is a private adb server with one instance behind it, on 127.0.0.1.
type guest struct {
	owners string
	first  string           // what the first owner check gets, when it is another
	ime    func(c net.Conn) // what the program behind the socket does

	mu       sync.Mutex
	services []string
}

func (g *guest) serve(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go g.answer(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func (g *guest) answer(c net.Conn) {
	defer c.Close()
	for n := range 2 {
		var head [4]byte
		if _, err := io.ReadFull(c, head[:]); err != nil {
			return
		}
		var size int
		fmt.Sscanf(string(head[:]), "%04x", &size)
		service := make([]byte, size)
		if _, err := io.ReadFull(c, service); err != nil {
			return
		}
		g.mu.Lock()
		g.services = append(g.services, string(service))
		g.mu.Unlock()
		if n == 1 && g.ime == nil && strings.HasPrefix(string(service), "localabstract:") {
			io.WriteString(c, "FAIL0006closed")
			return
		}
		io.WriteString(c, "OKAY")
		if n == 1 && strings.HasPrefix(string(service), "shell,v2,raw:") {
			out := func(id byte, p []byte) {
				c.Write(append(binary.LittleEndian.AppendUint32([]byte{id}, uint32(len(p))), p...))
			}
			g.mu.Lock()
			owners := g.owners
			if g.first != "" {
				owners, g.first = g.first, ""
			}
			g.mu.Unlock()
			out(1, []byte(owners))
			out(3, []byte{0})
			return
		}
	}
	g.ime(c)
}

var hello, focused, unfocused = imeFrame('V', []byte{1, 0, 0, 0}), imeFrame('F', []byte{1, 1, 0, 2, 0, 6, 0, 0, 18}), imeFrame('F', make([]byte, 9))

// imeWith greets, waits for the answer, tells the focus and hands on every frame it gets.
func imeWith(focus []byte, got chan string) func(net.Conn) {
	return func(c net.Conn) {
		c.Write(hello)
		for {
			kind, body, err := readFrame(c)
			if err != nil {
				close(got)
				return
			}
			got <- string(kind) + string(body)
			if kind == 'V' {
				c.Write(focus)
			}
		}
	}
}

func all(got chan string) string {
	out := ""
	for s := range got {
		out += "|" + s
	}
	return out
}

const typed = "你好，世界 😀"

func text(s string) []typing.Op { return []typing.Op{{Text: s}} }

// commit is a Session for one text.
func commit(ctx context.Context, port int, s string) error {
	c, err := Open(ctx, port, "emulator-21030")
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Send(ctx, text(s))
}

func TestSession(t *testing.T) {
	got := make(chan string, 20)
	g := &guest{owners: goodOwners, ime: imeWith(append(focused, imeFrame('R', make([]byte, 16))...), got)}
	ctx, cancel := context.WithCancel(t.Context())
	s, err := Open(ctx, g.serve(t), "emulator-21030")
	if err != nil {
		t.Fatal(err)
	}
	cancel() // the request that opened it is over
	for _, ops := range [][]typing.Op{text(typed), {{Key: "backspace", Times: 2}, {Text: "a"}, {Key: "enter"}}, {{Back: 3}, {Text: "b"}}} {
		if err := s.Send(t.Context(), ops); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Send(t.Context(), []typing.Op{{Text: "secret"}, {Key: "power"}}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("a key that is not allowed: %v", err)
	}
	began := time.Now()
	s.Close()
	if d := time.Since(began); d < imeSettle/2 {
		t.Errorf("it hung up after %v, before the IME could take the text", d)
	}
	if s.Alive() {
		t.Error("alive after Close")
	}
	del, enter := "|K\x43\x00\x00\x00\x00\x00\x00\x00\x02", "|K\x42\x00\x00\x00\x00\x00\x00\x00\x02"
	if s := all(got); s != "|V\x01\x00\x00\x00|C"+typed+del+del+"|Ca"+enter+"|D\x03\x00\x00\x00\x00\x00\x00\x00|Cb" {
		t.Fatalf("%q", s)
	}
	if len(g.services) != 4 || g.services[0] != "host:transport:emulator-21030" || g.services[1] != "localabstract:modavd_ime" {
		t.Fatalf("one connection, checked once: %q", g.services)
	}
}

// Text behind a key waits until the cursor has moved and come to rest, or for keyWait when nothing is reported.
func TestSessionTextAfterKeys(t *testing.T) {
	for name, reports := range map[string]bool{"reported": true, "silent": false} {
		t.Run(name, func(t *testing.T) {
			at := make(chan time.Time, 4) // when the key, the last report and the text were there
			g := &guest{owners: goodOwners, ime: func(c net.Conn) {
				c.Write(hello)
				readFrame(c)
				c.Write(focused)
				readFrame(c)
				at <- time.Now()
				for range 3 {
					if reports {
						time.Sleep(keyQuiet / 3)
						c.Write(imeFrame('R', make([]byte, 16)))
					}
				}
				at <- time.Now()
				readFrame(c)
				at <- time.Now()
				io.Copy(io.Discard, c)
			}}
			s, err := Open(t.Context(), g.serve(t), "emulator-21030")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Send(t.Context(), []typing.Op{{Key: "left"}}); err != nil {
				t.Fatal(err)
			}
			if err := s.Send(t.Context(), text("a")); err != nil {
				t.Fatal(err)
			}
			key, last, got := <-at, <-at, <-at
			if reports && (got.Sub(last) < keyQuiet/2 || got.Sub(key) >= keyWait) || !reports && got.Sub(key) < keyWait*9/10 {
				t.Errorf("text %v after the key, %v after the last report", got.Sub(key), got.Sub(last))
			}
			s.Close()
		})
	}
}

// The focus is followed: without a field nothing is sent, and one that is tapped just before the first letter counts.
func TestSessionFocus(t *testing.T) {
	got, turn := make(chan string, 20), make(chan []byte)
	g := &guest{owners: goodOwners, ime: func(c net.Conn) {
		go func() {
			for f := range turn {
				c.Write(f)
			}
		}()
		imeWith(unfocused, got)(c)
	}}
	defer close(turn)
	s, err := Open(t.Context(), g.serve(t), "emulator-21030")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(t.Context(), text("lost")); !errors.Is(err, ErrNoField) {
		t.Fatalf("%v", err)
	}
	go func() {
		time.Sleep(focusWait / 4)
		turn <- focused
	}()
	if err := s.Send(t.Context(), text("kept")); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s := all(got); s != "|V\x01\x00\x00\x00|Ckept" {
		t.Fatalf("%q", s)
	}
}

// The IME hangs up between two texts: the second one is known not to have been sent.
func TestSessionClosed(t *testing.T) {
	g := &guest{owners: goodOwners, ime: func(c net.Conn) {
		c.Write(hello)
		readFrame(c)
		c.Write(focused)
		readFrame(c)
	}}
	s, err := Open(t.Context(), g.serve(t), "emulator-21030")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Send(t.Context(), text("a")); err != nil {
		t.Fatal(err)
	}
	<-s.done
	if err := s.Send(t.Context(), text("b")); !errors.Is(err, ErrClosed) {
		t.Fatalf("%v", err)
	}
}

func TestOpenRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		owners string
		focus  []byte
		want   error  // nil: any
		sent   string // all that the other end may have got
	}{
		"no field":    {goodOwners, unfocused, ErrNoField, "|V\x01\x00\x00\x00"},
		"another app": {strings.ReplaceAll(goodOwners, "org.modavd.ime", "com.evil.ime"), focused, nil, ""},
		"no root":     {"su: not found\n", focused, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := make(chan string, 10)
			g := &guest{owners: tc.owners, ime: imeWith(tc.focus, got)}
			err := commit(t.Context(), g.serve(t), typed)
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("%v", err)
			}
			if strings.Contains(err.Error(), typed) {
				t.Fatalf("the text is in the error: %v", err)
			}
			if s := all(got); s != tc.sent {
				t.Fatalf("sent %q", s)
			}
		})
	}
	for name, tc := range map[string]struct {
		ime  func(net.Conn)
		want error
	}{
		"the window has it": {func(net.Conn) {}, ErrInUse},
		"nobody listens":    {nil, nil},
		"not a greeting":    {func(c net.Conn) { c.Write(focused); io.Copy(io.Discard, c) }, nil},
		"a bad length":      {func(c net.Conn) { c.Write([]byte{0, 0, 0, 255}); io.Copy(io.Discard, c) }, nil},
	} {
		g := &guest{owners: goodOwners, ime: tc.ime}
		if err := commit(t.Context(), g.serve(t), typed); err == nil || tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Open(t.Context(), 5037, "emulator-21030"); err == nil {
		t.Error("the default adb server was asked")
	}
}

// A connection of an automation tool that ended while the sockets were listed has no owner. The next look is clean.
func TestOpenLooksTwice(t *testing.T) {
	got := make(chan string, 10)
	g := &guest{owners: goodOwners, first: strings.Replace(goodOwners, "END\n", "SOCK 03 12700\nEND\n", 1), ime: imeWith(focused, got)}
	if err := commit(t.Context(), g.serve(t), typed); err != nil {
		t.Fatal(err)
	}
	if s := all(got); !strings.Contains(s, typed) {
		t.Fatalf("sent %q", s)
	}
}

func TestOpenGivesUp(t *testing.T) {
	g := &guest{owners: goodOwners, ime: func(c net.Conn) { io.Copy(io.Discard, c) }}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := commit(ctx, g.serve(t), typed); err == nil || time.Since(began) > 3*time.Second {
		t.Fatalf("%v after %v", err, time.Since(began))
	}
}
