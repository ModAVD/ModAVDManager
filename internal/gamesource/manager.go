// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
// Package gamesource discovers local emulator instances using their vendor's CLI.
package gamesource

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
)

type Source struct {
	Kind    string `json:"kind"`
	Index   int    `json:"index"`
	Install string `json:"installation,omitempty"`
	// Only the manager can attach a folder picked in its native dialog.
	Manual   *ManualInstall `json:"-"`
	BrowseID string         `json:"-"` // UI selection only. CLI calls have no browsing lifetime.
}

func (s Source) Valid() bool {
	return (s.Kind == "mumu" || s.Kind == "ldplayer" || s.Kind == "modavd") && s.Index >= 0
}

// An ADB source is issued by the Windows manager only. Its index is the local
// device port and its installation ID binds the selection to one Android boot.
// It is not a vendor installation or a CLI instance number.
func (s Source) DirectADB() bool {
	if s.Kind != "adb" || s.Index < 1 || s.Index > 65535 || s.Index == 5037 || len(s.Install) != 64 {
		return false
	}
	_, err := hex.DecodeString(s.Install)
	return err == nil
}

type Player struct {
	Source
	Name    string `json:"name"`
	Running bool   `json:"running"`
	Ready   bool   `json:"ready"`
	Port    int    `json:"adb_port,omitempty"`
	Error   int    `json:"error_code,omitempty"`
	Message string `json:"error,omitempty"`  // only on the placeholder row of a player that could not be read (Index -1)
	Output  string `json:"output,omitempty"` // diagnostics for a failed instance listing
	Edition string `json:"edition,omitempty"`

	enginePID    uint32
	launchFailed bool
	unknownState bool // An absent MuMu process flag is not proof the instance is off.
}

// run replaces the control program in tests. edition is the product name shown next to its instances.
type installation struct {
	engineCreated            func(uint32) time.Time
	kind, exe, data, edition string
	expandedID               string      // only when Windows expanded an 8.3 path at discovery
	pinned                   os.FileInfo // identity at the time of a manual selection
	run                      func(ctx context.Context, args ...string) ([]byte, error)
}

// id identifies the installation in game import and keymap discovery alike.
func (i installation) id() string {
	if i.expandedID != "" {
		return i.expandedID
	}
	return i.pathID()
}

func (i installation) pathID() string {
	return keymapID(i.kind + "\x00" + strings.ToLower(filepath.Clean(i.exe)) + "\x00" + strings.ToLower(filepath.Clean(i.data)))
}

// Expand aliases once for identity only. Keep the original paths for vendor commands.
func (i installation) withLongID() installation {
	long := i
	long.exe, long.data = longInstallPath(i.exe), longInstallPath(i.data)
	if long.exe != i.exe || long.data != i.data {
		i.expandedID = long.pathID()
	}
	return i
}

// Existing selections and keymap file IDs may still use the original short paths.
func (i installation) forID(id string) (installation, bool) {
	if id == i.id() {
		return i, true
	}
	if i.expandedID != "" && id == i.pathID() {
		i.expandedID = ""
		return i, true
	}
	return installation{}, false
}

type mumuRecord struct{ dir, edition string }

// mumuInstallations keeps one installation per directory (links resolved, case ignored) in discovery order.
// Older versions keep the control program in shell\.
func mumuInstallations(records []mumuRecord) []installation {
	var found []installation
	seen := make(map[string]bool)
	for _, record := range records {
		if !filepath.IsAbs(record.dir) {
			continue
		}
		key := record.dir
		if resolved, err := filepath.EvalSymlinks(key); err == nil {
			key = resolved
		}
		key = strings.ToLower(filepath.Clean(key))
		if seen[key] {
			continue
		}
		for _, sub := range []string{"nx_main", "shell"} {
			if exe := filepath.Join(record.dir, sub, "MuMuManager.exe"); isFile(exe) {
				i := installation{kind: "mumu", exe: exe, data: filepath.Join(record.dir, "vms"), edition: record.edition}
				found = append(found, i.withLongID())
				seen[key] = true
				break
			}
		}
	}
	return found
}

// locate returns the installation with the source's ID, or the first one found when the source has none.
func locate(s Source) (installation, error) {
	if runtime.GOOS != "windows" {
		return installation{}, errs.New(errs.Unsupported, "从模拟器导入游戏需要 Windows")
	}
	if s.Kind == "modavd" {
		// ModAVD instances are connected by the manager itself, from its own root and port plan.
		return installation{}, errs.New(errs.Unsupported, "ModAVD 实例由管理器自己连接")
	}
	if s.Kind != "mumu" && s.Kind != "ldplayer" {
		return installation{}, errs.New(errs.InvalidArgument, "模拟器类型须为 mumu 或 ldplayer")
	}
	if s.Manual != nil {
		i := s.Manual.install
		if i.kind != s.Kind || i.id() != s.Install {
			return installation{}, errs.New(errs.InvalidArgument, "请选择源模拟器和实例")
		}
		return i, nil
	}
	for _, i := range installed(s.Kind) {
		if s.Install == "" {
			return i, nil
		}
		if i, ok := i.forID(s.Install); ok {
			return i, nil
		}
	}
	return installation{}, errs.Newf(errs.NotFound, "找不到模拟器 %s 的控制程序", s.Kind)
}

// installed lists the installations of one kind: registered ones first, then the default Program Files folders.
func installed(kind string) []installation {
	var result []installation
	pf := os.Getenv("ProgramFiles")
	if kind == "mumu" {
		result = mumuInstallations(append(mumuRecords(),
			mumuRecord{filepath.Join(pf, "NetEase", "MuMu Player 12"), "MuMu Player 12"},
			mumuRecord{filepath.Join(pf, "NetEase", "MuMuPlayer"), "MuMuPlayer"},
		))
	} else if kind == "ldplayer" {
		for _, i := range ldInstallations() {
			if filepath.IsAbs(i.exe) && isFile(i.exe) {
				result = append(result, i)
			}
		}
	}
	return result
}

// Instance numbers are local to an installation, for both MuMu and LDPlayer.
func (i installation) tag(p *Player) {
	p.Install, p.Edition = i.id(), i.edition
}

func isFile(name string) bool { s, err := os.Stat(name); return err == nil && s.Mode().IsRegular() }

func (i installation) command(ctx context.Context, args ...string) ([]byte, error) {
	if i.run != nil {
		return i.run(ctx, args...)
	}
	if i.pinned != nil {
		current, err := os.Stat(i.exe)
		if err != nil || !os.SameFile(i.pinned, current) || i.pinned.Size() != current.Size() || !i.pinned.ModTime().Equal(current.ModTime()) {
			return nil, errs.New(errs.NotFound, "模拟器控制程序已变更，请重新选择安装目录")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, i.exe, args...)
	cmd.Dir = filepath.Dir(i.exe)
	host.HideConsoleCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if ctx.Err() == context.Canceled {
		return nil, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
	if ctx.Err() == context.DeadlineExceeded {
		return nil, errs.Newf(errs.Timeout, "等待 %s 模拟器回应超时", i.kind)
	}
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "源模拟器未能完成操作").WithOutput(fmt.Sprintf("%s %s: %s", filepath.Base(i.exe), args[0], err))
	}
	return out, nil
}

// List returns the instances of every installed player. A player that cannot be read gets one placeholder row
// (Index -1, Error and Message set), so the other players are still listed.
func List(ctx context.Context) ([]Player, error) {
	if runtime.GOOS != "windows" {
		return nil, errs.New(errs.Unsupported, "从模拟器导入游戏需要 Windows")
	}
	return listAll(ctx, append(installed("mumu"), installed("ldplayer")...))
}

func listAll(ctx context.Context, found []installation) ([]Player, error) {
	players := []Player{}
	seen := make(map[string]bool)
	for _, i := range found {
		// Two version records can point to the same installation after an upgrade.
		id := i.id()
		if seen[id] {
			continue
		}
		seen[id] = true
		list, err := i.list(ctx)
		if err != nil {
			if errs.CodeOf(err) == errs.Canceled {
				return nil, err
			}
			list = []Player{{Source: Source{Kind: i.kind, Index: -1}, Error: -1, Message: err.Error(), Output: errs.OutputOf(err)}}
		}
		for pos := range list {
			p := &list[pos]
			i.tag(p)
			if i.kind == "ldplayer" && p.Ready {
				p.Port = ldPort(i.data, *p)
			}
		}
		players = append(players, list...)
	}
	return players, nil
}

func (i installation) list(ctx context.Context) ([]Player, error) {
	if i.kind == "ldplayer" {
		out, err := i.command(ctx, "list2")
		if err != nil {
			return nil, err
		}
		return parseLDPlayers(out)
	}
	out, err := i.command(ctx, "info", "-v", "all")
	if err != nil {
		return nil, err
	}
	return parseMuMuPlayers(out)
}
func (i installation) launch(ctx context.Context, index int) error {
	n := strconv.Itoa(index)
	if i.kind == "ldplayer" {
		_, err := i.command(ctx, "launch", "--index", n)
		return err
	}
	out, err := i.command(ctx, "control", "-v", n, "launch")
	if err != nil {
		return err
	}
	var reply struct {
		Code    *int   `json:"errcode"`
		Message string `json:"errmsg"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return err
	}
	if reply.Code == nil || *reply.Code != 0 {
		code := "missing"
		if reply.Code != nil {
			code = strconv.Itoa(*reply.Code)
		}
		// The vendor message is unstructured and can contain URLs or credentials.
		return errs.Newf(errs.LaunchFailed, "MuMu 实例 %d 未能启动", index).WithOutput("control: errcode=" + code)
	}
	return nil
}

// Ready starts a stopped source and leaves it running. Imports use AcquirePlayer instead.
func Ready(ctx context.Context, s Source) (Player, error) {
	if !s.Valid() {
		return Player{}, errs.New(errs.InvalidArgument, "请选择源模拟器和实例")
	}
	i, err := locate(s)
	if err != nil {
		return Player{}, err
	}
	return i.ready(ctx, s, true)
}

// Connect waits for a running source without starting or stopping it.
func Connect(ctx context.Context, s Source) (Player, error) {
	if !s.Valid() {
		return Player{}, errs.New(errs.InvalidArgument, "请选择源模拟器和实例")
	}
	i, err := locate(s)
	if err != nil {
		return Player{}, err
	}
	return i.ready(ctx, s, false)
}

func (i installation) player(ctx context.Context, s Source) (Player, error) {
	players, err := i.list(ctx)
	if err != nil {
		return Player{}, err
	}
	pos := sort.Search(len(players), func(n int) bool { return players[n].Index >= s.Index })
	if pos == len(players) || players[pos].Index != s.Index {
		return Player{}, errs.Newf(errs.NotFound, "找不到 %s 实例 %d", s.Kind, s.Index)
	}
	p := players[pos]
	if p.Error != 0 {
		return p, errs.Newf(errs.Internal, "未能读取 %s 实例 %d 的状态", s.Kind, s.Index).WithOutput(strconv.Itoa(p.Error))
	}
	return p, nil
}

func (i installation) ready(ctx context.Context, s Source, launch bool) (Player, error) {
	return i.waitReady(ctx, s, launch, nil)
}

type launchProgress struct {
	seenRunning bool
}

// A stopped row can persist after launch. It signals an exit only after
// startup was observed, even if the PID observation window has ended.
func (l *launchProgress) observe(p Player) error {
	if p.launchFailed || (l.seenRunning && !p.Running && !p.Ready && !p.unknownState) {
		return errs.New(errs.LaunchFailed, "源模拟器未能完成操作")
	}
	l.seenRunning = l.seenRunning || p.Running || p.Ready
	return nil
}

func (i installation) waitReady(ctx context.Context, s Source, launch bool, owner *playerUse) (Player, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	p, err := i.player(ctx, s)
	if err != nil {
		return Player{}, err
	}
	progress := launchProgress{seenRunning: p.Running || p.Ready}
	if !progress.seenRunning {
		if p.unknownState {
			return Player{}, errs.New(errs.NotReady, "无法确认 MuMu 实例的运行状态，请先手动打开该实例再试")
		}
		if !launch || p.enginePID != 0 {
			return Player{}, errs.New(errs.NotReady, "源模拟器没有在运行")
		}
		if ctx.Err() != nil {
			return Player{}, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		if owner != nil {
			p, err = owner.launchAndObserve(ctx, i, s, &progress)
		} else {
			err = i.launch(ctx, s.Index)
		}
		if err != nil {
			return Player{}, err
		}
	}
	for {
		if ctx.Err() != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return Player{}, errs.Newf(errs.Timeout, "未能在规定时间内连接到 %s 实例 %d", s.Kind, s.Index)
			}
			return Player{}, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		}
		if owner != nil && owner.boot.pid != 0 && !owner.boot.matches(p) {
			owner.boot = playerBoot{}
		}
		if p.Ready {
			// ldPort uses the edition tagged by listAll; fresh rows from list need it too.
			i.tag(&p)
			if s.Kind == "ldplayer" {
				p.Port = ldPort(i.data, p)
			}
			if p.Port > 0 && p.Port <= 65535 {
				return p, nil
			}
		}
		select {
		case <-ctx.Done():
			continue
		case <-time.After(time.Second):
		}
		p, err = i.player(ctx, s)
		if err != nil {
			return Player{}, err
		}
		if err := progress.observe(p); err != nil {
			if owner != nil {
				owner.boot = playerBoot{}
			}
			return Player{}, err
		}
	}
}
