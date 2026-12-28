// 合并自：guestbake_test.go、launchapp_start_test.go、game_test.go

package emu

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- shared linker64 ELF fixture for root integration tests ----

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

// ==================== guestbake_test.go ====================
// TestBakeApplies: a plain adopt bakes nothing; nor does an instance without the bridge's boot marker.
func TestBakeApplies(t *testing.T) {
	dir := t.TempDir()
	if bakeApplies(setupLaunched, dir) {
		t.Error("no marker")
	}
	if err := os.WriteFile(filepath.Join(dir, bridgeMarkerName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !bakeApplies(setupLaunched, dir) || !bakeApplies(setupOwed, dir) || bakeApplies(setupAdopted, dir) {
		t.Error("with the marker: launched and owed bake, an adopt does not")
	}
}

// TestChainRestart: zygote is restarted on its own only when setDirectChain turned the switch on in a running zygote
// for a list with a target.
func TestChainRestart(t *testing.T) {
	ark := []string{"com.hypergryph.arknights"}
	for _, c := range []struct {
		before directChainState
		chain  []string
		want   bool
	}{
		{directChainState{zygote: "123"}, ark, true},
		{directChainState{on: true, zygote: "123"}, ark, false}, // the baked script had it on
		{directChainState{zygote: "123"}, nil, false},
		{directChainState{}, ark, false}, // the guest could not be read
	} {
		if got := chainRestart(c.before, c.chain); got != c.want {
			t.Errorf("chainRestart(%+v, %v) = %v", c.before, c.chain, got)
		}
	}
}

// ==================== launchapp_start_test.go ====================
// fakeApp is a fake guest for Manager.Start/LaunchApp integration tests.
type fakeApp struct {
	t        *testing.T
	commands []string
	pmPath   adb.Result
	resolve  adb.Result
	amStart  adb.Result
	pre      *adb.Result
	tops     []string
	probes   int
	probe    func(ctx context.Context, k int) adb.Result
}

func (f *fakeApp) guest() appGuest {
	return appGuest{
		Shell: func(ctx context.Context, command string, _ time.Duration) adb.Result {
			f.commands = append(f.commands, command)
			switch {
			case strings.HasPrefix(command, "paths=$(pm path "):
				r := f.pmPath
				if r.OK() && strings.TrimSpace(r.Out) != "" {
					if f.pre != nil {
						r.Out += f.pre.Out
						r.Code = f.pre.Code
					} else {
						r.Out += "pid: \r\ntop: topResumedActivity=null\r\n"
					}
				}
				return r
			case strings.HasPrefix(command, "cmd package resolve-activity "):
				return f.resolve
			case strings.HasPrefix(command, "am start "):
				return f.amStart
			case command == foregroundTopScript:
				k := f.probes
				f.probes++
				if f.probe != nil {
					return f.probe(ctx, k)
				}
				return adb.Result{Out: f.tops[min(k, len(f.tops)-1)]}
			}
			f.t.Errorf("unexpected command %q", command)
			return adb.Result{Code: 1}
		},
		Timeout: 200 * time.Millisecond,
		Poll:    5 * time.Millisecond,
	}
}

func topOf(component string) string {
	return fmt.Sprintf("top:   topResumedActivity=ActivityRecord{1d5b2a5 u0 %s t5}\r\n", component)
}

func amStarts(f *fakeApp) (n int) {
	for _, c := range f.commands {
		if strings.HasPrefix(c, "am start ") {
			n++
		}
	}
	return n
}

const installed = "package:/data/app/~~x/com.hypergryph.arknights-y/base.apk\r\n"

func TestStartLaunchesAfterTheBoot(t *testing.T) {
	oldBoot, oldGuest := startBootedStep, appGuestOf
	defer func() { startBootedStep, appGuestOf = oldBoot, oldGuest }()
	m := &Manager{Log: logx.Nop()}
	var order []string
	for _, launched := range []bool{true, false} { // booted by this call / running already
		order = nil
		startBootedStep = func(_ *Manager, _ context.Context, _ int, opt StartOptions) (*StartResult, error) {
			if opt.prefetchPackage != "com.example.app" {
				t.Errorf("launch prefetch got %q", opt.prefetchPackage)
			}
			order = append(order, "boot")
			return &StartResult{Launched: launched, Warnings: []string{}}, nil
		}
		f := &fakeApp{t: t, pmPath: adb.Result{Out: installed}, tops: []string{topOf("com.example.app/.Main")}}
		g := f.guest()
		inner := g.Shell
		g.Shell = func(ctx context.Context, c string, d time.Duration) adb.Result {
			if len(order) == 1 {
				order = append(order, "app")
			}
			return inner(ctx, c, d)
		}
		appGuestOf = func(*Manager, int) appGuest { return g }
		res, err := m.Start(context.Background(), 3, StartOptions{Launch: &AppTarget{Package: "com.example.app", Activity: ".Main"}})
		if err != nil || res.Launched != launched || res.App == nil || !res.App.OK || res.App.Component != "com.example.app/.Main" {
			t.Fatalf("launched=%v: %+v, %v", launched, res, err)
		}
		if fmt.Sprint(order) != "[boot app]" {
			t.Errorf("order %v", order)
		}
	}
}

// An app that is not there leaves the start a success.
func TestStartLaunchFailureKeepsTheStart(t *testing.T) {
	oldBoot, oldGuest := startBootedStep, appGuestOf
	defer func() { startBootedStep, appGuestOf = oldBoot, oldGuest }()
	startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		return &StartResult{Launched: true}, nil
	}
	f := &fakeApp{t: t, pmPath: adb.Result{Code: 1}}
	appGuestOf = func(*Manager, int) appGuest { return f.guest() }
	res, err := (&Manager{Log: logx.Nop()}).Start(context.Background(), 3, StartOptions{Launch: &AppTarget{Package: "com.example.missing"}})
	if err != nil || !res.Launched || res.App == nil || res.App.OK || res.App.Code != errs.AppNotInstalled {
		t.Fatalf("%+v, %v", res, err)
	}
}

// A bad name stops the call before anything is booted; a boot that fails has no app result.
func TestStartLaunchChecksBeforeBooting(t *testing.T) {
	oldBoot := startBootedStep
	defer func() { startBootedStep = oldBoot }()
	booted := 0
	startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		booted++
		return nil, errs.New(errs.LaunchFailed, "qemu exited")
	}
	m := &Manager{Log: logx.Nop()}
	if _, err := m.Start(context.Background(), 3, StartOptions{Launch: &AppTarget{Package: "com.x;reboot"}}); errs.CodeOf(err) != errs.InvalidArgument || booted != 0 {
		t.Fatalf("bad name: %v, boots %d", err, booted)
	}
	if _, err := m.Start(context.Background(), 3, StartOptions{Launch: &AppTarget{Package: "com.example.app", Activity: ".A$B"}}); errs.CodeOf(err) != errs.InvalidArgument || booted != 0 {
		t.Fatalf("bad activity: %v, boots %d", err, booted)
	}
	res, err := m.Start(context.Background(), 3, StartOptions{Launch: &AppTarget{Package: "com.example.app"}})
	if errs.CodeOf(err) != errs.LaunchFailed || res != nil || booted != 1 {
		t.Fatalf("failed boot: %+v, %v", res, err)
	}
}

// ==================== game_test.go ====================
func TestGameRejectsInvalidRequestsBeforeBoot(t *testing.T) {
	old := startBootedStep
	t.Cleanup(func() { startBootedStep = old })
	startBootedStep = func(*Manager, context.Context, int, StartOptions) (*StartResult, error) {
		t.Fatal("invalid game request reached boot")
		return nil, nil
	}
	m := &Manager{Log: logx.Nop()}
	target := &AppTarget{Package: "com.example.app"}
	for _, o := range []StartOptions{
		{Game: true, Window: true},
		{Game: true, Launch: target, Headless: true},
		{Game: true, Launch: target, Window: true, Headless: true},
		{Game: true, Window: true, Launch: &AppTarget{Package: "bad;exit"}},
		{WaitGame: true, Launch: target},
	} {
		if _, err := m.Start(t.Context(), 3, o); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("invalid game start %+v: %v", o, err)
		}
	}
}
