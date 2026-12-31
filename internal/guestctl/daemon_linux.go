//go:build linux

package guestctl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	serveArg   = "serve"
	shellUID   = 2000
	ksuContext = "u:r:ksu:s0"

	// KernelSU's supercall (uapi/supercall.h): this reboot(2) hands out a file descriptor instead, and the request on
	// it makes the calling thread root in KernelSU's own SELinux domain. The ramdisk allows it to the shell uid
	// (allow_shell=1), for ksud as well.
	ksuMagic1    = 0xDEADBEEF
	ksuMagic2    = 0xCAFEBABE
	ksuGrantRoot = 'K'<<8 | 1

	rootWait = 90 * time.Second
	portWait = 60 * time.Second
	idlePoll = 200 * time.Millisecond
)

// Main runs in the guest. The first round starts in the ramdisk, before init and before there is an SELinux policy; a
// process from there ends up in the domain "kernel", which may do next to nothing. It asks KernelSU for root as soon as
// init has loaded the policy, enters init's mount namespace and starts itself again there, to serve.
func Main(args []string) {
	if len(args) > 1 && args[1] == serveArg {
		serve()
		return
	}
	if syscall.Setresuid(shellUID, shellUID, shellUID) != nil {
		return
	}
	for end := time.Now().Add(rootWait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			// Credentials belong to the thread. One that got root too early, without the domain, is thrown away.
			runtime.LockOSThread()
			becomeRoot()
		}()
		<-done
	}
}

// becomeRoot does not return when it worked.
func becomeRoot() {
	fd := int32(-1)
	unix.Syscall6(unix.SYS_REBOOT, ksuMagic1, ksuMagic2, 0, uintptr(unsafe.Pointer(&fd)), 0, 0)
	if fd < 0 {
		return // no KernelSU yet
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), ksuGrantRoot, 0)
	unix.Close(int(fd))
	if errno != 0 || enterInit() != nil {
		return
	}
	context, err := os.ReadFile("/proc/thread-self/attr/current")
	if err != nil || strings.TrimRight(string(context), "\x00\n") != ksuContext {
		return
	}
	// The file is gone from the ramdisk by now, but not for the process that runs it.
	env := []string{"PATH=/system/bin", adbKeyEnv + "=" + os.Getenv(adbKeyEnv)}
	_ = syscall.Exec("/proc/self/exe", []string{HelperName, serveArg}, env)
}

// enterInit moves the calling thread, which must be locked and never reused, to init's mount namespace: the ramdisk's
// root is empty by now, and /apex is complete only there.
func enterInit() error {
	if err := unix.Unshare(unix.CLONE_FS); err != nil {
		return err
	}
	fd, err := unix.PidfdOpen(1, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return unix.Setns(fd, unix.CLONE_NEWNS)
}

type server struct {
	port         int
	work         *bootWork
	shuttingDown atomic.Bool
}

func serve() {
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("-1000"), 0)
	// None of them needs the port.
	var tasks sync.WaitGroup
	defer tasks.Wait()
	tasks.Go(func() { keepADBKey(os.Getenv(adbKeyEnv)) })
	cmdline, _ := os.ReadFile("/proc/cmdline")
	tasks.Go(func() { retryDigitalis(string(cmdline)) })
	work := newBootWork(string(cmdline))
	tasks.Go(work.run)
	for end := time.Now().Add(portWait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		fd, err := openPort("/sys/class/virtio-ports", "/dev")
		if err != nil {
			continue
		}
		kmsg("control port ready")
		(&server{port: fd, work: work}).run()
		return
	}
}

// openPort keeps the port for itself: root only, and the driver refuses a second open.
func openPort(class, dev string) (int, error) {
	names, _ := filepath.Glob(filepath.Join(class, "*", "name"))
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil || strings.TrimSpace(string(b)) != PortName {
			continue
		}
		path := filepath.Join(dev, filepath.Base(filepath.Dir(name)))
		if err := errors.Join(os.Chown(path, 0, 0), os.Chmod(path, 0o600)); err != nil {
			return -1, err
		}
		return unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
	return -1, os.ErrNotExist
}

func (s *server) run() {
	var pending []byte
	buf := make([]byte, 1024)
	for {
		n, err := unix.Read(s.port, buf)
		switch {
		case n > 0:
			pending = append(pending, buf[:n]...)
			for {
				at := bytes.IndexByte(pending, '\n')
				if at < 0 {
					break
				}
				line := strings.TrimSpace(string(pending[:at]))
				pending = pending[at+1:]
				if line != "" {
					s.handle(line)
				}
			}
			if len(pending) > maxLine {
				pending = nil
			}
		case err == unix.EAGAIN:
			fds := []unix.PollFd{{Fd: int32(s.port), Events: unix.POLLIN}}
			unix.Poll(fds, 1000)
		case err == nil, err == unix.EINTR:
			pending = nil // nobody is connected
			time.Sleep(idlePoll)
		default:
			return
		}
	}
}

// send drops what the host does not take: with nobody connected a blocking write would wait forever.
func (s *server) send(line string) {
	b := []byte(line + "\n")
	for range 2 {
		if _, err := unix.Write(s.port, b); err != unix.EAGAIN {
			return
		}
		unix.Poll([]unix.PollFd{{Fd: int32(s.port), Events: unix.POLLOUT}}, 300)
	}
}

func (s *server) handle(line string) {
	verb, id, err := parseRequest(line)
	if err != nil {
		if validID(id) {
			s.send("ERR " + id + " " + err.Error())
		}
		return
	}
	switch verb {
	case Status:
		// One process for all of them: a stop gives the guest little time for this answer, and it may have to wait for
		// another one first.
		props, err := properties()
		line := "OK " + id + " boot=" + orZero(props["sys.boot_completed"]) + " ss=" + strconv.Itoa(systemServer())
		if down, ok := s.goingDown(func(name string) (string, error) { return props[name], err }); ok {
			line += " down=" + down
		}
		if b, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
			line += " bootid=" + strings.TrimSpace(string(b))
		}
		s.send(line)
	case Sync:
		unix.Sync()
		s.send("OK " + id)
	case Home:
		out, err := run(3*time.Second, androidEnv(), "/system/bin/sh", "-c", HomeCommand)
		if out = strings.TrimSpace(out); err != nil || out != "app" && out != "home" {
			s.send("ERR " + id + " failed")
			return
		}
		s.send("OK " + id + " home=" + out)
	case AfterBoot:
		boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
		s.send("OK " + id + " boot=" + strings.TrimSpace(string(boot)) + s.work.answer())
	case Shutdown:
		s.shutdown(id)
	}
}

const (
	syncLimit = 2 * time.Second
	// frameworkWait is how long the framework may take to begin a shutdown before init is told to do it.
	frameworkWait = 5 * time.Second
	// afterCommand is how long it may take after svc has returned.
	afterCommand = 1500 * time.Millisecond
	// handoverWait is how long a shutdown whose system_server crashed may take to reach init by itself: the next
	// system_server usually goes on with it (ModAVD/ModAVD#990).
	handoverWait = 6 * time.Second
)

func (s *server) shutdown(id string) {
	if s.shuttingDown.Load() || getprop("sys.powerctl") != "" {
		s.send("OK " + id + " via=underway")
		return
	}
	synced := make(chan struct{})
	go func() { unix.Sync(); close(synced) }()
	select {
	case <-synced:
	case <-time.After(syncLimit):
	}
	pid, booted := systemServer(), getprop("sys.boot_completed") == "1"
	if pid != 0 && booted && askFramework() {
		s.shuttingDown.Store(true)
		s.send("OK " + id + " via=android")
		go s.watch(id, pid)
		return
	}
	if err := initPowerOff(); err != nil {
		s.send("ERR " + id + " init did not take the shutdown")
		return
	}
	s.shuttingDown.Store(true)
	if booted && pid != 0 && systemServer() == pid {
		s.send("OK " + id + " via=init " + silent)
		return
	}
	s.send("OK " + id + " via=init")
	if booted {
		s.send("EV " + id + " " + crashed) // the framework was gone
	}
}

// goingDown says whether Android is shutting down or rebooting, whoever asked for it: "1" or "0", and not ok when the
// properties cannot be read.
func (s *server) goingDown(property func(string) (string, error)) (down string, ok bool) {
	if s.shuttingDown.Load() {
		return "1", true
	}
	// The framework sets the first one long before init gets the second.
	for _, name := range []string{"sys.shutdown.requested", "sys.powerctl"} {
		if v, err := property(name); err != nil {
			return "", false
		} else if v != "" {
			return "1", true
		}
	}
	zygote, err := property("init.svc.zygote")
	if err != nil {
		return "", false
	}
	if shutBy("", zygote) {
		return "1", true
	}
	return "0", true
}

// askFramework runs the shutdown of Android's power menu and returns whether it began.
func askFramework() bool {
	env := androidEnv()
	if env == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), frameworkWait)
	defer cancel() // svc itself only returns when the guest is off, and must not keep /data busy until then
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = runContext(ctx, env, "/system/bin/svc", "power", "shutdown")
	}()
	return begins(ended, func() bool { return getprop("sys.shutdown.requested") != "" || getprop("sys.powerctl") != "" },
		frameworkWait, afterCommand)
}

// begins waits until begun, at most limit, and at most grace after the command has ended: svc returns once it has passed
// the request on, which can be before the framework shows that it took it.
func begins(ended <-chan struct{}, begun func() bool, limit, grace time.Duration) bool {
	deadline := time.Now().Add(limit)
	for !begun() {
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ended:
			ended = nil
			if d := time.Now().Add(grace); d.Before(deadline) {
				deadline = d
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	return true
}

func initPowerOff() error {
	_, err := run(3*time.Second, nil, "/system/bin/setprop", "sys.powerctl", "shutdown,userrequested")
	return err
}

// watch follows system_server until init has the shutdown.
func (s *server) watch(id string, pid int) {
	comm := "/proc/" + strconv.Itoa(pid) + "/comm"
	for {
		if b, err := os.ReadFile(comm); err == nil && strings.TrimSpace(string(b)) == systemServerName {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		break
	}
	for range 2 {
		if initHasIt() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.send("EV " + id + " " + crashed)
	for end := time.Now().Add(handoverWait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if initHasIt() {
			return
		}
	}
	unix.Sync()
	_ = initPowerOff()
}

// initHasIt: init is shutting the guest down, which ends the framework as well.
func initHasIt() bool {
	powerctl, err := property("sys.powerctl")
	if err != nil {
		return true // getprop does not run any more
	}
	zygote, err := property("init.svc.zygote")
	return err != nil || shutBy(powerctl, zygote)
}

// shutBy tells a shutdown by init from a crash of the framework. Init empties sys.powerctl again on its way, but it has
// stopped zygote then; after a crash zygote is restarting or running.
func shutBy(powerctl, zygote string) bool {
	return powerctl != "" || zygote == "stopped" || zygote == "stopping"
}

const systemServerName = "system_server"

func systemServer() int { return findProcess(systemServerName, 1000) }

// findProcess returns the pid of uid's process with this name, 0 when there is none.
func findProcess(name string, uid uint32) int {
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/comm")
		if err != nil || strings.TrimSpace(string(b)) != name {
			continue
		}
		// Not the owner of the directory: that is root for a process that may not be dumped.
		status, _ := os.ReadFile("/proc/" + d.Name() + "/status")
		if _, after, ok := strings.Cut(string(status), "\nUid:"); ok {
			if ids := strings.Fields(after); len(ids) > 0 && ids[0] == strconv.FormatUint(uint64(uid), 10) {
				return pid
			}
		}
	}
	return 0
}

// androidEnv is the environment init gives its services. Android's Java tools need its class path; nil without zygote.
func androidEnv() []string {
	pid := findProcess("main", 0) // zygote64 calls its main thread so
	if pid == 0 {
		pid = findProcess("zygote64", 0)
	}
	if pid == 0 {
		return nil
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil || !bytes.Contains(b, []byte("BOOTCLASSPATH=")) {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
}

func getprop(name string) string {
	v, _ := property(name)
	return v
}

func property(name string) (string, error) {
	out, err := run(2*time.Second, nil, "/system/bin/getprop", name)
	return strings.TrimSpace(out), err
}

// properties reads all of Android's properties.
func properties() (map[string]string, error) {
	out, err := run(2*time.Second, nil, "/system/bin/getprop")
	if err != nil {
		return nil, err
	}
	return parseProperties(out)
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func run(timeout time.Duration, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return runContext(ctx, env, name, args...)
}

// runContext runs a program of Android in init's mount namespace, and ends everything it started with ctx.
func runContext(ctx context.Context, env []string, name string, args ...string) (string, error) {
	var out []byte
	err := inInit(func() (err error) {
		cmd := exec.CommandContext(ctx, name, args...)
		if env == nil {
			env = []string{"PATH=/system/bin"}
		}
		cmd.Env, cmd.Dir = env, "/"
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = time.Second
		out, err = cmd.Output()
		return err
	})
	return string(out), err
}
