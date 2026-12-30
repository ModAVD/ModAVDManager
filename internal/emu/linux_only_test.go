//go:build linux

// 合并自：kernelsu_purge_linux_test.go、platform_linux_test.go、stock_profile_linux_test.go

package emu

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"modavd/internal/avd"
	"modavd/internal/emu/hostlaunch"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/precheck"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// ==================== kernelsu_purge_linux_test.go ====================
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
        if [ "${PURGE_BUNDLED:-0}" -eq 1 ]; then
            printf '%s\n' \
                'Filesystem features:    ext_attr dir_index filetype extent sparse_super large_file huge_file uninit_bg dir_nlink extra_isize' \
                'First block:            0' 'Block size:             4096' 'Blocks per group:       32768' \
                'Inode size:             256' 'First inode:            11' 'Inode count:            131072' \
                'Block count:            524288' 'Free inodes:            131061'
        else
            printf 'Filesystem features:    %s ext_attr\n' "${PURGE_FS_FEATURE:-extent}"
        fi
        exit "${PURGE_TUNE_EXIT:-0}"
        ;;
    e2fsck)
        [ "$#" -eq 3 ] && [ "$1" = -f ] && [ "$2" = -n ] && [ -f "$3" ] || exit 70
        if [ "${PURGE_IMAGE_CHANGED:-0}" -eq 1 ]; then
            touch -m -t 200001010000 "$3"
        fi
        exit "${PURGE_FSCK_EXIT:-0}"
        ;;
    losetup)
        case "$1" in
            -j)
                [ "$#" -eq 2 ] && [ -f "$2" ] || exit 70
                if [ "${PURGE_IMAGE_ATTACHED:-0}" -eq 1 ]; then
                    printf '%s\n' "$loop"
                fi
                ;;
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
		checked  = "tune2fs e2fsck losetup mount umount losetup"
		readOnly = "tune2fs e2fsck losetup"
		fallback = readOnly + " losetup mount umount losetup"
		active   = "modules/meta-overlayfs"
		pending  = "modules_update/meta-overlayfs"
	)
	for _, tc := range []struct {
		name       string
		guestFiles map[string]string
		imageFiles []string
		env        []string
		mountinfo  string
		staged     bool
		rawImage   string
		keep       bool
		trace      string
	}{
		{name: "empty bundle", trace: checked},
		{name: "pending bundle", staged: true, trace: checked},
		{name: "default image is empty without mounting", rawImage: "empty", trace: readOnly},
		{name: "alternate directory records verified by mount", rawImage: "changed root", trace: fallback},
		{name: "default image with a changed root record", rawImage: "changed root", imageFiles: []string{"unexpected"}, keep: true, trace: fallback},
		{name: "default image with a recovery file", rawImage: "recovered file", imageFiles: []string{"lost+found/recovered"}, keep: true, trace: fallback},
		{name: "alternate directory records with a failed mount", rawImage: "changed root", env: []string{"PURGE_MOUNT_EXIT=1"}, keep: true, trace: readOnly + " losetup mount losetup"},
		{name: "default image attached to a loop", rawImage: "empty", env: []string{"PURGE_IMAGE_ATTACHED=1"}, keep: true, trace: readOnly},
		{name: "image changed during verification", rawImage: "changed root", env: []string{"PURGE_IMAGE_CHANGED=1"}, keep: true, trace: readOnly},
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
			moduleImage := filepath.Join(adb, module, "modules.img")
			if tc.rawImage == "" {
				writePurgeFixture(t, moduleImage, "test image")
			} else {
				writePurgeExt4Fixture(t, moduleImage, tc.rawImage)
			}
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
				{`2147483648`, "40960"},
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
			if tc.rawImage != "" {
				cmd.Env = append(cmd.Env, "PURGE_BUNDLED=1")
			}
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

// Use real directory bytes and od with an abbreviated image. The disk tools
// supply the checked superblock geometry, and the script uses the fixture size.
func writePurgeExt4Fixture(t *testing.T, path, layout string) {
	t.Helper()
	const blockSize = 4096
	const tableBlock = 2
	const rootBlock = 4
	const foundBlock = 6
	image := make([]byte, 10*blockSize)
	binary.LittleEndian.PutUint32(image[blockSize+8:], tableBlock)
	for _, dir := range []struct{ inode, block, blocks int }{
		{2, rootBlock, 1},
		{11, foundBlock, 4},
	} {
		inode := image[tableBlock*blockSize+(dir.inode-1)*256:]
		binary.LittleEndian.PutUint32(inode[0:], 0x4000)
		binary.LittleEndian.PutUint32(inode[4:], uint32(dir.blocks*blockSize))
		binary.LittleEndian.PutUint32(inode[32:], 0x80000)
		binary.LittleEndian.PutUint32(inode[40:], 0x0001f30a)
		binary.LittleEndian.PutUint32(inode[44:], 4)
		binary.LittleEndian.PutUint32(inode[56:], uint32(dir.blocks))
		binary.LittleEndian.PutUint32(inode[60:], uint32(dir.block))
	}
	for offset, data := range map[int]string{
		rootBlock * blockSize:  "020000000c0001022e000000020000000c0002022e2e00000b000000e80f0a026c6f73742b666f756e64",
		foundBlock * blockSize: "0b0000000c0001022e00000002000000f40f02022e2e",
		7 * blockSize:          "0000000000100000",
		8 * blockSize:          "0000000000100000",
		9 * blockSize:          "0000000000100000",
	} {
		if _, err := hex.Decode(image[offset:], []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	switch layout {
	case "changed root":
		image[rootBlock*blockSize+32] = 'x'
	case "recovered file":
		image[7*blockSize] = 12
	}
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatal(err)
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

// ==================== platform_linux_test.go ====================
func TestLinuxSDKPreflight(t *testing.T) {
	if _, failed := precheck.FirstBlockingFailure([]CheckItem{{ID: "disk", Blocking: true}}); !failed {
		t.Fatal("unknown free space permitted a boot")
	}
	const usable = "KVM (version 12) is installed and usable."
	for _, tc := range []struct {
		exit   int
		output string
		ready  bool
	}{
		{0, "accel:\n0\n" + usable + "\naccel", true},
		{0, "KVM is installed and usable", true},
		{1, usable, false},
		{0, "accel:\n1\n" + usable + "\naccel", false},
		{0, "KVM is not usable.", false},
		{0, "WHPX is installed and usable", false},
	} {
		if got := precheck.ParseAccelCheck(tc.exit, tc.output); got.OK != tc.ready {
			t.Errorf("exit %d, %q: %+v", tc.exit, tc.output, got)
		}
	}
	if !root.OfficialEmulatorVersionSupported("37.3.10") || !root.OfficialEmulatorVersionSupported("37.3.10.0") || root.OfficialEmulatorVersionSupported("37.2.13") || root.OfficialEmulatorVersionSupported("") {
		t.Fatal("unexpected Linux emulator revision")
	}
}

func TestLinuxStopRequiresProcessView(t *testing.T) {
	m := bootTestManager(t)
	i := 1
	if _, err := m.Create(t.Context(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	t.Run("unavailable", func(t *testing.T) {
		failure := errs.Wrap(errs.Unsupported, os.ErrPermission, "test: proc unavailable")
		injectQemuSnapshotError(t, failure)
		if res, err := m.Stop(t.Context(), i, StopOptions{}); res != nil || !errors.Is(err, failure) {
			t.Fatalf("stop without process view: %+v, %v", res, err)
		}
		if targets, err := m.StopTargets(t.Context()); targets != nil || !errors.Is(err, failure) {
			t.Fatalf("stop --all without process view: %v, %v", targets, err)
		}
	})
	t.Run("empty", func(t *testing.T) {
		injectQemuSnapshotError(t, nil)
		if res, err := m.Stop(t.Context(), i, StopOptions{}); err != nil || res == nil || res.Method != "already_offline" {
			t.Fatalf("offline stop: %+v, %v", res, err)
		}
		if targets, err := m.StopTargets(t.Context()); err != nil || len(targets) != 0 {
			t.Fatalf("offline stop --all: %v, %v", targets, err)
		}
	})
}

func TestLinuxNextSettings(t *testing.T) {
	m := bootTestManager(t)
	if got := m.RootInfo().ManualSDKAdvice; got != root.LinuxSDKAdvice {
		t.Fatalf("SDK advice: %q", got)
	}
	i := 1
	if _, err := m.Create(t.Context(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	opts, err := m.DeviceOptions(t.Context(), i)
	if err != nil || opts.ProfileAvailable {
		t.Fatalf("device options: %+v %v", opts, err)
	}
	id := avd.DeviceProfiles()[0].ID
	if _, err := m.Update(t.Context(), i, UpdateRequest{DeviceProfile: &id}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("set profile: %v", err)
	}
	in, err := m.instance(i)
	if err != nil || in.DeviceProfile() != avd.DefaultDeviceProfile {
		t.Fatalf("profile changed after rejection: %v", err)
	}
	// A profile saved elsewhere may still be reset.
	in.Config.Set("modavd.deviceProfile", id)
	if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
		t.Fatal(err)
	}
	reset := avd.DefaultDeviceProfile
	if _, err := m.Update(t.Context(), i, UpdateRequest{DeviceProfile: &reset}); err != nil {
		t.Fatal(err)
	}
	in, err = m.instance(i)
	if err != nil || in.DeviceProfile() != reset {
		t.Fatalf("reset did not persist: %v", err)
	}
}

func TestLinuxNextTranslatorSetting(t *testing.T) {
	m := bootTestManager(t)
	i := 1
	if _, err := m.Create(t.Context(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"google", "digitalis", "auto"} {
		res, err := m.Update(t.Context(), i, UpdateRequest{NextTranslator: &value})
		if err != nil || res.Applied["next_translator"] != value || res.Instance.Config.NextTranslator != value || res.Instance.Translator != nil {
			t.Fatalf("setting %q: %+v, %v", value, res, err)
		}
	}
	bad := "other"
	if _, err := m.Update(t.Context(), i, UpdateRequest{NextTranslator: &bad}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatal(err)
	}
}

// TestLinuxNextGraphicsBackend: opengl needs the KernelSU files, vulkan never does, and neither the names nor a refused
// request are lost on the way.
func TestLinuxNextGraphicsBackend(t *testing.T) {
	m := bootTestManager(t)
	i := 1
	if _, err := m.Create(t.Context(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	opengl, vulkan, metal := engine.GraphicsOpenGL, engine.GraphicsVulkan, "metal"
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	info := func() InstanceInfo { return m.instanceInfo(t.Context(), in, nil, nil) }
	if got := info(); got.Config.GraphicsBackend != vulkan || got.GpuMode != "host" {
		t.Fatalf("default: %q, %q", got.Config.GraphicsBackend, got.GpuMode)
	}
	if opts, err := m.DeviceOptions(t.Context(), i); err != nil || opts.OpenGLAvailable {
		t.Fatalf("without KernelSU: %+v %v", opts, err)
	}
	if _, err := m.Update(t.Context(), i, UpdateRequest{GraphicsBackend: &opengl}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("opengl without KernelSU: %v", err)
	}
	if _, err := m.Update(t.Context(), i, UpdateRequest{GraphicsBackend: &metal}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("unknown backend: %v", err)
	}
	// An instance of 0.61.x that has opengl shows it and can go back.
	in.Config.Set("modavd.graphicsBackend", opengl)
	if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
		t.Fatal(err)
	}
	// Its renderer was read before the choice was recorded, so it may be the one of Vulkan.
	if err := writeInitMetaFixture(m.Root, i, true, "pixel", "GLES: x", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	if got := info(); got.Config.GraphicsBackend != opengl || !got.RendererStale {
		t.Fatalf("0.61.x: %q, stale %t", got.Config.GraphicsBackend, got.RendererStale)
	}
	res, err := m.Update(t.Context(), i, UpdateRequest{GraphicsBackend: &vulkan})
	if err != nil || res.Applied["graphics_backend"] != vulkan || res.Instance.Config.GraphicsBackend != vulkan {
		t.Fatalf("back to vulkan: %+v %v", res, err)
	}
	if in, err = m.instance(i); err != nil {
		t.Fatal(err)
	}
	if _, left := in.Config.Get("modavd.graphicsBackend"); left {
		t.Fatal("the old key is still there")
	}
	// Software rendering has no choice, and refuses one.
	if err := instsettings.Save(in.Dir, in.Engine, [][2]string{{instsettings.KeyNextRenderMode, "software"}}); err != nil {
		t.Fatal(err)
	}
	if got := info(); got.Config.GraphicsBackend != "" || got.GpuMode != "software" {
		t.Fatalf("software: %q, %q", got.Config.GraphicsBackend, got.GpuMode)
	}
	if _, err := m.Update(t.Context(), i, UpdateRequest{GraphicsBackend: &vulkan}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatalf("a backend with software rendering: %v", err)
	}
}

// TestLaunchGraphics: a chosen OpenGL is left out without its module. The advice to look at next_kernelsu is not given
// where KernelSU was withheld because it would panic the guest (ModAVD/ModAVD#1045).
func TestLaunchGraphics(t *testing.T) {
	in := &avd.Instance{Index: 1, Name: "mas_1", Dir: t.TempDir(), Engine: engine.Next, Config: avd.NewIni()}
	in.Config.Set("image.sysdir.1", "system-images/android-37.0/google_apis_playstore/x86_64/")
	in.Config.Set("hw.gpu.mode", "host")
	for _, tc := range []struct {
		choice string
		stock  ksu.StockModules
		want   string
		warns  bool
	}{
		{engine.GraphicsOpenGL, ksu.StockModules{OpenGL: true}, engine.GraphicsOpenGL, false},
		{engine.GraphicsOpenGL, ksu.StockModules{}, "", true},
		{engine.GraphicsOpenGL, ksu.StockModules{Withheld: true}, "", false},
		{engine.GraphicsVulkan, ksu.StockModules{Withheld: true}, engine.GraphicsVulkan, false},
		{engine.GraphicsVulkan, ksu.StockModules{}, engine.GraphicsVulkan, false},
	} {
		if err := os.WriteFile(instsettings.Path(in.Dir), []byte("[emulator]\nnext_graphics_backend = '"+tc.choice+"'\n"), 0600); err != nil {
			t.Fatal(err)
		}
		settings, _ := instsettings.Load(in.Dir, nil)
		warned := false
		m := &Manager{Log: logx.New(func(level logx.Level, _ string) { warned = warned || level == logx.Warn })}
		if got := m.launchGraphics(in, settings, tc.stock); got != tc.want || warned != tc.warns {
			t.Errorf("%s with %+v: %q, warned %t", tc.choice, tc.stock, got, warned)
		}
	}
}

func TestLinuxNextGPU(t *testing.T) {
	in := &avd.Instance{Name: "mas_1", Engine: engine.Next, Config: avd.NewIni()}
	for _, headless := range []bool{true, false} {
		for _, mode := range []string{"host", "software", "auto", ""} {
			args, err := launchArgsFor(engine.Next, in, 20010, 4096, hostlaunch.ArgsOptions{GPUMode: mode, Headless: headless})
			if mode == "" || mode == "auto" {
				if errs.CodeOf(err) != errs.Unsupported || args != nil {
					t.Fatalf("invalid GPU %q: %v %v", mode, args, err)
				}
				continue
			}
			idx := slices.Index(args, "-gpu")
			if err != nil || idx < 0 || idx+1 >= len(args) || args[idx+1] != mode || !slices.Contains(args, "-no-window") {
				t.Fatalf("gpu=%s headless=%v: %v %v", mode, headless, args, err)
			}
		}
	}
}

// ==================== stock_profile_linux_test.go ====================
func TestStockProfileUnavailableWithoutVerifiedFiles(t *testing.T) {
	m := bootTestManager(t)
	i := 1
	if _, err := m.Create(t.Context(), CreateRequest{Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(instsettings.Path(in.Dir), []byte("[guest]\nnext_kernelsu = \"on\"\n"))
	check := func() {
		t.Helper()
		opts, err := m.DeviceOptions(t.Context(), i)
		if err != nil || opts.ProfileAvailable {
			t.Fatalf("incomplete package: options=%+v err=%v", opts, err)
		}
		id := "xiaomi-14"
		if _, err := m.Update(t.Context(), i, UpdateRequest{DeviceProfile: &id}); errs.CodeOf(err) != errs.Unsupported {
			t.Fatalf("set profile with incomplete package: %v", err)
		}
	}
	check() // No kernel.
	kernel := filepath.Join(m.Root.SDK(), root.NextSystemImageTarget(), "kernel-ranchu")
	write(kernel, []byte("bad header"))
	check()
	header := make([]byte, 0x300)
	copy(header[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(header[0x20e:], 0x40)
	copy(header[0x240:], "6.12.1-android16-test")
	write(kernel, header)
	p, dir, err := m.nextKernelSU()
	if err != nil {
		t.Fatal(err)
	}
	check() // The kernel matches, but its files are missing.
	for _, file := range p.Files {
		if !file.IsManager {
			write(filepath.Join(dir, file.Name), []byte("invalid"))
		}
	}
	check() // Presence alone does not make a package valid.
	got, err := m.instance(i)
	if err != nil || got.DeviceProfile() != avd.DefaultDeviceProfile {
		t.Fatalf("profile changed despite rejection: %v", err)
	}
}

// TestStockProfileBootArguments covers the Manager's per-engine dispatcher.
func TestStockProfileBootArguments(t *testing.T) {
	const play = "system-images/android-37.0/google_apis_playstore/x86_64/"
	const model = "xiaomi-14"
	for _, tc := range []struct {
		image, profile string
		ramdisk, want  bool
	}{
		{play, model, true, true},
		{play, model, false, false},
		{play, avd.DefaultDeviceProfile, false, false},
		{"system-images/android-37.0/google_apis/x86_64/", model, true, false},
	} {
		in := &avd.Instance{Name: "mas_1", Engine: engine.Next, Config: avd.NewIni()}
		in.Config.Set("image.sysdir.1", tc.image)
		in.Config.Set("modavd.deviceProfile", tc.profile)
		options := hostlaunch.ArgsOptions{GPUMode: "host", NextDeviceProfile: in.DeviceProfile()}
		if tc.ramdisk {
			options.NextRamdisk = "fixture.img"
		}
		args, err := launchArgsFor(in.Engine, in, 23010, 4096, options)
		if err != nil {
			t.Fatal(err)
		}
		line := strings.Join(args, " ")
		if slices.Contains(args, "-ramdisk") != tc.want ||
			strings.Contains(line, avd.DeviceProfileBootArg) != tc.want ||
			(tc.want && !strings.Contains(line, avd.DeviceProfileBootArg+model)) {
			t.Fatalf("unexpected launch arguments for %+v: %v", tc, args)
		}
	}
}
