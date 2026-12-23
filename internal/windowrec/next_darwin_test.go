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
		rec := Record{Protocol: 1, Engine: "next", PID: uint32(len(roots) + 10), Created: 42,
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
