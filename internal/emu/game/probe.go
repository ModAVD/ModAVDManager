package game

import (
	"context"
	"strings"
	"time"

	"modavd/internal/emu/appctl"
	"modavd/internal/emu/contract"
)

// Only metadata needed for readiness leaves the guest. Never log the raw
// window dump, and never infer success from the window title or a splash.
// Use a final status line inside the pipeline. The shell's last command
// would otherwise hide a failing dumpsys behind a successful filter.
const foregroundProbe = `{ dumpsys activity activities && echo modavd-activity-complete; } |
  sed -n -E -e '/^modavd-activity-complete$/p' -e '/topResumedActivity=|mResumedActivity:/s/^/top: /p'`

// P37 nests the draw state in a Surface line. Preserve the same allowlist
// for all hosts and do not promote a hidden surface to a drawn window.
const windowProbe = `{ dumpsys window windows && echo modavd-window-complete; } |
  sed -E 's/^[[:space:]]*Surface: shown=true[[:space:]]+mDrawState=/mDrawState=/' |
  grep -E '^(modavd-window-complete$|[[:space:]]*(Window #[0-9]+ Window|mOwnerUid=|mAttrs=|ty=|mDrawState=|isOnScreen=|isVisible=))'`

func drawnWindow(out, pkg string) bool {
	var window, owner, app, drawn, onScreen, visible bool
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Window #"):
			window, owner, app, drawn, onScreen, visible = true, false, false, false, false, false
		case strings.HasPrefix(line, "mOwnerUid="):
			owner = strings.Contains(" "+line+" ", " package="+pkg+" ")
		case strings.HasPrefix(line, "mAttrs="), strings.HasPrefix(line, "ty="):
			attrs := " " + strings.TrimSuffix(line, "}") + " "
			app = strings.Contains(attrs, " ty=BASE_APPLICATION ") || strings.Contains(attrs, " ty=APPLICATION ")
		case strings.HasPrefix(line, "mDrawState="):
			drawn = strings.Fields(line)[0] == "mDrawState=HAS_DRAWN"
		case line == "isOnScreen=true":
			onScreen = true
		case line == "isVisible=true":
			visible = true
		}
		if window && owner && app && drawn && onScreen && visible {
			return true
		}
	}
	return false
}

type presence int

const (
	unknown presence = iota
	running
	absent
)

type observation struct {
	presence presence
	drawn    bool
	end      string
}

func (g Session) probe(ctx context.Context, pkg string, window bool) observation {
	if !g.Alive() {
		return observation{end: "stopped"}
	}
	// pidof exits 1 when the package has no process. A missing command,
	// truncation or a broken transport is not evidence that it exited.
	cmd := `echo "boot: $(cat /proc/sys/kernel/random/boot_id)"
p=$(pidof ` + pkg + `); rc=$?
if [ "$rc" -le 1 ]; then echo "pid: $p"; fi
` + foregroundProbe + "\n"
	if window {
		cmd += windowProbe + "\n"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r := g.Shell(ctx, cmd+"echo modavd-game-end", 3*time.Second)
	if !g.Alive() {
		return observation{end: "stopped"}
	}
	r.Out = guestReply(r.Out)
	if !r.OK() || !strings.HasSuffix(r.Out, "\nmodavd-game-end") {
		return observation{}
	}
	boot, _, _ := strings.Cut(r.Out, "\n")
	id, ok := strings.CutPrefix(strings.TrimSpace(boot), "boot: ")
	if !ok || !contract.IsBootID(id) {
		return observation{}
	}
	if id != g.BootID {
		return observation{end: "rebooted"}
	}
	// A complete reply proves a reboot even if the caller just canceled.
	// Do not count foreground or exit observations after cancellation.
	if ctx.Err() != nil || !strings.Contains(r.Out, "\nmodavd-activity-complete\n") {
		return observation{}
	}
	top, process, ok := appctl.AppPresence(r.Out)
	if !ok {
		return observation{}
	}
	if window && !strings.HasSuffix(r.Out, "\nmodavd-window-complete\nmodavd-game-end") {
		return observation{}
	}
	if top == pkg {
		return observation{presence: running, drawn: window && drawnWindow(r.Out, pkg)}
	}
	if process {
		return observation{presence: running}
	}
	return observation{presence: absent}
}
