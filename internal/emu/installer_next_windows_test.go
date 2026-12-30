//go:build windows

package emu

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/avd"
	emuinstallerx "modavd/internal/emu/installerx"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
)

const (
	installerTestLive    = "/data/adb/modules/modavd_installer"
	installerTestPending = "/data/adb/modules_update/modavd_installer"
)

// installerGuest keeps the installer module over cold boots, next to what nextBootFake answers.
type installerGuest struct {
	nextBootFake
	live, pending, pushed string // module IDs
	mounted               bool
}

func (g *installerGuest) boot(ids []string) {
	if g.pending != "" {
		g.live, g.pending = g.pending, ""
	}
	g.mounted = g.live != "" && strings.Contains(strings.Join(ids, " "), g.live)
}

func (g *installerGuest) exec(ctx context.Context, args []string, out, errOut io.Writer) int {
	cmd := strings.Join(args, " ")
	for k, a := range args {
		if a != "push" || !strings.HasSuffix(args[k+1], "modavd.zip") {
			continue
		}
		g.pushed = ""
		if z, err := zip.OpenReader(args[k+1]); err == nil {
			if f, err := z.Open("post-fs-data.sh"); err == nil {
				b, _ := io.ReadAll(f)
				f.Close()
				if _, rest, ok := strings.Cut(string(b), "InstallerX-Revived in the place"); ok {
					_, rest, _ = strings.Cut(rest, "\nid=")
					g.pushed, _, _ = strings.Cut(rest, "\n")
				}
			}
			z.Close()
		}
	}
	switch {
	case strings.Contains(cmd, "MODAVD_MODULE_INSTALLED") && g.pushed != "":
		g.pending, g.pushed = g.pushed, ""
	case strings.Contains(cmd, "MODAVD_INSTALLER_REMOVED"):
		g.live, g.pending = "", ""
		fmt.Fprintln(out, "MODAVD_INSTALLER_REMOVED")
		return 0
	case strings.Contains(cmd, `echo "$dir=$id"`):
		fmt.Fprintln(out, "installed")
		for dir, id := range map[string]string{installerTestLive: g.live, installerTestPending: g.pending} {
			if id != "" {
				fmt.Fprintln(out, dir+"="+id)
			}
		}
		result := ""
		if g.mounted {
			fmt.Fprintln(out, "requested\nmounted")
			result = "this selected"
		}
		fmt.Fprintln(out, "boot=this\nresult="+result+"\napp=\nend")
		return 0
	}
	return g.nextBootFake.exec(ctx, args, out, errOut)
}

// packInstaller puts an APK that counts as the reviewed InstallerX into the package.
func packInstaller(t *testing.T, m *Manager) {
	t.Helper()
	data := writeMinimalAPK(t, m.Root.InstallerAPK(), installerXPackage, 7)
	withVar(t, &installerXFallbackSHA256, guestpatch.SHA256Hex(data))
}

func installerSetting(t *testing.T, dir string) (string, instsettings.Source) {
	t.Helper()
	s, warnings := instsettings.Load(dir, nil)
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	return s.NextInstaller, s.Source(instsettings.KeyNextInstaller)
}

// New instances get InstallerX when the package has it; the choice is a line in their modavd.toml, and nothing else
// about the file changes.
func TestNextInstallerNewInstance(t *testing.T) {
	for _, tc := range []struct {
		name        string
		pack, stock bool
		want        string
		source      instsettings.Source
	}{
		{"with it", true, false, "installerx", instsettings.File},
		{"stock asked for", true, true, "stock", instsettings.Auto},
		{"package without it", false, false, "stock", instsettings.Auto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			if tc.pack {
				packInstaller(t, m)
			}
			in := nextBootInstance(t, m, CreateRequest{StockInstaller: tc.stock})
			if got, source := installerSetting(t, in.Dir); got != tc.want || source != tc.source {
				t.Fatal(got, source)
			}
		})
	}
}

// One start of an existing instance after InstallerX was chosen: staged, one restart, in use; and back again.
func TestNextInstallerBoot(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	fakeNextQemu(t)
	fastDebloatWait(t)
	withVar(t, &translatorProbeRetry, time.Millisecond)
	in := nextBootInstance(t, m, CreateRequest{StockInstaller: true})
	guest := &installerGuest{}
	m.ADB.Exec = guest.exec
	packInstaller(t, m)
	boot := func(restarted bool) afterBootResult {
		t.Helper()
		settings := m.bootSettings(in)
		svc := m.installerXService()
		plan := svc.PlanNext(in, &settings, restarted)
		svc.NextLaunched(in, plan)
		guest.boot(plan.IDs())
		ctx := context.WithValue(t.Context(), installerPlanKey{}, plan)
		ab, err := m.afterBoot(ctx, in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
		if err != nil {
			t.Fatal(err)
		}
		if !ab.nextRestart {
			svc.RecordNext(ctx, in, plan, true)
		}
		return ab
	}
	status := func() InstallerStatus { return *m.mustInfo(t, in.Index).Installer }
	if ab := boot(false); ab.nextRestart || guest.pending != "" || status().Actual != "stock" {
		t.Fatal("an instance nobody chose InstallerX for:", ab, status())
	}
	choice := "installerx"
	res, err := m.Update(t.Context(), in.Index, UpdateRequest{NextInstaller: &choice})
	if err != nil || res.Applied["next_installer"] != choice || res.Instance.Config.NextInstaller != choice {
		t.Fatal(res, err)
	}
	if ab := boot(false); !ab.nextRestart || ab.bootTraceReason != "installer-switch" || status().Reason != "next_boot" {
		t.Fatal(ab, status())
	}
	if ab := boot(true); ab.nextRestart || status().Text() != "InstallerX "+emuinstallerx.PinnedVersion {
		t.Fatal(ab, status())
	}
	choice = "stock"
	if _, err := m.Update(t.Context(), in.Index, UpdateRequest{NextInstaller: &choice}); err != nil {
		t.Fatal(err)
	}
	if ab := boot(false); ab.nextRestart || guest.live != "" || status() != (InstallerStatus{Actual: "stock"}) {
		t.Fatal(ab, status(), guest.live)
	}
	choice = "google"
	if _, err := m.Update(t.Context(), in.Index, UpdateRequest{NextInstaller: &choice}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatal(err)
	}
}

// A boot that installs KernelSU itself restarts anyway: the installer goes along and asks for no restart of its own.
func TestNextInstallerSharesTheKernelSURestart(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	noQemuProcesses(t)
	fakeNextQemu(t)
	fastDebloatWait(t)
	in := nextBootInstance(t, m, CreateRequest{StockInstaller: true})
	guest := &installerGuest{nextBootFake: nextBootFake{ksuRestart: true}}
	m.ADB.Exec = guest.exec
	packInstaller(t, m)
	if err := m.installerXService().SetNext(in, "installerx"); err != nil {
		t.Fatal(err)
	}
	settings := m.bootSettings(in)
	plan := m.installerXService().PlanNext(in, &settings, false)
	ctx := context.WithValue(t.Context(), installerPlanKey{}, plan)
	ab, err := m.afterBoot(ctx, in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
	if err != nil || !ab.nextRestart || ab.bootTraceReason != "kernel-su-module-missing" || guest.pending != plan.IDs()[0] {
		t.Fatal(ab, err, guest.pending)
	}
}

// A create only stages the installer: the first start runs it without a restart. That also holds for a resumed create
// whose first try got no further than KernelSU's own module.
func TestNextInstallerStagedByCreate(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(fmt.Sprintf("resumed=%t", resumed), func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			fakeNextQemu(t)
			fastDebloatWait(t)
			packInstaller(t, m)
			in := nextBootInstance(t, m, CreateRequest{})
			guest := &installerGuest{nextBootFake: nextBootFake{ksuRestart: !resumed}}
			m.ADB.Exec = guest.exec
			boot := func() afterBootResult {
				t.Helper()
				settings := m.bootSettings(in)
				plan := m.installerXService().PlanNext(in, &settings, false)
				m.installerXService().NextLaunched(in, plan)
				guest.boot(plan.IDs())
				ab, err := m.afterBoot(context.WithValue(t.Context(), installerPlanKey{}, plan), in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
				if err != nil || ab.nextRestart {
					t.Fatal(ab, err)
				}
				return ab
			}
			if err := m.creationAttempt().Set(in.Index, creationCreating, "", ""); err != nil {
				t.Fatal(err)
			}
			if ab := boot(); ab.modulesStaged == resumed || guest.pending == "" || LastInstallerStatus(in.Dir).Reason != "next_boot" {
				t.Fatal(ab, guest.pending, LastInstallerStatus(in.Dir))
			}
			if err := m.creationAttempt().Set(in.Index, "", "", ""); err != nil {
				t.Fatal(err)
			}
			guest.ksuRestart = false
			boot()
			if s := LastInstallerStatus(in.Dir); s.Text() != "InstallerX "+emuinstallerx.PinnedVersion || s.Failed {
				t.Fatal(s)
			}
			if b, err := os.ReadFile(filepath.Join(in.Dir, "modavd-installer.json")); err != nil || strings.Contains(string(b), "stages") {
				t.Fatalf("still counted as never active: %s, %v", b, err)
			}
		})
	}
}

// Without the installer staged, or without knowing, create restarts and tries again: the first start should not have
// to install it and restart for it.
func TestCreateRestartsForAMissingInstaller(t *testing.T) {
	for reason, broken := range map[string]func(g *installerGuest, cmd string) bool{
		"install_failed": func(g *installerGuest, cmd string) bool {
			return g.pushed != "" && strings.Contains(cmd, "ksud module install")
		},
		"unconfirmed": func(_ *installerGuest, cmd string) bool { return strings.Contains(cmd, `echo "$dir=$id"`) },
	} {
		t.Run(reason, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			noQemuProcesses(t)
			fakeNextQemu(t)
			fastDebloatWait(t)
			withVar(t, &translatorProbeRetry, time.Millisecond)
			packInstaller(t, m)
			in := nextBootInstance(t, m, CreateRequest{})
			guest := &installerGuest{nextBootFake: nextBootFake{ksuRestart: true}}
			m.ADB.Exec = func(ctx context.Context, args []string, out, errOut io.Writer) int {
				if broken(guest, strings.Join(args, " ")) {
					return 1
				}
				return guest.exec(ctx, args, out, errOut)
			}
			if err := m.creationAttempt().Set(in.Index, creationCreating, "", ""); err != nil {
				t.Fatal(err)
			}
			settings := m.bootSettings(in)
			plan := m.installerXService().PlanNext(in, &settings, false)
			ctx := context.WithValue(t.Context(), installerPlanKey{}, plan)
			ab, err := m.afterBoot(ctx, in, settings, setupLaunched, "", time.Time{}, "", "", &progressor{})
			if err != nil || !ab.nextRestart || ab.modulesStaged || LastInstallerStatus(in.Dir).Reason != reason {
				t.Fatal(err, ab, LastInstallerStatus(in.Dir))
			}
		})
	}
}

func TestNextInstallerOnlyOnWindowsPlay(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	i := 1
	if _, err := avd.Create(r, i, avd.CreateOptions{Engine: engine.Classic, MemoryMB: 4096, CPU: 4, DataPartitionGB: 64, FPS: 60, Resolution: 1080}); err != nil {
		t.Fatal(err)
	}
	choice := "installerx"
	if _, err := m.Update(t.Context(), i, UpdateRequest{NextInstaller: &choice}); errs.CodeOf(err) != errs.Unsupported {
		t.Fatal(err)
	}
	info := m.mustInfo(t, i)
	if info.Installer != nil || info.Config.NextInstaller != "" {
		t.Fatal(info.Installer, info.Config.NextInstaller)
	}
}

// A copy carries the guest's module, so it needs the choice and the record that go with it.
func TestNextInstallerIsCopied(t *testing.T) {
	r, _ := portPlanRoot(t)
	files := New(r, nil).cloneFiles()
	for _, name := range []string{instsettings.FileName, "modavd-installer.json"} {
		if files.Skips(name, false) {
			t.Fatal("not copied:", name)
		}
	}
}
