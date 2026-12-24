package guest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"modavd/internal/testutil"
)

// ddGuest is a fake guest for modavd-dldisk.sh under a POSIX sh (Git's on Windows): MODAVD_DLDISK_ROOT is a temporary
// directory standing for /, with a fake /proc/self/mountinfo. Stubs on PATH:
//   - stat -c %u / %u:%g / %a and chown, chmod, chcon, ls -Zd keep owner, mode and label in <path>.owner / .mode /
//     .label next to the path;
//   - pgrep -u <uid> prints a pid when <root>/running lists the uid; pgrep -f finds nothing (no watcher);
//   - truncate makes the file, mke2fs writes "ext4" into it and logs the call, tune2fs -l prints the state in
//     <root>/fsstate (clean without it);
//   - losetup keeps its table in <root>/loops and refuses an image path of more than 63 bytes, as the toybox one of the
//     guest does; mount adds a line to mountinfo and logs its options, umount takes the
//     line out and frees the loop device of an image, as the kernel does;
//   - df reports <root>/free_kb (30 GB without it); nohup starts nothing;
//   - mke2fs logs every call in mke2fs.attempts, also a failing one;
//   - mke2fs, mount and umount fail (doing nothing) on a path containing what <root>/<name>.fail holds.
//
// What the "image" holds is simply the inner directory: it stays when the image is unmounted and goes when the script
// deletes the disk, like the real thing.
type ddGuest struct {
	t        *testing.T
	sh, root string
	env      []string
}

const (
	ddPkg   = "com.hypergryph.arknights"
	ddUID   = "10194"
	ddRel   = "/files/HGGameUpdate/HGDownload"
	ddMedia = "/data/media/0/Android/data"
	ddView  = "/mnt/user/0/emulated/0/Android/data"
	ddBase  = "/data/local/tmp/modavd-dldisk"
	ddLabel = "u:object_r:media_rw_data_file:s0"
)

func newDDGuest(t *testing.T) *ddGuest {
	t.Helper()
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, tool := range []string{"grep", "find", "cut", "tr", "head", "awk", "cat", "cp", "rm", "mkdir", "rmdir"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	base := testutil.TempDir(t)
	if strings.ContainsAny(base, " \t") {
		t.Skip("the temporary directory has a space in its path (the guest's never do)")
	}
	g := &ddGuest{t: t, sh: sh, root: filepath.ToSlash(filepath.Join(base, "root"))}
	bin := filepath.Join(base, "bin")
	for _, d := range []string{bin, g.path("/data/local/tmp"), g.path("/data/data"), g.path(ddMedia), g.path(ddView)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write(ddMedia+".label", ddLabel)
	g.write("/proc/sys/kernel/random/boot_id", "boot1\n")

	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nR=$MODAVD_DLDISK_ROOT\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fails := func(what, path string) string {
		return `f=$(cat "$R/` + what + `.fail" 2>/dev/null)
if [ -n "$f" ]; then case "` + path + `" in *"$f"*) echo "` + what + `: failed" >&2; exit 1 ;; esac; fi
`
	}
	stub("stat", `[ "$1" = -c ] && [ -e "$3" ] || exit 1
case "$2" in
%u) cut -d: -f1 "$3.owner" 2>/dev/null || echo 0 ;;
%u:%g) cat "$3.owner" 2>/dev/null || echo 0:0 ;;
%a) cat "$3.mode" 2>/dev/null || echo 755 ;;
# Portable stand-in for a list of file identities/timestamps (BSD stat differs).
'%i %s %y %z %n') shift 2; cksum "$@" ;;
*) echo "stat: unexpected $*" >&2; exit 1 ;;
esac`)
	stub("chown", `printf '%s\n' "$1" > "$2.owner"`)
	stub("chmod", `printf '%s\n' "$1" > "$2.mode"`)
	stub("chcon", `[ "$1" != -R ] || shift
printf '%s\n' "$1" > "$2.label"`)
	stub("sync", `exit 0`)
	stub("ls", `[ "$1" = -Zd ] || { echo "ls: unexpected $*" >&2; exit 1; }
[ -e "$2" ] || exit 1
echo "$(cat "$2.label" 2>/dev/null || echo u:object_r:unlabeled:s0) $2"`)
	stub("pgrep", `[ "$1" = -u ] || exit 1
grep -qx "$2" "$R/running" 2>/dev/null && echo 4242
exit 0`)
	stub("truncate", `[ "$1" = -s ] || exit 1
: > "$3"`)
	stub("mke2fs", `for a in "$@"; do img=$a; done
echo "$*" >> "$R/mke2fs.attempts"
`+fails("mke2fs", "$img")+`echo ext4 > "$img"
echo "$*" >> "$R/mke2fs.log"`)
	stub("tune2fs", `echo "Filesystem state:         $(cat "$R/fsstate" 2>/dev/null || echo clean)"`)
	stub("losetup", `case "$1" in
-a) cat "$R/loops" 2>/dev/null ;;
-f) [ ${#3} -gt $(( ${#R} + 63 )) ] && { echo "losetup: ${3#$R} > 64 bytes" >&2; exit 1; }
    n=$(( $(grep -c . "$R/loops" 2>/dev/null) + 7 ))
    echo "/dev/block/loop$n: [fd00]:12 (${3#$R})" >> "$R/loops"; echo "/dev/block/loop$n" ;;
-d) grep -v "^$2:" "$R/loops" > "$R/loops.new"; cp "$R/loops.new" "$R/loops" ;;
esac`)
	// mount -t ext4 -o <options> <device> <dir>, or mount -t overlay overlay -o <options> <dir>
	stub("mount", `[ "$1" = -t ] && [ $# = 6 ] || { echo "mount: unexpected $*" >&2; exit 1; }
if [ "$3" = -o ]; then opts=$4; dev=$5; else opts=$5; dev=$3; fi
dir=$6
`+fails("mount", "$2 $dir")+`echo "$2 $opts ${dir#$R}" >> "$R/mount.log"
echo "50 22 7:56 / ${dir#$R} rw,noatime - $2 $dev rw,$opts" >> "$R/proc/self/mountinfo"`)
	stub("umount", `if [ -f "$R/busy" ]; then echo "Device or resource busy" >&2; exit 1; fi
`+fails("umount", "$1")+`echo "${1#$R}" >> "$R/umount.log"
dev=$(grep " ${1#$R} " "$R/proc/self/mountinfo" | awk '{print $(NF-1)}')
grep -vF " ${1#$R} " "$R/proc/self/mountinfo" > "$R/mountinfo.new"; cp "$R/mountinfo.new" "$R/proc/self/mountinfo"
case "$dev" in /dev/block/loop*) grep -v "^$dev:" "$R/loops" > "$R/loops.new"; cp "$R/loops.new" "$R/loops" ;; esac
exit 0`)
	stub("timeout", `shift; exec "$@"`)
	stub("am", `echo "$*" >> "$R/am.log"
rm -f "$R/busy" "$R/running"`)
	// Advance a cancelled shutdown without sleeping. The next real shutdown is after the hold expires.
	stub("sleep", `if [ "$1" = 0.25 ] && [ -f "$R/shutting-down" ]; then rm -f "$R/busy" "$R/running"; fi
[ -f "$R/cancel" ] || exit 0
echo tick >> "$R/ticks"
[ "$(grep -c tick "$R/ticks")" -lt 12 ] || echo 0shutdown > "$R/shutdown"`)
	stub("getprop", `[ "$1" = sys.shutdown.requested ] && cat "$R/shutdown" 2>/dev/null`)
	// "daemon" starts the watcher through nohup: here that starts nothing, so no loop is left running on the host
	stub("nohup", `exit 0`)
	stub("df", `echo "Filesystem 1K-blocks Used Available Use% Mounted on"
echo "/dev/block/dm-40 33109872 1 $(cat "$R/free_kb" 2>/dev/null || echo 30000000) 1% /data"`)
	g.env = append(os.Environ(), "MODAVD_DLDISK_ROOT="+g.root, "MODAVD_PS_STUBS="+filepath.ToSlash(bin))
	return g
}

func (g *ddGuest) path(p string) string { return filepath.FromSlash(g.root + p) }

func (g *ddGuest) write(p, data string) {
	g.t.Helper()
	if err := os.MkdirAll(filepath.Dir(g.path(p)), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(g.path(p), []byte(data), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *ddGuest) read(p string) string {
	b, _ := os.ReadFile(g.path(p))
	return strings.TrimSpace(strings.ReplaceAll(string(b), "\r", ""))
}

func (g *ddGuest) exists(p string) bool {
	_, err := os.Stat(g.path(p))
	return err == nil
}

func (g *ddGuest) mkdir(p string) {
	g.t.Helper()
	if err := os.MkdirAll(g.path(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
}

func (g *ddGuest) remove(p string) {
	g.t.Helper()
	if err := os.RemoveAll(g.path(p)); err != nil {
		g.t.Fatal(err)
	}
}

// run runs `sh modavd-dldisk.sh <action>` and returns its output.
func (g *ddGuest) run(action string) string {
	g.t.Helper()
	out, _ := g.runResult(action)
	return out
}

func (g *ddGuest) runResult(action string) (string, error) {
	g.t.Helper()
	b, err := Script(DownloadDisk)
	if err != nil {
		g.t.Fatal(err)
	}
	script := g.path("/data/local/tmp/modavd-dldisk.sh")
	if err := os.WriteFile(script, b, 0o644); err != nil {
		g.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.sh, "-c", stubbedSh, "sh", filepath.ToSlash(script), action)
	cmd.Env = g.env
	b, err = cmd.CombinedOutput()
	if ctx.Err() != nil {
		g.t.Fatal(ctx.Err())
	}
	out := strings.ReplaceAll(string(b), "\r", "")
	g.t.Logf("%s: %s", action, out) // shown when the test fails
	return out, err
}

func (g *ddGuest) mountedOn(p string) bool {
	return strings.Contains(g.read("/proc/self/mountinfo")+"\n", " "+p+" ")
}

// install makes the package's private data directory, which is how the script tells an installed app and its uid.
func (g *ddGuest) install() {
	g.mkdir("/data/data/" + ddPkg)
	g.write("/data/data/"+ddPkg+".owner", ddUID+":"+ddUID)
}

// launched makes the folders the app gets from the system at its first start, and the index the game writes there.
func (g *ddGuest) launched() {
	p := ddMedia
	for _, seg := range strings.Split(ddPkg+ddRel, "/") {
		p += "/" + seg
		g.mkdir(p)
		g.write(p+".owner", ddUID+":1078")
		g.write(p+".mode", "2770")
		g.write(p+".label", ddLabel)
	}
	g.write(ddMedia+"/"+ddPkg+ddRel+"/index.json", "{}")
}

func (g *ddGuest) calls(log string) int {
	if s := g.read("/" + log); s != "" {
		return strings.Count(s, "\n") + 1
	}
	return 0
}

// ddEntry is an entry of LIST in the script: package:folder:short name of the disk directory.
type ddEntry struct{ pkg, rel, short string }

// ddList reads LIST from the script itself.
func ddList(t *testing.T) []ddEntry {
	t.Helper()
	b, err := Script(DownloadDisk)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^LIST="([^"]*)"`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no LIST in the script")
	}
	var list []ddEntry
	for _, e := range strings.Fields(string(m[1])) {
		f := strings.Split(e, ":")
		if len(f) != 3 || f[0] == "" || f[1] == "" || f[2] == "" {
			t.Fatalf("LIST entry %q is not package:folder:short", e)
		}
		list = append(list, ddEntry{f[0], f[1], f[2]})
	}
	return list
}

// ddShort is the directory name of a listed package's disk.
func ddShort(t *testing.T, pkg string) string {
	t.Helper()
	for _, e := range ddList(t) {
		if e.pkg == pkg {
			return e.short
		}
	}
	t.Fatalf("%s is not in LIST", pkg)
	return ""
}

const (
	ddShortMain = "ak"
	ddDisk      = ddBase + "/" + ddShortMain
	ddInner     = ddDisk + "/inner"
	ddLower     = ddMedia + "/" + ddPkg + ddRel
	ddOver      = ddView + "/" + ddPkg + ddRel
)

func (g *ddGuest) wantOnDisk(what string) {
	g.t.Helper()
	if !g.mountedOn(ddInner) || !g.mountedOn(ddOver) {
		g.t.Fatalf("%s: not on its disk; mountinfo:\n%s", what, g.read("/proc/self/mountinfo"))
	}
}

func (g *ddGuest) wantNoDisk(what string) {
	g.t.Helper()
	if g.mountedOn(ddInner) || g.mountedOn(ddOver) || g.exists(ddDisk) || g.exists(ddBase+"/"+ddPkg) {
		g.t.Fatalf("%s: a disk is there; mountinfo:\n%s", what, g.read("/proc/self/mountinfo"))
	}
}

func TestDownloadDiskIdlePass(t *testing.T) {
	g := newDDGuest(t)
	// Each leftover alone must trigger cleanup after an uninstall.
	for _, p := range []string{ddDisk + "/dl.img", ddBase + "/" + ddPkg + "/dl.img",
		ddBase + "/." + ddPkg + ".note", ddBase + "/." + ddPkg + ".fails"} {
		g.write(p, "leftover")
		g.run("once")
		if g.exists(p) {
			t.Fatalf("left %s after uninstall", p)
		}
	}
	checkIdlePass(t, g.path(ddBase), g.run)
	g.install()
	g.run("once")
	g.wantOnDisk("first pass after install")
}

func TestDownloadDiskNotInstalled(t *testing.T) {
	g := newDDGuest(t)
	if out := g.run("once"); strings.TrimSpace(out) != "" {
		t.Errorf("output %q", out)
	}
	g.wantNoDisk("nothing installed")
	if g.exists(ddMedia + "/" + ddPkg) {
		t.Error("made folders for a game that is not installed")
	}
	if out := g.run("status"); !strings.Contains(out, ddPkg+": not installed") || !strings.Contains(out, "watchers: \n") {
		t.Errorf("status %q", out)
	}
}

// Every game on the list gets a disk of its own, on its own folder.
func TestDownloadDiskEveryListedGame(t *testing.T) {
	g := newDDGuest(t)
	list := ddList(t)
	if len(list) < 3 {
		t.Fatalf("LIST has %d entries", len(list))
	}
	for n, e := range list {
		g.mkdir("/data/data/" + e.pkg)
		g.write("/data/data/"+e.pkg+".owner", "1019"+string(rune('4'+n))+":1019"+string(rune('4'+n)))
	}
	out := g.run("once")
	for _, e := range list {
		if !g.mountedOn(ddBase+"/"+e.short+"/inner") || !g.mountedOn(ddView+"/"+e.pkg+"/"+e.rel) {
			t.Errorf("%s: not on its disk; mountinfo:\n%s", e.pkg, g.read("/proc/self/mountinfo"))
		}
		if !strings.Contains(out, e.pkg+": disk mounted (new image)") {
			t.Errorf("%s: output %q", e.pkg, out)
		}
	}
	if g.calls("mke2fs.log") != len(list) {
		t.Errorf("%d images made", g.calls("mke2fs.log"))
	}
}

// The guest's losetup takes an image path of 63 bytes at most (ModAVD/ModAVD#473): the directory of every game is a short
// name, and the names differ.
func TestDownloadDiskImagePathsFitLosetup(t *testing.T) {
	seen := map[string]string{}
	for _, e := range ddList(t) {
		img := ddBase + "/" + e.short + "/dl.img"
		if len(img) > 63 {
			t.Errorf("%s: %s is %d bytes", e.pkg, img, len(img))
		}
		if strings.ContainsAny(e.short, "/. ") {
			t.Errorf("%s: short name %q", e.pkg, e.short)
		}
		if other, dup := seen[e.short]; dup {
			t.Errorf("%s and %s share the directory %q", e.pkg, other, e.short)
		}
		seen[e.short] = e.pkg
	}
}

// The Bilibili build of Arknights: its package name made the old image path 70 bytes, which losetup refused.
func TestDownloadDiskBilibili(t *testing.T) {
	const pkg = "com.hypergryph.arknights.bilibili"
	g := newDDGuest(t)
	g.mkdir("/data/data/" + pkg)
	g.write("/data/data/"+pkg+".owner", "10195:10195")
	out := g.run("once")
	short := ddShort(t, pkg)
	if !g.mountedOn(ddBase+"/"+short+"/inner") || !g.mountedOn(ddView+"/"+pkg+ddRel) {
		t.Errorf("not on its disk; mountinfo:\n%s", g.read("/proc/self/mountinfo"))
	}
	if !strings.Contains(out, pkg+": disk mounted (new image)") || strings.Contains(out, "does not mount") {
		t.Errorf("output %q", out)
	}
	if st := g.run("status"); !strings.Contains(st, pkg+": on its disk") {
		t.Errorf("status %q", st)
	}
}

// A disk made under the package name (before the short names) moves with the download in it.
func TestDownloadDiskMigratesOldDirectory(t *testing.T) {
	oldDir := ddBase + "/" + ddPkg
	setup := func(g *ddGuest) {
		g.install()
		g.launched()
		g.write(oldDir+"/dl.img", "ext4\n")
		g.write(oldDir+"/inner/upper/file_1/download/a.downloading", "in flight")
		g.mkdir(oldDir + "/inner/lower")
		g.mkdir(oldDir + "/inner/work")
	}

	g := newDDGuest(t)
	setup(g)
	// the image is still attached to a loop device, as after a lost mount
	g.write("/loops", "/dev/block/loop9: [fd00]:12 ("+oldDir+"/dl.img)\n")
	out := g.run("once")
	g.wantOnDisk("migrated")
	if !strings.Contains(out, "disk mounted (kept image)") || g.calls("mke2fs.log") != 0 {
		t.Errorf("output %q, %d mke2fs", out, g.calls("mke2fs.log"))
	}
	if g.read(ddInner+"/upper/file_1/download/a.downloading") != "in flight" {
		t.Error("the download in flight is gone")
	}
	if g.exists(oldDir) {
		t.Error("the old directory is still there")
	}
	if strings.Contains(g.read("/loops"), oldDir) {
		t.Errorf("the old loop device is still attached: %q", g.read("/loops"))
	}

	// both there: the new one rules, the old one goes
	g = newDDGuest(t)
	setup(g)
	g.write(ddDisk+"/dl.img", "ext4\n")
	g.write(ddInner+"/upper/new.txt", "new")
	g.run("once")
	g.wantOnDisk("both directories")
	if g.exists(oldDir) || g.read(ddInner+"/upper/new.txt") != "new" || g.exists(ddInner+"/upper/file_1") {
		t.Error("the old directory was not dropped, or the new one was touched")
	}

	// the old disk is still under the game's folder: left alone, and no second disk beside it
	g = newDDGuest(t)
	setup(g)
	base := g.read("/proc/self/mountinfo") + "\n"
	g.write(oldDir+"/view", g.root+ddOver+"\n")
	g.write("/proc/self/mountinfo", base+"50 22 7:56 / "+oldDir+"/inner rw,noatime - ext4 /dev/block/loop9 rw\n"+
		"51 22 0:60 / "+ddOver+" rw,relatime - overlay overlay rw\n")
	// the app's data was cleared under it: without the old disk in the way the script would make a disk here
	g.remove(ddMedia + "/" + ddPkg + "/files")
	for _, action := range []string{"once", "off"} {
		g.run(action)
		if !g.exists(oldDir+"/inner/upper/file_1/download/a.downloading") || g.exists(ddDisk) || g.calls("mke2fs.log") != 0 {
			t.Errorf("%s: old disk there %v, new directory %v, %d mke2fs", action,
				g.exists(oldDir+"/inner/upper/file_1/download/a.downloading"), g.exists(ddDisk), g.calls("mke2fs.log"))
		}
	}

	// the folder lost its mount (the shared storage came back), the old image is still mounted: the image is let go
	// and moves, and the download in it carries on
	g.launched()
	g.write("/proc/self/mountinfo", base+"50 22 7:56 / "+oldDir+"/inner rw,noatime - ext4 /dev/block/loop9 rw\n")
	out = g.run("once")
	g.wantOnDisk("old image still mounted")
	if !strings.Contains(out, "disk mounted (kept image)") || g.calls("mke2fs.log") != 0 || g.exists(oldDir) ||
		g.read(ddInner+"/upper/file_1/download/a.downloading") != "in flight" {
		t.Errorf("output %q, %d mke2fs, old directory %v", out, g.calls("mke2fs.log"), g.exists(oldDir))
	}

	// the old image does not unmount: nothing is made this pass
	g = newDDGuest(t)
	setup(g)
	g.write("/proc/self/mountinfo", g.read("/proc/self/mountinfo")+"\n50 22 7:56 / "+oldDir+"/inner rw,noatime - ext4 /dev/block/loop9 rw\n")
	g.write("/umount.fail", oldDir+"/inner")
	g.run("once")
	if !g.exists(oldDir+"/dl.img") || g.exists(ddDisk) || g.calls("mke2fs.log") != 0 {
		t.Error("the old disk could not be let go and something was made or moved")
	}

	// the game is gone: the old directory does not stay either, with "once" or "off"
	for _, action := range []string{"once", "off"} {
		g = newDDGuest(t)
		g.write(oldDir+"/dl.img", "ext4\n")
		g.mkdir(oldDir + "/inner")
		g.run(action)
		if g.exists(oldDir) || g.exists(ddDisk) {
			t.Errorf("%s: a disk directory is left", action)
		}
	}
}

// Installed and never started: the folders are made as the system makes them, so the disk is there before the game's
// first download.
func TestDownloadDiskBeforeFirstStart(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	out := g.run("once")
	g.wantOnDisk("installed, never started")
	if !strings.Contains(out, ddPkg+": disk mounted (new image)") {
		t.Errorf("output %q", out)
	}
	p := ddMedia
	for _, seg := range strings.Split(ddPkg+ddRel, "/") {
		p += "/" + seg
		if g.read(p+".owner") != ddUID+":1078" || g.read(p+".mode") != "2770" || g.read(p+".label") != ddLabel {
			t.Errorf("%s: owner %q mode %q label %q", p, g.read(p+".owner"), g.read(p+".mode"), g.read(p+".label"))
		}
	}
	for _, layer := range []string{"/lower", "/upper"} {
		q := ddInner + layer
		if g.read(q+".owner") != ddUID+":1078" || g.read(q+".mode") != "2770" || g.read(q+".label") != ddLabel {
			t.Errorf("%s: owner %q mode %q label %q", q, g.read(q+".owner"), g.read(q+".mode"), g.read(q+".label"))
		}
	}
	log := g.read("/mount.log")
	if !strings.Contains(log, "ext4 noatime,data=journal,commit=3,discard "+ddInner) {
		t.Errorf("image mount: %q", log)
	}
	if !strings.Contains(log, "overlay lowerdir="+g.root+ddInner+"/lower,upperdir="+g.root+ddInner+"/upper,workdir="+
		g.root+ddInner+"/work,volatile "+ddOver) {
		t.Errorf("overlay mount: %q", log)
	}
	if g.read(ddDisk+"/dl.img.mode") != "600" {
		t.Errorf("image mode %q", g.read(ddDisk+"/dl.img.mode"))
	}
	if out := g.run("status"); !strings.Contains(out, ddPkg+": on its disk") {
		t.Errorf("status %q", out)
	}
	// the next pass has nothing to do
	if out := g.run("once"); strings.TrimSpace(out) != "" || g.calls("mke2fs.log") != 1 || g.calls("mount.log") != 2 {
		t.Errorf("second pass: output %q, %d mke2fs, %d mounts", out, g.calls("mke2fs.log"), g.calls("mount.log"))
	}
}

func TestDownloadDiskNeverUnderARunningGame(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write("/running", ddUID+"\n")
	g.run("once")
	g.wantNoDisk("game running")
	if out := g.run("status"); !strings.Contains(out, ddPkg+": nothing done yet") {
		t.Errorf("status %q", out)
	}
	// it has exited: the folder holds only the game's index, the disk goes on
	g.remove("/running")
	g.run("once")
	g.wantOnDisk("game exited")
}

const ddPart = "/file_1/download/a.downloading"

func TestDownloadDiskAdoptsPlainDownload(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write(ddLower+ddPart, "first")
	g.write(ddLower+"/.state", "resume")
	g.write(ddLower+"/index.json", `{"offset":5}`)
	g.write("/running", ddUID+"\n")
	g.run("once")
	g.wantNoDisk("game still running")
	g.remove("/running")
	g.run("once")
	g.wantOnDisk("plain download in flight")
	const upper = ddInner + "/upper"
	if g.read(upper+ddPart) != "first" || g.read(upper+"/.state") != "resume" ||
		g.read(upper+"/index.json") != `{"offset":5}` {
		t.Fatal("the game cannot resume from its files and index on the disk")
	}
	// The fake overlay stores the game's writes directly in upper.
	g.write(upper+ddPart, g.read(upper+ddPart)+" half")
	g.write(upper+"/index.json", `{"offset":10}`)
	g.remove(upper + "/.state")
	if g.read(ddLower+ddPart) != "first" {
		t.Fatal("writes changed the plain snapshot")
	}
	if out, err := g.runResult("off"); err != nil {
		t.Fatalf("off: %v: %s", err, out)
	}
	g.wantNoDisk("off")
	if g.read(ddLower+ddPart) != "first half" || g.read(ddLower+"/index.json") != `{"offset":10}` ||
		g.exists(ddLower+"/.state") {
		t.Fatal("off lost progress or restored a deleted file from the original tree")
	}
}

func TestDownloadDiskAdoptedAfterRelease(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.wantOnDisk("first pass")
	// The game downloaded without the disk after an index-only image was left behind.
	g.write(ddInner+"/upper/index.json", "obsolete")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write(ddLower+ddPart, "prefix")
	g.run("once")
	g.wantOnDisk("plain progress with an index-only image")
	const part = ddInner + "/upper" + ddPart
	if g.read(part) != "prefix" || g.read(ddInner+"/upper/index.json") != "{}" {
		t.Fatal("plain progress was hidden")
	}
	g.write(part, "prefix and more")
	for i := range 2 {
		if out, err := g.runResult("release"); err != nil {
			t.Fatalf("release: %v: %s", err, out)
		}
		if g.read(ddLower+ddPart) != "prefix" || g.read(part) != "prefix and more" {
			t.Fatal("release changed the plain download or the disk")
		}
		if i == 0 {
			g.write("/proc/sys/kernel/random/boot_id", "boot2\n")
			g.run("daemon")
			g.wantOnDisk("next boot")
			if g.calls("mke2fs.log") != 1 || g.read(part) != "prefix and more" {
				t.Fatal("the original plain files overwrote newer disk progress")
			}
		}
	}
	// Off after release must recognize the old plain files even without a mount.
	if out, err := g.runResult("off"); err != nil {
		t.Fatalf("off after release: %v: %s", err, out)
	}
	g.wantNoDisk("off after release")
	if g.read(ddLower+ddPart) != "prefix and more" {
		t.Fatal("the stale partial blocked handback")
	}
}

func TestDownloadDiskAdoptedPlainChanged(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write(ddLower+ddPart, "older")
	g.run("once")
	g.wantOnDisk("adopted")
	const part = ddInner + "/upper" + ddPart
	g.write(part, "disk progress")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write(ddLower+ddPart, "newer") // a separate, same-size write without the disk
	for _, action := range []string{"once", "off"} {
		out, err := g.runResult(action)
		if action == "off" && err == nil {
			t.Fatal("off reported success with a conflict")
		}
		if g.mountedOn(ddOver) || g.read(part) != "disk progress" || g.read(ddLower+ddPart) != "newer" {
			t.Fatalf("%s mixed or hid independent downloads: %s", action, out)
		}
	}
}

func TestDownloadDiskAdoptInterruptedHandback(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write(ddLower+ddPart, "old")
	g.run("once")
	g.wantOnDisk("adopted")
	// The game finished and removed all packages, including the old index.
	g.remove(ddInner + "/upper/file_1")
	g.remove(ddInner + "/upper/index.json")
	if out, err := g.runResult("release"); err != nil {
		t.Fatalf("release: %v: %s", err, out)
	}
	// A stop after staging and moving aside the plain snapshot must not
	// look like the player cleared application data.
	stage := filepath.ToSlash(filepath.Dir(ddLower)) + "/.modavd.abcdefgh"
	g.mkdir(stage)
	g.write(ddDisk+"/returning", g.root+stage+"\n")
	if err := os.Rename(g.path(ddLower), g.path(stage+"/old")); err != nil {
		t.Fatal(err)
	}
	if out, err := g.runResult("off"); err != nil {
		t.Fatalf("off: %v: %s", err, out)
	}
	g.wantNoDisk("retried handback")
	if !g.exists(ddLower) || g.exists(ddLower+ddPart) || g.exists(ddLower+"/index.json") {
		t.Fatal("handback lost the folder or resurrected completed downloads")
	}
}

// The returned files are in the plain folder, but the image does not unmount. The next off only has the disk to delete:
// it must neither take the returned files for another download nor copy the disk over what the game did with them.
func TestDownloadDiskOffRetriesAfterHandback(t *testing.T) {
	for _, adopted := range []bool{true, false} {
		for _, again := range []string{"off", "once"} {
			t.Run(map[bool]string{true: "adopted ", false: "plain "}[adopted]+again, func(t *testing.T) {
				g := newDDGuest(t)
				g.install()
				g.launched()
				if adopted {
					g.write(ddLower+ddPart, "half")
				}
				g.run("once")
				g.wantOnDisk("first pass")
				g.write(ddInner+"/upper"+ddPart, "more")
				g.write("/umount.fail", "/inner")
				for range 2 {
					out, err := g.runResult("off")
					if err == nil || !strings.Contains(out, "could not remove its disk") {
						t.Fatalf("the busy disk is not reported: %v: %s", err, out)
					}
					if g.read(ddLower+ddPart) != "more" || !g.exists(ddDisk+"/dl.img") {
						t.Fatalf("handback: %s", out)
					}
					if out = g.run("status"); !strings.Contains(out, ddPkg+": the old disk is still busy") {
						t.Fatalf("status: %s", out)
					}
				}
				// Still busy with the disk turned on again: the game stays in its plain folder.
				if again == "once" {
					g.run("once")
					if g.mountedOn(ddOver) {
						t.Fatal("the old disk was put over the returned files")
					}
				}
				g.write(ddLower+ddPart, "more in the plain folder")
				g.remove("/umount.fail")
				if out, err := g.runResult(again); err != nil {
					t.Fatalf("%s: %v: %s", again, err, out)
				}
				if again == "off" {
					g.wantNoDisk("retried off")
				} else {
					g.wantOnDisk("turned on again")
					if g.calls("mke2fs.log") != 2 || g.read(ddInner+"/upper"+ddPart) != "more in the plain folder" {
						t.Fatal("the new disk did not start from the plain folder")
					}
				}
				if g.read(ddLower+ddPart) != "more in the plain folder" {
					t.Fatal("the old disk was copied over newer progress")
				}
			})
		}
	}
}

// Stopped after the returned tree was renamed into place but before that was recorded.
func TestDownloadDiskOffAfterPublishedHandback(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write(ddLower+ddPart, "old")
	g.run("once")
	g.wantOnDisk("adopted")
	g.write(ddInner+"/upper"+ddPart, "whole")
	if out, err := g.runResult("release"); err != nil {
		t.Fatalf("release: %v: %s", err, out)
	}
	stage := filepath.ToSlash(filepath.Dir(ddLower)) + "/.modavd.abcdefgh"
	g.mkdir(stage)
	g.write(ddDisk+"/returning", g.root+stage+"\n")
	if err := os.Rename(g.path(ddLower), g.path(stage+"/old")); err != nil {
		t.Fatal(err)
	}
	g.write(ddLower+ddPart, "whole and more")
	if out, err := g.runResult("off"); err != nil {
		t.Fatalf("off: %v: %s", err, out)
	}
	g.wantNoDisk("published handback")
	if g.read(ddLower+ddPart) != "whole and more" || g.exists(stage) {
		t.Fatal("off replaced the returned download or left its staging copy")
	}
}

// Both trees stay when something else made the plain folder between the two renames.
func TestDownloadDiskHandbackKeepsForeignFolder(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write(ddLower+ddPart, "old")
	g.run("once")
	g.write(ddInner+"/upper"+ddPart, "whole")
	if out, err := g.runResult("release"); err != nil {
		t.Fatalf("release: %v: %s", err, out)
	}
	stage := filepath.ToSlash(filepath.Dir(ddLower)) + "/.modavd.abcdefgh"
	g.write(stage+"/new"+ddPart, "whole")
	g.write(ddDisk+"/returning", g.root+stage+"\n")
	if err := os.Rename(g.path(ddLower), g.path(stage+"/old")); err != nil {
		t.Fatal(err)
	}
	g.write(ddLower+ddPart, "separate")
	if out, err := g.runResult("off"); err == nil {
		t.Fatalf("off reported success with a conflict: %s", out)
	}
	if g.read(ddLower+ddPart) != "separate" || g.read(stage+"/old"+ddPart) != "old" ||
		g.read(ddInner+"/upper"+ddPart) != "whole" {
		t.Fatal("a download was deleted or replaced")
	}
}

// An import stopped before its copy was published: the game only ever used the plain folder.
func TestDownloadDiskUnpublishedImport(t *testing.T) {
	for _, baseline := range []bool{true, false} {
		for _, action := range []string{"off", "once"} {
			t.Run(map[bool]string{true: "baseline ", false: "no baseline "}[baseline]+action, func(t *testing.T) {
				g := newDDGuest(t)
				g.install()
				g.launched()
				g.write(ddLower+ddPart, "half")
				g.run("once")
				g.wantOnDisk("adopted")
				if out, err := g.runResult("release"); err != nil {
					t.Fatalf("release: %v: %s", err, out)
				}
				// back to the moment between the two renames of the import
				if err := os.Rename(g.path(ddInner+"/upper"), g.path(ddInner+"/.incoming")); err != nil {
					t.Fatal(err)
				}
				g.write(ddInner+"/.prior/index.json", "obsolete")
				if !baseline {
					g.remove(ddDisk + "/adopted")
				}
				g.write(ddLower+ddPart, "half and more") // the game went on without the disk
				g.write("/proc/sys/kernel/random/boot_id", "boot2\n")
				out, err := g.runResult(action)
				if err != nil {
					t.Fatalf("%s: %v: %s", action, err, out)
				}
				if g.read(ddLower+ddPart) != "half and more" {
					t.Fatal("the plain download was changed")
				}
				if action == "off" {
					g.wantNoDisk("off")
					return
				}
				g.wantOnDisk("imported again")
				if g.read(ddInner+"/upper"+ddPart) != "half and more" {
					t.Fatal("the unpublished copy hid newer progress")
				}
			})
		}
	}
}

// Killed while it copies the disk back: neither tree is touched, and the staged copy, which can be as large as the
// download, does not stay beside the game's folder for ever.
func TestDownloadDiskHandbackKilledDuringCopy(t *testing.T) {
	for _, name := range []string{"off", "once", "once, still mounted"} {
		t.Run(name, func(t *testing.T) {
			next, _, mounted := strings.Cut(name, ",")
			g := newDDGuest(t)
			g.install()
			g.launched()
			g.write(ddLower+ddPart, "half")
			g.run("once")
			g.wantOnDisk("adopted")
			g.write(ddInner+"/upper"+ddPart, "whole")
			if !mounted {
				if out, err := g.runResult("release"); err != nil {
					t.Fatalf("release: %v: %s", err, out)
				}
			}
			binCP := filepath.Join(filepath.Dir(g.root), "bin", "cp")
			if err := os.WriteFile(binCP, []byte(`#!/bin/sh
case "$1 $3" in "-a "*/.modavd.*/new)
	mkdir -p "$3" && echo incomplete > "$3/index.json"
	kill -9 $PPID
	exit 1 ;;
esac
exec /bin/cp "$@"
`), 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := g.runResult("off"); err == nil {
				t.Fatalf("off survived the kill: %s", out)
			}
			staged := func() []string {
				found, err := filepath.Glob(g.path(filepath.ToSlash(filepath.Dir(ddLower)) + "/.modavd.*"))
				if err != nil {
					t.Fatal(err)
				}
				return found
			}
			if len(staged()) != 1 || g.read(ddLower+ddPart) != "half" || g.read(ddInner+"/upper"+ddPart) != "whole" {
				t.Fatalf("not stopped during the copy: %v", staged())
			}
			if err := os.Remove(binCP); err != nil {
				t.Fatal(err)
			}
			if !mounted {
				g.write("/proc/sys/kernel/random/boot_id", "boot2\n")
			}
			if out, err := g.runResult(next); err != nil {
				t.Fatalf("%s: %v: %s", next, err, out)
			}
			if left := staged(); len(left) != 0 {
				t.Errorf("the staged copy stays: %v", left)
			}
			if next == "once" {
				g.wantOnDisk("turned on again")
				if g.read(ddLower+ddPart) != "half" || g.read(ddInner+"/upper"+ddPart) != "whole" {
					t.Fatal("a download was changed")
				}
				return
			}
			g.wantNoDisk("off again")
			if g.read(ddLower+ddPart) != "whole" {
				t.Fatal("the progress on the disk was not handed back")
			}
		})
	}
}

// The manager gave up waiting: nobody reads the messages any more. The other games still get their turn, and the lock
// is let go.
func TestDownloadDiskOffWithoutReader(t *testing.T) {
	g := newDDGuest(t)
	list := ddList(t)
	for n, e := range list {
		uid := "1019" + string(rune('4'+n))
		g.mkdir("/data/data/" + e.pkg)
		g.write("/data/data/"+e.pkg+".owner", uid+":"+uid)
	}
	g.run("once")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.sh, "-c", stubbedSh, "sh", filepath.ToSlash(g.path("/data/local/tmp/modavd-dldisk.sh")), "off")
	cmd.Env, cmd.Stdout, cmd.Stderr = g.env, w, w
	if err := cmd.Run(); err != nil {
		t.Errorf("off: %v", err)
	}
	for _, e := range list {
		if g.exists(ddBase + "/" + e.short) {
			t.Errorf("%s: its disk was not looked at", e.pkg)
		}
	}
	if g.exists(ddBase + "/.lock") {
		t.Error("the lock stays")
	}
}
func TestDownloadDiskAdoptMountFailure(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write(ddLower+ddPart, "old")
	g.run("once")
	g.wantOnDisk("adopted")
	g.write(ddInner+"/upper"+ddPart, "new")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write("/mount.fail", "ext4")
	g.run("once")
	if g.mountedOn(ddOver) || g.read(ddLower+ddPart) != "old" || g.read(ddInner+"/upper"+ddPart) != "new" {
		t.Fatal("a temporary mount failure lost progress")
	}
	g.remove("/mount.fail")
	g.run("once")
	g.wantOnDisk("retry")
	if g.read(ddInner+"/upper"+ddPart) != "new" {
		t.Fatal("a retry replaced the disk with the old partial")
	}
}

func TestDownloadDiskAdoptCopyFailure(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write(ddLower+ddPart, "half")
	// Simulate a full destination after some files were copied.
	binCP := filepath.Join(filepath.Dir(g.root), "bin", "cp")
	if err := os.WriteFile(binCP, []byte(`#!/bin/sh
if [ "$1" = -a ]; then
    if [ -f "$MODAVD_DLDISK_ROOT/copy.fail" ]; then
        mkdir -p "$3" && echo incomplete > "$3/index.json"
        exit 1
    fi
    if [ -f "$MODAVD_DLDISK_ROOT/start.game" ]; then
        cat "$MODAVD_DLDISK_ROOT/start.game" > "$MODAVD_DLDISK_ROOT/running"
    fi
fi
exec /bin/cp "$@"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	g.write("/copy.fail", "")
	g.run("once")
	if g.mountedOn(ddOver) || g.exists(ddDisk+"/adopted") || g.exists(ddInner+"/.incoming") ||
		g.read(ddLower+ddPart) != "half" {
		t.Fatal("published an incomplete copy or damaged the original")
	}
	g.remove("/copy.fail")
	g.run("once")
	g.wantOnDisk("retry")
	if g.read(ddInner+"/upper"+ddPart) != "half" || g.read(ddInner+"/upper/index.json") != "{}" {
		t.Fatal("retry reused an incomplete copy")
	}
	g.write(ddInner+"/upper"+ddPart, "whole")
	g.write("/copy.fail", "")
	if out, err := g.runResult("off"); err == nil || g.read(ddLower+ddPart) != "half" ||
		g.read(ddInner+"/upper"+ddPart) != "whole" {
		t.Fatalf("failed handback damaged a copy: %v: %s", err, out)
	}
	g.remove("/copy.fail")
	g.wantOnDisk("copy failure")
	g.write("/start.game", ddUID+"\n")
	if out, err := g.runResult("off"); err == nil || g.read(ddLower+ddPart) != "half" {
		t.Fatalf("the game started during handback: %v: %s", err, out)
	}
	g.wantOnDisk("game started during handback")
	g.remove("/start.game")
	g.remove("/running")
	if out, err := g.runResult("off"); err != nil || g.read(ddLower+ddPart) != "whole" {
		t.Fatalf("retrying handback: %v: %s", err, out)
	}
	g.wantNoDisk("successful retry")
}

// After a stop of any kind the image is attached again as it is (the kernel replays its journal at mount), and the
// marker of the last volatile mount is taken away first.
func TestDownloadDiskComesBackAfterReboot(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.write(ddInner+"/upper/file_1/download/a.downloading", "in flight")
	g.write(ddInner+"/work/work/incompat/volatile/dirty", "")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	out := g.run("daemon")
	g.wantOnDisk("after reboot")
	if !strings.Contains(out, "disk mounted (kept image)") || g.calls("mke2fs.log") != 1 {
		t.Errorf("output %q, %d mke2fs", out, g.calls("mke2fs.log"))
	}
	if g.read(ddInner+"/upper/file_1/download/a.downloading") != "in flight" {
		t.Error("the download in flight is gone")
	}
	if g.exists(ddInner + "/work/work/incompat") {
		t.Error("the volatile marker is still there")
	}
}

func TestDownloadDiskUninstalled(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.wantOnDisk("installed")
	g.remove("/data/data/" + ddPkg)
	g.remove(ddMedia + "/" + ddPkg)
	out := g.run("once")
	g.wantNoDisk("uninstalled")
	if !strings.Contains(out, "not installed any more, disk removed") {
		t.Errorf("output %q", out)
	}
}

// App data cleared: the folder under the mount is gone. Whatever the image holds belongs to the app's earlier life.
func TestDownloadDiskAppDataCleared(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.write(ddInner+"/upper/file_1/x.json", "old task")
	g.remove(ddMedia + "/" + ddPkg)
	// not while the game runs
	g.write("/running", ddUID+"\n")
	g.run("once")
	if !g.mountedOn(ddOver) {
		t.Fatal("unmounted under a running game")
	}
	g.remove("/running")
	g.run("once")
	g.wantOnDisk("after the data was cleared")
	if g.exists(ddInner+"/upper/file_1") || g.calls("mke2fs.log") != 2 {
		t.Errorf("the old image was kept (%d mke2fs)", g.calls("mke2fs.log"))
	}
	if !g.exists(ddLower) {
		t.Error("the folder was not made again")
	}

	// the same found at boot: the data was cleared, then the instance was stopped before a pass saw it
	g.write(ddInner+"/upper/file_2/y.json", "task of the earlier life")
	g.remove(ddMedia + "/" + ddPkg)
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.run("once")
	g.wantOnDisk("at the boot after the data was cleared")
	if g.exists(ddInner+"/upper/file_2") || g.calls("mke2fs.log") != 3 {
		t.Errorf("the old image was kept at boot (%d mke2fs)", g.calls("mke2fs.log"))
	}
}

func TestDownloadDiskBadImage(t *testing.T) {
	// does not mount: removed in this pass, a new one in the next
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write("/mount.fail", "ext4")
	out := g.run("once")
	g.wantNoDisk("image does not mount")
	if !strings.Contains(out, "the image does not mount (mount: failed), starting a new one") {
		t.Errorf("output %q", out)
	}
	g.remove("/mount.fail")
	g.run("once")
	g.wantOnDisk("new image")

	// marked with errors (its journal was aborted, e.g. /data ran full): not mounted at all
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write("/fsstate", "not clean with errors")
	n := g.calls("mount.log")
	out = g.run("once")
	if !strings.Contains(out, "the image has file system errors, starting a new one") {
		t.Errorf("output %q", out)
	}
	g.remove("/fsstate")
	g.run("once")
	g.wantOnDisk("after the image with errors")
	if g.calls("mount.log") != n+2 || g.calls("mke2fs.log") != 3 {
		t.Errorf("%d mounts since, %d mke2fs", g.calls("mount.log")-n, g.calls("mke2fs.log"))
	}

	// went read-only while mounted: replaced once the game is not running
	mi := strings.Replace(g.read("/proc/self/mountinfo"), ddInner+" rw,noatime", ddInner+" ro,noatime", 1)
	g.write("/proc/self/mountinfo", mi+"\n")
	g.write("/running", ddUID+"\n")
	g.run("once")
	if !g.mountedOn(ddOver) {
		t.Fatal("unmounted under a running game")
	}
	g.remove("/running")
	g.run("once")
	g.wantOnDisk("after the read-only image")
	if g.calls("mke2fs.log") != 4 {
		t.Errorf("%d mke2fs, want a new image", g.calls("mke2fs.log"))
	}
}

func TestDownloadDiskCannotBeMade(t *testing.T) {
	// no shared storage yet
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.remove("/mnt/user")
	g.run("once")
	g.wantNoDisk("no shared storage")
	g.mkdir(ddView)

	// /data nearly full
	g.write("/free_kb", "2097151")
	g.run("once")
	g.wantNoDisk("less than 2 GB free")
	if out := g.run("status"); !strings.Contains(out, "less than 2 GB free on /data, no disk") {
		t.Errorf("status %q", out)
	}
	g.write("/free_kb", "2097152")

	// mke2fs fails: nothing is left behind
	g.write("/mke2fs.fail", "dl.img")
	g.run("once")
	g.wantNoDisk("mke2fs failed")
	g.remove("/mke2fs.fail")

	// the overlay does not mount: the image is not left mounted either
	g.write("/mount.fail", "overlay")
	g.run("once")
	if g.mountedOn(ddInner) || g.mountedOn(ddOver) {
		t.Errorf("after a failed overlay mount:\n%s", g.read("/proc/self/mountinfo"))
	}
	if st := g.run("status"); !strings.Contains(st, "cannot mount the disk on") || !strings.Contains(st, "(mount: failed)") {
		t.Errorf("status %q", st)
	}
	g.remove("/mount.fail")
	g.run("once")
	g.wantOnDisk("in the end")
}

func TestDownloadDiskGivesUpAfterThreeFailures(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write("/mke2fs.fail", "dl.img")
	for i := 0; i < 3; i++ {
		g.run("once")
	}
	if n := g.calls("mke2fs.attempts"); n != 3 {
		t.Fatalf("%d mke2fs attempts in three passes", n)
	}
	want := "the disk failed 3 times, no more tries until the next boot (last: cannot make the image)"
	if st := g.run("status"); !strings.Contains(st, want) {
		t.Fatalf("status %q", st)
	}
	// later passes do not try, even once the cause is gone
	g.remove("/mke2fs.fail")
	for i := 0; i < 3; i++ {
		g.run("once")
	}
	g.wantNoDisk("given up")
	if n := g.calls("mke2fs.attempts"); n != 3 {
		t.Errorf("%d mke2fs attempts, want 3", n)
	}
	if st := g.run("status"); !strings.Contains(st, want) {
		t.Errorf("status %q", st)
	}
	// the next boot: the daemon clears the count and tries again
	g.run("daemon")
	g.wantOnDisk("after the next boot")
	if st := g.run("status"); !strings.Contains(st, ddPkg+": on its disk") {
		t.Errorf("status %q", st)
	}
}

// The game is uninstalled after the tries ran out. The failed image left no directory, yet the count must go, so the
// game installed again in the same boot gets its tries back.
func TestDownloadDiskUninstallAfterGivingUpForgetsFailures(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write("/mke2fs.fail", "dl.img")
	for i := 0; i < 3; i++ {
		g.run("once")
	}
	if n := g.calls("mke2fs.attempts"); n != 3 {
		t.Fatalf("%d mke2fs attempts in three passes", n)
	}
	if !g.exists(ddBase + "/." + ddPkg + ".fails") {
		t.Fatal("no failure count after three failures")
	}
	g.remove("/data/data/" + ddPkg)
	g.remove(ddMedia + "/" + ddPkg)
	g.run("once")
	if g.exists(ddBase+"/."+ddPkg+".fails") || g.exists(ddBase+"/."+ddPkg+".note") {
		t.Error("the failure count outlived the uninstall")
	}
	// installed again, the cause gone: it tries again and the disk is there
	g.remove("/mke2fs.fail")
	g.install()
	g.launched()
	g.run("once")
	if n := g.calls("mke2fs.attempts"); n != 4 {
		t.Errorf("%d mke2fs attempts, want 4 after the reinstall", n)
	}
	g.wantOnDisk("reinstalled")
}

// Even without a disk directory after a failed image creation, off clears both files.
func TestDownloadDiskOffForgetsFailuresWithoutDisk(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.write("/mke2fs.fail", "dl.img")
	g.run("once")
	g.wantNoDisk("image creation failed")
	prefix := ddBase + "/." + ddPkg
	if !g.exists(prefix+".fails") || !g.exists(prefix+".note") {
		t.Fatal("missing failure count or note after a failure")
	}
	if st := g.run("status"); !strings.Contains(st, ddPkg+": cannot make the image") {
		t.Fatalf("status before off: %q", st)
	}
	g.run("off")
	if g.exists(prefix+".fails") || g.exists(prefix+".note") {
		t.Error("off left the failure count or note")
	}
	if st := g.run("status"); !strings.Contains(st, ddPkg+": nothing done yet") {
		t.Errorf("status after off: %q", st)
	}
}

func TestDownloadDiskFailureCountResetsOnSuccess(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	// two failures, a success, two more failures: still trying
	g.write("/mount.fail", "overlay")
	g.run("once")
	g.run("once")
	g.remove("/mount.fail")
	g.run("once")
	g.wantOnDisk("success after two failures")
	if g.exists(ddBase + "/." + ddPkg + ".fails") {
		t.Error("the count stays after a success")
	}
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write("/mount.fail", "overlay")
	g.run("once")
	g.run("once")
	g.remove("/mount.fail")
	g.run("once")
	g.wantOnDisk("two more failures do not end the tries")
}

func TestDownloadDiskGiveUpIsPerGame(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	// a second listed game, installed and launched
	other := ""
	for _, e := range ddList(t) {
		if e.pkg != ddPkg {
			other = e.pkg
			break
		}
	}
	if other == "" {
		t.Skip("one listed game only")
	}
	g.mkdir("/data/data/" + other)
	g.write("/data/data/"+other+".owner", "10195:10195")
	for _, e := range ddList(t) {
		if e.pkg != other {
			continue
		}
		p := ddMedia
		for _, seg := range strings.Split(other+"/"+e.rel, "/") {
			p += "/" + seg
			g.mkdir(p)
			g.write(p+".owner", "10195:1078")
			g.write(p+".mode", "2770")
			g.write(p+".label", ddLabel)
		}
	}
	// only the first game's images fail
	g.write("/mke2fs.fail", "/"+ddShortMain+"/")
	for i := 0; i < 4; i++ {
		g.run("once")
	}
	st := g.run("status")
	if !strings.Contains(st, ddPkg+": the disk failed 3 times") {
		t.Errorf("status %q", st)
	}
	if !strings.Contains(st, other+": on its disk") {
		t.Errorf("the other game is affected: %q", st)
	}
}

func TestDownloadDiskOff(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.write(ddInner+"/upper/index.json", `{"task":1}`)
	g.write(ddInner+"/upper/file_1/download/a.downloading", "in flight")

	// a running game keeps its disk
	g.write("/running", ddUID+"\n")
	out := g.run("off")
	g.wantOnDisk("off, game running")
	if !strings.Contains(out, "running, its disk stays until the next boot") {
		t.Errorf("output %q", out)
	}

	// otherwise the downloads in flight go back into the plain folder and the disk goes
	g.remove("/running")
	out = g.run("off")
	g.wantNoDisk("off")
	if !strings.Contains(out, ddPkg+": disk removed") {
		t.Errorf("output %q", out)
	}
	if g.read(ddLower+"/index.json") != `{"task":1}` || g.read(ddLower+"/file_1/download/a.downloading") != "in flight" {
		t.Errorf("plain folder: index %q, package %q", g.read(ddLower+"/index.json"), g.read(ddLower+"/file_1/download/a.downloading"))
	}

	// the same from an image that is not mounted (off at the boot after it was in use)
	g.run("once")
	g.wantOnDisk("on again with the returned download")
	if g.read(ddInner+"/upper"+ddPart) != "in flight" {
		t.Fatal("a returned partial cannot resume on re-enable")
	}
	g.write(ddInner+"/upper/file_2/download/b.downloading", "second")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.run("off")
	g.wantNoDisk("off after a reboot")
	if g.read(ddLower+"/file_2/download/b.downloading") != "second" {
		t.Error("the download in the unmounted image was not copied back")
	}

	// the copy fails (unmount refused): the disk and what it holds stay
	g.remove(ddLower + "/file_2")
	g.run("once")
	g.write(ddInner+"/upper/file_3/c.downloading", "third")
	g.write("/umount.fail", ddOver)
	out = g.run("off")
	if !g.exists(ddInner+"/upper/file_3/c.downloading") || !strings.Contains(out, "disk in use, kept") {
		t.Errorf("after a refused unmount: output %q", out)
	}
}

// Turning the disk off hands its downloads back, but never over a newer download in the plain folder and never by
// deleting a disk it could not read first.
func TestDownloadDiskOffKeepsWhatItCannotSafelyMerge(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.write(ddInner+"/upper/file_1/download/a.downloading", "on the disk")
	// next boot: nothing mounted, and the game downloaded into the plain folder meanwhile (no root: no disk)
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write(ddLower+"/file_2/download/b.downloading", "newer, plain")
	out, err := g.runResult("off")
	if err == nil {
		t.Error("off that kept a disk exits 0")
	}
	if !g.exists(ddInner+"/upper/file_1/download/a.downloading") || g.exists(ddLower+"/file_1") ||
		g.read(ddLower+"/file_2/download/b.downloading") != "newer, plain" {
		t.Errorf("a plain download was overwritten or the disk dropped: %s", out)
	}
	if !strings.Contains(out, "a download is under way in the plain folder, keeping it and the disk") {
		t.Errorf("output %q", out)
	}

	// the plain download is done: the disk's downloads go back and the disk goes
	g.remove(ddLower + "/file_2")
	if out, err = g.runResult("off"); err != nil {
		t.Fatalf("off: %v: %s", err, out)
	}
	g.wantNoDisk("plain download finished")
	if g.read(ddLower+"/file_1/download/a.downloading") != "on the disk" {
		t.Error("the disk's download was not handed back")
	}

	// an image that cannot be read is kept, not taken for an empty one and deleted
	g.remove(ddLower + "/file_1") // the game took what was handed back
	g.run("once")
	g.write(ddInner+"/upper/file_3/c.downloading", "third")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	g.write("/mount.fail", "ext4")
	out, err = g.runResult("off")
	if err == nil {
		t.Error("off with an unreadable disk exits 0")
	}
	if !g.exists(ddInner + "/upper/file_3/c.downloading") {
		t.Errorf("the unreadable disk was deleted: %s", out)
	}
	if !strings.Contains(out, "cannot read its disk") {
		t.Errorf("output %q", out)
	}
	g.remove("/mount.fail")
	g.run("off")
	g.wantNoDisk("after the image could be read")
	if g.read(ddLower+"/file_3/c.downloading") != "third" {
		t.Error("the download in the unreadable image was not copied back")
	}

	// a disk whose contents cannot be listed is kept too: an I/O error must not read as an empty disk
	g.remove(ddLower + "/file_3") // the game took what was handed back
	g.run("once")
	g.write(ddInner+"/upper/file_4/d.downloading", "fourth")
	g.write("/proc/self/mountinfo", "22 1 253:0 / / ro,relatime - ext4 /dev/root ro\n")
	g.write("/loops", "")
	binFind := filepath.Join(filepath.Dir(g.root), "bin", "find")
	if err := os.WriteFile(binFind, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err = g.runResult("off")
	if rmErr := os.Remove(binFind); rmErr != nil {
		t.Fatal(rmErr)
	}
	if err == nil {
		t.Error("off with a disk it cannot list exits 0")
	}
	if !g.exists(ddInner + "/upper/file_4/d.downloading") {
		t.Errorf("the disk it could not list was deleted: %s", out)
	}
	if !strings.Contains(out, "cannot list its disk") {
		t.Errorf("output %q", out)
	}
	g.run("off")
	g.wantNoDisk("after the disk could be listed")
	if g.read(ddLower+"/file_4/d.downloading") != "fourth" {
		t.Error("the download in the unlisted image was not copied back")
	}
}

// A manager release must let /data go without turning an ordinary shutdown into off.
func TestDownloadDiskRelease(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.launched()
	g.run("once")
	g.wantOnDisk("before release")
	g.write(ddInner+"/upper/a.downloading", "partial")
	g.write(ddDisk+"/view", g.root+"/elsewhere\n")
	for range 2 {
		if out, err := g.runResult("release"); err != nil {
			t.Fatalf("release: %v: %s", err, out)
		}
	}
	g.run("once") // a pass racing shutdown must not put the disk back
	if g.read("/umount.log") != ddOver+"\n"+ddInner || g.mountedOn(ddOver) || g.mountedOn(ddInner) ||
		g.read("/loops") != "" || g.exists("/am.log") {
		t.Fatalf("mounts after release: %s, unmounts: %s", g.read("/proc/self/mountinfo"), g.read("/umount.log"))
	}
	if !g.exists(ddDisk+"/dl.img") || g.read(ddInner+"/upper/a.downloading") != "partial" || g.exists(ddLower+"/a.downloading") {
		t.Error("release deleted the image, lost the download or copied it back")
	}
	g.write("/proc/sys/kernel/random/boot_id", "boot2\n")
	g.run("daemon")
	g.wantOnDisk("next boot")
	if g.calls("mke2fs.log") != 1 || g.read(ddInner+"/upper/a.downloading") != "partial" {
		t.Error("did not reuse the image")
	}
}

func TestDownloadDiskReleaseBusy(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.run("once")
	g.write("/busy", "")
	g.write("/running", ddUID+"\n")
	g.write("/shutdown", "0userrequested\n")
	if out, err := g.runResult("watch"); err == nil || !strings.Contains(out, "disk still busy") || g.exists("/am.log") {
		t.Fatalf("watcher should not call am during shutdown: %v, %s", err, out)
	}
	g.wantOnDisk("view busy")
	g.remove("/shutdown")
	g.remove("/busy") // still running, between writes
	if out, err := g.runResult("release"); err != nil || g.read("/am.log") != "force-stop --user 0 "+ddPkg ||
		g.read("/umount.log") != ddOver+"\n"+ddInner {
		t.Fatalf("failed to retry busy view for its owner: %v, %s", err, out)
	}
}

func TestDownloadDiskReleaseDuringAndroidShutdown(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.run("once")
	g.write("/running", ddUID+"\n")
	g.write("/shutting-down", "")
	g.write("/shutdown", "0userrequested\n")
	if out, err := g.runResult("watch"); err != nil || g.exists("/am.log") ||
		g.read("/umount.log") != ddOver+"\n"+ddInner || g.read("/loops") != "" {
		t.Fatalf("watcher did not wait for Android to stop the owner: %v, %s", err, out)
	}
}

func TestDownloadDiskReleaseDoesNotTouchForeignMount(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.run("once")
	g.write("/running", ddUID+"\n")
	mi := strings.Replace(g.read("/proc/self/mountinfo"), "upperdir="+g.root+ddInner+"/upper", "upperdir=/other", 1)
	g.write("/proc/self/mountinfo", mi+"\n")
	if out, err := g.runResult("release"); err == nil || g.exists("/umount.log") || g.exists("/am.log") {
		t.Fatalf("foreign mount at the same path: %v, %s", err, out)
	}
	g.wantOnDisk("unrelated overlay")
}

func TestDownloadDiskReleaseRacingPass(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.run("once")
	g.mkdir(ddBase + "/.lock")
	if out, err := g.runResult("off"); err == nil || !g.exists(ddBase+"/.lock") || !strings.Contains(out, "setup still busy") {
		t.Fatalf("off interrupted a pass in progress: %v, %s", err, out)
	}
	if out, err := g.runResult("release"); err == nil || !g.exists(ddBase+"/.lock") || !strings.Contains(out, "setup still busy") {
		t.Fatalf("did not respect a pass in progress: %v, %s", err, out)
	}
	g.wantOnDisk("setup in progress")
	g.remove(ddBase + "/.lock")
	g.write("/shutdown", "1reboot\n")
	if out, err := g.runResult("watch"); err != nil || g.read("/umount.log") != ddOver+"\n"+ddInner || g.read("/loops") != "" {
		t.Fatalf("watcher did not retry release at shutdown: %v, %s", err, out)
	}
}

func TestDownloadDiskReleaseCancelled(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.run("once")
	g.run("release")
	g.write("/cancel", "")
	if out, err := g.runResult("watch"); err != nil || g.calls("mount.log") != 4 ||
		g.calls("umount.log") != 4 || g.calls("mke2fs.log") != 1 {
		t.Fatalf("watcher did not remount after a cancelled shutdown and release on a later shutdown: %v, %s", err, out)
	}
}

// init may have already unmounted inner. The overlay still pins the loop.
func TestDownloadDiskReleaseAfterInnerUnmount(t *testing.T) {
	g := newDDGuest(t)
	g.install()
	g.run("once")
	mi := g.read("/proc/self/mountinfo")
	g.write("/proc/self/mountinfo", mi[strings.LastIndex(mi, "\n")+1:]+"\n")
	const other = "/dev/block/loop99: [fd00]:12 (" + ddDisk + "/dl.img.bak)"
	g.write("/loops", other+"\n"+g.read("/loops")+"\n")
	if out, err := g.runResult("release"); err != nil || g.read("/umount.log") != ddOver || g.read("/loops") != other {
		t.Fatalf("wrong view or loop after inner disappeared: %v, %s, loops %q", err, out, g.read("/loops"))
	}
}
