package ksu

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
)

// DigitalisRelease pins one component build by the hash of its SHA256SUMS.
type DigitalisRelease struct {
	Digest, Version string
}

// WindowsDigitalis is the build in engine-next\digitalis of the Windows
// package, the same one as on Linux. A different digest is also what makes an
// instance that fell back to Google try again.
var WindowsDigitalis = DigitalisRelease{Digest: DigitalisDigest, Version: "1.1.0"}

// ErrNoDigitalis: this package carries no component at all (not a broken one).
var ErrNoDigitalis = errors.New("Digitalis is not part of this package")

const (
	playDigitalisStarting = ".digitalis-starting"
	playDigitalisResult   = ".digitalis-result"
	playDigitalisLive     = NextModuleDir + digitalisSuffix
	playDigitalisPending  = NextUpdateDir + digitalisSuffix
	playDigitalisEntry    = "libberberis_arm64.so"
	// 1 is the Linux module, whose hook refuses to run beside modavd.
	playDigitalisVersion = "2"
)

//go:embed digitalis_play_postfs.sh
var playDigitalisPostFS string

// Only a completed boot that really runs Digitalis clears the marker. The
// manager clears it as well once it has checked zygote.
const playDigitalisCompleted = `#!/system/bin/sh
MODDIR=${0%/*}
if [ "$(getprop sys.boot_completed)" = 1 ] &&
    [ "$(getprop ro.dalvik.vm.native.bridge)" = ` + playDigitalisEntry + ` ] &&
    [ -d "$MODDIR/` + playDigitalisStarting + `" ]; then
  rmdir "$MODDIR/` + playDigitalisStarting + `" && { fsync "$MODDIR" 2>/dev/null || sync; }
fi
exit 0
`

// PlayDigitalis is a verified component for the Windows Play module.
type PlayDigitalis struct {
	DigitalisRelease
	bundle digitalisBundle
}

// PlayDigitalisDir is where the package keeps the component.
func PlayDigitalisDir(engineDir string) string { return filepath.Join(engineDir, "digitalis") }

// LoadPlayDigitalis verifies every listed file in dir against release.
func LoadPlayDigitalis(dir string, release DigitalisRelease) (*PlayDigitalis, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoDigitalis
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("the Digitalis component is not a directory")
	}
	bundle, err := loadDigitalis(dir, release.Digest)
	if err != nil {
		return nil, err
	}
	return &PlayDigitalis{release, bundle}, nil
}

func (d *PlayDigitalis) moduleFiles() []ModuleFile {
	prop := "id=" + NextModuleID + digitalisSuffix + "\nname=ModAVD Digitalis ARM64\nversion=" + d.Version +
		"\nversionCode=" + playDigitalisVersion + "\nauthor=ModAVD\ndescription=ARM64 translator for Android 17 Google Play\n"
	script := strings.NewReplacer(
		"@DIGEST@", d.Digest, "@BOOTARG@", contract.NextDigitalisBootArg,
		"@RUNNERFILE@", digitalisRunner, "@RUNNER@", stockRunner,
		"@LIBRARY_SHA@", d.bundle.library, "@RUNNER_SHA@", d.bundle.runner,
		"@STARTING@", playDigitalisStarting, "@RESULT@", playDigitalisResult,
	).Replace(playDigitalisPostFS)
	return []ModuleFile{
		{"module.prop", []byte(prop)},
		{"post-fs-data.sh", []byte(script)},
		{"boot-completed.sh", []byte(playDigitalisCompleted)},
	}
}

func (d *PlayDigitalis) archive() ([]byte, error) {
	return zipNextFiles(append(d.moduleFiles(), d.bundle.files...))
}

// ID names this component together with this version of the module scripts.
func (d *PlayDigitalis) ID() string {
	var all []byte
	for _, f := range d.moduleFiles() {
		all = append(all, f.Data...)
	}
	return guestpatch.SHA256Hex(append(all, d.Digest...))
}

// sums identify an installed module. The hook checks the payload itself.
func (d *PlayDigitalis) sums() map[string]string {
	out := map[string]string{"payload/SHA256SUMS": d.Digest}
	for _, f := range d.moduleFiles() {
		out[f.Name] = guestpatch.SHA256Hex(f.Data)
	}
	return out
}

// One round trip. The marker and the result belong to the live module; the
// boot ID keeps an earlier boot's result from being read as this one's.
func (d *PlayDigitalis) probe() string {
	return `su 0 sh -c '
test -x /data/adb/ksud || { echo missing; exit 0; }
echo installed
for dir in ` + playDigitalisLive + ` ` + playDigitalisPending + `; do
  test -d "$dir" || continue
  echo "dir=$dir"
  test ! -e "$dir/disable" || echo disabled
  test ! -e "$dir/remove" || echo removed
  (cd "$dir" && sha256sum module.prop post-fs-data.sh boot-completed.sh payload/SHA256SUMS 2>/dev/null)
done
echo zygote
case " $(cat /proc/cmdline) " in *" ` + contract.NextDigitalisBootArg + d.Digest + ` "*) echo requested ;; esac
echo "boot=$(cat /proc/sys/kernel/random/boot_id)"
echo "entry=$(getprop ro.dalvik.vm.native.bridge)"
test ! -d ` + playDigitalisLive + `/` + playDigitalisStarting + ` || echo starting
echo "result=$(cat ` + playDigitalisLive + `/` + playDigitalisResult + ` 2>/dev/null)"
set -- $(pidof zygote64)
if test -n "$1"; then
  ! grep -q "/libberberis_arm64[.]so" "/proc/$1/maps" || echo mapped=digitalis
  ! grep -q "/libndk_translation[.]so" "/proc/$1/maps" || echo mapped=google
  (cd "/proc/$1/root" && sha256sum ` + digitalisLibrary + ` .` + stockRunner + ` 2>/dev/null)
fi
echo end'`
}

// PlayDigitalisState is what one probe saw on the running guest.
type PlayDigitalisState struct {
	Root      bool   // KernelSU answers
	Disabled  bool   // the user turned the live module off or removed it
	Current   bool   // the live module is this component
	Previous  bool   // the live payload is the previously verified component
	Staged    bool   // the queued replacement is this component
	Requested bool   // this boot carried this component's boot argument
	Entry     string // the native bridge property
	Result    string // the hook's words for this boot, "" when it left none
	Starting  bool   // the unfinished-boot marker is still there
	Active    bool   // zygote runs exactly this library and runner, and not Google's
}

// Selected: the boot picked Digitalis, whether or not it checked out.
func (s PlayDigitalisState) Selected() bool { return s.Entry == playDigitalisEntry }

// Probe checks the live component against its own library and runner hashes.
// An error means an incomplete reply, never that a file is missing.
func (d *PlayDigitalis) Probe(g GuestIO, previous *verifiedDigitalis) (PlayDigitalisState, error) {
	var s PlayDigitalisState
	res := g.shell(d.probe(), 0)
	if res.Code == 127 || res.Code == 0 && strings.TrimSpace(res.Out) == "missing" {
		return s, nil // before the KernelSU bootstrap
	}
	const zygote = "zygote"
	var at, boot, result string
	var mapped []string
	ended := false
	files := map[string]map[string]string{}
	for _, line := range contract.OutputLines(res.Out) {
		line = strings.TrimSpace(line)
		key, value, _ := strings.Cut(line, "=")
		switch {
		case line == "installed":
			s.Root = true
		case line == zygote:
			at = zygote
			files[at] = map[string]string{}
		case line == "end":
			ended = true
		case line == "requested":
			s.Requested = true
		case line == "starting":
			s.Starting = true
		case line == "disabled" || line == "removed":
			s.Disabled = s.Disabled || at == playDigitalisLive
		case key == "dir":
			at = value
			files[at] = map[string]string{}
		case key == "boot":
			boot = value
		case key == "entry":
			s.Entry = value
		case key == "result":
			result = value
		case key == "mapped":
			mapped = append(mapped, value)
		default:
			if f := strings.Fields(line); len(f) == 2 && files[at] != nil {
				files[at][strings.TrimPrefix(f[1], "*")] = f[0]
			}
		}
	}
	if res.Code != 0 || !s.Root || !ended || boot == "" || s.Entry == "" {
		return s, fmt.Errorf("cannot read the Digitalis state: %s", contract.Tail(res.Out, 200))
	}
	want := d.sums()
	same := func(dir string) bool {
		for name, sum := range want {
			if files[dir][name] != sum {
				return false
			}
		}
		return true
	}
	s.Current, s.Staged = same(playDigitalisLive), same(playDigitalisPending)
	if id, words, ok := strings.Cut(result, " "); ok && id == boot {
		s.Result = words
	}
	library, runner := d.bundle.library, d.bundle.runner
	if previous != nil && files[playDigitalisLive]["payload/SHA256SUMS"] == previous.Digest {
		s.Previous = true
		library, runner = previous.Library, previous.Runner
	}
	s.Active = s.Selected() && len(mapped) == 1 && mapped[0] == "digitalis" &&
		files[zygote][digitalisLibrary] == library && files[zygote]["."+stockRunner] == runner
	return s, nil
}

// Install stages the module for the next cold boot. daemon bootstraps
// KernelSU where it does not answer yet, as for the modavd module.
func (d *PlayDigitalis) Install(g GuestIO, daemon []byte, trace Trace) error {
	data, err := d.archive()
	if err != nil {
		return err
	}
	_, err = InstallNextModule(g, daemon, data, trace)
	return err
}

// ClearStarting drops the unfinished-boot marker. Call it only after the
// outcome is on the host's disk (or the boot was verified): until then the
// marker is what keeps the next cold boot on Google.
func ClearStarting(g GuestIO) bool {
	const marker = playDigitalisLive + "/" + playDigitalisStarting
	return g.shell(`su 0 sh -c 'test ! -d `+marker+` || rmdir `+marker+`'`, 0).Code == 0
}
