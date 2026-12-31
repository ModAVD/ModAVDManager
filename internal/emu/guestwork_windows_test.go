package emu

import (
	"context"
	"debug/elf"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestctl"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
)

// Every script is started one way only, whatever the guest program says or does not say.
func TestAfterBootGuestWorkOneWay(t *testing.T) {
	asked := guestctl.WorkPlan{DownloadDisk: "on", ResourceWatch: "on", Prefetch: "0123456789abcdef", NetProbe: "on"}
	done := func(status string) guestctl.WorkPart { return guestctl.WorkPart{Status: status} }
	all := guestctl.WorkResult{
		guestctl.DownloadDisk:  done("watchers: 41"),
		guestctl.ResourceWatch: done("watchers: 42\nerrwatch: 43"),
		guestctl.Prefetch:      done("watchers: 44\nboot: replaying com.example.game"),
		guestctl.NetProbe:      {},
	}
	noPrefetch := guestctl.WorkResult{guestctl.DownloadDisk: all[guestctl.DownloadDisk],
		guestctl.ResourceWatch: all[guestctl.ResourceWatch], guestctl.NetProbe: {}}
	scripts := []string{"modavd-dldisk.sh", "modavd-reswatch.sh", "modavd-prefetch.sh", "modavd-netprobe.sh"}
	// Short names: they are part of the folder, and a socket has no long path.
	for _, c := range []struct {
		name  string
		plan  guestctl.WorkPlan
		mode  bootSetup
		read  guestctl.WorkResult
		err   error
		alive bool
		reads int
		adb   []string
		log   string
	}{
		{name: "all in the guest", plan: asked, mode: setupLaunched, read: all, reads: 1, log: "下载盘: 守护已起（pid 41）"},
		{name: "the prefetch program is not there yet", plan: asked, mode: setupLaunched, read: noPrefetch, reads: 1, adb: scripts[2:3]},
		{name: "not finished", plan: asked, mode: setupLaunched, read: asked.Unread(), reads: 1, log: "dldisk netprobe prefetch reswatch"},
		{name: "no program", plan: asked, mode: setupLaunched, err: guestctl.ErrNoAnswer, reads: 1, adb: scripts, log: "改经 adb 启动"},
		{name: "older program", plan: asked, mode: setupLaunched, err: guestctl.ErrUnknown, alive: true, reads: 1, adb: scripts},
		{name: "it runs but does not answer", plan: asked, mode: setupLaunched, err: guestctl.ErrNoAnswer, alive: true, reads: 1, log: "还没有报告"},
		{name: "not asked for", mode: setupLaunched, adb: scripts},
		{name: "adopted", mode: setupAdopted, read: all, reads: 1, adb: scripts},
		{name: "adopted old", mode: setupAdopted, err: guestctl.ErrUnknown, reads: 1, adb: scripts},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			logs := &prefetchLogs{}
			m := New(r, logx.New(logs.sink()))
			inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
			writeTestFile(t, filepath.Join(r.RuntimeSDK(), "emulator", "resources", "modavd", "modavd-prefetch"),
				string(elfHeader(elf.ELFCLASS64, elf.EM_X86_64, elf.ET_DYN)))
			writeTestFile(t, filepath.Join(r.Dir, "runtime", "next", "ctl", fmt.Sprintf("%d.sock", inst.Index)), "")
			fastDebloatWait(t)
			fakeNextQemu(t)
			f := &nextBootFake{}
			m.ADB.Exec = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
				if c.alive && strings.Contains(strings.Join(args, " "), guestProgramProbe) {
					fmt.Fprintln(stdout, "312")
					return 0
				}
				return f.exec(ctx, args, stdout, stderr)
			}
			reads := 0
			withVar(t, &readGuestWork, func(context.Context, string, time.Duration, time.Duration) (guestctl.WorkResult, error) {
				reads++
				return c.read, c.err
			})
			ctx := context.WithValue(t.Context(), guestWorkKey{}, c.plan)
			if _, err := m.afterBoot(ctx, inst, instsettings.Defaults(), c.mode, "", time.Time{}, "", "", &progressor{}); err != nil {
				t.Fatal(err)
			}
			if reads != c.reads {
				t.Errorf("asked the guest %d times, want %d", reads, c.reads)
			}
			for _, script := range scripts {
				want := 0
				for _, name := range c.adb {
					if name == script {
						want = 1
					}
				}
				if got := f.count(script + " daemon"); got != want {
					t.Errorf("%s started %d times through adb, want %d", script, got, want)
				}
				if want == 0 && f.count(script) != 0 {
					t.Errorf("%s was pushed for nothing", script)
				}
			}
			if c.log != "" {
				waitLog(t, logs, c.log)
			}
		})
	}
}

// What the launch asks the guest program for reaches the engine's command line.
func TestLaunchAsksForGuestWork(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	if err := r.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true),
		avd.DataEncryptionKey: jsonord.NewString(avd.DataEncryptionNone)}); err != nil {
		t.Fatal(err)
	}
	withVar(t, &guestProgram, func() []byte { return []byte("program") })
	withVar(t, &signingKey, func() string { return "key" })
	withVar(t, &launchRamdisk, func(*Manager, string) (string, error) { return "ksu.img", nil })
	ctx := context.WithValue(t.Context(), launchAppKey{}, "com.example.game")
	for _, control := range []string{"on", "off"} {
		settings := instsettings.Defaults()
		settings.NextControl = control
		plan, err := m.launchPlanFor(ctx, inst, settings, 3072, false)
		if errs.CodeOf(err) == errs.Busy {
			t.Skipf("test ports in use: %v", err)
		}
		if err != nil {
			t.Fatal(err)
		}
		at := slices.Index(plan.args, "-append")
		if at < 0 {
			t.Fatalf("no kernel arguments: %v", plan.args)
		}
		var work string
		for _, arg := range strings.Fields(plan.args[at+1]) {
			if strings.HasPrefix(arg, guestctl.WorkArg) {
				work = arg
			}
		}
		if work != plan.work.Arg() || (work != "") != (control == "on") {
			t.Errorf("next_control %s: %q on the command line, %+v in the plan", control, work, plan.work)
		}
		if control == "on" && (plan.work.NetProbe != "on" || plan.work.App != "com.example.game") {
			t.Errorf("asked for %+v", plan.work)
		}
	}
}

// A whole start: the launch hears which app comes next, and the setup afterwards reads what the guest program did
// instead of doing it again through adb.
func TestStartLeavesWorkToGuest(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	fastDebloatWait(t)
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if err := writeInitMetaFixture(r, inst.Index, true, "pixel", "", false, "host", nil); err != nil {
		t.Fatal(err)
	}
	m.guestTune().RecordPreinstalledVersion(inst.Index)
	t.Setenv(fakeAdbEnv, "") // else the processes below are adb clients and end at once
	launcher, _ := startSleeper(t)
	q, _ := startSleeper(t)
	launched := false
	withVar(t, &startFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, launched, nil })
	withVar(t, &waitBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &afterBootFindQemu, func(*Manager, int) (host.Process, bool, error) { return q, true, nil })
	withVar(t, &waitBootProbe, func(*Manager, context.Context, int, time.Duration, bool) (bool, bool) { return true, true })
	withVar(t, &guestBootRead, func(int, bool) (bool, string, bool) { return true, testBootA, false })
	withVar(t, &spawnBootProcess, func(exe string, _ []string, _ host.StartOptions) (host.Process, error) {
		if exe == launcherExe(r, engine.Next) {
			launched = true
			return launcher, nil
		}
		return host.Process{}, nil
	})
	asked := guestctl.WorkPlan{DownloadDisk: "on", ResourceWatch: "on", Prefetch: "0123456789abcdef", NetProbe: "on"}
	withVar(t, &startPrepareLaunch, func(_ *Manager, ctx context.Context, _ *avd.Instance, _ instsettings.Settings, _ bool, _ ...string) (*launchPlan, error) {
		if app, _ := ctx.Value(launchAppKey{}).(string); app != "com.example.game" {
			t.Errorf("the launch was told to expect %q", app)
		}
		return &launchPlan{engine: engine.Next, args: []string{"-no-window"}, logPath: filepath.Join(r.LogsDir(), "launch.log"), work: asked}, nil
	})
	reads := 0
	withVar(t, &readGuestWork, func(context.Context, string, time.Duration, time.Duration) (guestctl.WorkResult, error) {
		reads++
		return guestctl.WorkResult{guestctl.DownloadDisk: {}, guestctl.ResourceWatch: {}, guestctl.Prefetch: {}, guestctl.NetProbe: {}}, nil
	})
	f := &nextBootFake{}
	m.ADB.Exec = f.exec
	res, err := m.Start(t.Context(), inst.Index, StartOptions{NoBridge: true, Timeout: 30 * time.Second, prefetchPackage: "com.example.game"})
	if err != nil || !res.Launched {
		t.Fatalf("%+v, %v", res, err)
	}
	if reads != 1 {
		t.Errorf("asked the guest %d times", reads)
	}
	for _, script := range []string{"modavd-dldisk.sh", "modavd-reswatch.sh", "modavd-prefetch.sh", "modavd-netprobe.sh"} {
		if n := f.count(script); n != 0 {
			t.Errorf("%s: %d commands through adb as well", script, n)
		}
	}
}

func TestGuestWorkPlan(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	inst := nextBootInstance(t, m, CreateRequest{})
	tool := elfHeader(elf.ELFCLASS64, elf.EM_X86_64, elf.ET_DYN)
	local := filepath.Join(r.RuntimeSDK(), "emulator", "resources", "modavd", "modavd-prefetch")
	writeTestFile(t, local, string(tool))
	program := []byte("program")
	withVar(t, &guestProgram, func() []byte { return program })
	ctx := context.WithValue(t.Context(), launchAppKey{}, "com.example.game")
	settings := instsettings.Defaults()
	check := func(name string, want guestctl.WorkPlan) {
		t.Helper()
		if got := m.guestWorkPlan(ctx, inst, settings); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	check("first boot", guestctl.WorkPlan{})
	if err := r.UpdateInstanceMeta(inst.Index, map[string]*jsonord.Value{"initialized": jsonord.NewBool(true)}); err != nil {
		t.Fatal(err)
	}
	// The download disk judges the space on /data, so it has to wait while the host may still grow that.
	check("the size of /data was never read", guestctl.WorkPlan{Prefetch: guestctl.ToolID(tool), NetProbe: "on", App: "com.example.game"})
	gb, _ := inst.DataPartitionGB()
	size := func(gb int, behind bool) {
		bytes := int64(gb) << 30
		m.diskService().RecordDataSpace(inst.Index, emudisk.DataSize{Device: bytes, FSSize: bytes, FreeBytes: bytes / 2, TotalBytes: bytes}, behind)
	}
	size(gb/2, false)
	check("the disk was made larger", guestctl.WorkPlan{Prefetch: guestctl.ToolID(tool), NetProbe: "on", App: "com.example.game"})
	size(gb, true)
	check("/data did not grow all the way", guestctl.WorkPlan{Prefetch: guestctl.ToolID(tool), NetProbe: "on", App: "com.example.game"})
	size(gb, false)
	full := guestctl.WorkPlan{DownloadDisk: "on", ResourceWatch: "on", Prefetch: guestctl.ToolID(tool), NetProbe: "on", App: "com.example.game"}
	check("defaults", full)

	settings.DownloadDisk, settings.ResourceWatch, settings.LaunchPrefetch = false, false, false
	settings.CaptivePortalHTTPSURL = "https://probe.example.com/generate_204"
	check("switched off", guestctl.WorkPlan{DownloadDisk: "off", ResourceWatch: "off", Prefetch: "off", App: "com.example.game"})

	settings = instsettings.Defaults()
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	want := full
	want.Prefetch = ""
	check("a package without the prefetch program", want)

	program = nil
	check("built without the guest program", guestctl.WorkPlan{})
}
