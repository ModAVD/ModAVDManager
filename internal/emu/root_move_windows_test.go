package emu

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/avd"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
)

func TestPrepareRootMoveTargetKeepsSameVolumeAndBootablePath(t *testing.T) {
	parent := t.TempDir()
	src := filepath.Join(parent, "old")
	if err := os.Mkdir(src, 0755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"relative", src, filepath.Join(src, "nested"), filepath.Join(parent, "中文")} {
		if _, err := checkRootMoveTarget(src, bad); errs.CodeOf(err) != errs.InvalidArgument {
			t.Fatalf("accepted %q: %v", bad, err)
		}
	}
	name := filepath.Join(parent, "new")
	if got, err := checkRootMoveTarget(src, name); err != nil || got != name {
		t.Fatalf("same-volume destination: %q %v", got, err)
	}
}

func TestPrepareRootMoveBatchPublishesOrRollsBackTogether(t *testing.T) {
	for _, failure := range []string{"", "prepare second", "publish second"} {
		t.Run("failure="+failure, func(t *testing.T) {
			r := t.TempDir()
			writeTestFile(t, filepath.Join(r, "sdk", "base.raw"), "plain synthetic backing")
			base := filepath.Join(r, "sdk", "base.raw")
			baseInfo, err := os.Stat(base)
			if err != nil {
				t.Fatal(err)
			}
			steps := []rootMoveDisk{}
			for _, name := range []string{"first", "second"} {
				p := filepath.Join(r, name, "ordinary.qcow2")
				writeTestFile(t, p, name)
				original, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				steps = append(steps, rootMoveDisk{image: p, base: base, baseInfo: baseInfo, fileInfo: original,
					imageInfo: &emudisk.QemuImgInfoResult{VirtualSize: 1024}})
			}
			origRebase, origReplace := rootMoveRun, rootMoveReplace
			t.Cleanup(func() { rootMoveRun, rootMoveReplace = origRebase, origReplace })
			runs := 0
			rootMoveRun = func(ctx context.Context, _, cwd string, args ...string) ([]byte, []byte, *os.ProcessState, error) {
				runs++
				if len(args) != 8 || args[0] != "rebase" || args[2] != "qcow2" || args[4] != "raw" ||
					args[6] != "../sdk/base.raw" || filepath.IsAbs(args[7]) ||
					cwd != filepath.Dir(steps[runs-1].image) {
					t.Fatalf("not the expected safe offline invocation: cwd=%q, args=%v", cwd, args)
				}
				if runs == 2 && failure == "prepare second" {
					return nil, nil, nil, errors.New("injected rebase failure")
				}
				if err := os.WriteFile(filepath.Join(cwd, args[7]), []byte("prepared"), 0600); err != nil {
					t.Fatal(err)
				}
				p := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
				err := p.Run()
				return nil, nil, p.ProcessState, err
			}
			rootMoveReplace = func(from, to string) error {
				if failure == "publish second" && to == steps[1].image && strings.HasSuffix(from, ".tmp") {
					return errors.New("injected publish failure")
				}
				return host.ReplaceFileDurable(from, to)
			}
			check := func(context.Context, string) (*emudisk.QemuImgInfoResult, error) {
				return &emudisk.QemuImgInfoResult{Format: "qcow2", BackingFilenameFmt: "raw", BackingFilename: "../sdk/base.raw", VirtualSize: 1024}, nil
			}
			err = stageRootMoveDisks(t.Context(), "fake-qemu-img", steps, check)
			if (err != nil) != (failure != "") {
				t.Fatalf("failure %q, got %v", failure, err)
			}
			for _, d := range steps {
				name := filepath.Base(filepath.Dir(d.image))
				want := name
				if failure == "" {
					want = "prepared"
					if b, err := os.ReadFile(d.backup); err != nil || string(b) != name {
						t.Fatalf("original %s missing: %q %v", name, b, err)
					}
				}
				if b, err := os.ReadFile(d.image); err != nil || string(b) != want {
					t.Fatalf("disk %s: %q %v, want %q", name, b, err, want)
				}
				if _, err := os.Stat(d.stage); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("abandoned stage file: %v", err)
				}
			}
		})
	}
}

func TestPrepareRootMoveRejectsNonportableRegistrationBeforeTool(t *testing.T) {
	m, _, i, _, _ := nextCloneSetup(t)
	inst, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Root.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		o.Set("initialized", jsonord.NewBool(true))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := avd.IniPath(m.Root, i)
	reg := "path=" + inst.Dir + "\n"
	if err := os.WriteFile(p, []byte(reg), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.planRootMoveDisk(t.Context(), inst); errs.CodeOf(err) != errs.PrecheckFailed {
		t.Fatalf("no portable registration: %v", err)
	}
}
