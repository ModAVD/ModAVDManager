//go:build windows

package win

import (
	"encoding/binary"
	"testing"
)

func TestUnityLoopbackListenerRows(t *testing.T) {
	const port = 27100
	const pid = uint32(42)
	v4 := func(ip []byte, owner uint32) []byte {
		row := make([]byte, 4+tcp4RowSize)
		binary.LittleEndian.PutUint32(row, 1)
		binary.LittleEndian.PutUint32(row[4+tcp4State:], 2)
		copy(row[8:12], ip)
		binary.BigEndian.PutUint16(row[4+tcp4Port:], port)
		binary.LittleEndian.PutUint32(row[4+tcp4PID:], owner)
		return row
	}
	for _, c := range []struct {
		ip    []byte
		owner uint32
		ok    bool
	}{
		{[]byte{127, 0, 0, 1}, pid, true},
		{[]byte{0, 0, 0, 0}, pid, false},
		{[]byte{192, 168, 0, 2}, pid, false},
		{[]byte{127, 0, 0, 1}, pid + 1, false},
	} {
		ok, found := loopbackListenerRows(v4(c.ip, c.owner), tcp4RowSize, 4, 4, tcp4Port, tcp4PID, port, pid)
		if ok != c.ok || found != c.ok {
			t.Fatal(c, ok, found)
		}
	}
	buf := make([]byte, 4+tcp6RowSize)
	binary.LittleEndian.PutUint32(buf, 1)
	buf[4+15] = 1
	binary.BigEndian.PutUint16(buf[4+tcp6Port:], port)
	binary.LittleEndian.PutUint32(buf[4+tcp6PID:], pid)
	if ok, found := loopbackListenerRows(buf, tcp6RowSize, 0, 16, tcp6Port, tcp6PID, port, pid); !ok || !found {
		t.Fatal(ok, found)
	}
	buf[4+15] = 0
	if ok, _ := loopbackListenerRows(buf, tcp6RowSize, 0, 16, tcp6Port, tcp6PID, port, pid); ok {
		t.Fatal("IPv6 wildcard accepted")
	}
	if ok, _ := loopbackListenerRows(buf[:10], tcp6RowSize, 0, 16, tcp6Port, tcp6PID, port, pid); ok {
		t.Fatal("truncated table accepted")
	}
}
