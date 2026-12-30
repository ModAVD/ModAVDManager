// Package guestctl is the way to Android that does not need adb (ModAVD/ModAVD#1043): a small program in the guest
// (Main, started by cmd/modavd-preinit from the ramdisk) answers on a virtio-serial port, and QEMU puts the other end of
// it on a Unix socket that only the current user can open (Client).
//
// A request is one line, "<verb> <id>", with an id the client makes up. The answer is "OK <id> <key>=<value> ..." or
// "ERR <id> <reason>". Only the verbs below exist and none takes an argument, so nothing a client sends reaches a shell.
package guestctl

import (
	"errors"
	"fmt"
	"strings"
)

// HelperName is the first argument that makes modavd-preinit the guest's side of this, and its name in the guest.
const HelperName = "modavd-control"

// PortName names the virtio-serial port, in QEMU's arguments and in the guest's sysfs.
const PortName = "org.modavd.control"

const (
	// Status: boot (sys.boot_completed), ss (the pid of system_server, 0 when there is none), down (1 while a shutdown
	// or reboot is under way) and bootid (the kernel's boot_id). down and bootid are missing when they cannot be read,
	// and in a guest that an older modavd started.
	Status = "STATUS"
	// Sync writes the guest's page cache to the virtual disks.
	Sync = "SYNC"
	// Home sends an app in the foreground home; home=app when there was one, home=home when not.
	Home = "HOME"
	// Shutdown syncs and has Android power off: via=android through its framework, via=init when there is no framework
	// to ask, or with framework=silent when it is there but did not begin in time, via=underway when a shutdown runs
	// already. It is answered once the shutdown has begun. If the framework of a booted Android is gone or ends before it
	// has handed over to init, "EV <id> crashed" follows.
	Shutdown = "SHUTDOWN"
	// AfterBoot tells how the work of WorkArg went: boot (the kernel's boot id), and for every part the guest program has
	// taken on "pending" or "<exit code>.<output>.<status output>", both texts in unpadded base64url.
	AfterBoot = "WORK"
)

// ErrUnknown answers a verb the guest program does not have: it is older than the client.
var ErrUnknown = errors.New("unknown request")

const (
	idLen   = 16
	maxLine = 256
	crashed = "crashed"
	silent  = "framework=silent"
)

// HomeCommand presses HOME unless nothing or the home screen is in front (the top resumed activity is the home
// activity's package), and says which: "app" when it pressed it, "home" when not.
const HomeCommand = `home=$(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -n 1); ` +
	`top=$(dumpsys activity activities | grep -m 1 topResumedActivity); ` +
	`case "$top" in ""|*=null*|*" ${home%%/*}/"*) echo home ;; *) input keyevent KEYCODE_HOME && echo app ;; esac`

// parseRequest accepts exactly "<verb> <id>".
func parseRequest(line string) (verb, id string, err error) {
	verb, id, ok := strings.Cut(line, " ")
	if !ok || !validID(id) {
		return "", "", fmt.Errorf("malformed request")
	}
	switch verb {
	case Status, Sync, Home, Shutdown, AfterBoot:
		return verb, id, nil
	}
	return "", id, ErrUnknown
}

func validID(id string) bool {
	return len(id) == idLen && strings.Trim(id, "0123456789abcdef") == ""
}

// Reply holds the values of an OK line.
type Reply map[string]string

// State is what a STATUS answer says about Android.
type State struct {
	Booted    bool // sys.boot_completed, which stays 1 while Android shuts down and after its framework crashed
	Framework bool // system_server runs
	Down      bool // a shutdown or reboot is under way
	// Known: the answer says whether it shuts down. Without that Booted does not mean that Android is there to be used.
	Known  bool
	BootID string
}

// Up: Android has booted, runs and is not on its way down.
func (s State) Up() bool { return s.Known && s.Booted && s.Framework && !s.Down }

// Crashed: Android had booted, but its framework is gone and nobody shuts it down.
func (s State) Crashed() bool { return s.Known && s.Booted && !s.Framework && !s.Down }

// State reads the answer to STATUS.
func (r Reply) State() State {
	down, known := r["down"]
	return State{Booted: r["boot"] == "1", Framework: r["ss"] != "" && r["ss"] != "0", Down: known && down != "0",
		Known: known && r["boot"] != "", BootID: r["bootid"]}
}

// parseReply reads a line of the guest. ok is false for anything that does not answer id: what the guest sent to an
// earlier client can still be in the port.
func parseReply(line, id string) (kind string, r Reply, reason string, ok bool) {
	kind, rest, _ := strings.Cut(line, " ")
	got, rest, _ := strings.Cut(rest, " ")
	if got != id {
		return "", nil, "", false
	}
	switch kind {
	case "OK":
		r = Reply{}
		for _, f := range strings.Fields(rest) {
			if k, v, found := strings.Cut(f, "="); found {
				r[k] = v
			}
		}
	case "ERR", "EV":
		reason = rest
	default:
		return "", nil, "", false
	}
	return kind, r, reason, true
}

// parseProperties reads the list of getprop, a line "[name]: [value]" for each. A value may have more lines; none that is
// asked for here does. No property at all is no answer.
func parseProperties(list string) (map[string]string, error) {
	props := map[string]string{}
	for line := range strings.Lines(list) {
		name, value, ok := strings.Cut(strings.TrimSpace(line), "]: [")
		if ok && strings.HasPrefix(name, "[") && strings.HasSuffix(value, "]") {
			props[name[1:]] = value[:len(value)-1]
		}
	}
	if len(props) == 0 {
		return nil, errors.New("no properties")
	}
	return props, nil
}
