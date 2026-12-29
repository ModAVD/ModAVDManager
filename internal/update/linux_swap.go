package update

// Putting a Linux package in place. The new files wait in .update/pkg, complete and verified. The folder is then renamed
// to .modavd-updating with a record in it, and every unit (linuxUnit) is exchanged with the installed one by one system
// call, so that at no moment a program is missing. Until the new manager says that it runs, the old files are all in that
// folder and the swap can be taken back.
//
// The record holds the identity (inode) of both sides of every unit. What a crash left is read from where these are now,
// not from a count of steps that might be one behind. Nothing is moved that is neither the old nor the new one.
//
// The updater of the packages 0.61.0 and 0.61.2 used the same folder, record and exchange (without ID and Created). A
// swap it made ends in this manager, which has to finish it or take it back.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

const (
	linuxSwapDir    = ".modavd-updating"
	linuxSwapRecord = "exchange.json"
	linuxOldDir     = ".modavd-old" // replaced versions until they are deleted
)

// linuxSwap is the record. The names of its fields are those of 0.61.x.
type linuxSwap struct {
	PID       int                  // the manager that made it. In 0.61.x the new one goes on under the same number
	Units     map[string][2]uint64 // installed, new; 0: that version does not have it
	Manifests [2]string            // SHA-256 of the manifests

	ID      HandoffID `json:",omitempty"` // the new manager is started with it; "" from 0.61.x
	Created uint64    `json:",omitempty"` // with PID: the manager that waits for the new one
}

func (l layout) linuxSwapDir() string { return filepath.Join(l.root, linuxSwapDir) }

func (l layout) linuxSwapPending() bool { return lexists(l.linuxSwapDir()) }

func (l layout) linuxSwapError(why string) error {
	return errs.New(errs.NotReady, "上次更新没有完成，也没能自动恢复，旧版文件都还在").WithOutput(why).WithAdvice(l.linuxByHand(linuxReleases))
}

const linuxReleases = "https://github.com/ModAVD/ModAVD/releases"

// linuxPackageNames are the units of the packages so far.
var linuxPackageNames = []string{"modavd", linuxManagerFile, manifestName, "install-desktop.sh", "LICENSE", "LICENSES", "NOTICE", "README.md", "README.en.md",
	"ui/fishtank", "ui/flutter"}

// linuxByHand is how a person puts the package from page in place. What an earlier package brought has to go first:
// unpacked over it, the new one would leave behind what it no longer has, and no automatic update could tell that from
// files of the user. sdk and avd stay where they are, because the disks of the instances name them by their full path.
func (l layout) linuxByHand(page string) string {
	names := slices.Clone(linuxPackageNames)
	for _, dir := range []string{l.root, l.linuxSwapDir()} {
		if m, err := readLinuxManifest(dir); err == nil {
			names = append(names, m.units()...)
		}
	}
	slices.Sort(names)
	names = slices.DeleteFunc(slices.Compact(names), func(name string) bool { return !lexists(filepath.Join(l.root, filepath.FromSlash(name))) })
	list := strings.Join(names, "、")
	if l.linuxSwapPending() {
		list = strings.Join(append(names, linuxSwapDir), "、") + "（隐藏文件夹）"
	}
	if list == "" {
		return fmt.Sprintf("请从 %s 下载 Linux x64 整包，先解压到别处。关掉所有实例和管理器，再把解压出来的文件放进根目录，空的 sdk 文件夹不用放。根目录里原有的 sdk、avd 和 mas-avd.json 不要动", page)
	}
	return fmt.Sprintf("请从 %s 下载 Linux x64 整包，先解压到别处。关掉所有实例和管理器，把根目录里的 %s 移到别处，再把解压出来的文件放进根目录，空的 sdk 文件夹不用放。根目录里原有的 sdk、avd 和 mas-avd.json 不要动", page, list)
}

// linuxNames lists files for a message, not more than a person reads.
func linuxNames(names []string) string {
	const most = 10
	if len(names) <= most {
		return strings.Join(names, "、")
	}
	return fmt.Sprintf("%s 等 %d 个文件", strings.Join(names[:most], "、"), len(names))
}

// linuxPlan compares the installed package with the new one in dir, which is not in place yet.
func (l layout) linuxPlan(dir string, installed, next *linuxManifest) (*linuxSwap, error) {
	if ui := filepath.Join(l.root, "ui"); lexists(ui) && !isRealDir(ui) {
		return nil, errs.New(errs.NotReady, "根目录里的 ui 是链接，不是文件夹，不能自动更新").WithAdvice("请把它换回普通文件夹后再更新")
	}
	plan := &linuxSwap{Units: map[string][2]uint64{}, Manifests: [2]string{installed.digest, next.digest}}
	has := [2][]string{installed.units(), next.units()}
	var taken []string
	for _, name := range linuxUnits(installed, next) {
		var pair [2]uint64
		for side, base := range []string{l.root, dir} {
			id, err := pathID(filepath.Join(base, filepath.FromSlash(name)))
			if err != nil {
				return nil, err
			}
			if listed := slices.Contains(has[side], name); listed != (id != 0) {
				if side == 0 && !listed {
					taken = append(taken, name)
					continue
				}
				return nil, fmt.Errorf("%s: listed %v, found %v", name, listed, id != 0)
			}
			pair[side] = id
		}
		plan.Units[name] = pair
	}
	if len(taken) > 0 {
		return nil, errs.Newf(errs.NotReady, "新版要放入 %s，但根目录里已经有同名的文件或文件夹", linuxNames(taken)).WithAdvice("请把它们移到别处，再更新")
	}
	return plan, nil
}

// probeLinuxSwap tries the two calls between the root and dir, before anything is downloaded or shut down.
func (l layout) probeLinuxSwap(dir string) error {
	inRoot, err := os.MkdirTemp(l.root, ".modavd-probe-")
	if err != nil {
		return err
	}
	defer os.Remove(inRoot)
	inDir, err := os.MkdirTemp(dir, ".modavd-probe-")
	if err != nil {
		return err
	}
	defer os.Remove(inDir)
	if err := exchangePaths(inRoot, inDir); err != nil {
		return err
	}
	if err := os.Remove(inDir); err != nil {
		return err
	}
	if err := movePath(inRoot, inDir); err != nil {
		return err
	}
	if !isRealDir(filepath.Join(l.root, "ui")) {
		return nil
	}
	// ui has its own permissions
	inUI, err := os.MkdirTemp(filepath.Join(l.root, "ui"), ".modavd-probe-")
	if err != nil {
		return err
	}
	return os.Remove(inUI)
}

// readLinuxSwap loads the record of dir and ties it to the two manifests: the units come from these, never from the
// record alone.
func (l layout) readLinuxSwap(dir string) (*linuxSwap, error) {
	if !isRealDir(dir) || !isRealDir(filepath.Join(dir, "ui")) || !isRealDir(filepath.Join(l.root, "ui")) {
		return nil, errors.New("not a folder")
	}
	name := filepath.Join(dir, linuxSwapRecord)
	st, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxLinuxManifest {
		return nil, errors.New("record is not a plain file")
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var plan linuxSwap
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, err
	}
	inRoot, err := readLinuxManifest(l.root)
	if err != nil {
		return nil, err
	}
	inDir, err := readLinuxManifest(dir)
	if err != nil {
		return nil, err
	}
	digests := [2]string{inRoot.digest, inDir.digest}
	if digests != plan.Manifests && digests != [2]string{plan.Manifests[1], plan.Manifests[0]} {
		return nil, errors.New("manifests changed")
	}
	if names := linuxUnits(inRoot, inDir); plan.PID <= 0 || len(names) != len(plan.Units) ||
		!slices.Equal(names[:len(names)-1], slices.DeleteFunc(slices.Sorted(maps.Keys(plan.Units)), func(s string) bool { return s == linuxManagerFile })) {
		return nil, errors.New("units and manifests differ")
	}
	return &plan, nil
}

// switched: the new side of name is in the root.
func (l layout) switched(dir, name string, pair [2]uint64) (bool, error) {
	live, err := pathID(filepath.Join(l.root, filepath.FromSlash(name)))
	if err != nil {
		return false, err
	}
	aside, err := pathID(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return false, err
	}
	switch pair {
	case [2]uint64{live, aside}:
		return false, nil
	case [2]uint64{aside, live}:
		return true, nil
	}
	return false, fmt.Errorf("%s is neither the old nor the new one", name)
}

// switchUnit moves both sides of one unit to the other place in one call.
func (l layout) switchUnit(dir, name string, pair [2]uint64, forward bool) error {
	done, err := l.switched(dir, name, pair)
	if err != nil || done == forward {
		return err
	}
	live, aside := filepath.Join(l.root, filepath.FromSlash(name)), filepath.Join(dir, filepath.FromSlash(name))
	if pair[0] != 0 && pair[1] != 0 {
		return exchangePaths(live, aside)
	}
	if (pair[0] == 0) == forward {
		return movePath(aside, live)
	}
	return movePath(live, aside)
}

// order: the manager last, and first on the way back. A start in between runs the version that then takes over.
func (p *linuxSwap) order(forward bool) []string {
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(p.Units)), func(s string) bool { return s == linuxManagerFile })
	names = append(names, linuxManagerFile)
	if !forward {
		slices.Reverse(names)
	}
	return names
}

func (l layout) switchAll(dir string, plan *linuxSwap, forward bool) error {
	for _, name := range plan.order(forward) {
		if err := l.switchUnit(dir, name, plan.Units[name], forward); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return syncFileSystem(l.root)
}

// startLinuxSwap puts the verified package in dir in place. What fails is taken back before it returns, unless the swap
// is still pending then and not linuxRestored. The error is raw text, also about what went wrong on the way back.
func (l layout) startLinuxSwap(dir string, plan *linuxSwap) error {
	// From the first exchange on nothing but renames is needed to end the swap, whatever happens to the free space.
	if err := l.makeLinuxOldDir(); err != nil {
		return err
	}
	for _, base := range []string{l.root, dir} { // a unit can be new in ui, or the last to go
		if err := os.Mkdir(filepath.Join(base, "ui"), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	if err := writeFileSync(filepath.Join(dir, linuxSwapRecord), raw); err != nil {
		return err
	}
	if err := syncFileSystem(l.root); err != nil { // the new files are on the disk before anything depends on them
		return err
	}
	if err := movePath(dir, l.linuxSwapDir()); err != nil {
		return err
	}
	err = syncFileSystem(l.root)
	if err == nil {
		err = l.switchAll(l.linuxSwapDir(), plan, true)
	}
	if err != nil {
		if undoErr := l.undoLinuxSwap(); undoErr != nil {
			return fmt.Errorf("%w\n%s", err, errs.OutputOf(undoErr))
		}
	}
	return err
}

// undoLinuxSwap puts the old version back, from wherever the swap was cut off. After an error the files can be back all
// the same (linuxRestored).
func (l layout) undoLinuxSwap() error {
	dir := l.linuxSwapDir()
	plan, err := l.readLinuxSwap(dir)
	if err == nil {
		err = l.switchAll(dir, plan, false)
	}
	if err == nil {
		err = l.retireLinuxSwap()
	}
	if err != nil {
		return l.linuxSwapError(err.Error())
	}
	return nil
}

// linuxRestored: a swap is pending, but every unit of the old version is in its place. Only its record could not be put
// away, which the next start of a manager tries again.
func (l layout) linuxRestored() bool {
	dir := l.linuxSwapDir()
	plan, err := l.readLinuxSwap(dir)
	if err != nil {
		return false
	}
	for name, pair := range plan.Units {
		if done, err := l.switched(dir, name, pair); err != nil || done {
			return false
		}
	}
	return true
}

func (l layout) makeLinuxOldDir() error {
	old := filepath.Join(l.root, linuxOldDir)
	if err := os.Mkdir(old, 0o755); err != nil && !isRealDir(old) {
		return err
	}
	return nil
}

// retireLinuxSwap ends the swap by one rename; the version in the root stays. Only then is the other one deleted, so
// that a deletion cut off half way is not taken for a swap to undo.
func (l layout) retireLinuxSwap() error {
	if err := l.makeLinuxOldDir(); err != nil { // 0.61.x did not make it
		return err
	}
	if err := movePath(l.linuxSwapDir(), filepath.Join(l.root, linuxOldDir, strconv.FormatInt(time.Now().UnixNano(), 10))); err != nil {
		return err
	}
	_ = host.SyncParent(l.linuxSwapDir()) // done already: at worst a power cut now takes the swap back
	return nil
}

// purgeLinuxOld deletes replaced versions, but not one whose FlutterUI still runs: it reads its files when it needs
// them. The next start of the manager tries again.
func (l layout) purgeLinuxOld(inUse func(dir string) bool) {
	old := filepath.Join(l.root, linuxOldDir)
	if !isRealDir(old) {
		return
	}
	entries, _ := os.ReadDir(old)
	for _, e := range entries {
		if p := filepath.Join(old, e.Name()); !inUse(p) {
			removeBestEffort(p)
		}
	}
	os.Remove(old) // when it is empty
}

// checkInstalled: the root is the package it says it is, unchanged.
func (l layout) checkInstalled(ctx context.Context) (*linuxManifest, error) {
	m, err := readLinuxManifest(l.root)
	if err != nil {
		return nil, err
	}
	err = verifyLinuxPackage(ctx, l.root, m)
	var changed changedFiles
	if !errors.As(err, &changed) {
		return m, err
	}
	var names []string
	extra := true
	for _, f := range changed {
		names = append(names, f.name)
		extra = extra && f.why == notInManifest
	}
	if extra {
		return nil, errs.Newf(errs.NotReady, "整包的文件夹里多出了 %s，自动更新会丢掉它们", linuxNames(names)).WithOutput(changed.Error()).
			WithAdvice("请把它们移到别处，再更新")
	}
	return nil, errs.Newf(errs.NotReady, "整包里的 %s 和安装时不同，自动更新会丢掉这些改动", linuxNames(names)).WithOutput(changed.Error()).
		WithAdvice(fmt.Sprintf("要保留的改动请先备份，再手动更新：%s", l.linuxByHand(linuxReleases)))
}
