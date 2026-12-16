package emu

import (
	"fmt"
	"os"
	"path/filepath"

	"modavd/internal/guestpatch"
	"modavd/internal/playstore"
	"modavd/internal/root"
)

// All files go at the top level, not under system/: KernelSU must not
// auto-mount a copy without the checks in post-fs-data.
type nextLibrary struct {
	guestpatch.PlayLibrary
	data []byte
}

func nextLibraryPlan(opts guestpatch.Options) []nextLibrary {
	var plan []nextLibrary
	for _, p := range guestpatch.PlayLibraries(opts) {
		plan = append(plan, nextLibrary{PlayLibrary: p})
	}
	return plan
}

func (s nextModuleFiles) hasLibraries(libs []nextLibrary) bool {
	if len(s.libraries) != len(libs) {
		return false
	}
	for _, lib := range libs {
		if s.libraries[lib.Source.Name] != lib.FixSHA256 {
			return false
		}
	}
	return true
}

// Read the original from the read-only SDK image, not a possibly already
// mounted guest file. An unknown image or a bad optional file must not
// take down setup of the linker, cpuinfo or any other library.
func (m *Manager) prepareNextLibraries(i int, plan []nextLibrary) []nextLibrary {
	img := filepath.Join(m.Root.RuntimeSDK(), root.NextSystemImageTarget(), "system.img")
	var ready []nextLibrary
	for _, lib := range plan {
		data, err := buildNextLibrary(img, lib.PlayLibrary)
		if err != nil {
			m.Log.Warnf("实例 %d：跳过新引擎库补丁 %s：%v", i, lib.Source.Name, err)
			continue
		}
		lib.data = data
		ready = append(ready, lib)
	}
	return ready
}

func buildNextLibrary(img string, lib guestpatch.PlayLibrary) ([]byte, error) {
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
func (lib nextLibrary) bindCommand() string {
	return fmt.Sprintf(`bind_library %s %s %s %s || echo "<3>modavd: %s skipped or failed" > /dev/kmsg
`, lib.Source.Name, lib.GuestPath, lib.Source.SHA256, lib.FixSHA256, lib.Source.Name)
}

const nextBindLibrary = `
bind_library() {
  copy=$MODDIR/$1
  dst=$2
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
