package contract

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"modavd/internal/errs"
)

func TestTailPreservesUTF8(t *testing.T) {
	s := "前缀" + strings.Repeat("中", 10)
	got := Tail(s, 7)
	if !utf8.ValidString(got) {
		t.Fatalf("Tail split UTF-8 rune: %q", got)
	}
	if len(got) > 7 {
		t.Fatalf("len(Tail) = %d > 7", len(got))
	}
}

func TestConsolePortOfSerialStrict(t *testing.T) {
	for _, tc := range []struct {
		in   string
		port int
		ok   bool
	}{
		{"emulator-5554", 5554, true},
		{"emulator-21060", 21060, true},
		{"emulator-", 0, false},
		{"emulator-+5554", 0, false},
		{"emulator--5554", 0, false},
		{"emulator-55a4", 0, false},
		{"127.0.0.1:5555", 0, false},
	} {
		p, ok := ConsolePortOfSerial(tc.in)
		if p != tc.port || ok != tc.ok {
			t.Errorf("ConsolePortOfSerial(%q) = (%d, %v), want (%d, %v)", tc.in, p, ok, tc.port, tc.ok)
		}
	}
}

func TestPyListEscaping(t *testing.T) {
	got := PyList([]string{"a\nb", "it's", "a'b\"c", "\x00"})
	want := `['a\nb', "it's", 'a\'b"c', '\x00']`
	if got != want {
		t.Errorf("PyList = %s, want %s", got, want)
	}
}

func TestIsSHA256Hex(t *testing.T) {
	valid := strings.Repeat("a0", 32)
	if !IsSHA256Hex(valid) {
		t.Fatalf("expected valid sha256")
	}
	if IsSHA256Hex(strings.ToUpper(valid)) {
		t.Fatalf("uppercase hex should be rejected")
	}
	if IsSHA256Hex(valid[:63]) {
		t.Fatalf("short hex should be rejected")
	}
}

func TestWriteFileReplaceAndRegularFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.json")
	if RegularFile(p) || RegularFile(dir) {
		t.Fatalf("unexpected RegularFile before write")
	}
	if err := WriteFileReplace(p, []byte("hello"), "t1"); err != nil {
		t.Fatalf("WriteFileReplace: %v", err)
	}
	if !RegularFile(p) {
		t.Fatalf("expected RegularFile after write")
	}
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "hello" {
		t.Fatalf("read = %q, %v", b, err)
	}
}

func TestCtxErr(t *testing.T) {
	if CtxErr(context.Background()) != nil {
		t.Fatalf("unexpected error for active context")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if errs.CodeOf(CtxErr(ctx)) != errs.Canceled {
		t.Fatalf("expected errs.Canceled")
	}
}
