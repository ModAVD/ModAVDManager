package report

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/diagnostics"
	"modavd/internal/root"
)

// SizeEstimate is what the manager shows before a problem report is collected (ModAVD/ModAVD#316): the bytes each
// instance's own files would add and the bytes of what is always there, before compression. It is a rough upper
// bound by the same rules as Collect (the newest logs of each kind, the failed boots, the manager logs' tails, the
// newest crash dumps), read from the file sizes only; the AUTO-MAS logs and Windows events are not counted.
type SizeEstimate struct {
	Instances map[int]int64 `json:"sizes"`        // by instance number; instances with nothing are left out
	Shared    int64         `json:"shared_bytes"` // logs and dumps shared by all instances
	Limit     int64         `json:"limit_bytes"`  // the package's own total cap (macOS), 0 when there is none
}

// estimateEnv and estimateNow are the environment and clock of EstimateSizes (tests give their own).
var (
	estimateEnv = os.Getenv
	estimateNow = time.Now
)

// EstimateSizes estimates the problem report of r by instance; see SizeEstimate. Unreadable files and folders count
// as empty: an estimate never fails.
func EstimateSizes(r *root.Root) SizeEstimate {
	est := SizeEstimate{Instances: map[int]int64{}}
	perFile := int64(-1) // no cap
	if runtime.GOOS == "darwin" {
		// report_darwin.go: each text at most darwinTextLimit, the package at most darwinTotalLimit
		perFile, est.Limit = 2<<20, 20<<20
	}
	capped := func(n int64) int64 {
		if perFile >= 0 && n > perFile {
			return perFile
		}
		return n
	}
	logDir := filepath.Join(r.Dir, root.LogsDir)
	all, _ := listFiles(logDir)
	var states map[int]diagnostics.State
	if v, err := r.ReadMetadata(); err == nil {
		states, _ = diagnostics.Parse(v.Obj())
	}

	// each instance: emulator logs and logcats (newest 8, or CollectKeep with diagnostics on), bridge logs (newest
	// 10), start-up hang dumps (newest 3), all within the log cap; failed boots' folders (newest 3)
	owners := map[int]bool{}
	for _, f := range all {
		if m := logName.FindStringSubmatch(f.Name()); m != nil {
			if i, ok := diagnosticIndex(m[1]); ok {
				owners[i] = true
			}
		}
		if m := bridgeLogName.FindStringSubmatch(f.Name()); m != nil {
			if i, ok := diagnosticIndex(root.AvdNamePrefix + m[1]); ok {
				owners[i] = true
			}
		}
	}
	dirs, _ := os.ReadDir(logDir)
	for _, d := range dirs {
		if m := bootDiagName.FindStringSubmatch(d.Name()); d.IsDir() && m != nil {
			if i, ok := diagnosticIndex(m[1]); ok {
				owners[i] = true
			}
		}
	}
	for i := range owners {
		name := regexp.QuoteMeta(root.AvdName(i))
		keep, logCap, bootCap := 8, logCapBytes, bootDiagCapBytes
		if states[i].Enabled {
			keep, logCap, bootCap = diagnostics.CollectKeep, diagnosticLogCapBytes, diagnosticBootCapBytes
		}
		var logs int64
		for _, re := range []struct {
			pattern string
			n       int
		}{
			{`(?i)^` + name + `-[0-9]{8}-[0-9]{6}\.log$`, keep},
			{`(?i)^logcat-` + name + `-[0-9]{8}-[0-9]{6}\.txt$`, keep},
			{`(?i)^modavd-bridge-` + strconv.Itoa(i) + `-[0-9]{8}-[0-9]{6}\.log$`, 10},
			{`(?i)^startup-` + name + `-.*-hang-threads\.txt$`, 3},
		} {
			for _, f := range newestByName(all, regexp.MustCompile(re.pattern), re.n) {
				logs += capped(f.Size())
			}
		}
		total := min(logs, logCap)
		var boots []string
		for _, d := range dirs {
			if m := bootDiagName.FindStringSubmatch(d.Name()); d.IsDir() && m != nil && strings.EqualFold(m[1], root.AvdName(i)) {
				boots = append(boots, d.Name())
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(boots)))
		var boot int64
		for k, d := range boots {
			if k == 3 || boot >= bootCap {
				break
			}
			boot += dirBytes(filepath.Join(logDir, d), capped)
		}
		total += min(boot, bootCap)
		if total > 0 {
			est.Instances[i] = total
		}
	}

	// shared: the manager's logs (their tails), the component fetch log, the host samples
	for _, f := range managerLogs {
		if fi, err := os.Stat(filepath.Join(logDir, f.name)); err == nil && fi.Mode().IsRegular() {
			est.Shared += capped(min(fi.Size(), managerLogTailBytes))
		}
	}
	for _, f := range all {
		if strings.EqualFold(f.Name(), "fetch-components.log") || hostSampleName.MatchString(f.Name()) {
			est.Shared += capped(f.Size())
		}
	}
	if runtime.GOOS == "windows" {
		est.Shared += crashDumpBytes(estimateEnv, estimateNow())
	}
	if est.Limit > 0 {
		est.Shared = min(est.Shared, est.Limit)
		for i, n := range est.Instances {
			est.Instances[i] = min(n, est.Limit)
		}
	}
	return est
}

// dirBytes is the size of the regular files directly in dir.
func dirBytes(dir string, capped func(int64) int64) int64 {
	files, _ := listFiles(dir)
	var n int64
	for _, f := range files {
		if f.Mode().IsRegular() {
			n += capped(f.Size())
		}
	}
	return n
}

// crashDumpBytes is crashDumps' choice by size: the newest 3 of the last 7 days in ModAVD's emu-crash-*-mas.db
// folders, a dump over dumpMaxBytes not taken.
func crashDumpBytes(getenv func(string) string, now time.Time) int64 {
	var dumps []fs.FileInfo
	seen := map[string]bool{}
	for _, b := range []struct{ env, sub string }{{"LOCALAPPDATA", `Temp\AndroidEmulator`}, {"TEMP", "AndroidEmulator"}} {
		v := getenv(b.env)
		if v == "" {
			continue
		}
		base, err := filepath.Abs(filepath.Join(v, b.sub))
		if err != nil {
			continue
		}
		base = longPath(base)
		if seen[strings.ToLower(base)] {
			continue
		}
		seen[strings.ToLower(base)] = true
		ents, err := listDir(base, false)
		if err != nil {
			continue
		}
		for _, db := range ents {
			if !db.IsDir() || !crashDB.MatchString(db.Name()) {
				continue
			}
			for _, f := range findFiles(filepath.Join(base, db.Name()), func(n string) bool { return strings.HasSuffix(strings.ToLower(n), ".dmp") }) {
				if f.info.Mode().IsRegular() && !f.info.ModTime().Before(now.AddDate(0, 0, -7)) {
					dumps = append(dumps, f.info)
				}
			}
		}
	}
	sort.SliceStable(dumps, func(i, j int) bool { return dumps[i].ModTime().After(dumps[j].ModTime()) })
	var n int64
	for k, d := range dumps {
		if k == 3 {
			break
		}
		if d.Size() <= dumpMaxBytes {
			n += d.Size()
		}
	}
	return n
}
