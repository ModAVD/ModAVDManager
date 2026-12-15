package lnkfix

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	testLoadOff  = 0x1000
	testLoadSize = 0x100
)

// strtab builds a .strtab: the leading NUL and then names. add returns a name's offset.
type strtab struct{ b []byte }

func newStrtab() *strtab { return &strtab{b: []byte{0}} }

func (s *strtab) add(name string) uint32 {
	off := uint32(len(s.b))
	s.b = append(s.b, name...)
	s.b = append(s.b, 0)
	return off
}

// sym is one .symtab entry after the null one.
type sym struct {
	name uint32 // st_name
	addr uint64 // st_value
}

// elfOpts is what buildELF varies.
type elfOpts struct {
	machine  elf.Machine // EM_NONE: EM_X86_64
	strtab   []byte
	syms     []sym
	noSymtab bool
}

// built is a synthetic ELF and where its parts are, for tests that corrupt it.
type built struct {
	data    []byte
	phdr    int
	shdr    int
	symOff  int
	symSize int
	strOff  int
	strSize int
}

// load makes the one PT_LOAD cover [off, off+size) of the file.
func (b *built) load(off, size uint64) {
	binary.LittleEndian.PutUint64(b.data[b.phdr+8:], off)
	binary.LittleEndian.PutUint64(b.data[b.phdr+32:], size)
}

// buildELF writes a minimal ELF64 little-endian file: a header, one PT_LOAD at testLoadOff of testLoadSize bytes, then
// .symtab (unless noSymtab), .strtab and .shstrtab outside the loadable range, then the section headers.
func buildELF(t *testing.T, o elfOpts) *built {
	t.Helper()
	le := binary.LittleEndian
	if o.machine == elf.EM_NONE {
		o.machine = elf.EM_X86_64
	}
	var symData []byte
	if !o.noSymtab {
		symData = make([]byte, elf.Sym64Size*(1+len(o.syms)))
		for k, s := range o.syms {
			e := symData[(k+1)*elf.Sym64Size:]
			le.PutUint32(e, s.name)
			e[4] = byte(elf.STB_LOCAL)<<4 | byte(elf.STT_OBJECT)
			le.PutUint16(e[6:], 1) // st_shndx
			le.PutUint64(e[8:], s.addr)
			le.PutUint64(e[16:], 8) // st_size
		}
	}
	shstr := []byte("\x00.symtab\x00.strtab\x00.shstrtab\x00")
	symOff := 0x1100
	strOff := symOff + len(symData)
	shstrOff := strOff + len(o.strtab)
	shoff := (shstrOff + len(shstr) + 7) &^ 7
	nsec := 3 // null, .strtab, .shstrtab
	if !o.noSymtab {
		nsec = 4
	}
	data := make([]byte, shoff+nsec*64)
	for k := testLoadOff; k < testLoadOff+testLoadSize; k++ {
		data[k] = byte(k)
	}

	copy(data, []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)})
	le.PutUint16(data[16:], uint16(elf.ET_DYN))
	le.PutUint16(data[18:], uint16(o.machine))
	le.PutUint32(data[20:], 1)              // e_version
	le.PutUint64(data[32:], 64)             // e_phoff
	le.PutUint64(data[40:], uint64(shoff))  // e_shoff
	le.PutUint16(data[52:], 64)             // e_ehsize
	le.PutUint16(data[54:], 56)             // e_phentsize
	le.PutUint16(data[56:], 1)              // e_phnum
	le.PutUint16(data[58:], 64)             // e_shentsize
	le.PutUint16(data[60:], uint16(nsec))   // e_shnum
	le.PutUint16(data[62:], uint16(nsec-1)) // e_shstrndx

	ph := data[64:]
	le.PutUint32(ph[0:], uint32(elf.PT_LOAD))
	le.PutUint32(ph[4:], uint32(elf.PF_R|elf.PF_X))
	le.PutUint64(ph[8:], testLoadOff)
	le.PutUint64(ph[16:], 0x400000)
	le.PutUint64(ph[24:], 0x400000)
	le.PutUint64(ph[32:], testLoadSize)
	le.PutUint64(ph[40:], testLoadSize)
	le.PutUint64(ph[48:], 0x1000)

	copy(data[symOff:], symData)
	copy(data[strOff:], o.strtab)
	copy(data[shstrOff:], shstr)

	sec := func(k int) []byte { return data[shoff+k*64:] }
	idx, strIdx := 1, 1
	if !o.noSymtab {
		strIdx = 2
		h := sec(idx)
		le.PutUint32(h[0:], 1) // ".symtab"
		le.PutUint32(h[4:], uint32(elf.SHT_SYMTAB))
		le.PutUint64(h[24:], uint64(symOff))
		le.PutUint64(h[32:], uint64(len(symData)))
		le.PutUint32(h[40:], uint32(strIdx))
		le.PutUint32(h[44:], 1) // sh_info: first global
		le.PutUint64(h[48:], 8)
		le.PutUint64(h[56:], elf.Sym64Size)
		idx++
	}
	h := sec(idx)
	le.PutUint32(h[0:], 9) // ".strtab"
	le.PutUint32(h[4:], uint32(elf.SHT_STRTAB))
	le.PutUint64(h[24:], uint64(strOff))
	le.PutUint64(h[32:], uint64(len(o.strtab)))
	le.PutUint64(h[48:], 1)
	idx++
	h = sec(idx)
	le.PutUint32(h[0:], 17) // ".shstrtab"
	le.PutUint32(h[4:], uint32(elf.SHT_STRTAB))
	le.PutUint64(h[24:], uint64(shstrOff))
	le.PutUint64(h[32:], uint64(len(shstr)))
	le.PutUint64(h[48:], 1)

	return &built{data: data, phdr: 64, shdr: shoff, symOff: symOff, symSize: len(symData),
		strOff: strOff, strSize: len(o.strtab)}
}

// names are the .strtab offsets of the API 37 set.
type names struct {
	head, tail, somain uint32
}

// api37 is the image's set: solist_head and somain with an .llvm suffix, solist_tail without one.
func api37() (*strtab, []sym, names) {
	st := newStrtab()
	n := names{
		head:   st.add("__dl__ZL11solist_head.llvm.4854067640043477354"),
		tail:   st.add("__dl__ZL11solist_tail"),
		somain: st.add("__dl__ZL6somain.llvm.4854067640043477354"),
	}
	return st, []sym{{n.head, 0x1eb3b0}, {n.tail, 0x1eb3a8}, {n.somain, 0x1eb3b8}}, n
}

// TestPatchThree: all three names are renamed to the API 34 ones, the changes name the symbols, the input is not
// touched, and the rest of each old string is zero.
func TestPatchThree(t *testing.T) {
	st, syms, n := api37()
	e := buildELF(t, elfOpts{strtab: st.b, syms: syms})
	keep := bytes.Clone(e.data)
	out, res, err := Patch(e.data)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Changed || res.Reason != "" {
		t.Fatalf("status %s, reason %q", res.Status, res.Reason)
	}
	want := []Change{
		{"__dl__ZL11solist_head.llvm.4854067640043477354", "__dl__ZL6solist", 0x1eb3b0},
		{"__dl__ZL11solist_tail", "__dl__ZL6sonext", 0x1eb3a8},
		{"__dl__ZL6somain.llvm.4854067640043477354", "__dl__ZL6somain", 0x1eb3b8},
	}
	if !slices.Equal(res.Changes, want) {
		t.Errorf("changes %+v, want %+v", res.Changes, want)
	}
	if !bytes.Equal(e.data, keep) {
		t.Fatal("Patch modified its input")
	}
	for _, c := range []struct {
		off uint32
		old string
	}{{n.head, want[0].Old}, {n.tail, want[1].Old}, {n.somain, want[2].Old}} {
		at := e.strOff + int(c.off)
		i := slices.IndexFunc(want, func(w Change) bool { return w.Old == c.old })
		if got := stringAt(out[e.strOff:e.strOff+e.strSize], c.off); got != want[i].New {
			t.Errorf("%s -> %q, want %s", c.old, got, want[i].New)
		}
		if rest := out[at+len(want[i].New) : at+len(c.old)+1]; !bytes.Equal(rest, make([]byte, len(rest))) {
			t.Errorf("bytes after %s: %x, want zeros", want[i].New, rest)
		}
	}
}

// TestPatchDigits: the .llvm number is not parsed, so any run of digits matches, however large.
func TestPatchDigits(t *testing.T) {
	for _, suffix := range []string{".llvm.1", ".llvm.42", ".llvm.99999999999999999999999999999999999999"} {
		st := newStrtab()
		head := st.add("__dl__ZL11solist_head" + suffix)
		tail := st.add("__dl__ZL11solist_tail" + suffix)
		somain := st.add("__dl__ZL6somain" + suffix)
		e := buildELF(t, elfOpts{strtab: st.b, syms: []sym{{head, 1}, {tail, 2}, {somain, 3}}})
		_, res, err := Patch(e.data)
		if err != nil {
			t.Fatalf("%s: %v", suffix, err)
		}
		if res.Status != Changed || len(res.Changes) != 3 {
			t.Errorf("%s: status %s, %d changes, reason %q", suffix, res.Status, len(res.Changes), res.Reason)
		}
	}
	// not a number: not the name
	st := newStrtab()
	head := st.add("__dl__ZL11solist_head.llvm.x")
	e := buildELF(t, elfOpts{strtab: st.b, syms: []sym{{head, 1}}})
	_, res, err := Patch(e.data)
	if err != nil || res.Status != Unrecognized {
		t.Errorf("non-numeric suffix: status %s, %v; want unrecognized", res.Status, err)
	}
}

// TestPatchOnlySolist: solist is required; the two other names are skipped, said in the result.
func TestPatchOnlySolist(t *testing.T) {
	st := newStrtab()
	head := st.add("__dl__ZL11solist_head.llvm.7")
	e := buildELF(t, elfOpts{strtab: st.b, syms: []sym{{head, 0x100}}})
	out, res, err := Patch(e.data)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Changed || len(res.Changes) != 1 || res.Changes[0].New != "__dl__ZL6solist" {
		t.Fatalf("status %s, changes %+v", res.Status, res.Changes)
	}
	if !strings.Contains(res.Reason, "__dl__ZL11solist_tail") || !strings.Contains(res.Reason, "__dl__ZL6somain") {
		t.Errorf("reason %q does not say what was skipped", res.Reason)
	}
	if stringAt(out[e.strOff:e.strOff+e.strSize], head) != "__dl__ZL6solist" {
		t.Error("solist not renamed")
	}
}

// TestPatchAlreadyOld: the SDK's name is already there: nothing to do, the input comes back unchanged (even with a
// renamed variant beside it).
func TestPatchAlreadyOld(t *testing.T) {
	st := newStrtab()
	old := st.add("__dl__ZL6solist")
	st.add("__dl__ZL11solist_head.llvm.1")
	e := buildELF(t, elfOpts{strtab: st.b, syms: []sym{{old, 0x100}}})
	out, res, err := Patch(e.data)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Unchanged || !bytes.Equal(out, e.data) {
		t.Fatalf("status %s, reason %q; output equal %v", res.Status, res.Reason, bytes.Equal(out, e.data))
	}
}

// TestPatchNoSymtab: without .symtab (or its string table) the file is not recognized.
func TestPatchNoSymtab(t *testing.T) {
	st := newStrtab()
	st.add("__dl__ZL11solist_head")
	e := buildELF(t, elfOpts{strtab: st.b, noSymtab: true})
	if out, res, err := Patch(e.data); err != nil || out != nil || res.Status != Unrecognized {
		t.Errorf("no .symtab: %v, %s, %v; want unrecognized", out != nil, res.Status, err)
	}
	// .symtab with sh_link 0: no string table
	e = buildELF(t, elfOpts{strtab: st.b, syms: []sym{{0, 1}}})
	binary.LittleEndian.PutUint32(e.data[e.shdr+64+40:], 0)
	if out, res, err := Patch(e.data); err != nil || out != nil || res.Status != Unrecognized {
		t.Errorf("no linked string table: %v, %s, %v; want unrecognized", out != nil, res.Status, err)
	}
}

// TestPatchStrtabInLoad: a .strtab that is part of a PT_LOAD is refused, and nothing is returned.
func TestPatchStrtabInLoad(t *testing.T) {
	st, syms, _ := api37()
	e := buildELF(t, elfOpts{strtab: st.b, syms: syms})
	e.load(uint64(e.strOff), 0x10)
	out, res, err := Patch(e.data)
	if err != nil || out != nil || res.Status != Refused || !strings.Contains(res.Reason, ".strtab") {
		t.Errorf("%v, %s (%s), %v; want refused for .strtab", out != nil, res.Status, res.Reason, err)
	}
}

// TestPatchSharedTail: another symbol's st_name pointing into a name refuses the whole patch.
func TestPatchSharedTail(t *testing.T) {
	st, syms, n := api37()
	syms = append(syms, sym{n.head + 8, 0x200}) // "11solist_head..." inside the solist_head string
	e := buildELF(t, elfOpts{strtab: st.b, syms: syms})
	out, res, err := Patch(e.data)
	if err != nil || out != nil || res.Status != Refused || !strings.Contains(res.Reason, "中间") {
		t.Errorf("%v, %s (%s), %v; want refused for the shared tail", out != nil, res.Status, res.Reason, err)
	}
}

// TestPatchTwoRefs: a name with two symbols is ambiguous and refused.
func TestPatchTwoRefs(t *testing.T) {
	st, syms, n := api37()
	syms = append(syms, sym{n.head, 0x200})
	e := buildELF(t, elfOpts{strtab: st.b, syms: syms})
	out, res, err := Patch(e.data)
	if err != nil || out != nil || res.Status != Refused || !strings.Contains(res.Reason, "不止一个") {
		t.Errorf("%v, %s (%s), %v; want refused for two references", out != nil, res.Status, res.Reason, err)
	}
}

// TestPatchNotX86: another machine is not this linker.
func TestPatchNotX86(t *testing.T) {
	st, syms, _ := api37()
	e := buildELF(t, elfOpts{machine: elf.EM_AARCH64, strtab: st.b, syms: syms})
	if out, res, err := Patch(e.data); err != nil || out != nil || res.Status != Unrecognized {
		t.Errorf("%v, %s, %v; want unrecognized", out != nil, res.Status, err)
	}
}

// TestPatchIdempotent: a second run on the output has nothing to do and returns it as it is.
func TestPatchIdempotent(t *testing.T) {
	st, syms, _ := api37()
	e := buildELF(t, elfOpts{strtab: st.b, syms: syms})
	out, _, err := Patch(e.data)
	if err != nil {
		t.Fatal(err)
	}
	again, res, err := Patch(out)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Unchanged || !bytes.Equal(again, out) {
		t.Errorf("second run: %s (%s), equal %v; want unchanged", res.Status, res.Reason, bytes.Equal(again, out))
	}
}

// TestPatchOutput: the output keeps the length and every PT_LOAD byte, and only .strtab bytes differ.
func TestPatchOutput(t *testing.T) {
	st, syms, _ := api37()
	e := buildELF(t, elfOpts{strtab: st.b, syms: syms})
	out, res, err := Patch(e.data)
	if err != nil || res.Status != Changed {
		t.Fatalf("%s: %v", res.Status, err)
	}
	if len(out) != len(e.data) {
		t.Fatalf("%d bytes, want %d", len(out), len(e.data))
	}
	if !bytes.Equal(out[testLoadOff:testLoadOff+testLoadSize], e.data[testLoadOff:testLoadOff+testLoadSize]) {
		t.Error("PT_LOAD bytes changed")
	}
	for k := range out {
		if out[k] != e.data[k] && (k < e.strOff || k >= e.strOff+e.strSize) {
			t.Errorf("byte 0x%x changed outside .strtab", k)
		}
	}
}

// TestPatchRealLinker64 runs only when MODAVD_TEST_LINKER64 names a real linker64 (read-only); with
// MODAVD_TEST_LINKER64_WANT_SHA256 it also checks the result's hash. Maintainers run it with the image's file.
func TestPatchRealLinker64(t *testing.T) {
	path := os.Getenv("MODAVD_TEST_LINKER64")
	if path == "" {
		t.Skip("MODAVD_TEST_LINKER64 未设置")
	}
	in, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, res, err := Patch(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Changed {
		t.Fatalf("status %s: %s", res.Status, res.Reason)
	}
	if want := os.Getenv("MODAVD_TEST_LINKER64_WANT_SHA256"); want != "" {
		sum := sha256.Sum256(out)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("sha256 %s, want %s", got, want)
		}
	}
}
