package guestctl

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// WorkArg on the kernel command line says what the guest program does by itself once Android has booted
// (ModAVD/ModAVD#1079), without the control port or adb. A launch without it leaves everything to the host.
const WorkArg = "modavd.work="

// The parts of that work, one script each (internal/guest/scripts).
const (
	DownloadDisk  = "dldisk"
	ResourceWatch = "reswatch"
	Prefetch      = "prefetch"
	NetProbe      = "netprobe"
)

const (
	on  = "on"
	off = "off"
)

// Switch is the value of a part that is on or off.
func Switch(v bool) string {
	if v {
		return on
	}
	return off
}

// WorkPlan is what one launch asks for. A part that is "" stays with the host.
type WorkPlan struct {
	DownloadDisk  string // "off" gives back what its disks hold
	ResourceWatch string
	Prefetch      string // the ToolID of the program it needs, or "off"
	NetProbe      string
	App           string // the app the start will open, for the prefetch
}

// ToolID names a version of the prefetch program.
func ToolID(program []byte) string {
	sum := sha256.Sum256(program)
	return hex.EncodeToString(sum[:8])
}

// maxApp keeps the kernel command line, which holds 2 KB, short.
const maxApp = 100

func (p WorkPlan) parts() [][2]string {
	all := [][2]string{{DownloadDisk, p.DownloadDisk}, {ResourceWatch, p.ResourceWatch}, {Prefetch, p.Prefetch}, {NetProbe, p.NetProbe}}
	return slices.DeleteFunc(all, func(part [2]string) bool { return part[1] == "" })
}

// Arg returns the kernel argument, "" when there is nothing to do.
func (p WorkPlan) Arg() string {
	if p.App != "" && !validApp(p.App) {
		p.App, p.Prefetch = "", "" // the host can tell the script
	}
	fields := p.parts()
	if len(fields) == 0 {
		return ""
	}
	if p.App != "" {
		fields = append(fields, [2]string{"app", p.App})
	}
	var list []string
	for _, f := range fields {
		list = append(list, f[0]+":"+f[1])
	}
	return WorkArg + strings.Join(list, ",")
}

// parseWork reads the kernel command line. What it does not know stays with the host.
func parseWork(cmdline string) (p WorkPlan) {
	for _, arg := range strings.Fields(cmdline) {
		list, ok := strings.CutPrefix(arg, WorkArg)
		if !ok {
			continue
		}
		p = WorkPlan{}
		for f := range strings.SplitSeq(list, ",") {
			name, value, _ := strings.Cut(f, ":")
			onOff := value == on || value == off
			switch {
			case name == DownloadDisk && onOff:
				p.DownloadDisk = value
			case name == ResourceWatch && onOff:
				p.ResourceWatch = value
			case name == NetProbe && onOff:
				p.NetProbe = value
			case name == Prefetch && (value == off || validID(value)):
				p.Prefetch = value
			case name == "app" && validApp(value):
				p.App = value
			}
		}
	}
	return p
}

// validApp: a package name, short enough for the command line. The script checks it again.
func validApp(name string) bool {
	return len(name) <= maxApp && strings.Contains(name, ".") && !strings.HasPrefix(name, ".") &&
		strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._") == ""
}

// hasWiFi: the output of `dumpsys connectivity` has a Wi-Fi network for the internet. modavd-netprobe.sh looks for the
// same line.
func hasWiFi(connectivity string) bool {
	for line := range strings.Lines(connectivity) {
		if strings.Contains(line, "NetworkAgentInfo{") && strings.Contains(line, "INTERNET") && strings.Contains(line, "Transports: WIFI") {
			return true
		}
	}
	return false
}

// WorkPart is how one part went.
type WorkPart struct {
	Pending bool   // not finished
	Code    int    // the script's exit code
	Out     string // what it said
	Status  string // what its "status" said right after
}

// maxOut bounds one text of the answer: all of it has to fit into one write to the port, 32 KB.
const maxOut = 2000

// String is the value of a part in the answer, which has neither spaces nor line breaks.
func (p WorkPart) String() string {
	if p.Pending {
		return "pending"
	}
	text := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s[:min(len(s), maxOut)])) }
	return strconv.Itoa(p.Code) + "." + text(p.Out) + "." + text(p.Status)
}

func parsePart(value string) (p WorkPart, ok bool) {
	if value == "pending" {
		return WorkPart{Pending: true}, true
	}
	f := strings.Split(value, ".")
	if len(f) != 3 {
		return p, false
	}
	code, err := strconv.Atoi(f[0])
	out, err1 := base64.RawURLEncoding.DecodeString(f[1])
	status, err2 := base64.RawURLEncoding.DecodeString(f[2])
	return WorkPart{Code: code, Out: string(out), Status: string(status)}, errors.Join(err, err1, err2) == nil
}

// WorkResult holds the parts the guest program does or did in this boot. A part that is not in it is the host's.
type WorkResult map[string]WorkPart

// PendingNames lists the parts that are not finished.
func (w WorkResult) PendingNames() string {
	var names []string
	for name, p := range w {
		if p.Pending {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

// Unread is the result while nothing is known: every part is with the guest program.
func (p WorkPlan) Unread() WorkResult {
	w := WorkResult{}
	for _, part := range p.parts() {
		w[part[0]] = WorkPart{Pending: true}
	}
	return w
}

var (
	// ErrNoAnswer: nobody has answered on the port.
	ErrNoAnswer = errors.New("the guest does not answer")
	errRebooted = errors.New("the guest has rebooted meanwhile")
)

const (
	workCall = 1500 * time.Millisecond
	workPoll = 250 * time.Millisecond
)

// ReadWork waits until the guest program has done its work after the boot. After silence without any answer it gives
// up with ErrNoAnswer, after limit it returns what there is, with parts still Pending. A guest program that does not
// know the question gives ErrUnknown at once. Between two questions the port is free for others.
func ReadWork(ctx context.Context, path string, silence, limit time.Duration) (WorkResult, error) {
	started, boot := time.Now(), ""
	var last WorkResult
	for {
		r, err := askWork(ctx, path)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, ErrUnknown):
			return nil, err
		case err == nil:
			if boot != "" && r["boot"] != boot {
				return nil, errRebooted
			}
			boot, last = r["boot"], WorkResult{}
			for _, name := range []string{DownloadDisk, ResourceWatch, Prefetch, NetProbe} {
				if part, ok := parsePart(r[name]); ok {
					last[name] = part
				}
			}
			if last.PendingNames() == "" {
				return last, nil
			}
		case last == nil && time.Since(started) > silence:
			return nil, ErrNoAnswer
		}
		if time.Since(started) > limit {
			return last, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(workPoll):
		}
	}
}

func askWork(ctx context.Context, path string) (Reply, error) {
	c, err := Dial(ctx, path)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.Call(ctx, AfterBoot, workCall)
}
