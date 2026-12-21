// Copyright 2026 Ji Mao Cai
package diag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/diagnostics"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// DiagnosticArchiveArg routes the hidden crash-dump archiver helper subcommand.
const DiagnosticArchiveArg = "__diagnostic_crashes"

// WaitCrashArchiveStopped waits briefly for any background crash-dump archive copy to release its lock.
func (s *Service) WaitCrashArchiveStopped(ctx context.Context, i int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l, free, err := host.Lock(s.LockPath(i, "crash-copy"), 5*time.Second)
	if err != nil {
		return err
	}
	if !free {
		return fmt.Errorf("转储复制仍在收尾")
	}
	l.Unlock()
	return nil
}

var diagnosticCrashDB = regexp.MustCompile(`(?i)^emu-crash-[0-9]+\.[0-9]+\.[0-9]+-mas\.db$`)

// CrashScanState persists the crashpad scan watermark for an instance's diagnostic session.
type CrashScanState struct {
	Policy  diagnostics.State
	Through time.Time
}

// CrashSource describes one validated crashpad .dmp candidate and its ancestor directories.
type CrashSource struct {
	Path    string
	DB      string
	Info    fs.FileInfo
	Parents []CrashParent
}

// CrashParent captures an ancestor directory's identity for TOCTOU validation.
type CrashParent struct {
	Path string
	Info fs.FileInfo
}

// CrashScanPath is <logs>/.mas_<i>-crashscan.json.
func (s *Service) CrashScanPath(i int) string {
	return filepath.Join(s.Root.LogsDir(), "."+root.AvdName(i)+"-crashscan.json")
}

// StartDiagnosticArchive starts bounded background crash-dump copying when diagnostics is enabled.
func (s *Service) StartDiagnosticArchive(i int) {
	if !root.CurrentPlatform().Windows() {
		return
	}
	states, err := diagnostics.Read(s.Root)
	if err != nil {
		s.log().Warnf("实例 %d 读不了诊断策略，未复制崩溃转储: %v", i, err)
		return
	}
	state := states[i]
	if !state.Enabled {
		return
	}
	_, err = host.StartOrphan(filepath.Join(s.Root.Dir, "tools", root.CurrentPlatform().CLI()), []string{DiagnosticArchiveArg,
		s.Root.Dir, strconv.Itoa(i), state.Since, state.CreatedAt, time.Now().UTC().Format(time.RFC3339Nano)},
		host.StartOptions{Env: s.ADB.Env()})
	if err != nil {
		s.log().Warnf("实例 %d 诊断转储后台复制没起来，下次开机重试: %v", i, err)
	}
}

// RunDiagnosticArchive runs the orphaned crash-dump archiver helper.
func RunDiagnosticArchive(args []string, stderr io.Writer, newSvc func(*root.Root, *logx.Logger) *Service) int {
	if len(args) != 5 {
		return 2
	}
	if !root.CurrentPlatform().Windows() {
		fmt.Fprintln(stderr, "当前平台尚不支持崩溃转储归档")
		return 1
	}
	i, err := strconv.Atoi(args[1])
	through, timeErr := time.Parse(time.RFC3339Nano, args[4])
	if err != nil || !root.ValidIndex(i) || timeErr != nil {
		return 2
	}
	r, err := root.New(args[0])
	if err != nil {
		return 1
	}
	s := newSvc(r, logx.New(logx.JSONSink(stderr, logx.Info)))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	expected := diagnostics.State{Enabled: true, Since: args[2], CreatedAt: args[3]}
	if err := s.ArchiveDiagnosticCrashes(ctx, i, expected, through); err != nil {
		s.log().Warnf("实例 %d 诊断转储未复制完整，下次开机重试: %v", i, err)
		return 1
	}
	return 0
}

// ArchiveDiagnosticCrashes copies new crashpad dumps into the instance's diagnostic archive.
func (s *Service) ArchiveDiagnosticCrashes(ctx context.Context, i int, expected diagnostics.State, through time.Time) error {
	lock, ok, err := host.Lock(s.LockPath(i, "crash-copy"), 5*time.Second)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	defer lock.Unlock()
	states, err := diagnostics.Read(s.Root)
	if err != nil {
		return err
	}
	if !expected.Enabled || states[i] != expected {
		return nil
	}
	if err := s.PruneCrashStaging(i); err != nil {
		return err
	}
	since := through.Add(-diagnostics.MaxAge)
	var previous CrashScanState
	if b, err := root.ReadFileShared(s.CrashScanPath(i)); err == nil {
		if err := json.Unmarshal(b, &previous); err != nil {
			return err
		}
		if previous.Policy == expected && previous.Through.After(since) {
			since = previous.Through
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	sources, err := DiagnosticCrashSources(since, through)
	if err != nil {
		return err
	}
	copyCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-watchDone:
				return
			case <-copyCtx.Done():
				return
			case <-ticker.C:
				current, err := diagnostics.Read(s.Root)
				if err != nil || current[i] != expected {
					cancel()
					return
				}
			}
		}
	}()
	for _, source := range sources {
		if err := copyCtx.Err(); err != nil {
			if s.CrashPolicyChanged(i, expected) {
				return nil
			}
			return err
		}
		if source.Info.Size() > diagnostics.MaxBytes {
			return fmt.Errorf("转储 %s 超过诊断保留总量，未复制", source.Info.Name())
		}
		free, err := DiagnosticDiskFree(s.Root.LogsDir())
		if err != nil {
			return err
		}
		if free < diagnostics.MinFreeBytes+uint64(source.Info.Size()) {
			return fmt.Errorf("磁盘空间不足，转储复制暂缓")
		}
		if err := s.CopyAndPublishCrash(copyCtx, i, expected, source); err != nil {
			if s.CrashPolicyChanged(i, expected) {
				return nil
			}
			return err
		}
	}
	config, err := s.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer config.Unlock()
	retention, err := s.RetentionLock()
	if err != nil {
		return err
	}
	defer retention.Unlock()
	states, err = diagnostics.Read(s.Root)
	if err != nil {
		return err
	}
	if states[i] != expected || copyCtx.Err() != nil {
		return nil
	}
	if _, err := s.Instance(i); err != nil {
		return err
	}
	if previous.Policy == expected && previous.Through.After(through) {
		return nil
	}
	b, err := json.Marshal(CrashScanState{Policy: expected, Through: through})
	if err != nil {
		return err
	}
	path := s.CrashScanPath(i)
	tmp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// CrashPolicyChanged reports whether diagnostics metadata for instance i no longer equals expected.
func (s *Service) CrashPolicyChanged(i int, expected diagnostics.State) bool {
	states, err := diagnostics.Read(s.Root)
	return err == nil && states[i] != expected
}

// PruneCrashStaging removes stale crash-dump staging temp files for instance i.
func (s *Service) PruneCrashStaging(i int) error {
	lock, err := s.RetentionLock()
	if err != nil {
		return err
	}
	defer lock.Unlock()
	entries, err := os.ReadDir(s.Root.LogsDir())
	if err != nil {
		return err
	}
	prefix := "." + root.AvdName(i) + "-crash-copy-"
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(s.Root.LogsDir(), entry.Name())
		info, err := snapshotLog(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if busy, gone := FileInUse(path); busy || gone {
			continue
		}
		if RemoveLog(LogFile{Path: path, Name: entry.Name(), Size: info.Size(), Mtime: info.ModTime(), Info: info}, s.log()) == UnlinkFailed {
			return fmt.Errorf("未完成的转储副本 %s 无法清理", entry.Name())
		}
	}
	return nil
}

// DiagnosticCrashSources scans crashpad databases for .dmp files in [since, through].
func DiagnosticCrashSources(since, through time.Time) ([]CrashSource, error) {
	var sources []CrashSource
	seen := map[string]bool{}
	var bases []string
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		bases = append(bases, filepath.Join(local, "Temp", "AndroidEmulator"))
	}
	if temp := os.TempDir(); temp != "" {
		bases = append(bases, filepath.Join(temp, "AndroidEmulator"))
	}
	for _, base := range bases {
		base, _ = filepath.Abs(base)
		key := strings.ToLower(filepath.Clean(base))
		if seen[key] {
			continue
		}
		seen[key] = true
		baseInfo, err := snapshotLog(base)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !baseInfo.IsDir() || baseInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			return nil, err
		}
		for _, db := range entries {
			if !db.IsDir() || !diagnosticCrashDB.MatchString(db.Name()) || db.Type()&os.ModeSymlink != 0 {
				continue
			}
			dbPath := filepath.Join(base, db.Name())
			parents := map[string]fs.FileInfo{base: baseInfo}
			err = filepath.WalkDir(dbPath, func(path string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				info, err := snapshotLog(path)
				if err != nil {
					return err
				}
				if info.Mode()&os.ModeSymlink != 0 {
					if entry.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if info.IsDir() {
					parents[path] = info
					return nil
				}
				if !info.Mode().IsRegular() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".dmp") || info.ModTime().Before(since) || info.ModTime().After(through) {
					return nil
				}
				candidate := CrashSource{Path: path, DB: db.Name(), Info: info}
				for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
					parentInfo, ok := parents[parent]
					if !ok {
						return fmt.Errorf("转储父目录身份未知: %s", parent)
					}
					candidate.Parents = append(candidate.Parents, CrashParent{Path: parent, Info: parentInfo})
					if strings.EqualFold(parent, base) {
						break
					}
				}
				sources = append(sources, candidate)
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(sources, func(a, b int) bool { return sources[a].Info.ModTime().Before(sources[b].Info.ModTime()) })
	return sources, nil
}

// CrashParentsUnchanged re-verifies all ancestor directories of source against TOCTOU swaps.
func CrashParentsUnchanged(source CrashSource) bool {
	for _, parent := range source.Parents {
		current, err := snapshotLog(parent.Path)
		if err != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(parent.Info, current) {
			return false
		}
	}
	return true
}

type crashContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r crashContextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(b)
}

// CopyDiagnosticDump copies a bounded crash dump under ctx; tests replace it.
var CopyDiagnosticDump = func(ctx context.Context, output io.Writer, input io.Reader, size int64) (int64, error) {
	return io.Copy(output, io.LimitReader(crashContextReader{ctx: ctx, reader: input}, size))
}

// CopyAndPublishCrash copies one validated crash dump and publishes it under retention and config locks.
func (s *Service) CopyAndPublishCrash(ctx context.Context, i int, expected diagnostics.State, source CrashSource) error {
	if !CrashParentsUnchanged(source) {
		return fmt.Errorf("转储目录身份变化，未复制")
	}
	input, err := root.OpenShared(source.Path)
	if err != nil {
		return err
	}
	defer input.Close()
	opened, err := input.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(source.Info, opened) || opened.Size() != source.Info.Size() || !opened.ModTime().Equal(source.Info.ModTime()) {
		return fmt.Errorf("转储身份变化，未复制")
	}
	if err := os.MkdirAll(s.Root.LogsDir(), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Root.LogsDir(), "."+root.AvdName(i)+"-crash-copy-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	n, copyErr := CopyDiagnosticDump(ctx, io.MultiWriter(tmp, hash), input, opened.Size())
	closeErr := tmp.Close()
	current, statErr := snapshotLog(source.Path)
	finished, handleErr := input.Stat()
	if err := errors.Join(copyErr, closeErr, statErr, handleErr, ctx.Err()); err != nil {
		return err
	}
	if n != opened.Size() || !current.Mode().IsRegular() || !os.SameFile(opened, current) || !os.SameFile(opened, finished) ||
		current.Size() != opened.Size() || finished.Size() != opened.Size() || !current.ModTime().Equal(opened.ModTime()) ||
		!finished.ModTime().Equal(opened.ModTime()) || !CrashParentsUnchanged(source) {
		return fmt.Errorf("复制时转储变化，未发布")
	}
	config, err := s.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer config.Unlock()
	retention, err := s.RetentionLock()
	if err != nil {
		return err
	}
	defer retention.Unlock()
	states, err := diagnostics.Read(s.Root)
	if err != nil {
		return err
	}
	if states[i] != expected || ctx.Err() != nil {
		return nil
	}
	if _, err := s.Instance(i); err != nil {
		return err
	}
	dir := filepath.Join(s.Root.LogsDir(), root.AvdName(i)+"-crashdumps")
	if info, err := snapshotLog(dir); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("诊断转储目录不是常规目录")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dirInfo, err := snapshotLog(dir)
	if err != nil {
		return err
	}
	guard, err := holdDiagnosticDirectory(dir, dirInfo)
	if err != nil {
		return err
	}
	defer guard.Close()
	dbHash := sha256.Sum256([]byte(source.DB))
	name := hex.EncodeToString(dbHash[:4]) + "-" + hex.EncodeToString(hash.Sum(nil)[:12]) + "-" + source.Info.Name()
	if err := os.Chtimes(tmp.Name(), opened.ModTime(), opened.ModTime()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	guard.Close()
	plan, err := s.DiagnosticCleanup(i, false)
	if err != nil {
		return err
	}
	_, _, err = ApplyCleanup(plan, s.log())
	return err
}
