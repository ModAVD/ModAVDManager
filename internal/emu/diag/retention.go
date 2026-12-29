// Copyright 2026 Ji Mao Cai
package diag

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/diagnostics"
	"modavd/internal/emu/contract"
	"modavd/internal/host"
	"modavd/internal/logx"
)

// LogKind categorizes a retained log artifact.
type LogKind uint8

const (
	EmulatorLog LogKind = iota
	GuestLog
	BridgeLog
	FailedBoot
	CrashDump
)

var logOwner = regexp.MustCompile(`^(?:logcat-mas_|mas_|modavd-bridge-)([0-9]+)-`)
var crashDirName = regexp.MustCompile(`^mas_([0-9]+)-crashdumps$`)
var crashInternalName = regexp.MustCompile(`^\.mas_([0-9]+)-(?:crash-copy-.+|crashscan\.json)$`)
var pendingBootName = regexp.MustCompile(`^\.mas_([0-9]+)-[0-9]{8}-[0-9]{6}-bootfail-([0-9]+)-([0-9]+)-.+$`)

// RetainedLog binds a LogFile snapshot to its instance index and kind.
type RetainedLog struct {
	LogFile
	Index int
	Kind  LogKind
}

// CleanupPlan is a snapshot of closed files selected for deletion and their byte total.
type CleanupPlan struct {
	Files []LogFile
	Bytes int64
}

// ClassifyLog determines the instance index and LogKind of a managed log entry.
func ClassifyLog(f LogFile) (RetainedLog, bool) {
	m := logOwner.FindStringSubmatch(f.Name)
	if m == nil {
		return RetainedLog{}, false
	}
	i, err := strconv.Atoi(m[1])
	if err != nil {
		return RetainedLog{}, false
	}
	kind := EmulatorLog
	switch {
	case f.Dir:
		kind = FailedBoot
	case strings.HasPrefix(f.Name, "logcat-"):
		kind = GuestLog
	case strings.HasPrefix(f.Name, "modavd-bridge-"):
		kind = BridgeLog
	}
	return RetainedLog{LogFile: f, Index: i, Kind: kind}, true
}

// ClosedLogs filters files down to closed, classified retained logs.
func ClosedLogs(files []LogFile) []RetainedLog {
	var closed []RetainedLog
	inUse := inUseCheck()
	for _, f := range files {
		if !f.Dir {
			if busy, gone := inUse(f.Path); busy || gone {
				continue
			}
		}
		if r, ok := ClassifyLog(f); ok {
			closed = append(closed, r)
		}
	}
	return closed
}

// PlanCleanup protects each diagnostic instance with its own quota. The normal root-wide quota never consumes it.
func PlanCleanup(files []RetainedLog, i, keep int, normalCap int64, states map[int]diagnostics.State, lowDisk bool, now time.Time) CleanupPlan {
	drop := map[string]LogFile{}
	add := func(f RetainedLog) { drop[f.Path] = f.LogFile }
	var byKind = map[LogKind][]RetainedLog{}
	for _, f := range files {
		on := states[f.Index].Enabled && !lowDisk
		if f.Kind == CrashDump && !on {
			add(f)
			continue
		}
		if on && f.Kind != BridgeLog && f.Mtime.Before(now.Add(-diagnostics.MaxAge)) {
			add(f)
			continue
		}
		if f.Index == i {
			byKind[f.Kind] = append(byKind[f.Kind], f)
		}
	}
	for kind, group := range byKind {
		on := states[i].Enabled && !lowDisk
		limit := keep
		if on {
			if kind != FailedBoot {
				continue
			}
			limit = diagnostics.BootKeep
		} else if kind == FailedBoot {
			limit = BootDiagKeep
		}
		sort.Slice(group, func(a, b int) bool {
			if !group[a].Mtime.Equal(group[b].Mtime) {
				return group[a].Mtime.After(group[b].Mtime)
			}
			return group[a].Name > group[b].Name
		})
		if len(group) > limit {
			for _, f := range group[limit:] {
				add(f)
			}
		}
	}
	pools := map[int][]RetainedLog{}
	for _, f := range files {
		if _, gone := drop[f.Path]; gone {
			continue
		}
		pool := -1
		if states[f.Index].Enabled && !lowDisk {
			if f.Kind == BridgeLog {
				continue
			}
			pool = f.Index
		}
		pools[pool] = append(pools[pool], f)
	}
	for pool, group := range pools {
		cap := normalCap
		if pool >= 0 {
			cap = diagnostics.MaxBytes
		}
		var total int64
		for _, f := range group {
			total += f.Size
		}
		sort.Slice(group, func(a, b int) bool {
			if !group[a].Mtime.Equal(group[b].Mtime) {
				return group[a].Mtime.Before(group[b].Mtime)
			}
			return group[a].Name < group[b].Name
		})
		for _, f := range group {
			if total <= cap {
				break
			}
			add(f)
			total -= f.Size
		}
	}
	plan := CleanupPlan{}
	for _, f := range drop {
		plan.Files = append(plan.Files, f)
		plan.Bytes += f.Size
	}
	SortLogFiles(plan.Files, false)
	return plan
}

// RemoveRetainedLog removes one planned log entry; tests replace it.
var RemoveRetainedLog = RemoveLog

// ApplyCleanup executes a CleanupPlan and reports removed counts and freed bytes.
func ApplyCleanup(plan CleanupPlan, log *logx.Logger) (removed int, freed int64, err error) {
	for _, f := range plan.Files {
		switch RemoveRetainedLog(f, log) {
		case UnlinkRemoved:
			removed++
			freed += f.Size
		case UnlinkFailed:
			err = errors.Join(err, fmt.Errorf("日志 %s 未能删除，可重试关闭诊断模式", f.Name))
		}
	}
	return removed, freed, err
}

// RetentionLock acquires the cross-process log retention lock.
func (s *Service) RetentionLock() (*host.FileLock, error) {
	if err := os.MkdirAll(s.Root.LogsDir(), 0o755); err != nil {
		return nil, err
	}
	l, ok, err := host.Lock(filepath.Join(s.Root.LogsDir(), ".modavd-retention.lock"), 5*time.Second)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("正在清理日志，稍后重试")
	}
	return l, nil
}

// DiagnosticDiskFree reads available disk space for retention decisions; tests replace it.
var DiagnosticDiskFree = host.DiskFree

// DiagnosticCleanup builds a CleanupPlan while RetentionLock is held.
func (s *Service) DiagnosticCleanup(i int, previewOff bool) (CleanupPlan, error) {
	states, err := diagnostics.Read(s.Root)
	if err != nil {
		return CleanupPlan{}, err
	}
	free, err := DiagnosticDiskFree(s.Root.LogsDir())
	if err != nil {
		return CleanupPlan{}, err
	}
	low := free < diagnostics.MinFreeBytes
	if previewOff {
		st := states[i]
		st.Enabled = false
		states[i] = st
	}
	for index, st := range states {
		if previewOff {
			break
		}
		marker := filepath.Join(s.Root.LogsDir(), fmt.Sprintf(".mas_%d-diagnostics-lowdisk", index))
		if st.Enabled && low {
			if f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
				f.Close()
				s.log().Warnf("实例 %d 所在盘剩余不足 20 GiB，诊断日志暂按平常规则保留", index)
			}
		} else {
			os.Remove(marker)
		}
	}
	files, err := ManagedLogFiles(s.Root.LogsDir())
	if err != nil {
		return CleanupPlan{}, err
	}
	closed := ClosedLogs(files)
	entries, err := os.ReadDir(s.Root.LogsDir())
	if err != nil {
		return CleanupPlan{}, err
	}
	for _, entry := range entries {
		if match := pendingBootName.FindStringSubmatch(entry.Name()); match != nil && entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			index, _ := strconv.Atoi(match[1])
			pid, pidErr := strconv.ParseUint(match[2], 10, 32)
			created, createdErr := strconv.ParseUint(match[3], 10, 64)
			if pidErr != nil || createdErr != nil || pid == 0 || created == 0 {
				continue
			}
			if (host.Process{PID: uint32(pid), Created: created}).Alive() {
				continue
			}
			path := filepath.Join(s.Root.LogsDir(), entry.Name())
			info, err := snapshotLog(path)
			if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
				closed = append(closed, RetainedLog{LogFile: LogFile{Path: path, Name: entry.Name(), Dir: true, Size: DirSize(path), Mtime: info.ModTime(), Info: info}, Index: index, Kind: FailedBoot})
			}
			continue
		}
		if match := crashInternalName.FindStringSubmatch(entry.Name()); match != nil && entry.Type().IsRegular() {
			index, _ := strconv.Atoi(match[1])
			if !states[index].Enabled {
				path := filepath.Join(s.Root.LogsDir(), entry.Name())
				info, err := snapshotLog(path)
				if err == nil && info.Mode().IsRegular() {
					if busy, gone := FileInUse(path); !busy && !gone {
						closed = append(closed, RetainedLog{LogFile: LogFile{Path: path, Name: entry.Name(), Size: info.Size(), Mtime: info.ModTime(), Info: info}, Index: index, Kind: CrashDump})
					}
				}
			}
			continue
		}
		match := crashDirName.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		index, _ := strconv.Atoi(match[1])
		dir := filepath.Join(s.Root.LogsDir(), entry.Name())
		info, err := snapshotLog(dir)
		if err != nil {
			s.log().Warnf("诊断转储 %s 读不了，跳过这一项: %v", entry.Name(), err)
			continue
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			s.log().Warnf("诊断转储 %s 不是常规目录，跳过这一项", entry.Name())
			continue
		}
		if !states[index].Enabled || low {
			closed = append(closed, RetainedLog{LogFile: LogFile{Path: dir, Name: entry.Name(), Dir: true, Size: DirSize(dir), Mtime: info.ModTime(), Info: info}, Index: index, Kind: CrashDump})
			continue
		}
		for _, f := range RegularCrashFiles(dir) {
			closed = append(closed, RetainedLog{LogFile: f, Index: index, Kind: CrashDump})
		}
	}
	return PlanCleanup(closed, i, contract.LogKeepPerInstance, contract.LogsDirMaxBytes, states, low, time.Now()), nil
}

// RegularCrashFiles lists closed regular crash dump files in dir.
func RegularCrashFiles(dir string) []LogFile {
	entries, _ := os.ReadDir(dir)
	var files []LogFile
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := snapshotLog(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if busy, gone := FileInUse(p); !busy && !gone {
			files = append(files, LogFile{Path: p, Name: e.Name(), Size: info.Size(), Mtime: info.ModTime(), Info: info})
		}
	}
	return files
}

// CleanupDiagnostics acquires RetentionLock and applies the cleanup plan for instance i.
func (s *Service) CleanupDiagnostics(ctx context.Context, i int) (int, int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	l, err := s.RetentionLock()
	if err != nil {
		return 0, 0, err
	}
	defer l.Unlock()
	plan, err := s.DiagnosticCleanup(i, false)
	if err != nil {
		return 0, 0, err
	}
	removed, freed, err := ApplyCleanup(plan, s.log())
	return removed, freed, err
}
