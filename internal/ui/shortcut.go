package ui

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"modavd/internal/appicons"
	"modavd/internal/emu"
	"modavd/internal/errs"
)

// 发送到桌面 (ModAVD/ModAVD#1013): an app of an instance as a shortcut on the desktop of this computer, which runs this
// manager with --start and --launch. Only the manager's own port has it: the phone port has routes of its own
// (internal/phone). Windows only (shortcut_windows.go).

// shortcut is what a shortcut file says.
type shortcut struct {
	Target    string
	Args      []string // as the target gets them, without any quoting
	Dir       string   // where the target starts
	Icon      string
	IconIndex int
}

const (
	// shortcutPartUnits is the longest the app's and the instance's name are in a file name, in UTF-16 code units as
	// Windows counts, to stay within MAX_PATH.
	shortcutPartUnits = 60
	// shortcutNumbers is how many shortcuts of one name there can be.
	shortcutNumbers = 99
)

func errNoShortcuts() error { return errs.New(errs.Unsupported, "发送到桌面需要 Windows") }

type shortcutResult struct {
	Name string `json:"name"` // the file's, without .lnk
}

// handleShortcut is POST /api/instances/{i}/shortcut {"app": "<package>"}: the app has to be in the instance's stored
// list, so the instance need not run. The page names neither the folder nor the file.
func (s *server) handleShortcut(w http.ResponseWriter, r *http.Request) {
	i, ok := pathIndex(w, r)
	if !ok {
		return
	}
	if !s.shortcuts {
		writeError(w, errNoShortcuts())
		return
	}
	var body struct {
		App string `json:"app"`
	}
	if !decode(w, r, &body) {
		return
	}
	if _, err := emu.ParseAppTarget(body.App); err != nil {
		writeError(w, err)
		return
	}
	in, ok := s.hub.cachedInstance(i, statusMaxAge)
	if !ok {
		info, err := s.mgr.Info(r.Context(), i)
		if err != nil {
			writeError(w, err)
			return
		}
		in = *info
	}
	apps := appicons.Load(s.root, i).Apps
	// a list has packages only, so "package/activity" is not in it either
	k := slices.IndexFunc(apps, func(a appicons.Entry) bool { return a.Package == body.App })
	if k < 0 {
		writeError(w, errs.Newf(errs.NotFound, "实例 %d 的应用列表里没有 %s", i, body.App).
			WithAdvice("请开机后在「应用」页面确认应用仍已安装"))
		return
	}
	name, err := s.createShortcut(in, apps[k])
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, shortcutResult{name})
}

func shortcutFailed(err error) error {
	return errs.Wrap(errs.Internal, err, "无法发送到桌面").WithOutput(err.Error()).
		WithAdvice("请检查「桌面」文件夹的写入权限、磁盘剩余空间和安全软件的拦截记录")
}

// createShortcut writes the shortcut of an app and returns its name.
func (s *server) createShortcut(in emu.InstanceInfo, app appicons.Entry) (string, error) {
	dir, why := s.desktopDir()
	if dir == "" {
		return "", errs.New(errs.NotFound, "找不到「桌面」文件夹").WithOutput(why)
	}
	exe, err := s.executable()
	if err != nil {
		return "", shortcutFailed(err)
	}
	want := shortcut{
		Target: exe,
		Args:   []string{"--root", s.root.Dir, "--start", strconv.Itoa(in.Index), "--launch", app.Package},
		Dir:    s.root.Dir,
		Icon:   exe, // the manager's own, when the app has none
	}
	if app.Icon != "" {
		if ico, err := appicons.ICO(s.root, app.Icon); err != nil {
			s.log.Warnf("实例 %d 的应用图标没能做成快捷方式图标，改用管理器的图标: %v", in.Index, err)
		} else {
			want.Icon = ico
		}
	}
	s.shortcutMu.Lock()
	defer s.shortcutMu.Unlock()
	file, err := saveShortcut(dir, shortcutName(app, in), want)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(filepath.Base(file), ".lnk"), nil
}

// saveShortcut writes the shortcut aside and then gives it its name. Managers of other roots share the desktop, so a
// free name is taken by a rename that replaces nothing, and chosen again when one of them was first.
func saveShortcut(dir, name string, want shortcut) (string, error) {
	temp, err := newShortcutTemp(dir)
	if err != nil {
		return "", shortcutFailed(err)
	}
	defer os.Remove(temp) // not there any more once it has its name
	if err := writeShortcut(temp, want); err != nil {
		return "", shortcutFailed(err)
	}
	// Compared as Windows stores it: saving spells a path out, for one a short (8.3) name of the target.
	if want, err = readShortcut(temp); err != nil {
		return "", shortcutFailed(err)
	}
	for try := 1; ; try++ {
		file, own, err := shortcutFile(dir, name, want)
		if err != nil {
			return "", err
		}
		err = publishShortcut(temp, file, own)
		if err == nil {
			return file, nil
		}
		if own || !errors.Is(err, fs.ErrExist) || try == shortcutNumbers {
			return "", shortcutFailed(err)
		}
	}
}

// shortcutFile is where the shortcut goes: over the one of that name, numbered or not, that is already the same (own),
// else the first name that is free. A file that is anything else is left alone.
func shortcutFile(dir, name string, want shortcut) (file string, own bool, err error) {
	free := ""
	for n := 1; n <= shortcutNumbers; n++ {
		file := filepath.Join(dir, name+".lnk")
		if n > 1 {
			file = filepath.Join(dir, fmt.Sprintf("%s (%d).lnk", name, n))
		}
		switch st, err := os.Lstat(file); {
		case errors.Is(err, fs.ErrNotExist):
			free = cmp.Or(free, file)
		case err != nil:
			return "", false, shortcutFailed(err)
		case st.Mode().IsRegular():
			if old, err := readShortcut(file); err == nil && sameShortcut(old, want) {
				return file, true, nil
			}
		}
	}
	if free == "" {
		return "", false, errs.New(errs.AlreadyExists, "桌面上同名的快捷方式太多").WithAdvice("请删除或重命名其中一部分，然后重试")
	}
	return free, false, nil
}

// sameShortcut: old runs the very program of want with exactly its arguments. One with anything more or else, also an
// argument given twice (the last one counts for the manager), is the user's.
func sameShortcut(old, want shortcut) bool {
	return strings.EqualFold(old.Target, want.Target) && slices.Equal(old.Args, want.Args)
}

// shortcutName is what the file is called, without .lnk: "<app> - <instance>", as Windows allows a file to be called.
func shortcutName(app appicons.Entry, in emu.InstanceInfo) string {
	// a title can be all characters that a file name cannot have
	name := cmp.Or(fileNamePart(app.Name), fileNamePart(app.Package)) + " - " +
		cmp.Or(fileNamePart(shownName(in)), fmt.Sprintf("emu-%d", in.Index))
	// a device name is one also with anything after a dot
	stem, _, _ := strings.Cut(name, ".")
	if reservedFileName(strings.TrimRight(stem, " ")) {
		name = "_" + name
	}
	return name
}

// fileNamePart leaves out what a file name cannot have, and the dots and spaces it cannot end with.
func fileNamePart(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsGraphic(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, s)
	units := 0
	for at, r := range s {
		if units += utf16.RuneLen(r); units > shortcutPartUnits {
			s = s[:at]
			break
		}
	}
	return strings.TrimRight(strings.TrimLeft(s, " "), " .")
}

func reservedFileName(s string) bool {
	switch s = strings.ToUpper(s); s {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	rest, com := strings.CutPrefix(s, "COM")
	if !com {
		var lpt bool
		if rest, lpt = strings.CutPrefix(s, "LPT"); !lpt {
			return false
		}
	}
	return len([]rune(rest)) == 1 && strings.ContainsAny(rest, "0123456789¹²³")
}
