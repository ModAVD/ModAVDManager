package disk

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestCompactChecksSharedStateBeforeRewrite(t *testing.T) {
	in := &avd.Instance{Index: 2, Dir: t.TempDir()}
	spec := engine.Spec{DataDisk: []string{UserdataBacking, UserdataOverlay}}
	pending := errors.New("unfinished swap")
	s := &Service{Root: &root.Root{Dir: in.Dir}}
	s.SharedBacking = func(path string) (string, error) {
		if path != filepath.Join(in.Dir, UserdataOverlay) {
			t.Fatalf("checked wrong layer: %s", path)
		}
		return "", pending
	}
	if _, err := s.rewriteDataDisk(t.Context(), in, spec, nil, 0, false, nil); !errors.Is(err, pending) {
		t.Fatalf("compact with pending swap: %v", err)
	}
	s.SharedBacking = func(string) (string, error) { return "shared", nil }
	if _, err := s.rewriteDataDisk(t.Context(), in, spec, nil, 0, false, nil); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("compact with a shared layer: %v", err)
	}
}

func TestCompactKeepsDisputedCopy(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "userdata.cmp")
	if err := os.WriteFile(tmp, []byte("verified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp+".keep", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := (&Service{}).clearStrayCompactTmp(tmp); errs.CodeOf(err) != errs.Busy {
		t.Errorf("wanted manual recovery, got %v", err)
	}
	if data, err := os.ReadFile(tmp); err != nil || string(data) != "verified" {
		t.Fatalf("copy after cleanup = %q, %v", data, err)
	}
}

func TestCompactRecoveryRecord(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("compact uses Windows write-through replacement")
	}
	tmp := filepath.Join(t.TempDir(), "userdata.cmp")
	err := preserveCompactCopy(tmp, errs.New(errs.Busy, "disk changed"))
	if data, readErr := os.ReadFile(tmp + ".keep"); readErr != nil || string(data) != CompactImageChanged {
		t.Fatalf("recovery record = %q, %v (advice %q)", data, readErr, errs.As(err).Advice)
	}
}

func TestCompactRecoveryRecordFailure(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "missing", "userdata.cmp")
	err := preserveCompactCopy(tmp, errs.New(errs.Busy, "disk changed"))
	if !strings.Contains(errs.As(err).Advice, "请勿开机") {
		t.Fatalf("missing backup warning: %s", errs.As(err).Advice)
	}
}

func TestParseDiscardMaxBytes(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want int64
		ok   bool
	}{
		{"typical", "2147483136\n", 2147483136, true},
		{"zero means no discard", "0\n", 0, true},
		{"padded", "  65536  ", 65536, true},
		{"empty", "", 0, false},
		{"cat error", "cat: /sys/...: No such file or directory", 0, false},
	}
	for _, c := range cases {
		got, ok := ParseDiscardMaxBytes(c.out)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%s: ParseDiscardMaxBytes(%q) = (%d, %v), want (%d, %v)",
				c.name, c.out, got, ok, c.want, c.ok)
		}
	}
}

func TestParseQcow2Header(t *testing.T) {
	hdr := func(magic uint32, bits uint32, size uint64) []byte {
		b := make([]byte, 72)
		binary.BigEndian.PutUint32(b[0:], magic)
		binary.BigEndian.PutUint32(b[4:], 3)
		binary.BigEndian.PutUint32(b[20:], bits)
		binary.BigEndian.PutUint64(b[24:], size)
		return b
	}
	got, err := ParseQcow2Header(hdr(0x514649fb, 16, 8<<30))
	if err != nil || got.VirtualSize != 8<<30 || got.ClusterSize != 65536 {
		t.Errorf("good header = %+v, %v", got, err)
	}
	for name, b := range map[string][]byte{
		"short":       make([]byte, 31),
		"not qcow2":   hdr(0x12345678, 16, 8<<30),
		"bits tiny":   hdr(0x514649fb, 3, 8<<30),
		"bits huge":   hdr(0x514649fb, 40, 8<<30),
		"absurd size": hdr(0x514649fb, 16, 1<<63),
	} {
		if _, err := ParseQcow2Header(b); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseQemuImgCheck(t *testing.T) {
	clean := `{
    "image-end-offset": 2136866816,
    "total-clusters": 131072,
    "check-errors": 0,
    "allocated-clusters": 32586,
    "filename": "C:\\avd\\x.avd\\userdata-qemu.img.qcow2",
    "format": "qcow2",
    "fragmented-clusters": 6736
}
`
	c, err := ParseQemuImgCheck([]byte(clean))
	if err != nil || *c.AllocatedClusters != 32586 || *c.ImageEndOffset != 2136866816 || c.CheckErrors != 0 {
		t.Errorf("clean = %+v, %v", c, err)
	}
	c, err = ParseQemuImgCheck([]byte("qemu-img: warning: x\n{\"check-errors\": 2, \"corruptions\": 2, \"allocated-clusters\": 5}"))
	if err != nil || *c.AllocatedClusters != 5 || c.CheckErrors != 2 || c.Corruptions != 2 || c.ImageEndOffset != nil {
		t.Errorf("corrupt = %+v, %v", c, err)
	}
	c, err = ParseQemuImgCheck([]byte(`{"check-errors": 0, "total-clusters": 131072}`))
	if err != nil || c.AllocatedClusters == nil || *c.AllocatedClusters != 0 {
		t.Errorf("no clusters = %+v, %v", c, err)
	}
	for name, in := range map[string]string{
		"empty":     "",
		"no json":   "qemu-img: Could not open",
		"truncated": `{"allocated-clusters": `,
		"negative":  `{"allocated-clusters": -1}`,
	} {
		if _, err := ParseQemuImgCheck([]byte(in)); err == nil {
			t.Errorf("%s: no error", name)
		} else if errs.CodeOf(err) != errs.Internal || errs.OutputOf(err) == "" || strings.Contains(err.Error(), "qemu-img") || strings.Contains(err.Error(), "allocated-clusters") {
			t.Errorf("%s: %v, output %q", name, err, errs.OutputOf(err))
		} else if name == "no json" && !strings.Contains(errs.OutputOf(err), in) {
			t.Errorf("%s: missing diagnostic %q", name, in)
		}
	}
}

func TestReclaimable(t *testing.T) {
	for _, c := range []struct{ onDisk, alloc, want int64 }{
		{10, 4, 6}, {4, 4, 0}, {3, 4, 0}, {0, 0, 0},
	} {
		if got := Reclaimable(c.onDisk, c.alloc); got != c.want {
			t.Errorf("Reclaimable(%d, %d) = %d, want %d", c.onDisk, c.alloc, got, c.want)
		}
	}
}
