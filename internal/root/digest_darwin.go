package root

import (
	"os"
	"sync"
	"syscall"
)

// A status poll must not reread the entire system image each time. Cache
// successful hashes only in this process and only while the kernel reports
// the same inode, size and change time (even if mtime was restored).
type verifiedFile struct {
	id   os.FileInfo
	hash string
}

var verifiedFiles = struct {
	sync.Mutex
	byPath map[string]verifiedFile
}{byPath: make(map[string]verifiedFile)}

func (v verifiedFile) same(info os.FileInfo) bool {
	if v.id == nil || !os.SameFile(v.id, info) || v.id.Size() != info.Size() || !v.id.ModTime().Equal(info.ModTime()) {
		return false
	}
	before, ok1 := v.id.Sys().(*syscall.Stat_t)
	after, ok2 := info.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && before.Ctimespec == after.Ctimespec
}

func matchesProgramFile(path, want string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	verifiedFiles.Lock()
	cached := verifiedFiles.byPath[path]
	verifiedFiles.Unlock()
	if cached.hash == want && cached.same(info) {
		return true
	}
	got, err := fileSHA256(path)
	if err != nil || got != want {
		return false
	}
	entry := verifiedFile{info, got}
	after, err := os.Lstat(path)
	if err != nil || !entry.same(after) {
		return false
	}
	verifiedFiles.Lock()
	if len(verifiedFiles.byPath) >= 64 {
		clear(verifiedFiles.byPath)
	}
	verifiedFiles.byPath[path] = entry
	verifiedFiles.Unlock()
	return true
}
