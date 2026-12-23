// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
// Package gamesource discovers local emulator instances using their vendor's CLI.
package gamesource

import (
	"context"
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
}

func (s Source) Valid() bool {
	return (s.Kind == "mumu" || s.Kind == "ldplayer" || s.Kind == "modavd") && s.Index >= 0
}

type Player struct {
	Source
	Name      string `json:"name"`
	Running   bool   `json:"running"`
	Ready     bool   `json:"ready"`
	Port      int    `json:"adb_port,omitempty"`
	Error     int    `json:"error_code,omitempty"`
	Message   string `json:"error,omitempty"` // only on the placeholder row of a player that could not be read (Index -1)
	Edition   string `json:"edition,omitempty"`
	enginePID uint32
}

// run replaces the control program in tests. edition is the product name shown next to its instances.
type installation struct {
	kind, exe, data, edition string
	run                      func(ctx context.Context, args ...string) ([]byte, error)
}

// id identifies the installation in game import and keymap discovery alike.
func (i installation) id() string {
	return keymapID(i.kind + "\x00" + strings.ToLower(filepath.Clean(i.exe)) + "\x00" + strings.ToLower(filepath.Clean(i.data)))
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
				found = append(found, installation{kind: "mumu", exe: exe, data: filepath.Join(record.dir, "vms"), edition: record.edition})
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
	for _, i := range installed(s.Kind) {
		if s.Install == "" || i.id() == s.Install {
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
		return nil, errs.Newf(errs.Timeout, "%s 命令超时", i.kind)
	}
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", filepath.Base(i.exe), args[0], err)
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
			list = []Player{{Source: Source{Kind: i.kind, Index: -1}, Error: -1, Message: err.Error()}}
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
		return errs.Newf(errs.LaunchFailed, "MuMu 实例 %d 启动失败：%s", index, reply.Message)
	}
	return nil
}

// Ready returns the player of s once it is running and ready for adb, starting the instance when it is off.
// Browsing and the import use it; the estimate uses Connect, which never starts one.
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

// Connect is Ready for a source that must not be started: a source that is not running is refused with NotReady
// instead of being launched, and one that is running is waited for as there. The estimate uses it, so an emulator
// the user closed stays closed.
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

// ready waits for the player of s to be running and ready for adb. launch: an instance that is off is started once
// (Ready); without it, one that is off is refused (Connect). A running instance is waited for either way.
func (i installation) ready(ctx context.Context, s Source, launch bool) (Player, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	launched := false
	for {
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
			return Player{}, fmt.Errorf("%s info %d: %d", s.Kind, s.Index, p.Error)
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
		if !p.Running && !launched {
			if !launch {
				return Player{}, errs.New(errs.NotReady, "源模拟器没有在运行")
			}
			if err := i.launch(ctx, s.Index); err != nil {
				return Player{}, err
			}
			launched = true
		}
		select {
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				return Player{}, errs.Newf(errs.Timeout, "等待 %s 实例 %d 的本机 ADB 连接超时", s.Kind, s.Index)
			}
			return Player{}, errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		case <-time.After(time.Second):
		}
	}
}
