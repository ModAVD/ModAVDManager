//go:build linux && amd64

package linux

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type fileID struct{ dev, ino uint64 }

// OpenFiles is what the current user's processes held open when it was read.
type OpenFiles struct {
	ids map[fileID]struct{}
	// unsure: a process that may be writing a log could not be inspected, so
	// every file counts as open.
	unsure bool
}

// ReadOpenFiles looks through /proc/<pid>/fd of every process of the current
// user. A file is known by device and inode, so a renamed one is found too.
func ReadOpenFiles() OpenFiles { return readOpenFiles("/proc") }

func readOpenFiles(proc string) OpenFiles {
	o := OpenFiles{ids: make(map[fileID]struct{})}
	entries, err := os.ReadDir(proc)
	if err != nil {
		o.unsure = true
		return o
	}
	self := false
	for _, entry := range entries {
		pid, err := strconv.ParseUint(entry.Name(), 10, 31)
		if err != nil {
			continue
		}
		dir := filepath.Join(proc, entry.Name())
		status, err := os.ReadFile(filepath.Join(dir, "status"))
		if processGone(err) || errors.Is(err, os.ErrPermission) && ownedByOther(dir) {
			continue
		}
		p, ok := parseProcStatus(string(status))
		if err != nil || !ok {
			o.unsure = true
			continue
		}
		// A zombie has closed its files and only waits for its parent to notice.
		if p.euid != os.Geteuid() || p.zombie {
			continue
		}
		self = self || pid == uint64(os.Getpid())
		// Some of the user's own processes never show their files (ssh-agent,
		// systemd's "(sd-pam)"). They run all the time and write none of our
		// logs: counting them would keep every log forever.
		if err := o.add(filepath.Join(dir, "fd")); err != nil && !processGone(err) && p.mayWriteLogs() && !o.addEnding(dir) {
			o.unsure = true
		}
	}
	// Without this very process the view is not the one of this system.
	o.unsure = o.unsure || !self
	return o
}

// addEnding: the files of a process cannot be listed any more once it has begun to exit, and closing them takes it a
// moment longer. It reports whether the process was gone, or had shown its files, within a few tries.
func (o OpenFiles) addEnding(dir string) bool {
	for range 5 {
		time.Sleep(10 * time.Millisecond)
		status, err := os.ReadFile(filepath.Join(dir, "status"))
		if p, _ := parseProcStatus(string(status)); processGone(err) || p.zombie {
			return true
		}
		if err := o.add(filepath.Join(dir, "fd")); err == nil || processGone(err) {
			return true
		}
	}
	return false
}

// ownedByOther: /proc mounted with hidepid=1 lists the processes of other
// users but does not let their status be read.
func ownedByOther(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) != os.Geteuid()
}

func processGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH)
}

// add records the files behind the links of dir, a process's fd folder. The
// first file that could not be read is returned after the others are recorded.
func (o OpenFiles) add(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	names, first := d.Readdirnames(-1)
	for _, name := range names {
		var st unix.Statx_t
		// Follow the link: on /proc this reaches the open file itself, also
		// after its name was removed. DONT_SYNC: any program may hold a file
		// on a network drive that no longer answers, and asking that server
		// would block the start of every instance.
		switch err := unix.Statx(int(d.Fd()), name, unix.AT_STATX_DONT_SYNC, unix.STATX_INO, &st); {
		case err == nil:
			o.ids[fileID{unix.Mkdev(st.Dev_major, st.Dev_minor), st.Ino}] = struct{}{}
		case !errors.Is(err, os.ErrNotExist) && first == nil:
			first = err
		}
	}
	return first
}

// InUse says whether the file at path was open, or is no longer there. What it
// cannot tell counts as in use.
func (o OpenFiles) InUse(path string) (busy, vanished bool) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, true
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || o.unsure {
		return true, false
	}
	// Another user's log is written by a process whose files were not read.
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return true, false
	}
	_, busy = o.ids[fileID{st.Dev, st.Ino}]
	return busy, false
}

// procOwner is the part of /proc/<pid>/status that everybody may read.
type procOwner struct {
	name   string // at most 15 bytes
	ppid   int
	euid   int
	zombie bool
}

func parseProcStatus(status string) (procOwner, bool) {
	p := procOwner{ppid: -1, euid: -1}
	for line := range strings.Lines(status) {
		key, value, _ := strings.Cut(strings.TrimRight(line, "\n"), ":")
		value = strings.TrimSpace(value)
		switch key {
		case "Name":
			p.name = value
		case "State": // "Z (zombie)"
			p.zombie = strings.HasPrefix(value, "Z")
		case "Threads": // the main thread can end first: the others still hold the files
			p.zombie = p.zombie && value == "1"
		case "PPid":
			if n, err := strconv.Atoi(value); err == nil {
				p.ppid = n
			}
		case "Uid": // real, effective, saved, file system
			if f := strings.Fields(value); len(f) == 4 {
				if n, err := strconv.Atoi(f[1]); err == nil {
					p.euid = n
				}
			}
		}
	}
	return p, p.name != "" && p.ppid >= 0 && p.euid >= 0
}

// mayWriteLogs: the programs that hold a log of ours open, or a child of this
// process on its way to becoming one.
func (p procOwner) mayWriteLogs() bool {
	name := strings.ToLower(p.name)
	for _, prefix := range []string{"qemu", "emulator", "adb", "fishtank", "crashpad"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return strings.Contains(name, "modavd") || p.ppid == os.Getpid()
}
