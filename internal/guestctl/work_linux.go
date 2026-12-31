//go:build linux

package guestctl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modavd/internal/guest/scripts"
)

const scriptLabel = "u:object_r:shell_data_file:s0"

// bootWork is the work after a boot. It ends with this boot: one that Android starts by itself loads the ramdisk and
// this program again, and when only the framework restarts, the scripts' watchers live on.
type bootWork struct {
	plan WorkPlan

	mu    sync.Mutex
	parts WorkResult
}

func newBootWork(cmdline string) *bootWork {
	plan := parseWork(cmdline)
	return &bootWork{plan: plan, parts: plan.Unread()}
}

// answer lists the parts, each with a space in front.
func (w *bootWork) answer() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var b strings.Builder
	for name, part := range w.parts {
		b.WriteString(" " + name + "=" + part.String())
	}
	return b.String()
}

// run does the parts as the host would after a boot: the watch after the disk, the others beside them.
func (w *bootWork) run() {
	if len(w.parts) == 0 || !wait(bootWait, 500*time.Millisecond, booted) || getprop("sys.shutdown.requested") != "" {
		return
	}
	var parts sync.WaitGroup
	parts.Go(func() {
		w.do(DownloadDisk, w.downloadDisk)
		w.do(ResourceWatch, w.resourceWatch)
	})
	parts.Go(func() { w.do(Prefetch, w.prefetch) })
	parts.Go(func() {
		var probe func()
		w.do(NetProbe, func() (part WorkPart, err error) { probe, err = w.netProbe(); return part, err })
		if probe != nil {
			probe() // nobody waits for it
		}
	})
	parts.Wait()
}

// do runs a part that was asked for. One that could not even begin goes back to the host.
func (w *bootWork) do(name string, run func() (WorkPart, error)) {
	w.mu.Lock()
	_, mine := w.parts[name]
	w.mu.Unlock()
	if !mine {
		return
	}
	part, err := run()
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		kmsg(name + " left to the host: " + err.Error())
		delete(w.parts, name)
		return
	}
	w.parts[name] = part
}

func (w *bootWork) downloadDisk() (WorkPart, error) {
	if w.plan.DownloadDisk == off {
		return runScript(scripts.DownloadDisk, false, off)
	}
	return runScript(scripts.DownloadDisk, true, "daemon")
}

// Nothing of an earlier boot runs any more, so "off" has nothing to end in this part and the next two.
func (w *bootWork) resourceWatch() (WorkPart, error) {
	if w.plan.ResourceWatch == off {
		return WorkPart{}, nil
	}
	return runScript(scripts.ResWatch, true, "daemon")
}

func (w *bootWork) prefetch() (WorkPart, error) {
	if w.plan.Prefetch == off {
		return WorkPart{}, nil
	}
	var id string
	err := inInit(func() error {
		b, err := os.ReadFile(scripts.Dir + "/" + scripts.PrefetchTool)
		id = ToolID(b)
		return err
	})
	if err != nil || id != w.plan.Prefetch {
		return WorkPart{}, errors.New("its program is missing or another version")
	}
	args := []string{"daemon"}
	if w.plan.App != "" {
		args = append(args, w.plan.App)
	}
	return runScript(scripts.LaunchPrefetch, true, args...)
}

// netProbe returns what starts the probe, nil when it is off. The script judges Wi-Fi if there is one, else mobile
// data, and reconnects only what it finds. Through adb it comes seconds after the host has saved or restored the Wi-Fi
// network. Here it would find mobile data alone, and Wi-Fi would come up later and fail for good (ModAVD/ModAVD#897).
func (w *bootWork) netProbe() (func(), error) {
	if w.plan.NetProbe == off {
		return nil, nil
	}
	path, err := putScript(scripts.NetProbe)
	if err != nil {
		return nil, err
	}
	return func() {
		down := func() bool { return getprop("sys.shutdown.requested") != "" }
		wait(wifiWait, time.Second, func() bool { return down() || wifiReady() })
		if down() {
			return
		}
		// As shell, like through adb: what it changes are settings a shell may change.
		if out, code := asAdb("su", "2000", "sh", path, "daemon", scripts.FallbackProbeURL); code != 0 {
			kmsg("connectivity check not started: " + strings.TrimSpace(out))
		}
	}, nil
}

// wifiWait is for a slow computer. A guest whose user has turned Wi-Fi off waits for all of it.
const wifiWait = 30 * time.Second

// wifiReady: Wi-Fi is connected, or this boot has none. The kernel module makes wlan0 on top of another device.
func wifiReady() bool {
	if lower, _ := filepath.Glob("/sys/class/net/wlan0/lower_*"); len(lower) == 0 {
		return true
	}
	out, _ := run(10*time.Second, androidEnv(), "/system/bin/dumpsys", "connectivity")
	return hasWiFi(out)
}

// runScript runs a script as root, then its "status".
func runScript(name string, status bool, args ...string) (part WorkPart, err error) {
	path, err := putScript(name)
	if err != nil {
		return part, err
	}
	part.Out, part.Code = asAdb(append([]string{"sh", path}, args...)...)
	if status {
		part.Status, _ = asAdb("sh", path, "status")
	}
	return part, nil
}

// putScript puts the script where adb push would, with the same owner, mode and label.
func putScript(name string) (path string, err error) {
	content, err := scripts.Read(name)
	if err != nil {
		return "", err
	}
	path = scripts.Dir + "/" + name
	return path, inInit(func() error {
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, content) {
			return nil
		}
		return replaceFile(path, content, func(fd int) error { return own(fd, shellUID, shellUID, 0o644, scriptLabel) })
	})
}

// asAdb runs a command the way a root shell of adb would: this program is kept from the OOM killer, what adbd starts
// is not. There is no time limit, as ending a script halfway could leave a disk half made.
func asAdb(command ...string) (out string, code int) {
	args := append([]string{"-c", `echo 0 > /proc/self/oom_score_adj; exec "$@" 2>&1`, "sh"}, command...)
	env := androidEnv()
	if env == nil {
		env = []string{"PATH=/system/bin"}
	}
	env = append(env, "HOME=/", "TMPDIR="+scripts.Dir)
	out, err := runContext(context.Background(), env, "/system/bin/sh", args...)
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return out, exit.ExitCode()
	case err != nil:
		return out + err.Error(), 1
	}
	return out, 0
}
