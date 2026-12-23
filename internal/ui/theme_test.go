//go:build windows

package ui

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/testutil"
	"modavd/internal/theme"
)

func TestThemeEndpoints(t *testing.T) {
	local := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", local) // theme.json lives under the user's directory: a fresh one
	t.Setenv("XDG_CONFIG_HOME", local)
	h := newHarness(t, nil)

	// nothing saved: system, and the page is told so it can move its own old choice over
	var v themeView
	expect(t, h.do("GET", "/api/theme", nil), 200, &v)
	if v.Preference != theme.System || v.Saved {
		t.Fatalf("fresh: %+v", v)
	}

	expect(t, h.do("PUT", "/api/theme", `{"preference":"dark"}`), 200, &v)
	if v.Preference != theme.Dark || !v.Saved || theme.Preference() != theme.Dark {
		t.Fatalf("PUT dark: %+v, saved %q", v, theme.Preference())
	}
	b, err := os.ReadFile(filepath.Join(local, "ModAVD", "theme.json"))
	if err != nil || !strings.Contains(string(b), `"dark"`) {
		t.Fatalf("theme.json: %s %v", b, err)
	}
	expect(t, h.do("GET", "/api/theme", nil), 200, &v)
	if v.Preference != theme.Dark || !v.Saved {
		t.Fatalf("GET after PUT: %+v", v)
	}

	expectError(t, h.do("PUT", "/api/theme", `{}`), 400, errs.Usage)
	expectError(t, h.do("PUT", "/api/theme", `{"preference":"blue"}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/theme", `{"preference":7}`), 400, errs.InvalidArgument)
	if theme.Preference() != theme.Dark {
		t.Fatalf("a refused PUT changed the choice: %q", theme.Preference())
	}
	expect(t, h.do("PUT", "/api/theme", `{"preference":"system"}`), 200, &v)
	if v.Preference != theme.System || !v.Saved {
		t.Fatalf("PUT system: %+v", v)
	}

	// the interface colour, alone and with the theme
	expect(t, h.do("PUT", "/api/theme", `{"color":"sea"}`), 200, &v)
	if v.Color != "sea" || v.Preference != theme.System || theme.Color() != "sea" {
		t.Fatalf("PUT color: %+v, saved %q", v, theme.Color())
	}
	expect(t, h.do("PUT", "/api/theme", `{"preference":"dark","color":"#2F6FDE"}`), 200, &v)
	if v.Color != "#2F6FDE" || v.Preference != theme.Dark {
		t.Fatalf("PUT both: %+v", v)
	}
	expectError(t, h.do("PUT", "/api/theme", `{"color":"<b>"}`), 400, errs.InvalidArgument)
	expectError(t, h.do("PUT", "/api/theme", `{"preference":"light","color":"<b>"}`), 400, errs.InvalidArgument)
	if theme.Color() != "#2F6FDE" || theme.Preference() != theme.Dark {
		t.Fatalf("a refused PUT changed something: %q %q", theme.Color(), theme.Preference())
	}
	expect(t, h.do("PUT", "/api/theme", `{"color":""}`), 200, &v)
	if v.Color != "" || v.Preference != theme.Dark {
		t.Fatalf("PUT the default colour: %+v", v)
	}
}

// index.html comes with the choice in its <html> tag, so the window opens in the user's colours.
func TestPageCarriesTheLook(t *testing.T) {
	local := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("XDG_CONFIG_HOME", local)
	h := newHarness(t, nil)
	page := func() (string, string) {
		t.Helper()
		resp := h.do("GET", "/", nil, noCookie)
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status %d, %v", resp.StatusCode, err)
		}
		return string(b), resp.Header.Get("ETag")
	}
	plain, tag := page()
	if !strings.Contains(plain, `<html lang="zh-CN"`) {
		t.Fatalf("nothing chosen, yet the tag is %.120s", plain)
	}
	if err := theme.SavePreference(theme.Dark); err != nil {
		t.Fatal(err)
	}
	if err := theme.SaveColor("sea"); err != nil {
		t.Fatal(err)
	}
	chosen, changed := page()
	if !strings.Contains(chosen, `<html data-theme="dark" data-color="sea" lang="zh-CN"`) {
		t.Fatalf("the tag is %.160s", chosen)
	}
	if changed == tag {
		t.Fatal("the page changed and its ETag did not: the window would show the old one")
	}
	// following Windows is no attribute: the style sheet decides
	if err := theme.SavePreference(theme.System); err != nil {
		t.Fatal(err)
	}
	if follows, _ := page(); !strings.Contains(follows, `<html data-color="sea" lang="zh-CN"`) {
		t.Fatalf("the tag is %.160s", follows)
	}
}
