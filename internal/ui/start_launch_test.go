//go:build windows

package ui

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestManagerPortConflictDoesNotProtectUnrelatedListener(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	service, err := net.Listen("tcp4", defaultAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	port := service.Addr().(*net.TCPAddr).Port
	ln, release, err := listenManager(r, port)
	if err == nil {
		ln.Close()
		release()
		t.Fatal("bound an occupied port")
	}
	if !portConflict(err) {
		t.Fatal(err)
	}
	if held, err := host.ExclusiveLockHeld(filepath.Join(host.ManagerPortDir(dir), strconv.Itoa(port))); held || err != nil {
		t.Fatalf("protected a different service: %v", err)
	}
}

func TestManagerPortLockFailurePreservesCause(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(host.UserSettingsDir(), nil, 0600); err != nil {
		t.Fatal(err)
	}
	ln, release, err := listenManager(r, 0)
	if err == nil {
		ln.Close()
		release()
		t.Fatal("listening without a port lock")
	}
	if errs.CodeOf(err) != errs.Internal || !strings.Contains(errs.OutputOf(err), "manager-ports") {
		t.Fatalf("lost the lock error: %v", err)
	}
}

func TestRunProtectsManagerPortUntilExit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	var addr string
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		path := ""
		err := Run(ctx, Options{Root: r, Addr: addr, token: testToken,
			newBackend: func(l *logx.Logger) backend { return fakeBackend{newFake(), l} },
			Ready: func(base, _ string) {
				addr = strings.TrimSuffix(strings.TrimPrefix(base, "http://"), "/")
				port := strings.TrimPrefix(addr, "127.0.0.1:")
				path = filepath.Join(dir, "ModAVD", "manager-ports", port)
				if held, err := host.ExclusiveLockHeld(path); !held || err != nil {
					t.Errorf("port %s is not protected: %v", port, err)
				}
				cancel()
			}})
		cancel()
		if err != nil || path == "" {
			t.Fatalf("manager did not start: %v", err)
		}
		if held, err := host.ExclusiveLockHeld(path); held || err != nil {
			t.Fatalf("manager left a port reserved: %v", err)
		}
	}
}

// POST /api/instances/{i}/start with "launch" hands the app to emu; a name that is not one is refused before a job
// exists, and a start without it opens nothing.
func TestStartWithLaunch(t *testing.T) {
	h := newHarness(t, nil)
	var j jobView
	expect(t, h.do("POST", "/api/instances/3/start", `{"launch":"com.example.app/.Main"}`), http.StatusAccepted, &j)
	h.waitJob(j.ID, stateIs(stateDone))
	expect(t, h.do("POST", "/api/instances/3/start", `{}`), http.StatusAccepted, &j)
	h.waitJob(j.ID, stateIs(stateDone))

	for _, bad := range []string{"app", "com.x;reboot", "com.x/.A$B", "com.x/$(id)", "$(id).x", "com.x -n y"} {
		e := expectError(t, h.do("POST", "/api/instances/3/start", `{"launch":"`+bad+`"}`), http.StatusBadRequest, errs.InvalidArgument)
		if e.Message == "" {
			t.Errorf("%q: no message", bad)
		}
	}
	expectError(t, h.do("POST", "/api/instances/3/start", `{"launch":5}`), http.StatusBadRequest, errs.InvalidArgument)
	expectError(t, h.do("POST", "/api/instances/3/start", `{"package":"com.example.app"}`), http.StatusBadRequest, errs.Usage)

	h.f.mu.Lock()
	starts := slices.Clone(h.f.starts)
	h.f.mu.Unlock()
	if len(starts) != 2 || starts[0].Launch == nil || *starts[0].Launch != (emu.AppTarget{Package: "com.example.app", Activity: ".Main"}) ||
		!starts[0].Window || starts[1].Launch != nil {
		t.Fatalf("start options %+v", starts)
	}
}

func TestStartRefusesInvalidOrUnavailableGameSessionBeforeQueue(t *testing.T) {
	h := newHarness(t, nil)
	const path = "/api/instances/3/start"
	expectError(t, h.do("POST", path, `{"game":true}`), http.StatusBadRequest, errs.InvalidArgument)
	expectError(t, h.do("POST", path, `{"game":true,"launch":"bad;exit"}`), http.StatusBadRequest, errs.InvalidArgument)
	expectError(t, h.do("POST", path, `{"game":true,"launch":"com.example.app"}`), http.StatusUnprocessableEntity, errs.Unsupported)
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.starts) != 0 {
		t.Fatal("queued an unavailable game session")
	}
}

// ModAVD.exe --start: Options.Start is the same job as the request, begun once the server listens.
func TestRunStartsTheRequestedInstance(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	f := newFake()
	done := make(chan error, 1)
	go func() {
		done <- Run(t.Context(), Options{Root: r, IdleExit: 100 * time.Millisecond, token: testToken,
			newBackend: func(l *logx.Logger) backend { return fakeBackend{f, l} },
			removeOld:  func(*logx.Logger) {},
			Start:      &StartRequest{Index: 3, Launch: "com.example.app"}})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not exit")
	}
	f.mu.Lock()
	starts := slices.Clone(f.starts)
	f.mu.Unlock()
	if len(starts) != 1 || !starts[0].Window || starts[0].Launch == nil || starts[0].Launch.Package != "com.example.app" {
		t.Fatalf("start options %+v", starts)
	}
}

// An explicit empty name is a bad name (400, no job), as for the CLI and MCP; an absent or null field is no app.
func TestStartWithEmptyLaunchIsRefused(t *testing.T) {
	h := newHarness(t, nil)
	e := expectError(t, h.do("POST", "/api/instances/3/start", `{"launch":""}`), http.StatusBadRequest, errs.InvalidArgument)
	if e.Message == "" {
		t.Error("no message")
	}
	h.f.mu.Lock()
	n := len(h.f.starts)
	h.f.mu.Unlock()
	var jobs struct{ Jobs []jobView }
	expect(t, h.do("GET", "/api/jobs", nil), http.StatusOK, &jobs)
	if n != 0 || len(jobs.Jobs) != 0 {
		t.Fatalf("a job began: %d starts, %d jobs", n, len(jobs.Jobs))
	}
	for _, body := range []string{`{}`, `{"launch":null}`} {
		var j jobView
		expect(t, h.do("POST", "/api/instances/3/start", body), http.StatusAccepted, &j)
		h.waitJob(j.ID, stateIs(stateDone))
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.starts) != 2 || h.f.starts[0].Launch != nil || h.f.starts[1].Launch != nil {
		t.Fatalf("start options %+v", h.f.starts)
	}
}

// ModAVD.exe --start that the manager does not accept ends Run with an error that says so, without a job and without
// a manager left running; one that is accepted ends with no error even when its app cannot be opened.
func TestRunStartNotAccepted(t *testing.T) {
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	f := newFake()
	run := func(start *StartRequest) error {
		done := make(chan error, 1)
		go func() {
			done <- Run(t.Context(), Options{Root: r, IdleExit: 100 * time.Millisecond, token: testToken,
				newBackend: func(l *logx.Logger) backend { return fakeBackend{f, l} },
				removeOld:  func(*logx.Logger) {}, Start: start})
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(15 * time.Second):
			t.Fatal("Run did not exit")
			return nil
		}
	}
	for _, launch := range []string{"com.x;reboot", "app"} {
		err := run(&StartRequest{Index: 3, Launch: launch})
		var refused *StartRefusedError
		if !errors.As(err, &refused) || refused.Index != 3 || errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("%q: %v", launch, err)
		}
	}
	f.mu.Lock()
	n := len(f.starts)
	f.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d starts for refused requests", n)
	}
	if err := run(&StartRequest{Index: 3, Launch: "com.example.missing"}); err != nil {
		t.Fatalf("accepted request: %v", err)
	}
}
