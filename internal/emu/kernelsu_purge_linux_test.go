//go:build linux

package emu

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const purgeGuestTools = `#!/bin/sh
set -eu
tool=${0##*/}
printf '%s\n' "$tool" >> "$PURGE_TRACE"
loop=/dev/block/loop42
attachment=$PURGE_TRACE.attached

# A simulated mount can touch only the empty probe created by the script.
safe_probe() {
    [ "${1%/*}" = "$PURGE_ADB" ] && [ -d "$1" ] && [ ! -L "$1" ] || return 1
    case "${1##*/}" in .modavd-meta.*) ;; *) return 1 ;; esac
}

case "$tool" in
    tune2fs)
        [ "$#" -eq 2 ] && [ "$1" = -l ] && [ -f "$2" ] || exit 70
        printf 'Filesystem state:       %s\n' "${PURGE_FS_STATE:-clean}"
        printf 'Filesystem features:    %s ext_attr\n' "${PURGE_FS_FEATURE:-extent}"
        exit "${PURGE_TUNE_EXIT:-0}"
        ;;
    e2fsck)
        [ "$#" -eq 3 ] && [ "$1" = -f ] && [ "$2" = -n ] && [ -f "$3" ] || exit 70
        exit "${PURGE_FSCK_EXIT:-0}"
        ;;
    losetup)
        case "$1" in
            -f)
                [ "$#" -eq 4 ] && [ "$2" = -r ] && [ "$3" = -s ] && [ -f "$4" ] && [ ! -e "$attachment" ] || exit 70
                [ "${PURGE_ATTACH_EXIT:-0}" -eq 0 ] || exit "$PURGE_ATTACH_EXIT"
                : > "$attachment"
                printf '%s\n' "$loop"
                ;;
            -d)
                [ "$#" -eq 2 ] && [ "$2" = "$loop" ] && [ -f "$attachment" ] || exit 70
                if [ "${PURGE_DETACH_FAIL_ONCE:-0}" -eq 1 ] && [ ! -e "$PURGE_TRACE.detach-retry" ]; then
                    : > "$PURGE_TRACE.detach-retry"
                    exit 1
                fi
                rm "$attachment"
                ;;
            *) exit 70 ;;
        esac
        ;;
    mount)
        [ "$#" -eq 6 ] && [ "$1" = -t ] && [ "$2" = ext4 ] &&
            [ "$3" = -o ] && [ "$4" = ro,noload,nodev,nosuid,noexec ] &&
            [ "$5" = "$loop" ] && [ -f "$attachment" ] && safe_probe "$6" || exit 70
        [ "${PURGE_MOUNT_EXIT:-0}" -eq 0 ] || exit "$PURGE_MOUNT_EXIT"
        cp -R "$PURGE_IMAGE/." "$6/"
        ;;
    umount)
        [ "$#" -eq 2 ] && [ "$1" = -D ] && safe_probe "$2" || exit 70
        if [ "${PURGE_UMOUNT_FAIL_ONCE:-0}" -eq 1 ] && [ ! -e "$PURGE_TRACE.retry" ]; then
            : > "$PURGE_TRACE.retry"
            exit 1
        fi
        find "$2" -mindepth 1 -delete >/dev/null
        ;;
    *) exit 70 ;;
esac
`

func TestKernelSUGuestPurgeScript(t *testing.T) {
	const (
		checked = "tune2fs e2fsck losetup mount umount losetup"
		active  = "modules/meta-overlayfs"
		pending = "modules_update/meta-overlayfs"
	)
	for _, tc := range []struct {
		name       string
		guestFiles map[string]string
		imageFiles []string
		env        []string
		mountinfo  string
		staged     bool
		keep       bool
		trace      string
	}{
		{name: "empty bundle", trace: checked},
		{name: "pending bundle", staged: true, trace: checked},
		{name: "other installed module", guestFiles: map[string]string{"modules/user-module/file": "keep"}, keep: true},
		{name: "other pending module", guestFiles: map[string]string{"modules_update/user-module/file": "keep"}, keep: true},
		{name: "unknown module file", guestFiles: map[string]string{active + "/.unknown": "keep"}, keep: true, trace: checked},
		{name: "module filename is a newline", guestFiles: map[string]string{active + "/\n": "keep"}, keep: true},
		{name: "changed script", guestFiles: map[string]string{active + "/metamount.sh": "changed"}, keep: true},
		{name: "pending unknown files protect active bundle", guestFiles: map[string]string{pending + "/module.prop": "id=meta-overlayfs\n", pending + "/custom": "keep"}, keep: true, trace: checked},
		{name: "unexpected mount", mountinfo: "31 20 0:1 / /data/adb/modules/meta-overlayfs/mnt rw - ext4 disk rw\n", keep: true},
		{name: "image contains a module", imageFiles: []string{"user-module/system/file"}, keep: true, trace: checked},
		{name: "image filename is a newline", imageFiles: []string{"\n"}, keep: true, trace: checked},
		{name: "lost+found is not empty", imageFiles: []string{"lost+found/recovered"}, keep: true, trace: checked},
		{name: "superblock unreadable", env: []string{"PURGE_TUNE_EXIT=1"}, keep: true, trace: "tune2fs"},
		{name: "filesystem not clean", env: []string{"PURGE_FS_STATE=clean with errors"}, keep: true, trace: "tune2fs"},
		{name: "journal replay needed", env: []string{"PURGE_FS_FEATURE=needs_recovery"}, keep: true, trace: "tune2fs"},
		{name: "e2fsck fails", env: []string{"PURGE_FSCK_EXIT=4"}, keep: true, trace: "tune2fs e2fsck"},
		{name: "loop attach fails", env: []string{"PURGE_ATTACH_EXIT=1"}, keep: true, trace: "tune2fs e2fsck losetup"},
		{name: "mount fails and loop detaches", env: []string{"PURGE_MOUNT_EXIT=1"}, keep: true, trace: "tune2fs e2fsck losetup mount losetup"},
		{name: "unmount fails and cleanup retries", env: []string{"PURGE_UMOUNT_FAIL_ONCE=1"}, keep: true, trace: "tune2fs e2fsck losetup mount umount umount losetup"},
		{name: "detach fails and cleanup retries", env: []string{"PURGE_DETACH_FAIL_ONCE=1"}, keep: true, trace: checked + " losetup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			adb := filepath.Join(dir, "guest adb")
			image := filepath.Join(dir, "image fixture")
			tools := filepath.Join(dir, "disk tools")
			trace := filepath.Join(dir, "trace")
			mountinfo := filepath.Join(dir, "mountinfo")
			for _, p := range []string{
				filepath.Join(adb, "modules"),
				filepath.Join(adb, "modules_update"),
				filepath.Join(image, "lost+found"),
			} {
				if err := os.MkdirAll(p, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			module := active
			if tc.staged {
				module = pending
			}
			const properties = "id=meta-overlayfs\n"
			const mountScript = "#!/bin/sh\nexit 0\n"
			writePurgeFixture(t, filepath.Join(adb, module, "module.prop"), properties)
			writePurgeFixture(t, filepath.Join(adb, module, "metamount.sh"), mountScript)
			writePurgeFixture(t, filepath.Join(adb, module, "modules.img"), "test image")
			if err := os.Symlink(filepath.Join(adb, active), filepath.Join(adb, "metamodule")); err != nil {
				t.Fatal(err)
			}
			for path, contents := range tc.guestFiles {
				writePurgeFixture(t, filepath.Join(adb, path), contents)
			}
			for _, path := range tc.imageFiles {
				writePurgeFixture(t, filepath.Join(image, path), "keep")
			}
			for _, tool := range []string{"tune2fs", "e2fsck", "losetup", "mount", "umount"} {
				writePurgeFixture(t, filepath.Join(tools, tool), purgeGuestTools)
			}
			writePurgeFixture(t, mountinfo, tc.mountinfo)
			writePurgeFixture(t, trace, "")
			before := purgeGuestSnapshot(t, adb)

			// Adjust the guest paths and bundle fingerprints for the fixture. The
			// script still runs its real sha256sum, find, link and deletion checks.
			script := kernelSUGuestPurgeScript
			for _, change := range []struct {
				pattern, replacement string
			}{
				{`(?m)^adb=/data/adb$`, "adb=" + strings.ReplaceAll(importQuote(adb), "$", "$$")},
				{`/proc/self/mountinfo`, strings.ReplaceAll(importQuote(mountinfo), "$", "$$")},
				{`(same_file "\$1/module\.prop" )[0-9a-f]{64}`,
					fmt.Sprintf("${1}%x", sha256.Sum256([]byte(properties)))},
				{`(metamount\.sh\) digest=)[0-9a-f]{64}`,
					fmt.Sprintf("${1}%x", sha256.Sum256([]byte(mountScript)))},
			} {
				pattern := regexp.MustCompile(change.pattern)
				if len(pattern.FindAllStringIndex(script, -1)) != 1 {
					t.Fatalf("cannot isolate production script: expected one match for %q", change.pattern)
				}
				script = pattern.ReplaceAllString(script, change.replacement)
			}

			cmd := exec.Command("/bin/sh", "-c", script)
			cmd.Env = append(cmd.Environ(),
				"PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
				"LC_ALL=C", "PURGE_ADB="+adb, "PURGE_TRACE="+trace, "PURGE_IMAGE="+image,
				"PURGE_TUNE_EXIT=0", "PURGE_FS_STATE=clean", "PURGE_FS_FEATURE=extent",
				"PURGE_FSCK_EXIT=0", "PURGE_ATTACH_EXIT=0", "PURGE_MOUNT_EXIT=0", "PURGE_UMOUNT_FAIL_ONCE=0", "PURGE_DETACH_FAIL_ONCE=0")
			cmd.Env = append(cmd.Env, tc.env...)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("purge failed: %v\n%s", err, output)
			}
			after := purgeGuestSnapshot(t, adb)
			if tc.keep {
				if strings.TrimSpace(string(output)) != "meta-overlayfs-retained" {
					t.Errorf("expected retention marker, got %q", output)
				}
				if !maps.Equal(before, after) {
					t.Errorf("purge changed retained guest data:\nbefore: %v\nafter:  %v", before, after)
				}
			} else if len(after) != 0 || strings.TrimSpace(string(output)) != "" {
				t.Errorf("purge left guest data %v or output %q", after, output)
			}
			calls, err := os.ReadFile(trace)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(strings.Fields(string(calls)), " "); got != tc.trace {
				t.Errorf("disk calls = %q, want %q", got, tc.trace)
			}
			if _, err := os.Stat(trace + ".attached"); !os.IsNotExist(err) {
				t.Errorf("expected the probe loop device to be gone, stat: %v", err)
			}
		})
	}
}

func writePurgeFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
}

func purgeGuestSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			files[name] = "dir"
		case entry.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			files[name] = "link:" + target
		default:
			contents, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[name] = "file:" + string(contents)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
