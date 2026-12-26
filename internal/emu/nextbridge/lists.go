package nextbridge

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
)

const (
	BootPrefix  = "androidboot.modavd.bridge."
	DefaultGame = "com.hypergryph.arknights"
	// A manager budget, not the mutable Android property limit. Leave room
	// for the other bootconfig entries and for the Windows command line.
	ListBytes = 1024

	LivePrefix = "debug.modavd.bridge"
	ChunkBytes = 90 // leave room for NUL even on short mutable properties
)

type Lists [3]string

var ListNames = [...]string{"games", "nosigsegv", "chain"}

// Both the cold boot and a live replacement carry all three lists, never deltas. The launcher
// quotes each value in bootconfig without escaping it. Only validated package
// names, commas and the explicit empty sentinel (as in the environment) can
// cross this boundary. Auto uses the independently curated Next game; the two
// optimization lists remain empty by default and never inherit Classic defaults.
func EncodeLists(s *instsettings.Settings) (Lists, error) {
	var lists Lists
	for i, list := range []struct {
		key      string
		packages []string
	}{
		{instsettings.KeyBridgeGames, s.BridgeGames},
		{instsettings.KeyNDKFastSigsegv, s.NDKFastSigsegv},
		{instsettings.KeyNDKDirectChain, s.NDKDirectChain},
	} {
		value := "0"
		if s.Source(list.key) == instsettings.Auto {
			list.packages = nil
			if list.key == instsettings.KeyBridgeGames && !s.Unreadable() && !s.Invalid(list.key) {
				list.packages = []string{DefaultGame}
			}
		}
		if len(list.packages) != 0 {
			size := len(list.packages) - 1 // commas
			for _, name := range list.packages {
				if !instsettings.ValidPackage(name) {
					return Lists{}, errs.New(errs.InvalidArgument, "执行桥应用名单含有无效的应用包名").WithOutput(list.key)
				}
				size += len(name)
				if size > ListBytes {
					return Lists{}, errs.Newf(errs.InvalidArgument, "执行桥应用名单超过 %d 字节，请缩短名单", ListBytes).WithOutput(list.key)
				}
			}
			value = strings.Join(list.packages, ",")
		}
		lists[i] = value
	}
	return lists, nil
}

func BootArgs(s *instsettings.Settings) ([]string, error) {
	lists, err := EncodeLists(s)
	if err != nil {
		return nil, err
	}
	var args []string
	for i, value := range lists {
		args = append(args, "-append-userspace-opt", BootPrefix+ListNames[i]+"="+value)
	}
	return args, nil
}

// AddBootArgs uses Start's decision (capability, instance setting and NoBridge)
// and this boot's resolved settings. Do this after the manager has logged its
// plan, so its log never includes the user's package lists. Only the Play
// KernelSU ramdisk can consume them. Launcher options belong before any -qemu
// passthrough, not among the device arguments.
func AddBootArgs(args []string, inst *avd.Instance, wanted bool, s *instsettings.Settings) ([]string, error) {
	if !wanted || !inst.NextPlay() || s.NextKernelSU == "off" {
		return args, nil
	}
	at := slices.Index(args, "-qemu")
	if at < 0 {
		at = len(args)
	}
	if !slices.Contains(args[:at], "-ramdisk") {
		return args, nil
	}
	extra, err := BootArgs(s)
	if err != nil {
		return args, err
	}
	return slices.Insert(args, at, extra...), nil
}

// Only a deliberate adoption of an already running Next Play instance. The
// start lock serializes writers; a watch, a cold launch or a disabled feature
// must not send an extra guest command. The current boot ID is checked again
// before publishing, so a restarted guest keeps its own baseline.
//
// PinnedPair names the two pinned bridge files the probe must verify.
type PinnedFile struct {
	Name   string
	SHA256 string
}

type PinnedPair struct {
	Shim PinnedFile
	Gate PinnedFile
}

// ProbeScript probes only the pinned reader pair and a complete boot request.
// Properties use the existing r08 debug_prop label, never su, resetprop or persist.*.
func ProbeScript(p PinnedPair) string {
	return `set -e
[ "$(getenforce)" = Enforcing ]
[ "$(getprop sys.boot_completed)" = 1 ]
[ "$(getprop ro.dalvik.vm.native.bridge)" = libmodavd_bridge.so ]
[ "$(getprop -Z debug.modavd.bridge.current)" = u:object_r:debug_prop:s0 ]
check() {
  digest=$(sha256sum "/system/lib64/$1")
  [ "${digest%% *}" = "$2" ]
}
check ` + p.Shim.Name + " " + p.Shim.SHA256 + `
check ` + p.Gate.Name + " " + p.Gate.SHA256 + `
cat /proc/sys/kernel/random/boot_id
getprop ro.boot.modavd.bridge.games
getprop ro.boot.modavd.bridge.nosigsegv
getprop ro.boot.modavd.bridge.chain
getprop debug.modavd.bridge.current
echo ok`
}

func ValidCSV(value string) bool {
	if value == "0" {
		return true
	}
	if len(value) == 0 || len(value) > ListBytes {
		return false
	}
	for name := range strings.SplitSeq(value, ",") {
		if !instsettings.ValidPackage(name) {
			return false
		}
	}
	return true
}

// Both readers and writers use a fixed, canonical 27-byte marker. FNV-1a
// covers each complete list including the NUL separator. This is a consistency
// check, not authentication: only the guest property service authorizes writes.
func (lists Lists) Marker(bank byte) string {
	h := fnv.New64a()
	for _, value := range lists {
		h.Write([]byte(value))
		h.Write([]byte{0})
	}
	return fmt.Sprintf("1%c%03x%03x%03x%016x", bank, len(lists[0]), len(lists[1]), len(lists[2]), h.Sum64())
}

func ValidMarker(s string) bool {
	if len(s) != 27 || s[0] != '1' || (s[1] != 'a' && s[1] != 'b') ||
		strings.Trim(s[2:], "0123456789abcdef") != "" {
		return false
	}
	for i := 2; i < 11; i += 3 {
		n, err := strconv.ParseUint(s[i:i+3], 16, 16)
		if err != nil || n == 0 || n > ListBytes {
			return false
		}
	}
	return true
}

// Every interpolated word is either constant, a UUID, a validated commit
// marker or a fragment of a validated package CSV (letters, digits, _ . ,).
// Nothing read from a guest is ever evaluated. Each list is split on the host,
// so the guest needs neither byte-counting tools nor a per-package property.
func (lists Lists) Script(bootID, old string) string {
	bank := byte('a')
	if old != "" && old[1] == 'a' {
		bank = 'b'
	}
	verifyOnly := old != "" && lists.Marker(old[1]) == old
	if verifyOnly {
		bank = old[1]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "p=%s\nid=%s\nold='%s'\n", LivePrefix, bootID, old)
	b.WriteString(`guard() {
  v=$(getprop "$p.current") && [ "$v" = "$old" ] &&
  boot=$(cat /proc/sys/kernel/random/boot_id) && [ "$boot" = "$id" ] &&
  [ "$(getprop ro.dalvik.vm.native.bridge)" = libmodavd_bridge.so ] &&
  [ "$(getprop -Z "$p.current")" = u:object_r:debug_prop:s0 ] &&
  [ "$(getenforce)" = Enforcing ] || exit 1
}
put() {
`)
	if !verifyOnly {
		b.WriteString("  setprop \"$1\" \"$2\" || exit 1\n")
	}
	b.WriteString(`  got=$(getprop "$1") && [ "$got" = "$2" ] || exit 1
}
stage() {
  key=$1; shift; i=0
  for part do
    put "$key.$i" "$part"
    i=$((i+1))
  done
}
guard
`)
	for i, value := range lists {
		fmt.Fprintf(&b, "stage $p.%c.%s", bank, ListNames[i])
		for len(value) > 0 {
			n := min(len(value), ChunkBytes)
			b.WriteByte(' ')
			b.WriteString(value[:n])
			value = value[n:]
		}
		b.WriteByte('\n')
	}
	b.WriteString("guard\n")
	if !verifyOnly {
		fmt.Fprintf(&b, "put $p.current %s\n", lists.Marker(bank))
	}
	b.WriteString("echo ok")
	return b.String()
}

func SyncLists(settings *instsettings.Settings, bootID string, run func(string) adb.Result, pair PinnedPair) bool {
	want, err := EncodeLists(settings)
	if err != nil || !contract.IsBootID(bootID) {
		return false
	}
	r := run(ProbeScript(pair))
	lines := strings.Split(strings.ReplaceAll(r.Out, "\r\n", "\n"), "\n")
	if r.Code != 0 || len(lines) != 6 || lines[0] != bootID || lines[5] != "ok" {
		return false
	}
	boot := Lists(lines[1:4])
	for _, list := range boot {
		if !ValidCSV(list) {
			return false
		}
	}
	old := lines[4]
	if old != "" && !ValidMarker(old) {
		return false
	}
	if old == "" && boot == want {
		return true
	}
	script := want.Script(bootID, old)
	if len(script) > 4000 { // keep even the largest shell service request under 4 KiB
		return false
	}
	r = run(script)
	return r.Code == 0 && r.Out == "ok"
}

// Verified interprets a completed ProbeScript reply. A baseline requires the
// exact lists and the empty first-boot marker; without one, a valid existing
// marker is accepted.
func Verified(r adb.Result, bootID string, baseline *Lists) bool {
	lines := strings.Split(strings.ReplaceAll(r.Out, "\r\n", "\n"), "\n")
	if r.Code != 0 || len(lines) != 6 || !contract.IsBootID(bootID) || lines[0] != bootID || lines[5] != "ok" {
		return false
	}
	lists := Lists(lines[1:4])
	for _, list := range lists {
		if !ValidCSV(list) {
			return false
		}
	}
	if baseline != nil {
		return *baseline == lists && lines[4] == ""
	}
	return lines[4] == "" || ValidMarker(lines[4])
}
