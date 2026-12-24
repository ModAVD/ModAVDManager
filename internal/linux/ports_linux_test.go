//go:build linux && amd64

package linux

import (
	"net"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestLinuxTCPTable(t *testing.T) {
	const header = "sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"
	const rows = "0: 0100007F:1389 00000000:0000 0A 0:0 0:0 0 1000 0 11\n" +
		"1: 0100007F:1389 0100007F:138A 01 0:0 0:0 0 1000 0 22\n" + // established
		"2: 00000000000000000000000001000000:138A 00000000000000000000000000000000:0000 0A 0:0 0:0 0 1000 0 33\n"
	want := []linuxListener{{5001, "socket:[11]"}, {5002, "socket:[33]"}}
	if got, err := readTCPTable(strings.NewReader(header+rows), nil); err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	if got, err := readTCPTable(strings.NewReader(header+rows), map[int]bool{5002: true}); err != nil || !slices.Equal(got, want[1:]) {
		t.Fatal(got, err)
	}
	for _, invalid := range []string{"", header + rows + "3: truncated", header + strings.Replace(rows, ":1389", ":BADPORT", 1)} {
		if _, err := readTCPTable(strings.NewReader(invalid), nil); err == nil {
			t.Fatal("accepted incomplete listener table")
		}
	}
}

func TestLinuxListenerOwnership(t *testing.T) {
	const port = 5001
	for _, tc := range []struct {
		name string
		rows []Listener
		want uint32
	}{
		{"one owner", []Listener{{port, 17}, {port, 17}}, 17},
		{"unknown", []Listener{{port, 0}}, 0},
		{"partly unknown", []Listener{{port, 17}, {port, 0}}, 0},
		{"multiple", []Listener{{port, 17}, {port, 23}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pid, up, err := uniqueListenerPID(port, tc.rows)
			if !up || pid != tc.want || (err != nil) != (tc.want == 0) {
				t.Fatal(pid, up, err)
			}
		})
	}
}

func TestLinuxListenerRejectsReusedPID(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	rows, err := linuxTCPTable(map[int]bool{port: true})
	if err != nil || len(rows) != 1 {
		t.Fatal("fixture listener missing", err)
	}
	p, ok := FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("self missing")
	}
	socket := rows[0].socket
	owners := linuxSocketOwners{socket: {}}
	stale := p
	stale.Created++
	owners.observe(stale)
	if len(owners[socket]) != 0 {
		t.Fatal("stale process claimed the listener")
	}
	owners.observe(p)
	if !owners[socket][p.PID] {
		t.Fatal("did not identify live process")
	}
}
