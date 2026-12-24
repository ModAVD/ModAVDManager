package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/ui"
)

// One manager per root: a lock file plus a state file under ui.AppDataDir, both named after a hash of the
// root path. The lock is held for the manager's whole life and dies with its process, so a crash never blocks the
// next start; the state file tells a second launch where the running manager listens.

// instanceKey is "ui-<16 hex>" for the root (Windows path or Unix directory identity).
func instanceKey(r *root.Root) string {
	return "ui-" + host.ManagerRootKey(r.Dir)
}

func lockPath(r *root.Root) string  { return filepath.Join(ui.AppDataDir(), instanceKey(r)+".lock") }
func statePath(r *root.Root) string { return filepath.Join(ui.AppDataDir(), instanceKey(r)+".json") }

// state is the content of the state file.
type state struct {
	PID       int    `json:"pid"`
	URL       string `json:"url"` // "http://127.0.0.1:<port>/"
	Port      int    `json:"port"`
	Token     string `json:"token"`
	Root      string `json:"root"`
	StartedAt string `json:"started_at"`
}

type instance struct {
	r    *root.Root
	lock *host.FileLock
	path string // keep the same identity even if the root is moved before release
	left bool   // an earlier manager's state file was still there: it did not get to release
}

// lockInstance takes the root's manager lock; nil (and no error) when another manager holds it.
func lockInstance(r *root.Root) (*instance, error) {
	if err := prepareBrowserDir(); err != nil {
		return nil, err
	}
	lockName := lockPath(r)
	l, ok, err := host.TryLock(lockName)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	// a state file left by a manager that was killed must not send a second launch to a dead port meanwhile
	in := &instance{r: r, lock: l, path: strings.TrimSuffix(lockName, ".lock") + ".json"}
	_, err = os.Lstat(in.path)
	in.left = err == nil
	in.clearState()
	return in, nil
}

// writeState writes the state file atomically (a second launch may read it at any moment).
func (in *instance) writeState(baseURL, token string) error {
	var port int
	fmt.Sscanf(strings.TrimPrefix(baseURL, "http://127.0.0.1:"), "%d", &port)
	data, err := json.MarshalIndent(state{PID: os.Getpid(), URL: baseURL, Port: port, Token: token, Root: in.r.Dir,
		StartedAt: time.Now().Format(time.RFC3339)}, "", "  ")
	if err != nil {
		return err
	}
	if browserFile {
		if err := writeBrowserFile(loginPath(in.path), baseURL, token, port); err != nil {
			return err
		}
	}
	// Publish the address last: a second launch can open the login page immediately.
	if err := writePrivate(in.path, data); err != nil {
		in.clearState()
		return err
	}
	return nil
}

func loginPath(path string) string { return strings.TrimSuffix(path, ".json") + ".html" }

func writePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ui-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func (in *instance) clearState() {
	os.Remove(in.path)
	if browserFile {
		os.Remove(loginPath(in.path))
	}
}

// release removes the state file, then lets go of the lock (in that order: a new manager may write its own state
// as soon as it has the lock). Safe to call twice.
func (in *instance) release() {
	if in.lock == nil {
		return
	}
	in.clearState()
	in.lock.Unlock()
	in.lock = nil
}

// readStateWait reads the running manager's state, waiting up to d for it to appear (that manager may still be
// starting).
func readStateWait(r *root.Root, d time.Duration) (state, error) {
	deadline := time.Now().Add(d)
	for {
		st, err := readState(r)
		if err == nil {
			return st, nil
		}
		if time.Now().After(deadline) {
			return state{}, err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func readState(r *root.Root) (state, error) {
	data, err := os.ReadFile(statePath(r))
	if err != nil {
		return state{}, err
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return state{}, err
	}
	if st.URL == "" || st.Token == "" || !strings.HasPrefix(st.URL, "http://127.0.0.1:") {
		return state{}, errors.New("状态文件内容不对: " + statePath(r))
	}
	return st, nil
}
