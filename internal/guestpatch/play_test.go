package guestpatch

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

// Make small, redistributable test data from the edited spans only. Give it
// its own pins so mismatches below exercise more than the outer hash check.
func playFixture(t *testing.T, p PlayLibrary) (PlayLibrary, []byte, []byte) {
	t.Helper()
	in := make([]byte, p.Source.Size)
	want := make([]byte, p.Source.Size)
	for _, e := range p.edits {
		old, err1 := hex.DecodeString(e.before)
		newBytes, err2 := hex.DecodeString(e.after)
		if err1 != nil || err2 != nil || len(old) != len(newBytes) || bytes.Equal(old, newBytes) {
			t.Fatalf("bad edit at %#x", e.offset)
		}
		copy(in[e.offset:], old)
		copy(want[e.offset:], newBytes)
	}
	p.Source.SHA256 = SHA256Hex(in)
	p.FixSHA256 = SHA256Hex(want)
	return p, in, want
}

func TestPlayLibraryContract(t *testing.T) {
	for _, original := range PlayLibraries(Options{NDKTable: true}) {
		t.Run(original.Source.Name, func(t *testing.T) {
			p, in, want := playFixture(t, original)
			refuse := func(p PlayLibrary, data []byte) {
				t.Helper()
				if out, err := p.Patch(data); err == nil || out != nil {
					t.Fatal("returned an unverified copy")
				}
			}
			refuse(original, in) // right spans, wrong build
			refuse(p, in[:len(in)-1])
			refuse(p, want)
			got, err := p.Patch(in)
			if err != nil || !bytes.Equal(got, want) || SHA256Hex(in) != p.Source.SHA256 {
				t.Fatalf("copy or input changed unexpectedly: %v", err)
			}
			for _, e := range p.edits {
				in[e.offset] ^= 1
				bad := p
				bad.Source.SHA256 = SHA256Hex(in)
				refuse(bad, in)
				if SHA256Hex(in) != bad.Source.SHA256 {
					t.Fatalf("partial edit at %#x", e.offset)
				}
				in[e.offset] ^= 1
			}
			p.FixSHA256 = original.FixSHA256
			refuse(p, in)
		})
	}
}

func TestPlayNDKTableLayout(t *testing.T) {
	p, in, _ := playFixture(t, playNDKTable())
	out, err := p.Patch(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.edits) != 17 {
		t.Fatal("expected 17 second-level sites")
	}
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(out[at:]) }
	for _, at := range []int{0x3a7a54, 0x7b057b, 0x7b05d1} {
		if u32(at+1) != 16<<20 {
			t.Fatalf("bad map size at %#x", at)
		}
	}
	for _, site := range []struct{ mask, sib int }{
		{0x3a7922 + 3, 0x3a7946 + 3}, {0x3a8f9b + 3, 0x3a8fba + 3},
		{0x7a4c61 + 3, 0x7a4c68 + 3}, {0x7b06f4 + 2, 0x7b06fa + 3},
		{0x7b0eea + 2, 0x7b0ef0 + 3}, {0x7b19f3 + 3, 0x7b1a1e + 5},
	} {
		if u32(site.mask) != 0xfffffc || out[site.sib]>>6 != 0 || out[site.sib]^in[site.sib] != 0x80 {
			t.Fatalf("wrong mask/scale or changed register at %#x", site.sib)
		}
	}
	mask, scale := u32(0x7a48c4+1), u32(0x7a48d2+3)
	if mask != 0xfffffc || scale != 0 {
		t.Fatal("indirect dispatch differs from the static consumers")
	}
	for _, pc := range []uint32{0, 4, 0xffc, 0x1000, 0xfffffc, 0x1000000, 0xfffffffc} {
		if off := (pc & mask) << (scale >> 16); off != ((pc>>2)&0x3fffff)*4 || off+4 > 16<<20 {
			t.Fatalf("bad slot %#x for %#x", off, pc)
		}
	}
}

func TestPlayVulkanLockScope(t *testing.T) {
	p, in, _ := playFixture(t, playVulkan())
	out, err := p.Patch(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.edits) != 15 || binary.LittleEndian.Uint64(out[0x2ab738:]) != 0x1cf260 {
		t.Fatal("KHR2 must use the core entry before its old wrapper can be reused")
	}
	call := func(at, target int) {
		t.Helper()
		if out[at] != 0xe8 || at+5+int(int32(binary.LittleEndian.Uint32(out[at+1:]))) != target {
			t.Fatalf("bad call at %#x", at)
		}
	}
	for _, f := range []struct {
		sub, lock, fail, addFail, success, addSuccess int
		frame                                         byte
	}{
		{0x178b1d, 0x178b2d, 0x178d36, 0x178d4a, 0x178d59, 0x178d7f, 0x38},
		{0x178dad, 0x178db1, 0x1790ac, 0x1790c0, 0x1790cf, 0x1790f0, 0x78},
	} {
		for _, at := range []int{f.sub, f.addFail, f.addSuccess} {
			if out[at+3] != f.frame {
				t.Fatalf("unbalanced frame at %#x", at)
			}
		}
		if out[f.lock] != 0xf8 || out[f.fail] != 0xf9 || out[f.success] != 0xf9 {
			t.Fatal("expected clc on entry, stc on both exits")
		}
		for _, at := range []int{f.lock, f.fail, f.success} {
			call(at+1, 0x1d3b30)
		}
	}
	call(0x1d3b4d, 0x2a5350)
	call(0x1d3b5c, 0x2a5360)
	if out[0x1d3b43] != 0x72 || 0x1d3b45+int(out[0x1d3b44]) != 0x1d3b54 ||
		out[0x1d3b52] != 0xeb || 0x1d3b54+int(out[0x1d3b53]) != 0x1d3b61 ||
		!bytes.Equal(out[0x1d3b69:0x1d3b72], in[0x178b2d:0x178b36]) || out[0x1d3b83] != 0xc3 {
		t.Fatal("bad lock/unlock split, canary load or return")
	}
}
