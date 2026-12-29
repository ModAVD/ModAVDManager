package hostlaunch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseUserDir(t *testing.T) {
	const home = "/home/u"
	for text, want := range map[string]string{
		"": "",
		"# XDG_PICTURES_DIR=\"$HOME/no\"\nXDG_DOWNLOAD_DIR=\"$HOME/no\"\n": "",
		"XDG_PICTURES_DIR=\"$HOME/图片\"\n":                                  "/home/u/图片",
		"  XDG_PICTURES_DIR=\"$HOME/My \\\"best\\\" pictures/\"  ":         "/home/u/My \"best\" pictures",
		"XDG_PICTURES_DIR=\"/data/pictures\"\r\n":                          "/data/pictures",
		"XDG_PICTURES_DIR=\"/one\"\nXDG_PICTURES_DIR=\"/two\"\n":           "/two",
		"XDG_PICTURES_DIR=\"$HOME/\"\n":                                    "", // turned off
		"XDG_PICTURES_DIR=\"pictures\"\n":                                  "",
		"XDG_PICTURES_DIR=\"/open\n":                                       "",
		"XDG_PICTURES_DIR=/bare\n":                                         "",
	} {
		if got := parseUserDir(text, "XDG_PICTURES_DIR", home); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestUserDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	mkdir := func(name string) string {
		t.Helper()
		dir := filepath.Join(home, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	check := func(want string) {
		t.Helper()
		if dir, why := PicturesDir(); dir != want || (why == "") != (want != "") {
			t.Fatalf("%q, %q; want %q", dir, why, want)
		}
	}
	check("")
	usual := mkdir("Pictures")
	check(usual)
	file := filepath.Join(mkdir(".config"), "user-dirs.dirs")
	if err := os.WriteFile(file, []byte("XDG_PICTURES_DIR=\"$HOME/Bilder\"\nXDG_DOWNLOAD_DIR=\"$HOME/Laster ned\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(usual) // the named folder is not there
	check2 := mkdir("Bilder")
	check(check2)
	downloads := mkdir("Laster ned")
	if dir, why := DownloadsDir(); dir != downloads || why != "" {
		t.Fatalf("%q, %q; want %q", dir, why, downloads)
	}
}
