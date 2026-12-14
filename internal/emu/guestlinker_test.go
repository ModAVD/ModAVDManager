package emu

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guestpatch"
	"modavd/internal/lnkfix"
	"modavd/internal/logx"
)

// ---- a synthetic linker64 -----------------------------------------------------------------------------------------

const (
	linkerTestLoadOff  = 0x1000
	linkerTestLoadSize = 0x100
)

// linkerTestELF is a minimal ELF64 x86_64 file with one PT_LOAD, .symtab, .strtab and .shstrtab; strOff/strSize and
// phdr let a test make the string table part of the load (lnkfix then refuses it).
type linkerTestELF struct {
	data    []byte
	phdr    int
	strOff  int
	strSize int
}

// buildLinkerELF builds it: names go into .strtab, each referenced by one symbol.
func buildLinkerELF(t *testing.T, names ...string) *linkerTestELF {
	t.Helper()
	le := binary.LittleEndian
	str := []byte{0}
	var syms []uint32
	for _, n := range names {
		syms = append(syms, uint32(len(str)))
		str = append(str, n...)
		str = append(str, 0)
	}
	symData := make([]byte, elf.Sym64Size*(1+len(syms)))
	for k, name := range syms {
		e := symData[(k+1)*elf.Sym64Size:]
		le.PutUint32(e, name)
		e[4] = byte(elf.STB_LOCAL)<<4 | byte(elf.STT_OBJECT)
		le.PutUint16(e[6:], 1) // st_shndx
		le.PutUint64(e[8:], uint64(0x1000*(k+1)))
		le.PutUint64(e[16:], 8) // st_size
	}
	shstr := []byte("\x00.symtab\x00.strtab\x00.shstrtab\x00")
	symOff := 0x1100
	strOff := symOff + len(symData)
	shstrOff := strOff + len(str)
	shoff := (shstrOff + len(shstr) + 7) &^ 7
	const nsec = 4 // null, .symtab, .strtab, .shstrtab
	data := make([]byte, shoff+nsec*64)
	for k := linkerTestLoadOff; k < linkerTestLoadOff+linkerTestLoadSize; k++ {
		data[k] = byte(k)
	}

	copy(data, []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)})
	le.PutUint16(data[16:], uint16(elf.ET_DYN))
	le.PutUint16(data[18:], uint16(elf.EM_X86_64))
	le.PutUint32(data[20:], 1)             // e_version
	le.PutUint64(data[32:], 64)            // e_phoff
	le.PutUint64(data[40:], uint64(shoff)) // e_shoff
	le.PutUint16(data[52:], 64)            // e_ehsize
	le.PutUint16(data[54:], 56)            // e_phentsize
	le.PutUint16(data[56:], 1)             // e_phnum
	le.PutUint16(data[58:], 64)            // e_shentsize
	le.PutUint16(data[60:], nsec)          // e_shnum
	le.PutUint16(data[62:], nsec-1)        // e_shstrndx

	ph := data[64:]
	le.PutUint32(ph[0:], uint32(elf.PT_LOAD))
	le.PutUint32(ph[4:], uint32(elf.PF_R|elf.PF_X))
	le.PutUint64(ph[8:], linkerTestLoadOff)
	le.PutUint64(ph[16:], 0x400000)
	le.PutUint64(ph[24:], 0x400000)
	le.PutUint64(ph[32:], linkerTestLoadSize)
	le.PutUint64(ph[40:], linkerTestLoadSize)
	le.PutUint64(ph[48:], 0x1000)

	copy(data[symOff:], symData)
	copy(data[strOff:], str)
	copy(data[shstrOff:], shstr)

	sec := func(k int) []byte { return data[shoff+k*64:] }
	h := sec(1)
	le.PutUint32(h[0:], 1) // ".symtab"
	le.PutUint32(h[4:], uint32(elf.SHT_SYMTAB))
	le.PutUint64(h[24:], uint64(symOff))
	le.PutUint64(h[32:], uint64(len(symData)))
	le.PutUint32(h[40:], 2) // sh_link: .strtab
	le.PutUint32(h[44:], 1) // sh_info: first global
	le.PutUint64(h[48:], 8)
	le.PutUint64(h[56:], elf.Sym64Size)
	h = sec(2)
	le.PutUint32(h[0:], 9) // ".strtab"
	le.PutUint32(h[4:], uint32(elf.SHT_STRTAB))
	le.PutUint64(h[24:], uint64(strOff))
	le.PutUint64(h[32:], uint64(len(str)))
	le.PutUint64(h[48:], 1)
	h = sec(3)
	le.PutUint32(h[0:], 17) // ".shstrtab"
	le.PutUint32(h[4:], uint32(elf.SHT_STRTAB))
	le.PutUint64(h[24:], uint64(shstrOff))
	le.PutUint64(h[32:], uint64(len(shstr)))
	le.PutUint64(h[48:], 1)
	return &linkerTestELF{data: data, phdr: 64, strOff: strOff, strSize: len(str)}
}

// api37Names are the linker's API 37 solist names (what lnkfix renames).
var api37Names = []string{"__dl__ZL11solist_head.llvm.4854067640043477354", "__dl__ZL11solist_tail", "__dl__ZL6somain.llvm.4854067640043477354"}

// ---- a fake guest ------------------------------------------------------------------------------------------------

// linkerLog is one captured log line.
type linkerLog struct {
	level logx.Level
	msg   string
}

// fakeLinkerGuest is the guest of mountLinkerAlias: canned answers, every shell and adb call recorded in order.
type fakeLinkerGuest struct {
	t        *testing.T
	probe    string
	state    string
	verify   string
	mountOut string
	mountErr bool
	pullFail bool
	origData []byte

	commands []string
	pushed   []byte
}

func (f *fakeLinkerGuest) io(cache, record string) linkerAliasIO {
	return linkerAliasIO{guestIO: guestIO{shell: f.shell, adb: f.adb}, cache: cache, record: record}
}

func (f *fakeLinkerGuest) shell(command string, _ time.Duration) adb.Result {
	f.commands = append(f.commands, command)
	switch {
	case command == linkerProbeScript:
		return adb.Result{Out: f.probe}
	case command == linkerStateScript:
		return adb.Result{Out: f.state}
	case command == linkerLabelCommand:
		return adb.Result{Out: ""}
	case strings.HasPrefix(command, "su 0 sh -c 'nsenter -t ") && strings.Contains(command, " mount -o bind "):
		if f.mountErr {
			return adb.Result{Code: 1, Out: f.mountOut}
		}
		return adb.Result{Out: f.mountOut}
	case strings.HasPrefix(command, "su 0 sh -c 'nsenter -t ") && strings.Contains(command, " sha256sum "):
		return adb.Result{Out: f.verify}
	}
	f.t.Errorf("unexpected shell command %q", command)
	return adb.Result{Code: 1, Out: "unexpected command"}
}

func (f *fakeLinkerGuest) adb(_ time.Duration, args ...string) adb.Result {
	f.commands = append(f.commands, strings.Join(args, " "))
	switch {
	case len(args) == 3 && args[0] == "pull":
		if f.pullFail {
			return adb.Result{Code: 1, Out: "adb: error: failed to stat remote object"}
		}
		if err := os.WriteFile(args[2], f.origData, 0o644); err != nil {
			f.t.Fatal(err)
		}
		return adb.Result{Out: "1 file pulled"}
	case len(args) == 3 && args[0] == "push":
		b, err := os.ReadFile(args[1])
		if err != nil {
			f.t.Fatal(err)
		}
		f.pushed = b
		return adb.Result{Out: "1 file pushed"}
	}
	f.t.Errorf("unexpected adb %q", args)
	return adb.Result{Code: 1, Out: "unexpected adb"}
}

// linkerTestManager is a Manager with only the log captured (the step's guest I/O comes from the fake).
func linkerTestManager(t *testing.T) (*Manager, *[]linkerLog) {
	t.Helper()
	var lines []linkerLog
	m := &Manager{Log: logx.New(func(level logx.Level, msg string) { lines = append(lines, linkerLog{level, msg}) })}
	return m, &lines
}

// hasLine: a line of level with want in it.
func hasLine(lines []linkerLog, level logx.Level, want string) bool {
	for _, l := range lines {
		if l.level == level && strings.Contains(l.msg, want) {
			return true
		}
	}
	return false
}

// ---- the step --------------------------------------------------------------------------------------------------

// TestMountLinkerAliasChanged: no usable copy yet: pull the image's linker, patch it, push it, label it, mount it in
// zygote64's namespace and verify the mounted hash. Every command is checked, and what was pushed is the patched
// linker.
func TestMountLinkerAliasChanged(t *testing.T) {
	m, lines := linkerTestManager(t)
	cache := filepath.Join(t.TempDir(), "guest-patches", linkerAliasCacheName)
	record := filepath.Join(t.TempDir(), linkerAliasRecordName)
	orig := buildLinkerELF(t, api37Names...).data
	want, _, err := lnkfix.Patch(orig)
	if err != nil {
		t.Fatal(err)
	}
	fix := guestpatch.SHA256Hex(want)
	f := &fakeLinkerGuest{
		t:        t,
		probe:    "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
		state:    "orig=" + guestpatch.SHA256Hex(orig) + "\r\nalias=\r\n",
		verify:   fix + "  " + linkerImagePath + "\r\n",
		origData: orig,
	}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasMounted {
		t.Fatalf("state = %v, want mounted", got)
	}
	// literal command texts: what the guest gets, not the constants that build them
	probe := `echo "zygote=$(pidof zygote64)"; echo "uid=$(su 0 id -u 2>&1)"; echo "nsenter=$(command -v nsenter)"`
	state := `echo "orig=$(sha256sum /apex/com.android.runtime/bin/linker64 | cut -d' ' -f1)"; ` +
		`echo "alias=$(sha256sum /data/local/tmp/linker64.alias 2>/dev/null | cut -d' ' -f1)"`
	label := `su 0 sh -c 'chown 0:2000 /data/local/tmp/linker64.alias && chmod 755 /data/local/tmp/linker64.alias && ` +
		`chcon u:object_r:system_linker_exec:s0 /data/local/tmp/linker64.alias'`
	mount := "su 0 sh -c 'nsenter -t 4321 -m -- mount -o bind " + linkerAliasPath + " " + linkerImagePath + "'"
	verify := "su 0 sh -c 'nsenter -t 4321 -m -- sha256sum " + linkerImagePath + "'"
	local := filepath.Join(filepath.Dir(cache), fmt.Sprintf("%s-%d-%d.orig", linkerAliasCacheName, os.Getpid(), 3))
	wantCommands := []string{probe, state, "pull " + linkerImagePath + " " + local,
		"push " + cache + " " + linkerAliasPath, label, mount, verify}
	if !reflect.DeepEqual(f.commands, wantCommands) {
		t.Errorf("commands\n got %q\nwant %q", f.commands, wantCommands)
	}
	if !reflect.DeepEqual(f.pushed, want) {
		t.Error("pushed file is not the patched linker")
	}
	rec, ok := readLinkerAliasRecord(record)
	if !ok || rec.OrigSHA256 != guestpatch.SHA256Hex(orig) || rec.FixSHA256 != fix {
		t.Errorf("record %+v %v", rec, ok)
	}
	if !hasLine(*lines, logx.Info, "已挂上") {
		t.Errorf("no mounted line: %v", *lines)
	}
}

// TestMountLinkerAliasReuse: the guest copy is still there and the record still matches the image's linker: no pull,
// no push, no patch, only the mount and its check.
func TestMountLinkerAliasReuse(t *testing.T) {
	m, lines := linkerTestManager(t)
	cache := filepath.Join(t.TempDir(), linkerAliasCacheName)
	record := filepath.Join(t.TempDir(), linkerAliasRecordName)
	origHash, fix := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	if err := writeLinkerAliasRecord(record, linkerAliasRecord{OrigSHA256: origHash, FixSHA256: fix}); err != nil {
		t.Fatal(err)
	}
	f := &fakeLinkerGuest{
		t:      t,
		probe:  "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
		state:  "orig=" + origHash + "\r\nalias=" + fix + "\r\n",
		verify: fix + "  " + linkerImagePath + "\r\n",
	}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasMounted {
		t.Fatalf("state = %v, want mounted", got)
	}
	mount := "su 0 sh -c 'nsenter -t 4321 -m -- mount -o bind " + linkerAliasPath + " " + linkerImagePath + "'"
	verify := "su 0 sh -c 'nsenter -t 4321 -m -- sha256sum " + linkerImagePath + "'"
	if want := []string{linkerProbeScript, linkerStateScript, mount, verify}; !reflect.DeepEqual(f.commands, want) {
		t.Errorf("commands %q, want %q", f.commands, want)
	}
	if f.pushed != nil {
		t.Error("pushed the copy again")
	}
	if !hasLine(*lines, logx.Info, "直接挂") {
		t.Errorf("no reuse line: %v", *lines)
	}
}

// TestMountLinkerAliasUnchanged: the image's linker already has the old name: nothing is pushed or mounted.
func TestMountLinkerAliasUnchanged(t *testing.T) {
	m, lines := linkerTestManager(t)
	orig := buildLinkerELF(t, "__dl__ZL6solist").data
	f := &fakeLinkerGuest{
		t:        t,
		probe:    "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
		state:    "orig=" + guestpatch.SHA256Hex(orig) + "\r\nalias=\r\n",
		origData: orig,
	}
	cache := filepath.Join(t.TempDir(), linkerAliasCacheName)
	record := filepath.Join(t.TempDir(), linkerAliasRecordName)
	if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasNotMounted {
		t.Errorf("state = %v, mounted an unchanged linker", got)
	}
	local := filepath.Join(filepath.Dir(cache), fmt.Sprintf("%s-%d-%d.orig", linkerAliasCacheName, os.Getpid(), 3))
	if want := []string{linkerProbeScript, linkerStateScript, "pull " + linkerImagePath + " " + local}; !reflect.DeepEqual(f.commands, want) {
		t.Errorf("commands %q, want %q", f.commands, want)
	}
	if !hasLine(*lines, logx.Info, "不需要") {
		t.Errorf("no unchanged line: %v", *lines)
	}
	if _, ok := readLinkerAliasRecord(record); ok {
		t.Error("wrote a record for an unchanged linker")
	}
}

// TestMountLinkerAliasBadInput: a file lnkfix does not recognize (garbage) or refuses (its string table is part of
// the load) is a warning with the reason, and nothing is pushed or mounted.
func TestMountLinkerAliasBadInput(t *testing.T) {
	refused := buildLinkerELF(t, api37Names...)
	binary.LittleEndian.PutUint64(refused.data[refused.phdr+8:], uint64(refused.strOff))
	binary.LittleEndian.PutUint64(refused.data[refused.phdr+32:], 0x10)
	binary.LittleEndian.PutUint64(refused.data[refused.phdr+40:], 0x10)
	for _, c := range []struct {
		name string
		data []byte
		has  string
	}{
		{"unrecognized", []byte("not an ELF"), "不是 ELF"},
		{"refused", refused.data, "refused"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, lines := linkerTestManager(t)
			f := &fakeLinkerGuest{
				t:        t,
				probe:    "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
				state:    "orig=" + guestpatch.SHA256Hex(c.data) + "\r\nalias=\r\n",
				origData: c.data,
			}
			cache := filepath.Join(t.TempDir(), linkerAliasCacheName)
			record := filepath.Join(t.TempDir(), linkerAliasRecordName)
			if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasNotMounted {
				t.Errorf("state = %v, mounted a bad linker", got)
			}
			if len(f.commands) != 3 || !strings.HasPrefix(f.commands[2], "pull ") {
				t.Errorf("commands %q", f.commands)
			}
			if !hasLine(*lines, logx.Warn, c.has) {
				t.Errorf("no warning with %q: %v", c.has, *lines)
			}
		})
	}
}

// TestMountLinkerAliasNoRoot: without root nothing else runs (the mount has to be made as root).
func TestMountLinkerAliasNoRoot(t *testing.T) {
	m, lines := linkerTestManager(t)
	f := &fakeLinkerGuest{t: t, probe: "zygote=4321\r\nuid=1000\r\nnsenter=/system/bin/nsenter\r\n"}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io("c", "r")); got != linkerAliasNotMounted {
		t.Errorf("state = %v, mounted without root", got)
	}
	if !reflect.DeepEqual(f.commands, []string{linkerProbeScript}) {
		t.Errorf("commands %q", f.commands)
	}
	if !hasLine(*lines, logx.Warn, "取不到 root") {
		t.Errorf("no root line: %v", *lines)
	}
}

// TestMountLinkerAliasNoZygote: without zygote64 there is no namespace to mount in.
func TestMountLinkerAliasNoZygote(t *testing.T) {
	m, lines := linkerTestManager(t)
	f := &fakeLinkerGuest{t: t, probe: "zygote=\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n"}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io("c", "r")); got != linkerAliasNotMounted {
		t.Errorf("state = %v, mounted without zygote64", got)
	}
	if !reflect.DeepEqual(f.commands, []string{linkerProbeScript}) {
		t.Errorf("commands %q", f.commands)
	}
	if !hasLine(*lines, logx.Warn, "找不到 zygote64") {
		t.Errorf("no zygote line: %v", *lines)
	}
}

// TestMountLinkerAliasNoNsenter: without nsenter the namespace cannot be entered.
func TestMountLinkerAliasNoNsenter(t *testing.T) {
	m, lines := linkerTestManager(t)
	f := &fakeLinkerGuest{t: t, probe: "zygote=4321\r\nuid=0\r\nnsenter=\r\n"}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io("c", "r")); got != linkerAliasNotMounted {
		t.Errorf("state = %v, mounted without nsenter", got)
	}
	if !reflect.DeepEqual(f.commands, []string{linkerProbeScript}) {
		t.Errorf("commands %q", f.commands)
	}
	if !hasLine(*lines, logx.Warn, "没有 nsenter") {
		t.Errorf("no nsenter line: %v", *lines)
	}
}

// TestMountLinkerAliasVerifyMismatch: the mount command ran but the path has neither the copy's hash nor the
// original's: the check cannot say whether the mount is in effect, so the state is unknown, not "not mounted".
func TestMountLinkerAliasVerifyMismatch(t *testing.T) {
	m, lines := linkerTestManager(t)
	orig := buildLinkerELF(t, api37Names...).data
	f := &fakeLinkerGuest{
		t:        t,
		probe:    "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
		state:    "orig=" + guestpatch.SHA256Hex(orig) + "\r\nalias=\r\n",
		verify:   strings.Repeat("ab", 32) + "  " + linkerImagePath + "\r\n",
		origData: orig,
	}
	cache := filepath.Join(t.TempDir(), linkerAliasCacheName)
	record := filepath.Join(t.TempDir(), linkerAliasRecordName)
	if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasUnknown {
		t.Errorf("state = %v, reported mounted or not mounted although the hash matches neither", got)
	}
	if !hasLine(*lines, logx.Warn, "可能已经挂上") {
		t.Errorf("no unknown warning: %v", *lines)
	}
}

// TestMountLinkerAliasVerifyTimeout: the mount command succeeded but the check after it timed out (no output): the
// copy may be mounted, so the step reports unknown, never mounted.
func TestMountLinkerAliasVerifyTimeout(t *testing.T) {
	m, lines := linkerTestManager(t)
	cache := filepath.Join(t.TempDir(), linkerAliasCacheName)
	record := filepath.Join(t.TempDir(), linkerAliasRecordName)
	origHash, fix := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	if err := writeLinkerAliasRecord(record, linkerAliasRecord{OrigSHA256: origHash, FixSHA256: fix}); err != nil {
		t.Fatal(err)
	}
	f := &fakeLinkerGuest{
		t:      t,
		probe:  "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
		state:  "orig=" + origHash + "\r\nalias=" + fix + "\r\n",
		verify: "", // timed out
	}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasUnknown {
		t.Fatalf("state = %v, want unknown after a sent mount and a timed-out check", got)
	}
	if !hasLine(*lines, logx.Warn, "挂没挂上不确定") || !hasLine(*lines, logx.Warn, "可能已经挂上") {
		t.Errorf("no unknown warning: %v", *lines)
	}
}

// TestMountLinkerAliasVerifyOriginal: the check after the mount shows the original linker: nothing is mounted, and
// that is known, not unknown.
func TestMountLinkerAliasVerifyOriginal(t *testing.T) {
	m, lines := linkerTestManager(t)
	cache := filepath.Join(t.TempDir(), linkerAliasCacheName)
	record := filepath.Join(t.TempDir(), linkerAliasRecordName)
	origHash, fix := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	if err := writeLinkerAliasRecord(record, linkerAliasRecord{OrigSHA256: origHash, FixSHA256: fix}); err != nil {
		t.Fatal(err)
	}
	f := &fakeLinkerGuest{
		t:      t,
		probe:  "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
		state:  "orig=" + origHash + "\r\nalias=" + fix + "\r\n",
		verify: origHash + "  " + linkerImagePath + "\r\n",
	}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasNotMounted {
		t.Errorf("state = %v, want not mounted", got)
	}
	if !hasLine(*lines, logx.Warn, "还是原文件") {
		t.Errorf("no not-mounted warning: %v", *lines)
	}
}

// TestMountLinkerAliasBusyButMounted: the bind mount was made earlier in this boot (mount says busy), the path already
// has the copy: that is mounted, an info, not a failed mount.
func TestMountLinkerAliasBusyButMounted(t *testing.T) {
	m, lines := linkerTestManager(t)
	origHash, fix := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	f := &fakeLinkerGuest{
		t:        t,
		probe:    "zygote=4321\r\nuid=0\r\nnsenter=/system/bin/nsenter\r\n",
		state:    "orig=" + origHash + "\r\nalias=" + fix + "\r\n",
		verify:   fix + "  " + linkerImagePath + "\r\n",
		mountErr: true,
		mountOut: "mount: /apex/com.android.runtime/bin/linker64: bind: Device or resource busy",
	}
	cache := filepath.Join(t.TempDir(), linkerAliasCacheName)
	record := filepath.Join(t.TempDir(), linkerAliasRecordName)
	if err := writeLinkerAliasRecord(record, linkerAliasRecord{OrigSHA256: origHash, FixSHA256: fix}); err != nil {
		t.Fatal(err)
	}
	if got := m.mountLinkerAlias(context.Background(), 3, f.io(cache, record)); got != linkerAliasMounted {
		t.Errorf("state = %v, not reported as mounted", got)
	}
	if !hasLine(*lines, logx.Info, "本次开机之前已挂上") {
		t.Errorf("no already-mounted line: %v", *lines)
	}
}

// TestLinkerAliasRecord: a round trip, and a broken or incomplete record is not used.
func TestLinkerAliasRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), linkerAliasRecordName)
	want := linkerAliasRecord{OrigSHA256: strings.Repeat("a1", 32), FixSHA256: strings.Repeat("b2", 32)}
	if err := writeLinkerAliasRecord(path, want); err != nil {
		t.Fatal(err)
	}
	if got, ok := readLinkerAliasRecord(path); !ok || got != want {
		t.Errorf("read back %+v %v", got, ok)
	}
	for _, bad := range []string{`not json`, `{"orig_sha256":"a1"}`, `{"orig_sha256":"zz","fix_sha256":"b2"}`} {
		if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, ok := readLinkerAliasRecord(path); ok {
			t.Errorf("%s: read %+v", bad, got)
		}
	}
}

// ---- image identity ----------------------------------------------------------------------------------------------

// TestGuestImageOf: the image comes from config.ini's target (or image.sysdir.1), the engine is only the fallback.
// API 34 and API 37 are both x86_64 and must never read as each other.
func TestGuestImageOf(t *testing.T) {
	ini := func(target, sysdir string) *avd.Ini {
		c := avd.NewIni()
		if target != "" {
			c.Set("target", target)
		}
		if sysdir != "" {
			c.Set("image.sysdir.1", sysdir)
		}
		return c
	}
	cases := []struct {
		name   string
		cfg    *avd.Ini
		engine engine.Kind
		want   guestpatch.Image
	}{
		{"api 34", ini("android-34", ""), "", guestpatch.ImageAPI34},
		{"api 35", ini("android-35", ""), "", guestpatch.ImageAPI35},
		{"api 37", ini("android-37.0", ""), "", guestpatch.ImageAPI37},
		{"api 37 by sysdir", ini("", "system-images/android-37.0/google_apis/x86_64/"), "", guestpatch.ImageAPI37},
		{"no target, classic", ini("", ""), engine.Classic, guestpatch.ImageAPI34},
		{"no target, next", ini("", ""), engine.Next, guestpatch.ImageAPI37},
		{"no config, next", nil, engine.Next, guestpatch.ImageAPI37},
		{"no config, unknown engine", nil, "bogus", guestpatch.ImageUnknown},
	}
	for _, c := range cases {
		inst := &avd.Instance{Config: c.cfg, Engine: c.engine}
		if got := guestImageOf(inst); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestLinkerAliasApplies: only the API 37 x86_64 image gets the linker step; API 34 (also x86_64) and API 37 on
// another ABI do not.
func TestLinkerAliasApplies(t *testing.T) {
	inst := func(target, abi string) *avd.Instance {
		c := avd.NewIni()
		c.Set("target", target)
		c.Set("abi.type", abi)
		return &avd.Instance{Config: c}
	}
	for _, c := range []struct {
		name     string
		instance *avd.Instance
		want     bool
	}{
		{"api 37 x86_64", inst("android-37.0", "x86_64"), true},
		{"api 37 without abi", inst("android-37.0", ""), true},
		{"api 34 x86_64", inst("android-34", "x86_64"), false},
		{"api 37 arm64", inst("android-37.0", "arm64-v8a"), false},
		{"nil", nil, false},
	} {
		if got := linkerAliasApplies(c.instance); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
