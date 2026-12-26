// Package pagestate is what the manager's page remembers between runs (ModAVD/ModAVD#827): the layout of the instance
// cards, the apps on them, the enlarged preview rate and the reminders already seen. The manager listens on a new port
// every start, so the page's own storage does not last. Saved in page-state.json next to theme.json for this user, one entry per root.
package pagestate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"modavd/internal/appproxy"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// How the cards are arranged.
const (
	ModeAuto = "auto"
	ModeFree = "free"
	ModeList = "list"
)

const (
	MinBase           = 250 // the base column width of the free arrangement
	MaxBase           = 320
	DefaultBase       = 285
	DefaultPreviewFPS = 15 // foreground target for the enlarged desktop raw preview

	MaxSeen       = 200 // reminders kept for an installation
	MaxSeenLength = 300 // characters of one of them

	MaxApps = 200 // apps chosen for the card of one instance

	maxRoots = 20 // installations kept; the one written longest ago goes first
	lockWait = 5 * time.Second
)

// readWait is for a file another program has open for itself: a backup, a virus scanner. A variable for tests.
var readWait = time.Second

// Layout is how the page arranges the instance cards.
type Layout struct {
	Mode  string            `json:"mode"`
	Base  int               `json:"base"`
	Sizes map[string]string `json:"sizes"` // instance number -> "S", "M", "L" or "X"
	Order []int             `json:"order"` // instance numbers, first card first
}

// State is everything kept for one installation.
type State struct {
	Layout Layout   `json:"layout"`
	Seen   []string `json:"seen"` // keys the page makes up for the reminders it has shown, the newest last
	// Apps: instance number -> the packages the user chose for its card, in their order. An instance that is not in it
	// has no choice made; an empty list is a choice too.
	Apps       map[string][]string `json:"apps"`
	PreviewFPS int                 `json:"preview_fps,omitempty"`
}

// Change is what to save. The reminders come one by one, so that two pages do not write over what the other has seen.
type Change struct {
	Layout     *Layout             // replaces the saved one as a whole; nil keeps it
	See        []string            // seen now: they become the newest, and the oldest go when there are more than MaxSeen
	Unsee      []string            // news again the next time
	Apps       map[string][]string // replaces the saved ones as a whole; nil keeps them
	PreviewFPS *int                // nil keeps the separate preview preference
}

type entry struct {
	State
	Write uint64 `json:"write"` // higher: written later (not a time, so that a changed clock does not matter)
}

type file struct {
	Roots map[string]entry `json:"roots"` // by host.ManagerRootKey
}

// filePath is next to theme.json; a variable for tests.
var filePath = func() string {
	base := host.UserSettingsDir()
	if base == "" {
		return ""
	}
	return filepath.Join(base, "page-state.json")
}

// Load is what is saved for the installation at rootDir: the defaults for what was never saved or is not valid. An error
// says that the file is there and cannot be opened now.
func Load(rootDir string) (State, error) {
	f, err := read(filePath())
	if err != nil {
		return State{}, errs.Wrap(errs.Internal, err, "无法读取管理器的页面设置").WithOutput(err.Error())
	}
	return f.Roots[host.ManagerRootKey(rootDir)].clean(), nil
}

// Save makes the change and returns what is saved now. Nothing is written when a part of it is not valid
// (errs.InvalidArgument).
func Save(rootDir string, c Change) (State, error) {
	if c.PreviewFPS != nil && !validPreviewFPS(*c.PreviewFPS) {
		return State{}, errs.New(errs.InvalidArgument, "预览帧率上限只能选择 15、30 或 60 帧")
	}
	if c.Layout != nil {
		if err := checkLayout(*c.Layout); err != nil {
			return State{}, err
		}
	}
	for _, keys := range [][]string{c.See, c.Unsee} {
		if err := checkSeen(keys); err != nil {
			return State{}, err
		}
	}
	if c.Apps != nil {
		if err := checkApps(c.Apps); err != nil {
			return State{}, err
		}
	}
	return update(rootDir, func(s *State) bool {
		if c.Layout != nil {
			s.Layout = *c.Layout
		}
		s.Seen = slices.DeleteFunc(s.Seen, func(key string) bool { return slices.Contains(c.Unsee, key) || slices.Contains(c.See, key) })
		for k, key := range c.See {
			if !slices.Contains(c.See[k+1:], key) {
				s.Seen = append(s.Seen, key)
			}
		}
		s.Seen = s.Seen[max(0, len(s.Seen)-MaxSeen):]
		if c.Apps != nil {
			s.Apps = c.Apps
		}
		if c.PreviewFPS != nil {
			s.PreviewFPS = *c.PreviewFPS
		}
		return true
	})
}

// Forget takes instance i out of what is kept for the installation: a new instance gets the number of a deleted one and
// must not come with its size, its place and its apps, nor with its reminders seen (their keys start with "<number>:").
func Forget(rootDir string, i int) error {
	_, err := update(rootDir, func(s *State) bool {
		key := strconv.Itoa(i)
		of := func(seen string) bool { return strings.HasPrefix(seen, key+":") }
		_, sized := s.Layout.Sizes[key]
		_, chosen := s.Apps[key]
		if !sized && !chosen && !slices.Contains(s.Layout.Order, i) && !slices.ContainsFunc(s.Seen, of) {
			return false
		}
		delete(s.Layout.Sizes, key)
		delete(s.Apps, key)
		s.Layout.Order = slices.DeleteFunc(s.Layout.Order, func(n int) bool { return n == i })
		s.Seen = slices.DeleteFunc(s.Seen, of)
		return true
	})
	return err
}

func validPreviewFPS(n int) bool { return n == DefaultPreviewFPS || n == 30 || n == 60 }

func checkLayout(l Layout) error {
	if l.Mode != ModeAuto && l.Mode != ModeFree && l.Mode != ModeList {
		return errs.Newf(errs.InvalidArgument, "不认识的排列方式 %q", l.Mode)
	}
	if l.Base < MinBase || l.Base > MaxBase {
		return errs.Newf(errs.InvalidArgument, "基准列宽 %d 超出范围（%d–%d）", l.Base, MinBase, MaxBase)
	}
	for key, size := range l.Sizes {
		if !validKey(key) {
			return errs.Newf(errs.InvalidArgument, "卡片大小里的实例编号 %q 不可用", key)
		}
		if size != "S" && size != "M" && size != "L" && size != "X" {
			return errs.Newf(errs.InvalidArgument, "不认识的卡片大小 %q", size)
		}
	}
	for k, i := range l.Order {
		if !root.ValidIndex(i) {
			return errs.Newf(errs.InvalidArgument, "排列顺序里的实例编号 %d 不可用", i)
		}
		if slices.Contains(l.Order[:k], i) {
			return errs.Newf(errs.InvalidArgument, "排列顺序里的实例编号 %d 重复了", i)
		}
	}
	return nil
}

func checkSeen(seen []string) error {
	if len(seen) > MaxSeen {
		return errs.Newf(errs.InvalidArgument, "看过的提醒最多记 %d 条，收到 %d 条", MaxSeen, len(seen))
	}
	for _, s := range seen {
		if n := utf8.RuneCountInString(s); n < 1 || n > MaxSeenLength {
			return errs.Newf(errs.InvalidArgument, "看过的提醒每条要有 1–%d 个字符，收到 %d 个", MaxSeenLength, n)
		}
	}
	return nil
}

// validKey: an instance number the way the maps have it.
func validKey(key string) bool {
	i, err := strconv.Atoi(key)
	return err == nil && strconv.Itoa(i) == key && root.ValidIndex(i)
}

func checkApps(apps map[string][]string) error {
	for key, list := range apps {
		if !validKey(key) {
			return errs.Newf(errs.InvalidArgument, "卡片应用里的实例编号 %q 不可用", key)
		}
		if len(list) > MaxApps {
			return errs.Newf(errs.InvalidArgument, "每台实例的卡片最多记 %d 个应用，收到 %d 个", MaxApps, len(list))
		}
		for k, pkg := range list {
			if !appproxy.ValidPackage(pkg) {
				return errs.Newf(errs.InvalidArgument, "卡片应用里的包名 %q 不正确", pkg)
			}
			if slices.Contains(list[:k], pkg) {
				return errs.Newf(errs.InvalidArgument, "卡片应用里的包名 %q 重复了", pkg)
			}
		}
	}
	return nil
}

// clean is s with the defaults in place of a part that is missing or not valid (a file edited by hand), and with no
// null in it.
func (s State) clean() State {
	if !validPreviewFPS(s.PreviewFPS) {
		s.PreviewFPS = DefaultPreviewFPS
	}
	if checkLayout(s.Layout) != nil {
		s.Layout = Layout{Mode: ModeAuto, Base: DefaultBase}
	}
	if s.Layout.Sizes == nil {
		s.Layout.Sizes = map[string]string{}
	}
	if s.Layout.Order == nil {
		s.Layout.Order = []int{}
	}
	if s.Seen == nil || checkSeen(s.Seen) != nil {
		s.Seen = []string{}
	}
	if s.Apps == nil || checkApps(s.Apps) != nil {
		s.Apps = map[string][]string{}
	}
	for key, list := range s.Apps {
		if list == nil {
			s.Apps[key] = []string{}
		}
	}
	return s
}

// read is the file. None, or one with bad content, is empty without an error; an error says that it cannot be opened
// now, and then it must not be written over: that would drop what the other installations have in it.
func read(path string) (file, error) {
	var f file
	b, err := root.ReadFileShared(path)
	for until := time.Now().Add(readWait); err != nil && !errors.Is(err, fs.ErrNotExist); b, err = root.ReadFileShared(path) {
		if time.Now().After(until) {
			return file{}, err
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil || json.Unmarshal(b, &f) != nil {
		f = file{}
	}
	if f.Roots == nil {
		f.Roots = map[string]entry{}
	}
	return f, nil
}

// update changes the entry of the installation and writes the file when change says so. The lock is for the managers
// of other installations, which keep their entries in the same file.
func update(rootDir string, change func(*State) bool) (State, error) {
	path := filePath()
	if path == "" {
		return State{}, errs.New(errs.Internal, "找不到当前用户的配置目录，无法保存页面状态")
	}
	failed := func(err error) (State, error) {
		return State{}, errs.Wrap(errs.Internal, err, "无法保存管理器的页面设置").WithOutput(err.Error())
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return failed(err)
	}
	lock, ok, err := host.Lock(path+".lock", lockWait)
	if err != nil {
		return failed(err)
	}
	if !ok {
		return State{}, errs.New(errs.Busy, "页面状态正被另一个管理器改写，请稍后再试")
	}
	defer lock.Unlock()
	f, err := read(path)
	if err != nil {
		return failed(err)
	}
	key := host.ManagerRootKey(rootDir)
	s := f.Roots[key].clean()
	if !change(&s) {
		return s, nil
	}
	s = s.clean() // a part given without sizes, order or items has [] and {}, not null
	var last uint64
	for _, e := range f.Roots {
		last = max(last, e.Write)
	}
	f.Roots[key] = entry{State: s, Write: last + 1}
	for len(f.Roots) > maxRoots {
		oldest := key
		for k, e := range f.Roots {
			if e.Write < f.Roots[oldest].Write {
				oldest = k
			}
		}
		delete(f.Roots, oldest)
	}
	if err := write(path, f); err != nil {
		return failed(err)
	}
	return s, nil
}

func write(path string, f file) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := root.ReplaceWithRetry(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
