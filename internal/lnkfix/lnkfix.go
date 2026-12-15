// Package lnkfix builds a copy of the guest linker64 whose solist symbol names are the API 34 ones, from the image's
// own /apex/com.android.runtime/bin/linker64 on the user's machine; the patched file is never distributed
// (ModAVD/ModAVD#580).
//
// A security SDK opens the x86_64 linker64 itself and reads .symtab / .strtab to find the loaded-library list by name.
// API 34's linker has __dl__ZL6solist; API 37's LLVM LTO build renamed it __dl__ZL11solist_head.llvm.<digits> (with
// solist_tail -> __dl__ZL11solist_tail and somain -> __dl__ZL6somain.llvm.<digits>). When the SDK does not find the old
// name it calls solist_get_head() instead: an arm64 game's translated call lands in x86_64 code and hangs. The fix is
// this copy, mounted over the original at boot (the mount is not part of this package): only the names in .strtab are
// rewritten, in place, and every code and data byte stays.
//
// A name is matched as a whole NUL-terminated string, optionally ending in .llvm.<digits> (the number differs per
// image). It is renamed only when exactly one symbol references it and no other symbol's st_name points into it (a
// shared tail would be renamed with it). __dl__ZL6solist is required: without it nothing is changed. The other two are
// optional: one that is not found is skipped and said in the result. When a symbol already carries __dl__ZL6solist,
// nothing needs to be done. .symtab and .strtab must lie outside every PT_LOAD, and a result is only returned after its own
// checks: same length, every PT_LOAD byte equal, only .strtab bytes different, and a second run changes nothing.
package lnkfix

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"strings"

	"modavd/internal/errs"
)

// Status is what Patch did.
type Status string

const (
	Changed      Status = "changed"      // names were renamed in .strtab
	Unchanged    Status = "unchanged"    // nothing to do: __dl__ZL6solist is already there
	Unrecognized Status = "unrecognized" // not the linker this patch knows
	Refused      Status = "refused"      // it is, but the names cannot be renamed safely
)

// Change is one renamed name: the API 37 string in the input, the API 34 name written over it, and the address of the
// symbol that references it.
type Change struct {
	Old  string
	New  string
	Addr uint64
}

// Result is what Patch found and did.
type Result struct {
	Status  Status
	Reason  string   // why nothing was changed, or which optional names were skipped
	Changes []Change // the renamed symbols, in rule order (Changed)
}

// rule is one variable of the linker's solist: its API 37 name and the API 34 name written over it.
type rule struct {
	base     string // API 37 name without the .llvm.<digits> suffix
	old      string // API 34 name
	onlyLLVM bool   // somain: the plain base is already the old name
	required bool   // solist: without it nothing is renamed
}

// rules are the three names, solist first: it is required, the others are renamed when found.
var rules = []rule{
	{base: "__dl__ZL11solist_head", old: "__dl__ZL6solist", required: true},
	{base: "__dl__ZL11solist_tail", old: "__dl__ZL6sonext"},
	{base: "__dl__ZL6somain", old: "__dl__ZL6somain", onlyLLVM: true},
}

// matches reports whether name is this rule's API 37 name: base, optionally followed by .llvm.<digits>.
func (r rule) matches(name string) bool {
	if name == r.base {
		return !r.onlyLLVM
	}
	rest, ok := strings.CutPrefix(name, r.base+".llvm.")
	return ok && allDigits(rest)
}

// allDigits reports whether s is a non-empty run of ASCII digits (the .llvm suffix's number, which is not parsed: it
// can be larger than any integer type).
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Patch returns the linker64 copy to mount. On Changed out is the patched copy and Changes lists the renamed symbols;
// on Unchanged out is a copy of the input (nothing to do); on Unrecognized and Refused out is nil and Reason says why.
// err is only for a result that fails its own checks: out is nil then too. The input is never changed.
func Patch(original []byte) ([]byte, Result, error) {
	f, err := elf.NewFile(bytes.NewReader(original))
	if err != nil {
		return nil, Result{Status: Unrecognized, Reason: "不是 ELF 文件: " + err.Error()}, nil
	}
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Machine != elf.EM_X86_64 {
		return nil, Result{Status: Unrecognized, Reason: fmt.Sprintf("不是 ELF64 小端 x86_64（class %v，data %v，machine %v）", f.Class, f.Data, f.Machine)}, nil
	}
	symtab := f.Section(".symtab")
	if symtab == nil {
		return nil, Result{Status: Unrecognized, Reason: "没有 .symtab"}, nil
	}
	if symtab.Type != elf.SHT_SYMTAB || symtab.Link == 0 || int(symtab.Link) >= len(f.Sections) {
		return nil, Result{Status: Unrecognized, Reason: ".symtab 没有连着的字符串表"}, nil
	}
	strtab := f.Sections[symtab.Link]
	if strtab.Type != elf.SHT_STRTAB {
		return nil, Result{Status: Unrecognized, Reason: fmt.Sprintf(".symtab 连着的节 %d 不是字符串表", symtab.Link)}, nil
	}
	if symtab.Flags&elf.SHF_COMPRESSED != 0 || strtab.Flags&elf.SHF_COMPRESSED != 0 {
		return nil, Result{Status: Unrecognized, Reason: ".symtab 或 .strtab 是压缩的"}, nil
	}
	symOff, symSize := symtab.Offset, symtab.FileSize
	strOff, strSize := strtab.Offset, strtab.FileSize
	if !inFile(symOff, symSize, len(original)) || !inFile(strOff, strSize, len(original)) {
		return nil, Result{Status: Unrecognized, Reason: ".symtab 或 .strtab 超出文件范围"}, nil
	}
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD {
			continue
		}
		if !inFile(p.Off, p.Filesz, len(original)) {
			return nil, Result{Status: Unrecognized, Reason: fmt.Sprintf("PT_LOAD（文件偏移 0x%x，大小 0x%x）超出文件范围", p.Off, p.Filesz)}, nil
		}
		if overlaps(p.Off, p.Filesz, symOff, symSize) {
			return nil, Result{Status: Refused, Reason: fmt.Sprintf(".symtab（文件偏移 0x%x，大小 0x%x）和 PT_LOAD（文件偏移 0x%x，大小 0x%x）重叠", symOff, symSize, p.Off, p.Filesz)}, nil
		}
		if overlaps(p.Off, p.Filesz, strOff, strSize) {
			return nil, Result{Status: Refused, Reason: fmt.Sprintf(".strtab（文件偏移 0x%x，大小 0x%x）和 PT_LOAD（文件偏移 0x%x，大小 0x%x）重叠", strOff, strSize, p.Off, p.Filesz)}, nil
		}
	}
	symData := original[symOff : symOff+symSize]
	if len(symData)%elf.Sym64Size != 0 {
		return nil, Result{Status: Unrecognized, Reason: fmt.Sprintf(".symtab 大小 %d 不是 %d 的整数倍", len(symData), elf.Sym64Size)}, nil
	}
	strData := original[strOff : strOff+strSize]
	syms := readSymbols(symData)

	// Already done: the name the SDK looks for is there.
	if referenced(strData, syms, "__dl__ZL6solist") {
		return bytes.Clone(original), Result{Status: Unchanged, Reason: "__dl__ZL6solist 已经在"}, nil
	}

	strs := stringsOf(strData)
	type edit struct {
		off      uint32
		old, new string
	}
	var edits []edit
	var changes []Change
	var skipped []string
	for _, r := range rules {
		var found []strAt
		for _, s := range strs {
			if r.matches(s.name) {
				found = append(found, s)
			}
		}
		if len(found) == 0 {
			if r.required {
				return nil, Result{Status: Unrecognized, Reason: fmt.Sprintf("找不到 %s（也没有 %s）", r.base, r.old)}, nil
			}
			skipped = append(skipped, r.base)
			continue
		}
		if len(found) > 1 {
			return nil, Result{Status: Refused, Reason: fmt.Sprintf("%s 在 .strtab 里有 %d 份", r.base, len(found))}, nil
		}
		s := found[0]
		owner, why := reference(syms, s)
		if why != "" {
			return nil, Result{Status: Refused, Reason: why}, nil
		}
		edits = append(edits, edit{off: s.off, old: s.name, new: r.old})
		changes = append(changes, Change{Old: s.name, New: r.old, Addr: owner.addr})
	}

	// Everything checked out: write the names and the zeros over the rest of each old one.
	data := bytes.Clone(original)
	for _, e := range edits {
		at := int(strOff + uint64(e.off))
		copy(data[at:], e.new)
		clear(data[at+len(e.new) : at+len(e.old)])
	}
	res := Result{Status: Changed, Changes: changes}
	if len(skipped) > 0 {
		res.Reason = "没找到 " + strings.Join(skipped, "、") + "，跳过"
	}
	if err := check(original, data, strOff, strSize, f.Progs); err != nil {
		return nil, Result{}, err
	}
	return data, res, nil
}

// check verifies a result before it is returned: same length, every PT_LOAD byte equal, only .strtab bytes different,
// and a second run changes nothing.
func check(original, data []byte, strOff, strSize uint64, progs []*elf.Prog) error {
	if len(data) != len(original) {
		return errs.Newf(errs.Internal, "自检：改完的 linker64 %d 字节，原来 %d 字节", len(data), len(original))
	}
	for _, p := range progs {
		if p.Type != elf.PT_LOAD {
			continue
		}
		if !bytes.Equal(original[p.Off:p.Off+p.Filesz], data[p.Off:p.Off+p.Filesz]) {
			return errs.Newf(errs.Internal, "自检：PT_LOAD（文件偏移 0x%x，大小 0x%x）变了", p.Off, p.Filesz)
		}
	}
	for k := range data {
		if data[k] != original[k] && (uint64(k) < strOff || uint64(k) >= strOff+strSize) {
			return errs.Newf(errs.Internal, "自检：.strtab 外的字节 0x%x 变了", k)
		}
	}
	_, again, err := Patch(data)
	if err != nil {
		return errs.Newf(errs.Internal, "自检：再跑一遍出错: %v", err)
	}
	if again.Status != Unchanged {
		return errs.Newf(errs.Internal, "自检：再跑一遍是 %s（%s），不是不需要改", again.Status, again.Reason)
	}
	return nil
}

// inFile reports whether [off, off+size) lies in a file of n bytes.
func inFile(off, size uint64, n int) bool {
	return off <= uint64(n) && size <= uint64(n)-off
}

// overlaps reports whether [a, a+an) and [b, b+bn) share a byte.
func overlaps(a, an, b, bn uint64) bool {
	return an > 0 && bn > 0 && a < b+bn && b < a+an
}

// symbol is what the patch reads from a .symtab entry.
type symbol struct {
	name uint32 // st_name
	addr uint64 // st_value
}

// readSymbols reads the st_name and st_value of every entry in .symtab's data.
func readSymbols(data []byte) []symbol {
	syms := make([]symbol, len(data)/elf.Sym64Size)
	for k := range syms {
		e := data[k*elf.Sym64Size:]
		syms[k] = symbol{name: binary.LittleEndian.Uint32(e), addr: binary.LittleEndian.Uint64(e[8:])}
	}
	return syms
}

// stringAt returns the NUL-terminated string at off in strtab, or "" when off is out of range.
func stringAt(strtab []byte, off uint32) string {
	if uint64(off) >= uint64(len(strtab)) {
		return ""
	}
	s := strtab[off:]
	if i := bytes.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return string(s)
}

// referenced reports whether a symbol names exactly name.
func referenced(strtab []byte, syms []symbol, name string) bool {
	for _, s := range syms {
		if stringAt(strtab, s.name) == name {
			return true
		}
	}
	return false
}

// strAt is one NUL-terminated string of .strtab and its offset.
type strAt struct {
	off  uint32
	name string
}

// stringsOf lists the strings of strtab with their offsets. A name that only exists as a suffix of another string is
// not listed: no string starts there.
func stringsOf(strtab []byte) []strAt {
	var out []strAt
	for off := 0; off < len(strtab); {
		end := bytes.IndexByte(strtab[off:], 0)
		if end < 0 {
			end = len(strtab) - off
		}
		if end > 0 {
			out = append(out, strAt{off: uint32(off), name: string(strtab[off : off+end])})
		}
		off += end + 1
	}
	return out
}

// reference finds the one symbol that names s. It refuses when none or more than one does, or when another symbol's
// st_name points into s: a shared tail would be renamed with it.
func reference(syms []symbol, s strAt) (symbol, string) {
	var owner *symbol
	for k := range syms {
		st := syms[k].name
		switch {
		case st == s.off:
			if owner != nil {
				return symbol{}, fmt.Sprintf("%s 被不止一个符号引用", s.name)
			}
			owner = &syms[k]
		case st > s.off && st < s.off+uint32(len(s.name)):
			return symbol{}, fmt.Sprintf("%s 的中间（偏移 %d）被另一个符号的 st_name 指着", s.name, st)
		}
	}
	if owner == nil {
		return symbol{}, fmt.Sprintf("%s 没有被符号引用", s.name)
	}
	return *owner, ""
}
