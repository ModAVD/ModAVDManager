package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/host"
	"modavd/internal/logx"
)

const (
	// A broken CLI can leave a descendant holding the output pipe open.
	uiBackendProbeWaitDelay = time.Second
	// Retry transient failures without spawning the probe for every UI job.
	uiBackendProbeRetryDelay = 5 * time.Second
)

var errCLIBackendABI = errors.New("incompatible CLI UI backend ABI")

type uiBackendVersionEnvelope struct {
	OK   bool `json:"ok"`
	Data struct {
		Version string `json:"version"`
		ABI     int    `json:"ui_backend_abi"`
	} `json:"data"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func decodeUIBackendVersion(out []byte) (uiBackendVersionEnvelope, error) {
	var env uiBackendVersionEnvelope
	if err := json.Unmarshal(out, &env); err != nil {
		return env, fmt.Errorf("invalid UI backend version response: %w", err)
	}
	return env, nil
}

func (env uiBackendVersionEnvelope) version() (string, error) {
	if !env.OK || env.Data.Version == "" {
		return "", errors.New("invalid UI backend version response")
	}
	if env.Data.ABI != buildinfo.UIBackendABI {
		return "", fmt.Errorf("%w: got %d, expected %d", errCLIBackendABI, env.Data.ABI, buildinfo.UIBackendABI)
	}
	return env.Data.Version, nil
}

// realUIBackendVersion opts into the private UI-to-CLI contract. An older
// CLI may have the same release version, but can't advertise this ABI.
func realUIBackendVersion(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cliVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--json", "version", "--ui-backend")
	cmd.WaitDelay = uiBackendProbeWaitDelay
	host.HideConsoleCmd(cmd)
	out, runErr := cmd.Output()
	env, decodeErr := decodeUIBackendVersion(out)
	if runErr != nil {
		var exitErr *exec.ExitError
		if ctx.Err() == nil && errors.As(runErr, &exitErr) && decodeErr == nil && !env.OK && env.Error.Code == "usage" {
			// The released CLI returns structured usage for an unknown flag.
			return "", fmt.Errorf("%w: %v", errCLIBackendABI, runErr)
		}
		return "", runErr
	}
	if decodeErr != nil {
		return "", decodeErr
	}
	return env.version()
}

type cliBackendProbeStamp struct {
	file           os.FileInfo
	managerVersion string
}

func (a cliBackendProbeStamp) sameFile(b cliBackendProbeStamp) bool {
	return a.file != nil && b.file != nil &&
		a.file.Size() == b.file.Size() && a.file.ModTime().Equal(b.file.ModTime()) &&
		os.SameFile(a.file, b.file)
}

func (a cliBackendProbeStamp) matches(b cliBackendProbeStamp) bool {
	return a.managerVersion == b.managerVersion && a.sameFile(b)
}

func readCLIBackendProbeStamp(path, version string) (cliBackendProbeStamp, error) {
	// File.Stat captures identity from this open handle. On Windows, os.Stat
	// may defer loading that identity until SameFile and reopen the old path,
	// by which time it can refer to the replacement instead.
	f, err := os.Open(path)
	if err != nil {
		return cliBackendProbeStamp{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return cliBackendProbeStamp{}, err
	}
	if !st.Mode().IsRegular() {
		return cliBackendProbeStamp{}, fmt.Errorf("not a regular executable file: %s", path)
	}
	return cliBackendProbeStamp{file: st, managerVersion: version}, nil
}

type cliBackendProbeEntry struct {
	stamp      cliBackendProbeStamp
	done       chan struct{}
	compatible bool
	retryAfter time.Time // zero for definitive results
}

type cliBackendProbeCache struct {
	mu    sync.Mutex
	paths map[string]*cliBackendProbeEntry
}

var packagedCLIProbeCache cliBackendProbeCache

const cliBackendProbeCacheLimit = 32

func packagedCLICompatible(path string, l *logx.Logger) bool {
	return packagedCLIProbeCache.check(path, buildinfo.Version, time.Now, realUIBackendVersion, l)
}

func (c *cliBackendProbeCache) check(path, version string, now func() time.Time, probe func(string) (string, error), l *logx.Logger) bool {
	stamp, err := readCLIBackendProbeStamp(path, version)
	if err != nil {
		return false
	}
	c.mu.Lock()
	if entry := c.paths[path]; entry != nil && entry.stamp.matches(stamp) {
		if waiting := entry.done; waiting != nil {
			c.mu.Unlock()
			<-waiting
			return entry.compatible
		}
		if entry.retryAfter.IsZero() || now().Before(entry.retryAfter) {
			ok := entry.compatible
			c.mu.Unlock()
			return ok
		}
	}
	entry := &cliBackendProbeEntry{stamp: stamp, done: make(chan struct{})}
	if c.paths == nil {
		c.paths = make(map[string]*cliBackendProbeEntry)
	}
	c.paths[path] = entry
	c.mu.Unlock()

	v, err := probe(path)
	after, statErr := readCLIBackendProbeStamp(path, version)
	stable := statErr == nil && stamp.sameFile(after)
	ok := stable && err == nil && v == version
	c.mu.Lock()
	entry.compatible = ok
	if !stable && c.paths[path] == entry {
		// The answer can't be assigned to either identity with certainty.
		// A subsequent request will probe the current executable afresh.
		delete(c.paths, path)
	}
	if err != nil && !errors.Is(err, errCLIBackendABI) {
		entry.retryAfter = now().Add(uiBackendProbeRetryDelay)
	}
	close(entry.done)
	entry.done = nil
	if len(c.paths) > cliBackendProbeCacheLimit {
		for path, old := range c.paths {
			if old != entry && old.done == nil {
				delete(c.paths, path)
				if len(c.paths) <= cliBackendProbeCacheLimit {
					break
				}
			}
		}
	}
	c.mu.Unlock()

	if stable && l != nil {
		switch {
		case err != nil:
			l.Warnf("读不出 %s 的版本，管理器改在自己进程里执行操作: %v", path, err)
		case !ok:
			l.Warnf("%s 的版本（%s）和管理器（%s）不一样，管理器改在自己进程里执行操作", path, v, version)
		}
	}
	return ok
}
