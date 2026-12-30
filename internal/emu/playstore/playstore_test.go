package playstore

import (
	"slices"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestParsePlayStoreRun(t *testing.T) {
	run := ParseRun("copied /product/a\r\nRESULT failed\n\nplay /product/a\nstaged /product/b.new\nstub hidden\npackage /x\nRESULT installed\n")
	if run.Result != ResultInstalled || len(run.Lines) != 5 || run.Ran {
		t.Fatalf("%+v", run)
	}
	if got := FileLines(run.Lines); !slices.Equal(got, []string{"play /product/a", "staged /product/b.new", "stub hidden", "package /x"}) {
		t.Errorf("FileLines %q", got)
	}
	if ParseRun("error: closed").Result != "" {
		t.Error("a result without RESULT")
	}
}

// TestStatusWithoutWindows: on a host that cannot change the store, the status of an image that has it is known, and
// everything else is refused before the guest is asked.
func TestStatusWithoutWindows(t *testing.T) {
	linux, _ := engine.ForPlatform(root.LinuxPlatform(), engine.Next)
	service := func(sysdir string, notReady error) *Service {
		cfg := avd.NewIni()
		cfg.Set("image.sysdir.1", sysdir)
		return &Service{
			RequireWindows: func() error { return errs.New(errs.Unsupported, "not here") },
			Instance: func(i int) (*avd.Instance, error) {
				return &avd.Instance{Index: i, Engine: engine.Next, Config: cfg}, nil
			},
			StrictEngineAt:        func(int, string) (engine.Spec, error) { return linux, nil },
			RequireBootableEngine: func(*avd.Instance) error { return errs.New(errs.Unsupported, "legacy image") },
			RequireEngineFeature:  engine.RequireFeature,
			NotCreated:            func(int, string) error { return notReady },
		}
	}
	play := service(linux.ImageSysdir, nil)
	if r, err := play.Run(t.Context(), 3, "status"); err != nil || r.State != "built-in" || !r.Installed || r.Index != 3 {
		t.Fatalf("status: %+v, %v", r, err)
	}
	for _, action := range []string{"install", "uninstall", "gsfid", "other"} {
		if err := play.Check(3, action); errs.CodeOf(err) != errs.Unsupported {
			t.Errorf("%s: %v", action, err)
		}
	}
	if _, err := play.GSFID(t.Context(), 3); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("gsfid: %v", err)
	}
	if _, err := service("system-images/android-37.0/google_apis/x86_64/", nil).Run(t.Context(), 3, "status"); errs.CodeOf(err) != errs.Unsupported {
		t.Errorf("an image without the store: %v", err)
	}
	if _, err := service(linux.ImageSysdir, errs.New(errs.Busy, "creating")).Run(t.Context(), 3, "status"); errs.CodeOf(err) != errs.Busy {
		t.Errorf("an instance being created: %v", err)
	}
}
