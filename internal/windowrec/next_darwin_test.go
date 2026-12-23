//go:build darwin && cgo

package windowrec

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/root"
)

func TestW5SeparateRootJournals(t *testing.T) {
	var roots []*root.Root
	var want []Record
	for _, letter := range []string{"a", "b"} {
		dir := filepath.Join(t.TempDir(), "窗口 "+letter)
		if os.Mkdir(dir, 0700) != nil {
			t.Fatal("mkdir")
		}
		r, err := root.New(dir)
		if err != nil || os.MkdirAll(r.AvdHome(), 0700) != nil {
			t.Fatal("test root")
		}
		rec := Record{Protocol: 1, Engine: "next", QemuPID: 101, QemuCreated: 21, PID: uint32(len(roots) + 10), Created: 42,
			WindowSessionID: strings.Repeat(letter, 32), Rendezvous: strings.Repeat(letter, 16),
			LaunchID: "test-" + letter, BootID: "abcdabcd-abcd-abcd-abcd-abcdabcdabcd", GrantRequestID: strings.Repeat(letter, 32)}
		for _, phase := range []string{"pending", "granted", "active"} {
			rec.State = phase
			if WriteNext(r, 0, rec) != nil {
				t.Fatal("write")
			}
			file := Path(r, 0)
			st, err := os.Lstat(file)
			if err != nil || st.Mode() != 0600 {
				t.Fatal("not private")
			}
			data, err := os.ReadFile(file)
			got, ok := DecodeNext(data)
			if err != nil || !ok || got != rec {
				t.Fatal("journal round trip")
			}
			if _, ok := DecodeNext(bytes.Replace(data, []byte("{"), []byte(`{"protocol":1,`), 1)); ok {
				t.Fatal("duplicate key")
			}
		}
		roots = append(roots, r)
		want = append(want, rec)
	}
	if os.Remove(Path(roots[0], 0)) != nil {
		t.Fatal("remove first")
	}
	if rec, ok := Read(roots[1], 0); !ok || rec != want[1] {
		t.Fatal("second journal changed")
	}
}

func TestLegacyWindowLayout(t *testing.T) {
	b, err := json.Marshal(Record{PID: 1, Created: 2, Engine: "next"})
	if err != nil || string(b) != `{"pid":1,"created":2,"engine":"next"}` {
		t.Fatal("legacy record changed")
	}
	if _, ok := DecodeNext(b); ok {
		t.Fatal("not a v1 session")
	}
}

func TestW3RecordOrderAndFieldSet(t *testing.T) {
	r := Record{PID: 11, Created: 22, Engine: "next", Protocol: 1, State: "active",
		QemuPID: 1, QemuCreated: 12, WindowSessionID: strings.Repeat("a", 32), GrantRequestID: strings.Repeat("b", 32),
		Rendezvous: strings.Repeat("c", 16), BootID: "abcdabcd-abcd-abcd-abcd-abcdabcdabcd", LaunchID: "test-1"}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var unordered map[string]any
	if err := json.Unmarshal(raw, &unordered); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(unordered, "", "  ")
	if err != nil || bytes.Equal(data, raw) {
		t.Fatal("missing alternative encoding")
	}
	if got, ok := DecodeNext(data); !ok || got != r {
		t.Fatal("reordered journal rejected")
	}
	for _, extra := range []string{`"protocol":1`, `"PID":11`, `"unknown":0`, `"keymap_session":"bad"`, `"p\u0069d":11`} {
		if _, ok := DecodeNext(append([]byte("{"+extra+","), data[1:]...)); ok {
			t.Fatalf("accepted %s", extra)
		}
	}
	for _, bad := range [][]byte{
		append(bytes.Clone(data), []byte("{}")...),
		bytes.Replace(data, []byte(r.Rendezvous), []byte("../replacement"), 1),
		bytes.Replace(data, []byte("active"), []byte("unknown"), 1),
		bytes.Replace(data, []byte(`"qemu_pid": 1`), []byte(`"qemu_pid": null`), 1),
	} {
		if _, ok := DecodeNext(bad); ok {
			t.Fatal("accepted malformed journal")
		}
	}
}
