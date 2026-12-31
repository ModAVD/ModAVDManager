package adb

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// NextSession pins one QEMU and both private transports for the duration
// of a Mac guest operation. A service restart requires a fresh session.
type NextSession struct {
	client                *Client
	index                 int
	qemu, manager, script host.Process
}

func nextServer(r *root.Root, port int) (host.Process, bool) {
	if port == 5037 || port < 1 || port > 65535 {
		return host.Process{}, false
	}
	pid, up, err := host.ListenerPID(port)
	if err != nil || !up || pid == 0 {
		return host.Process{}, false
	}
	p, ok := identityProcess(pid)
	return p, ok && p.Created != 0 && serverBelongsTo(r, port, pid, p.Name)
}

func (s *NextSession) valid() bool {
	r := s.client.Root
	tools := root.DarwinPlatformTools()
	if !tools.Complete(tools.Dir(r.RuntimeSDK())) {
		return false
	}
	for _, item := range []struct {
		port int
		p    host.Process
	}{
		{r.AdbServerPort(), s.manager}, {r.ScriptAdbServerPort(), s.script},
	} {
		p, ok := nextServer(r, item.port)
		if !ok || p.PID != item.p.PID || p.Created != item.p.Created {
			return false
		}
	}
	p, ok := QemuOnAdbPort(r, r.Ports().Console(s.index))
	return ok && p.PID == s.qemu.PID && p.Created == s.qemu.Created
}

func nextIdentityError() error {
	return errs.New(errs.NotReady, "无法确认实例和连接服务都属于当前安装")
}

// NextSession re-registers only an already identified instance. A failure
// never falls back to the default server or an arbitrary device.
func (c *Client) NextSession(ctx context.Context, i int, q host.Process) (*NextSession, error) {
	r := c.Root
	if engine.Next.Runtime().Process != engine.DarwinNextProcess {
		return nil, nextIdentityError()
	}
	if _, ok := NextRuntimeOf(r, q, i); !ok {
		return nil, nextIdentityError()
	}
	for _, ensure := range []func(context.Context, time.Duration) (bool, error){c.EnsureServer, c.EnsureScriptServer} {
		up, err := ensure(ctx, 4*time.Second)
		if err != nil {
			return nil, err
		}
		if !up {
			return nil, nextIdentityError()
		}
	}
	manager, ok := nextServer(r, r.AdbServerPort())
	if !ok {
		return nil, nextIdentityError()
	}
	script, ok := nextServer(r, r.ScriptAdbServerPort())
	if !ok {
		return nil, nextIdentityError()
	}
	s := &NextSession{c, i, q, manager, script}
	for _, port := range []int{r.AdbServerPort(), r.ScriptAdbServerPort()} {
		if !s.valid() {
			return nil, nextIdentityError()
		}
		if _, err := shareWith(ctx, port, r.Ports().Console(i)); err != nil {
			return nil, nextIdentityError()
		}
	}
	if !s.valid() {
		return nil, nextIdentityError()
	}
	return s, nil
}

func (s *NextSession) command(ctx context.Context, port int, args ...string) (string, error) {
	r := s.client.Root
	serial := r.Ports().Serial(s.index)
	if !s.valid() {
		return "", nextIdentityError()
	}
	serials, err := serverDevices(ctx, port, 2*time.Second)
	if err != nil || !slices.Contains(serials, serial) || !s.valid() {
		return "", nextIdentityError()
	}
	arg := append([]string{"-P", strconv.Itoa(port), "-s", serial}, args...)
	result := s.client.execAdb(ctx, true, nil, time.Now().Add(10*time.Second), 10*time.Second, args, arg)
	if !result.OK() {
		return "", nextIdentityError()
	}
	return strings.TrimSpace(string(result.Stdout)), nil
}

// GuestID reads the kernel ID through both services. The caller checks
// the UUID format and the durable ready record before any shutdown.
func (s *NextSession) GuestID(ctx context.Context) (string, error) {
	r := s.client.Root
	var first string
	for _, port := range []int{r.AdbServerPort(), r.ScriptAdbServerPort()} {
		id, err := s.command(ctx, port, "shell", "cat", "/proc/sys/kernel/random/boot_id")
		if err != nil || id == "" || first != "" && first != id {
			return "", nextIdentityError()
		}
		first = id
	}
	if !s.valid() {
		return "", nextIdentityError()
	}
	return first, nil
}

// GuestID checks both transports. Ready additionally verifies Android and
// the package manager on the script transport against that boot ID.
func (s *NextSession) Ready(ctx context.Context, bootID string) bool {
	out, err := s.command(ctx, s.client.Root.ScriptAdbServerPort(), "shell",
		"getprop sys.boot_completed && pm path android && cat /proc/sys/kernel/random/boot_id")
	return err == nil && nextBootReady(out, bootID) && s.valid()
}

func nextBootReady(out, bootID string) bool {
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	if len(lines) < 3 || lines[0] != "1" || bootID == "" || lines[len(lines)-1] != bootID {
		return false
	}
	for _, entry := range lines[1 : len(lines)-1] {
		if !strings.HasPrefix(entry, "package:/") || !strings.HasSuffix(entry, ".apk") {
			return false
		}
	}
	return true
}

func (s *NextSession) Sync(ctx context.Context) error {
	_, err := s.command(ctx, s.client.Root.ScriptAdbServerPort(), "shell", "sync")
	return err
}

func (s *NextSession) EmuKill(ctx context.Context) error {
	_, err := s.command(ctx, s.client.Root.ScriptAdbServerPort(), "emu", "kill")
	return err
}

// VerifyNextInput binds the service and the selected serial to the same
// installation before and after checking the connected IME.
func VerifyNextInput(r *root.Root, i, port int, serial string) bool {
	if r == nil || !r.DarwinSharedVideo() || !root.ValidIndex(i) ||
		port != r.AdbServerPort() || serial != r.Ports().Serial(i) {
		return false
	}
	l, err := r.ReadNextLease(i)
	if err != nil || l.Phase != "ready" {
		return false
	}
	if _, ok := nextServer(r, port); !ok {
		return false
	}
	p, ok := identityProcess(l.QEMU.PID)
	if !ok || p.Created != l.QEMU.Created {
		return false
	}
	_, ok = NextRuntimeOf(r, p, i)
	return ok
}
