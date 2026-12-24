package ksu

import (
	"fmt"
	"os"
	"path/filepath"

	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
	"modavd/internal/playstore"
	"modavd/internal/root"
)

// All files go at the top level, not under system/: KernelSU must not
// auto-mount a copy without the checks in post-fs-data.
type Library struct {
	guestpatch.PlayLibrary
	Data []byte
}

func NextLibraryPlan(opts guestpatch.Options) []Library {
	var plan []Library
	for _, p := range guestpatch.PlayLibraries(opts) {
		plan = append(plan, Library{PlayLibrary: p})
	}
	return plan
}

func (s ModuleFiles) HasLibraries(libs []Library) bool {
	if len(s.Libraries) != len(libs) {
		return false
	}
	for _, lib := range libs {
		if s.Libraries[lib.Source.Name] != lib.FixSHA256 {
			return false
		}
	}
	return true
}

// Read the original from the read-only SDK image, not a possibly already
// mounted guest file. An unknown image or a bad optional file must not
// take down setup of the linker, cpuinfo or any other library.
func (s Service) prepareNextLibraries(i int, plan []Library) []Library {
	img := filepath.Join(s.Root.RuntimeSDK(), root.NextSystemImageTarget(), "system.img")
	var ready []Library
	for _, lib := range plan {
		data, err := BuildNextLibrary(img, lib.PlayLibrary)
		if err != nil {
			s.Log.Warnf("实例 %d：跳过新引擎库补丁 %s：%v", i, lib.Source.Name, err)
			continue
		}
		lib.Data = data
		ready = append(ready, lib)
	}
	return ready
}

func BuildNextLibrary(img string, lib guestpatch.PlayLibrary) ([]byte, error) {
	dir, err := os.MkdirTemp("", "modavd-play-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = playstore.Extract(img, []playstore.File{lib.Source}, dir); err != nil {
		return nil, err
	}
	original, err := os.ReadFile(filepath.Join(dir, lib.Source.Name))
	if err != nil {
		return nil, err
	}
	return lib.Patch(original)
}

// Paths and digests here are compile-time profile values, never parsed
// from the guest. Keep the helper and all calls in post-fs-data only.
func (lib Library) BindCommand() string {
	return fmt.Sprintf(`bind_library %s %s %s %s || echo "<3>modavd: %s skipped or failed" > /dev/kmsg
`, lib.Source.Name, lib.GuestPath, lib.Source.SHA256, lib.FixSHA256, lib.Source.Name)
}

const NextBindLibrary = `
bind_library() {
  copy=$MODDIR/$1
  dst=$2
  # A boot that asked for Digitalis needs the unpatched original at this path.
  # The copy stays in the module, so switching translators never replaces it.
  case "$1 $(cat /proc/cmdline)" in
    libndk_translation.so*" ` + contract.NextDigitalisBootArg + `"*) return 0 ;;
  esac
  [ -f "$copy" ] && [ ! -L "$copy" ] && [ -f "$dst" ] && [ ! -L "$dst" ] || return 1
  # Only an unmounted, known original may be covered. Fail closed even
  # on an empty or unreadable mountinfo, not just a matching entry.
  awk -v p="$dst" '$5 == p { found=1 } END { exit (NR == 0 || found) }' /proc/self/mountinfo || return 1
  [ "$(sha256sum "$dst" | cut -d' ' -f1)" = "$3" ] &&
    [ "$(sha256sum "$copy" | cut -d' ' -f1)" = "$4" ] || return 1
  label=$(/system/bin/ls -Zd "$dst" | awk '{print $1}')
  case "$label" in u:object_r:*:s0) ;; *) return 1 ;; esac
  chown 0:0 "$copy" && chmod 0644 "$copy" && chcon "$label" "$copy" &&
    [ "$(/system/bin/ls -Zd "$copy" | awk '{print $1}')" = "$label" ] &&
    mount -o bind "$copy" "$dst" || return 1
  if [ "$(sha256sum "$dst" | cut -d' ' -f1)" != "$4" ]; then
    umount "$dst" || echo "<3>modavd: $1 rollback failed" > /dev/kmsg
    return 1
  fi
  echo "<6>modavd: $1 bind ok" > /dev/kmsg
}
`
