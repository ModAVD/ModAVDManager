package theme

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func usePrefDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := prefPath
	prefPath = func() string { return filepath.Join(dir, "ModAVD", "theme.json") }
	t.Cleanup(func() { prefPath = old })
	return dir
}

func TestPreference(t *testing.T) {
	dir := usePrefDir(t)
	if p, ok := Saved(); p != System || ok {
		t.Fatalf("nothing saved: %q %v", p, ok)
	}
	if Env() != "MODAVD_THEME=system" {
		t.Fatalf("env without a choice: %q", Env())
	}
	for _, p := range []string{Dark, Light, System} {
		if err := SavePreference(p); err != nil {
			t.Fatal(err)
		}
		if got, ok := Saved(); got != p || !ok {
			t.Fatalf("saved %q, read %q %v", p, got, ok)
		}
		if Env() != "MODAVD_THEME="+p {
			t.Fatalf("env %q", Env())
		}
	}
	for _, bad := range []string{"", "Dark", "blue", " light"} {
		if SavePreference(bad) == nil {
			t.Errorf("%q saved", bad)
		}
	}
	if Preference() != System {
		t.Fatalf("a refused save changed the choice: %q", Preference())
	}
	// unreadable and unknown files are no choice (the page then offers its own to migrate)
	path := filepath.Join(dir, "ModAVD", "theme.json")
	for _, body := range []string{"{", `{"theme":"blue"}`, `{}`} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if p, ok := Saved(); p != System || ok {
			t.Errorf("%s: %q %v", body, p, ok)
		}
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file left: %v", err)
	}
}

func TestPreferenceFollowsLocalAppData(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	if err := SavePreference(Dark); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(prefPath(), dir) || Preference() != Dark {
		t.Fatalf("%s: %q", prefPath(), Preference())
	}
}

func TestIsDarkAndPalette(t *testing.T) {
	old := systemDark
	defer func() { systemDark = old }()
	for _, sys := range []bool{false, true} {
		systemDark = func() bool { return sys }
		for p, want := range map[string]bool{Light: false, Dark: true, System: sys, "": sys, "blue": sys} {
			if IsDark(p) != want {
				t.Errorf("system dark %v: IsDark(%q) = %v", sys, p, !want)
			}
			wantPal := LightPalette
			if want {
				wantPal = DarkPalette
			}
			if PaletteOf(p) != wantPal {
				t.Errorf("system dark %v: PaletteOf(%q) = %+v", sys, p, PaletteOf(p))
			}
		}
	}
}

// The boot cover's palette: fixed for light and dark, for system Windows is asked again at most once a second.
func TestFollow(t *testing.T) {
	old := systemDark
	defer func() { systemDark = old }()
	dark, reads := false, 0
	systemDark = func() bool { reads++; return dark }
	clock := time.Unix(1000, 0)
	now := func() time.Time { return clock }

	for _, c := range []struct {
		pref string
		want Palette
	}{{Light, LightPalette}, {Dark, DarkPalette}} {
		f := Follow(c.pref, time.Second, now)
		dark = c.pref == Light // Windows says the opposite: it does not matter
		if f() != c.want || f() != c.want {
			t.Errorf("%s: %+v", c.pref, f())
		}
	}
	if reads != 0 {
		t.Fatalf("light / dark asked Windows %d times", reads)
	}

	for _, pref := range []string{System, "", "blue"} {
		dark, reads = false, 0
		f := Follow(pref, time.Second, now)
		if f() != LightPalette || reads != 1 {
			t.Fatalf("%q: first %v after %d reads", pref, f(), reads)
		}
		dark = true // Windows switches to dark
		clock = clock.Add(500 * time.Millisecond)
		if f() != LightPalette || reads != 1 {
			t.Fatalf("%q: read again within a second (%d)", pref, reads)
		}
		clock = clock.Add(500 * time.Millisecond)
		if f() != DarkPalette || reads != 2 {
			t.Fatalf("%q: no switch after a second (%d reads)", pref, reads)
		}
		clock = clock.Add(-time.Hour) // the clock went back: read again rather than wait an hour
		dark = false
		if f() != LightPalette || reads != 3 {
			t.Fatalf("%q: clock back (%d reads)", pref, reads)
		}
	}
}

// The interface colour is kept beside the theme; saving one keeps the other.
func TestColor(t *testing.T) {
	dir := usePrefDir(t)
	if Color() != "" {
		t.Fatalf("nothing saved: %q", Color())
	}
	for _, c := range []string{"sea", "210-180", "#2F6FDE", "", "pine"} {
		if err := SaveColor(c); err != nil || Color() != c {
			t.Fatalf("saved %q, read %q, %v", c, Color(), err)
		}
	}
	if p, ok := Saved(); p != System || ok {
		t.Fatalf("a colour alone is no choice of theme: %q %v", p, ok)
	}
	if err := SavePreference(Dark); err != nil || Color() != "pine" || Preference() != Dark {
		t.Fatalf("theme saved over the colour: %q %q %v", Color(), Preference(), err)
	}
	if err := SaveColor("sea"); err != nil || Color() != "sea" || Preference() != Dark {
		t.Fatalf("colour saved over the theme: %q %q %v", Color(), Preference(), err)
	}
	// it goes into the page's <html> tag: nothing that could leave the attribute
	for _, bad := range []string{"Sea", "deep sea", `sea" onload="x`, "#2f6fde", "#FFF", "1234-5", "-", strings.Repeat("a", 17)} {
		if SaveColor(bad) == nil {
			t.Errorf("%q saved", bad)
		}
	}
	path := filepath.Join(dir, "ModAVD", "theme.json")
	if err := os.WriteFile(path, []byte(`{"theme":"light","color":"\"><script>"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if Color() != "" || Preference() != Light {
		t.Fatalf("a file with something else in it: %q %q", Color(), Preference())
	}
}

// The emulator's title bar has these colours in its own source (lean-title-bar-logic.cpp palette()), which this repository
// cannot read: a change here has to come with a change there.
func TestPaletteIsTheEmulatorsTitleBar(t *testing.T) {
	if want := (Palette{Background: 0xF6F1EB, Text: 0x34221D, Hover: 0xEDE6E0, Pressed: 0xE7DFD9, Divider: 0xDCCDBF}); LightPalette != want {
		t.Errorf("light: %06X", LightPalette)
	}
	if want := (Palette{Background: 0x16110F, Text: 0xF7EADB, Hover: 0x241E1B, Pressed: 0x2D2724, Divider: 0x43362E}); DarkPalette != want {
		t.Errorf("dark: %06X", DarkPalette)
	}
}
