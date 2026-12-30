package installerx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/ksu"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// nextFake is one instance over many cold boots. Its guest keeps the modules and acts out the module's hook: only how a
// boot with InstallerX ends is scripted.
type nextFake struct {
	t   *testing.T
	svc Service
	in  *avd.Instance

	live, pending string // module IDs
	marker        string // of an unfinished boot: open, again, again again or failed
	disabled      bool
	userApp       bool
	damaged       bool     // a file of the live module
	unsupported   []string // modules that do not know the system image
	outcome       string   // ok, or the hook's words
	mounted       bool
	requested     []string
	result        string
	dead          int // probes that get no complete answer

	noRoot   bool // the first boot of a new instance
	installs int
	failing  bool // staging fails
	removed  int
	appGone  bool
	warns    []string
}

func newNextFake(t *testing.T) *nextFake {
	t.Helper()
	f := &nextFake{t: t, outcome: "ok", in: &avd.Instance{Dir: t.TempDir(), Index: 1}}
	r := &root.Root{Dir: t.TempDir()}
	f.svc = Service{
		Root: r,
		Log: logx.New(func(l logx.Level, msg string) {
			if l == logx.Warn {
				f.warns = append(f.warns, msg)
			}
		}),
		GuestAt: func(context.Context, *avd.Instance) ksu.GuestIO {
			return ksu.GuestIO{Shell: f.shell}
		},
		InstallModule: func(_ context.Context, _ ksu.GuestIO, rooted bool, files []ksu.ModuleFile) error {
			if rooted == f.noRoot {
				t.Fatal("ksud:", rooted)
			}
			if f.failing {
				return errors.New("no space")
			}
			f.installs++
			f.pending = moduleID(t, files)
			return nil
		},
	}
	f.pack("one")
	return f
}

func moduleID(t *testing.T, files []ksu.ModuleFile) string {
	t.Helper()
	for _, m := range files {
		if m.Name == "post-fs-data.sh" {
			_, rest, _ := strings.Cut(string(m.Data), "\nid=")
			id, _, _ := strings.Cut(rest, "\n")
			if contract.IsSHA256Hex(id) {
				return id
			}
		}
	}
	t.Fatal("the hook has no ID")
	return ""
}

// pack puts another reviewed InstallerX into the package.
func (f *nextFake) pack(build string) {
	f.t.Helper()
	data := writeMinimalAPK(f.t, f.svc.Root.InstallerAPK(), Package, uint32(len(build)+1))
	sha := guestpatch.SHA256Hex(data)
	f.svc.FallbackSHA256 = func() string { return sha }
}

func (f *nextFake) set(lines string) {
	f.t.Helper()
	if err := os.WriteFile(instsettings.Path(f.in.Dir), []byte("[guest]\n"+lines+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *nextFake) choose(value string) {
	f.t.Helper()
	if err := f.svc.SetNext(f.in, value); err != nil {
		f.t.Fatal(err)
	}
}

func (f *nextFake) shell(command string, _ time.Duration) adb.Result {
	switch {
	case command == nextProbe:
		if f.noRoot {
			return adb.Result{Out: "missing\n"}
		}
		if f.dead > 0 {
			f.dead--
			return adb.Result{Out: "installed\n"}
		}
		var b strings.Builder
		b.WriteString("installed\n")
		if f.live != "" {
			fmt.Fprintf(&b, "%s=%s\n", nextLive, f.live)
			if f.disabled {
				b.WriteString("disabled\n")
			}
			if slices.Contains(f.requested, f.live) {
				b.WriteString("requested\n")
			}
		}
		if f.pending != "" {
			fmt.Fprintf(&b, "%s=%s\n", nextPending, f.pending)
		}
		b.WriteString("boot=this\nresult=" + f.result + "\n")
		if f.marker != "" {
			b.WriteString("starting\n")
		}
		app := ""
		if f.mounted {
			b.WriteString("mounted\n")
			app = "package:" + ApkTarget
		}
		if f.userApp {
			app = "package:/data/app/x/base.apk"
		}
		b.WriteString("app=" + app + "\n")
		if f.userApp {
			b.WriteString("version=27.01\n")
		}
		b.WriteString("end\n")
		return adb.Result{Out: b.String()}
	case strings.Contains(command, "rm -rf "+nextLive+"/"+nextStarting):
		f.marker = ""
		return adb.Result{}
	case strings.Contains(command, "rm -f "+nextLive+"/disable"):
		f.disabled = false
		return adb.Result{Out: "MODAVD_INSTALLER_ENABLED\n"}
	case strings.Contains(command, "rm -rf "+nextLive+" "+nextPending+" "+nextNotified):
		if f.mounted {
			f.t.Fatal("took the module away under a running InstallerX")
		}
		f.removed++
		f.live, f.pending, f.marker = "", "", ""
		if strings.Contains(command, "pm uninstall "+Package) {
			f.appGone, f.userApp = f.userApp, false
		}
		return adb.Result{Out: "MODAVD_INSTALLER_REMOVED\n"}
	}
	f.t.Fatalf("unexpected command: %s", command)
	return adb.Result{}
}

// guestBoot is the hook and Android's answer to it. KernelSU keeps a module turned off when it is replaced.
func (f *nextFake) guestBoot(ids []string) {
	if f.pending != "" {
		f.live, f.pending, f.marker, f.damaged = f.pending, "", "", false
	}
	f.requested, f.mounted, f.result = ids, false, "earlier selected"
	if !slices.Contains(ids, f.live) || f.disabled {
		return
	}
	next, ok := map[string]string{"": "open", "open": "again", "again": "again again"}[f.marker]
	switch {
	case f.marker == "failed":
		f.result = "this interrupted"
	case !ok:
		f.result = "this unfinished"
	case slices.Contains(f.unsupported, f.live):
		f.result = "this unsupported image"
	case f.damaged:
		f.result = "this failed payload"
	case f.outcome == "ok":
		f.mounted, f.result, f.marker = true, "this selected", next
	case f.outcome == "silent":
	default:
		f.result = "this " + f.outcome
		if strings.Contains(f.outcome, "crash-loop") {
			f.marker = "failed"
		}
	}
}

// cut is a start that ends before the manager could look at the guest.
func (f *nextFake) cut() {
	f.t.Helper()
	settings, _ := instsettings.Load(f.in.Dir, nil)
	plan := f.svc.planNext(f.in, &settings, false)
	f.svc.NextLaunched(f.in, plan)
	f.guestBoot(plan.IDs())
}

// newScripts is a manager whose module differs from the installed one in its scripts only.
func (f *nextFake) newScripts() {
	f.t.Helper()
	old := nextCompleted
	f.t.Cleanup(func() { nextCompleted = old })
	nextCompleted += "# newer\n"
}

// start is one start with the restart it may ask for. It returns the number of cold boots.
func (f *nextFake) start() int {
	f.t.Helper()
	f.warns = nil
	for boots := 1; ; boots++ {
		settings, _ := instsettings.Load(f.in.Dir, nil)
		plan := f.svc.planNext(f.in, &settings, boots > 1)
		if settings.NextKernelSU == "off" && len(plan.IDs()) != 0 {
			f.t.Fatal("asked for a module without KernelSU")
		}
		f.svc.NextLaunched(f.in, plan)
		if s := LastNextStatus(f.in.Dir); s.Actual != nextUnknown {
			f.t.Fatal("status before the check:", s)
		}
		f.guestBoot(plan.IDs())
		restart, err := f.svc.SetupNext(f.t.Context(), f.in, plan, NextSetup{Launched: true}, nil)
		if err != nil {
			f.t.Fatal(err)
		}
		if f.noRoot { // KernelSU's own setup restarts here
			f.noRoot, restart = false, true
		}
		if !restart {
			f.svc.RecordNext(f.t.Context(), f.in, plan, true)
			return boots
		}
		if boots > 1 {
			f.t.Fatal("asked for a second restart")
		}
	}
}

func (f *nextFake) expect(step string, boots, wantBoots int, actual, reason string, failed bool, warns int) {
	f.t.Helper()
	s := LastNextStatus(f.in.Dir)
	if boots != wantBoots || s.Actual != actual || s.Reason != reason || s.Failed != failed || len(f.warns) != warns {
		f.t.Fatalf("%s: %d boots, %+v, warnings %q; want %d boots, %s %q failed=%t, %d warnings", step, boots, *s, f.warns, wantBoots, actual, reason, failed, warns)
	}
	if (actual == NextInstallerX) != f.mounted {
		f.t.Fatalf("%s: the status says %s, mounted is %t", step, actual, f.mounted)
	}
	if f.mounted && f.marker != "" {
		f.t.Fatalf("%s: a finished boot is still marked as unfinished", step)
	}
}

func TestNextNewInstance(t *testing.T) {
	f := newNextFake(t)
	f.noRoot = true
	f.choose(NextInstallerX)
	f.expect("create", f.start(), 2, NextInstallerX, "", false, 0)
	f.expect("next start", f.start(), 1, NextInstallerX, "", false, 0)
	if f.installs != 1 || LastNextStatus(f.in.Dir).Text() != "InstallerX "+PinnedVersion {
		t.Fatal(f.installs, LastNextStatus(f.in.Dir).Text())
	}
}

// An instance from before this feature has no key: nothing is staged, asked for or restarted, whatever the package has.
func TestNextExistingInstance(t *testing.T) {
	f := newNextFake(t)
	f.set("")
	f.expect("upgrade", f.start(), 1, NextStock, "", false, 0)
	if f.installs != 0 {
		t.Fatal("installed by itself")
	}
	f.choose(NextInstallerX)
	f.expect("chosen", f.start(), 2, NextInstallerX, "", false, 0)

	// a package with a newer one changes nothing until InstallerX is chosen again
	one := f.live
	f.pack("another")
	f.expect("new package", f.start(), 1, NextInstallerX, "", false, 0)
	if f.live != one || f.installs != 1 {
		t.Fatal("updated by itself")
	}
	f.choose(NextInstallerX)
	f.expect("update", f.start(), 2, NextInstallerX, "", false, 0)
	if f.live == one || f.installs != 2 {
		t.Fatal("not updated")
	}
	f.expect("after the update", f.start(), 1, NextInstallerX, "", false, 0)

	// the package loses its file: what is installed goes on
	if err := os.Remove(f.svc.Root.InstallerAPK()); err != nil {
		t.Fatal(err)
	}
	f.choose(NextInstallerX)
	f.expect("package without it", f.start(), 1, NextInstallerX, "", false, 0)

	f.choose(NextStock)
	f.expect("back", f.start(), 1, NextStock, "", false, 0)
	if f.removed != 1 || f.live != "" {
		t.Fatal("the module is still there")
	}
	f.expect("and stays", f.start(), 1, NextStock, "", false, 0)
	if f.removed != 1 {
		t.Fatal("removed again")
	}
}

// While an update is staged the installed one keeps running: a boot with Android's own would delete its settings.
func TestNextUpdateKeepsTheInstalledOne(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.pack("another")
	f.choose(NextInstallerX)
	settings, _ := instsettings.Load(f.in.Dir, nil)
	plan := f.svc.planNext(f.in, &settings, false)
	if len(plan.IDs()) != 2 || plan.IDs()[1] != f.live || plan.IDs()[0] == f.live {
		t.Fatal(plan.IDs())
	}
	f.failing = true
	f.expect("staging fails", f.start(), 1, NextInstallerX, whyInstall, false, 1)
	f.failing = false
	f.expect("next time", f.start(), 2, NextInstallerX, "", false, 0)

	// one that never goes in must not cost the user the InstallerX that works
	two := f.live
	f.pack("a third one")
	f.choose(NextInstallerX)
	f.failing = true
	for range nextMaxStages + 1 {
		f.expect("staging fails", f.start(), 1, NextInstallerX, whyInstall, false, 1)
	}
	f.expect("given up", f.start(), 1, NextInstallerX, "", false, 0)
	f.failing = false
	f.expect("left alone", f.start(), 1, NextInstallerX, "", false, 0)
	if f.live != two {
		t.Fatal("updated without being chosen again")
	}
	f.choose(NextInstallerX)
	f.expect("chosen again", f.start(), 2, NextInstallerX, "", false, 0)
}

// The scripts are the manager's: they follow it, at a cold boot that happens anyway, and InstallerX stays as it is.
func TestNextScriptsFollowTheManager(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	one := f.live
	f.newScripts()
	f.expect("newer manager", f.start(), 1, NextInstallerX, "", false, 0)
	if f.live != one || f.pending == "" {
		t.Fatal("not staged, or restarted for it")
	}
	f.expect("next start", f.start(), 1, NextInstallerX, "", false, 0)
	if f.live == one || f.installs != 2 {
		t.Fatal("not in use", f.installs)
	}
	f.expect("settled", f.start(), 1, NextInstallerX, "", false, 0)

	// with another InstallerX in the package neither goes in
	two := f.live
	f.newScripts()
	f.pack("another")
	f.expect("another InstallerX", f.start(), 1, NextInstallerX, "", false, 0)
	if f.pending != "" || f.live != two || f.installs != 2 {
		t.Fatal("InstallerX was updated by itself")
	}

	// a module that cannot be staged is given up on; a later one gets its own try
	f.pack("one")
	f.failing = true
	for range nextMaxStages + 1 {
		f.expect("staging fails", f.start(), 1, NextInstallerX, whyInstall, false, 1)
	}
	f.failing = false
	f.expect("given up", f.start(), 1, NextInstallerX, "", false, 0)
	if f.installs != 2 {
		t.Fatal("tried again")
	}
	f.newScripts()
	f.start()
	f.expect("a later one", f.start(), 1, NextInstallerX, "", false, 0)
	if f.installs != 3 {
		t.Fatal(f.installs)
	}
}

// A new system image comes with a module that knows it. Instances must get that one without being asked.
func TestNextNewSystemImage(t *testing.T) {
	for _, other := range []bool{false, true} { // whether the package's InstallerX is another one as well
		f := newNextFake(t)
		f.choose(NextInstallerX)
		f.start()
		f.unsupported = []string{f.live}
		f.newScripts()
		if other {
			f.pack("another")
		}
		f.expect("new image", f.start(), 2, NextInstallerX, "", false, 0)
		f.expect("settled", f.start(), 1, NextInstallerX, "", false, 0)
		if f.installs != 2 {
			t.Fatal(f.installs)
		}
	}
	// the image came first: InstallerX is given up until a manager has a module for the image
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.unsupported = []string{f.live}
	f.expect("image without a module", f.start(), 1, NextStock, whyImage, true, 1)
	f.expect("quiet", f.start(), 1, NextStock, whyImage, true, 0)
	f.newScripts()
	f.svc.FallbackSHA256 = nil
	f.expect("newer manager without its component", f.start(), 1, NextStock, whyImage, true, 0)
	f.pack("one")
	f.expect("newer manager", f.start(), 2, NextInstallerX, "", false, 0)
	// the newer one does not know it either
	f = newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.newScripts()
	f.unsupported = []string{f.live, f.svc.packagedID()}
	f.expect("still not", f.start(), 2, NextStock, whyImage, true, 1)
	f.expect("quiet", f.start(), 1, NextStock, whyImage, true, 0)
	// staging fails: tried at the next starts, and not forever
	f = newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.unsupported = []string{f.live}
	f.newScripts()
	f.failing = true
	for range nextMaxStages {
		f.expect("staging fails", f.start(), 1, NextStock, whyInstall, false, 1)
	}
	f.expect("given up", f.start(), 1, NextStock, whyInstall, true, 1)
	f.failing = false
	f.expect("quiet", f.start(), 1, NextStock, whyInstall, true, 0)
	f.choose(NextInstallerX)
	f.expect("chosen again", f.start(), 2, NextInstallerX, "", false, 0)
}

// A damaged module is a failure like others, and choosing InstallerX again brings a good one.
func TestNextDamagedModule(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.damaged = true
	f.expect("damaged", f.start(), 1, NextStock, whyMount, true, 1)
	f.expect("quiet", f.start(), 1, NextStock, whyMount, true, 0)
	f.choose(NextInstallerX)
	f.expect("chosen again", f.start(), 2, NextInstallerX, "", false, 0)
	f.expect("settled", f.start(), 1, NextInstallerX, "", false, 0)
	if f.installs != 2 {
		t.Fatal(f.installs)
	}
}

// Closing an instance while it boots says nothing about InstallerX: at worst one boot goes without it.
func TestNextBootsCutShort(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.cut()
	f.cut()
	f.expect("after two", f.start(), 1, NextInstallerX, "", false, 0)
	for range 3 {
		f.cut()
	}
	f.expect("after three", f.start(), 1, NextStock, whyUnfinished, false, 1)
	f.expect("back by itself", f.start(), 1, NextInstallerX, "", false, 0)
}

func TestNextFailures(t *testing.T) {
	for _, tc := range []struct{ outcome, reason string }{
		{"failed crash-loop", whyBoot},
		{"failed mount-apps", whyMount},
		{"unsupported image", whyImage},
		{"silent", whyMount},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			f := newNextFake(t)
			f.choose(NextInstallerX)
			f.outcome = tc.outcome
			f.expect("fails", f.start(), 2, NextStock, tc.reason, true, 1)
			if f.marker != "" {
				t.Fatal("the marker is still there after the failure was recorded")
			}
			f.outcome = "ok"
			f.expect("not tried again", f.start(), 1, NextStock, tc.reason, true, 0)
			f.choose(NextInstallerX)
			if LastNextStatus(f.in.Dir).Failed {
				t.Fatal("choosing it again must give it another try")
			}
			f.expect("tried again", f.start(), 1, NextInstallerX, "", false, 0)
			if f.installs != 1 {
				t.Fatal("installed", f.installs)
			}
			f.choose(NextStock)
			f.start()
			if f.removed != 1 {
				t.Fatal("not removed")
			}
		})
	}
	// killed before the host could write anything down: the marker in the guest stops the next boot
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.marker = "failed"
	f.expect("failed unseen", f.start(), 1, NextStock, whyBoot, true, 1)
	// going back after a failure takes the module out although it never worked
	f = newNextFake(t)
	f.choose(NextInstallerX)
	f.outcome = "failed crash-loop"
	f.start()
	f.choose(NextStock)
	f.expect("back", f.start(), 1, NextStock, "", false, 0)
	if f.removed != 1 {
		t.Fatal("not removed")
	}
}

func TestNextPassingProblems(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	f.outcome = "conflict mount /system/priv-app"
	f.expect("conflict", f.start(), 1, NextStock, whyConflict, false, 1)
	f.outcome = "ok"
	f.expect("gone", f.start(), 1, NextInstallerX, "", false, 0)
	f.disabled = true
	f.expect("disabled in Android", f.start(), 1, NextStock, whyDisabled, false, 1)
	f.expect("the user's own doing", f.start(), 1, NextStock, whyDisabled, false, 1)
	f.choose(NextInstallerX)
	if s := LastNextStatus(f.in.Dir); s.Reason != whyPending {
		t.Fatal("still says it is turned off:", s.Reason)
	}
	f.expect("chosen again", f.start(), 2, NextInstallerX, "", false, 0)
	f.disabled = true
	f.pack("another")
	f.choose(NextInstallerX)
	f.expect("with a newer one in the package", f.start(), 2, NextInstallerX, whyPending, false, 0)
	f.expect("updated", f.start(), 1, NextInstallerX, "", false, 0)
	f.dead = 1
	f.expect("one lost answer", f.start(), 1, NextInstallerX, "", false, 0)
	f.dead = 2
	boots := f.start()
	if s := LastNextStatus(f.in.Dir); boots != 1 || s.Actual != nextUnknown || s.Reason != whyUnconfirmed || len(f.warns) != 1 {
		t.Fatal(boots, *s, f.warns)
	}
	// the module is gone from the guest: installed afresh at the start after
	f.live = ""
	f.expect("lost", f.start(), 1, NextStock, whyPending, false, 0)
	f.expect("installed afresh", f.start(), 2, NextInstallerX, "", false, 0)
}

func TestNextStagesAreBounded(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	for range nextMaxStages {
		f.failing = true
		f.expect("staging fails", f.start(), 1, NextStock, whyInstall, false, 1)
	}
	f.expect("given up", f.start(), 1, NextStock, whyInstall, true, 1)
	f.expect("quiet", f.start(), 1, NextStock, whyInstall, true, 0)
}

func TestNextPlanReasons(t *testing.T) {
	for _, tc := range []struct {
		name, lines string
		pack        func(*nextFake)
		reason      string
		warn        int
	}{
		{name: "not chosen", lines: ""},
		{name: "stock", lines: `next_installer = "stock"`},
		{name: "typo", lines: `next_installer = "instalerx"`},
		{name: "broken file", lines: `next_installer = `},
		{name: "no KernelSU", lines: "next_kernelsu = \"off\"\nnext_installer = \"installerx\"", reason: whyKernelSUOff},
		{name: "old package", lines: `next_installer = "installerx"`, reason: whyMissing, pack: func(f *nextFake) {
			if err := os.Remove(f.svc.Root.InstallerAPK()); err != nil {
				f.t.Fatal(err)
			}
		}},
		{name: "not reviewed", lines: `next_installer = "installerx"`, reason: whyInvalid, warn: 1, pack: func(f *nextFake) {
			f.svc.FallbackSHA256 = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNextFake(t)
			f.set(tc.lines)
			if tc.pack != nil {
				tc.pack(f)
			}
			f.expect("start", f.start(), 1, NextStock, tc.reason, false, tc.warn)
			if f.installs != 0 || f.removed != 0 {
				t.Fatal("touched the guest")
			}
		})
	}
}

// A settings file that cannot be read is no choice: going back would delete InstallerX's settings.
func TestNextUnreadableSettingsKeepIt(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	f.start()
	for _, lines := range []string{`next_installer = `, `next_installer = "x"`} {
		f.set(lines)
		f.expect(lines, f.start(), 1, NextInstallerX, "", false, 0)
	}
	// without KernelSU nothing can run or be removed; with it again everything is as before
	f.set("next_kernelsu = \"off\"\nnext_installer = \"installerx\"")
	f.expect("no KernelSU", f.start(), 1, NextStock, whyKernelSUOff, false, 0)
	f.set("next_kernelsu = \"off\"\nnext_installer = \"stock\"")
	f.expect("no KernelSU, stock", f.start(), 1, NextStock, "", false, 0)
	if f.removed != 0 || f.live == "" {
		t.Fatal("removed without root")
	}
	f.set(`next_installer = "installerx"`)
	f.expect("KernelSU again", f.start(), 1, NextInstallerX, "", false, 0)
}

// Going back removes InstallerX's own update of itself, never an InstallerX the user had before.
func TestNextKeepsTheUsersOwnApp(t *testing.T) {
	for _, own := range []bool{false, true} {
		f := newNextFake(t)
		f.userApp = own
		f.choose(NextInstallerX)
		f.start()
		f.userApp = true // updated from inside the app
		f.start()
		if s := LastNextStatus(f.in.Dir); s.Version != "27.01" {
			t.Fatal("not the version that runs:", s.Version)
		}
		f.choose(NextStock)
		f.start()
		if f.removed != 1 || f.appGone == own {
			t.Fatalf("own=%t: removed %d, app gone %t", own, f.removed, f.appGone)
		}
	}
}

// A take-over only looks: it stages, restarts and records failures for nobody else's boot.
func TestNextTakeOver(t *testing.T) {
	f := newNextFake(t)
	f.choose(NextInstallerX)
	settings, _ := instsettings.Load(f.in.Dir, nil)
	plan := f.svc.planNext(f.in, &settings, false)
	f.guestBoot(nil)
	if restart, err := f.svc.SetupNext(t.Context(), f.in, plan, NextSetup{}, nil); restart || err != nil || f.installs != 0 {
		t.Fatal(restart, err, f.installs)
	}
	f.expect("not staged", 1, 1, NextStock, whyPending, false, 0)
	f.start()
	// launched while Android's own was chosen, taken over after InstallerX was chosen again
	f.guestBoot(nil)
	f.result = "this"
	if _, err := f.svc.SetupNext(t.Context(), f.in, plan, NextSetup{}, nil); err != nil {
		t.Fatal(err)
	}
	if s := LastNextStatus(f.in.Dir); s.Actual != NextStock || s.Failed {
		t.Fatal(*s)
	}
	// launched with InstallerX, taken over after Android's own was chosen: it says what runs and removes nothing
	f.guestBoot(plan.IDs())
	if err := f.svc.SetNext(f.in, NextStock); err != nil {
		t.Fatal(err)
	}
	settings, _ = instsettings.Load(f.in.Dir, nil)
	f.svc.RecordNext(t.Context(), f.in, f.svc.planNext(f.in, &settings, false), false)
	if s := LastNextStatus(f.in.Dir); s.Actual != NextInstallerX || s.Version != PinnedVersion || f.removed != 0 {
		t.Fatal(*s, f.removed)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.svc.SetupNext(ctx, f.in, plan, NextSetup{Launched: true}, nil); err == nil {
		t.Fatal("a canceled start went on")
	}
}

func TestNextModuleFiles(t *testing.T) {
	f := newNextFake(t)
	m, err := f.svc.NextModule()
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, x := range m.files {
		files[x.Name] = string(x.Data)
	}
	if len(files) != 5 || files[nextXML] != PermissionsXML || moduleID(t, m.files) != m.ID {
		t.Fatal(m.ID, len(files))
	}
	post, completed := files["post-fs-data.sh"], files["boot-completed.sh"]
	for name, script := range map[string]string{"post": post, "completed": completed} {
		if strings.Contains(strings.ReplaceAll(script, `"$@"`, ""), "@") || strings.Contains(script, "\r") {
			t.Errorf("%s: unreplaced placeholder or CR", name)
		}
	}
	if !strings.Contains(post, contract.NextInstallerBootArg+"$id") || !strings.Contains(post, guestpatch.SHA256Hex([]byte(files[nextAPK]))) || !strings.Contains(post, XMLSHA()) {
		t.Fatal("the hook does not check what it mounts")
	}
	if strings.Count(nextProbe, "'") != 2 {
		t.Fatal("broken probe quoting")
	}
	// every part of the module is in its name
	if m.ID != f.svc.packagedID() {
		t.Fatal("the ID needs the package")
	}
	f.pack("another")
	other, err := f.svc.NextModule()
	if err != nil || other.ID == m.ID || other.ID != f.svc.packagedID() {
		t.Fatal("another APK has the same ID", err)
	}
}

func TestNextStateFile(t *testing.T) {
	dir := t.TempDir()
	if s := LastNextStatus(dir); s.Actual != nextUnknown {
		t.Fatal(*s)
	}
	write := func(data string) {
		if err := os.WriteFile(filepath.Join(dir, nextStateName), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, data := range []string{"{", `{"actual":"other"}`, ""} {
		write(data)
		if s := LastNextStatus(dir); s.Actual != nextUnknown {
			t.Fatal(data, *s)
		}
	}
	write(`{"actual":"stock","reason":"boot_failed","detail":"<script>","module":{"id":"x"},"failure":{"reason":"boot_failed"}}`)
	st := readNextState(dir)
	if st.Detail != "" || st.Module != nil || !st.Failed || st.Text() != "安卓自带（用 InstallerX 没有开完机）" {
		t.Fatalf("%+v %s", st, st.Text())
	}
}
