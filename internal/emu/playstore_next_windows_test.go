package emu

import (
	"testing"

	"modavd/internal/avd"
	"modavd/internal/errs"
)

func setLegacyImage(t *testing.T, m *Manager, i int) {
	t.Helper()
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	in.Config.Set("image.sysdir.1", `system-images\android-37.0\google_apis\x86_64\`)
	in.Config.Set("PlayStore.enabled", "no")
	in.Config.Set("tag.display", "Google APIs")
	in.Config.Set("tag.id", "google_apis")
	if err := avd.WriteIni(avd.ConfigPath(m.Root, i), in.Config); err != nil {
		t.Fatal(err)
	}
}

func legacyNextInstance(t *testing.T, m *Manager) int {
	t.Helper()
	i := nextInstance(t, m)
	setLegacyImage(t, m, i)
	return i
}

func TestNextPlayStoreBuiltIn(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	info := m.instanceInfo(t.Context(), in, nil, nil)
	if !info.PlayStore || info.PlayStorePartial || info.EngineCaps.PlayStore || info.LegacyNextImage {
		t.Fatal("native store capability")
	}
	res, err := m.PlayStore(t.Context(), i, "status")
	if err != nil || res.State != "built-in" || !res.Installed {
		t.Fatal(res, err)
	}
	for _, action := range []string{"install", "uninstall"} {
		if _, err := m.PlayStore(t.Context(), i, action); errs.CodeOf(err) != errs.Unsupported || errs.DetailsOf(err)[errs.Reason] != PlayStoreReasonUnsupported {
			t.Fatal(action, err)
		}
	}
	setLegacyImage(t, m, i)
	in, err = m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	info = m.instanceInfo(t.Context(), in, nil, nil)
	if info.PlayStore || info.EngineCaps.PlayStore || info.EngineCaps.Boot || info.EngineCaps.Resume || !info.LegacyNextImage {
		t.Fatal("legacy store capability")
	}
	for _, action := range []string{"install", "uninstall"} {
		if _, err := m.PlayStore(t.Context(), i, action); errs.CodeOf(err) != errs.Unsupported {
			t.Fatal(action, err)
		}
	}
}
