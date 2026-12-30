//go:build linux && amd64

package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/testutil"
)

// linuxDesktop puts only the given programs on PATH; each writes its arguments and its input to the returned file.
func linuxDesktop(t *testing.T, programs ...string) string {
	t.Helper()
	bin, out := testutil.TempDir(t), filepath.Join(testutil.TempDir(t), "out")
	for _, name := range programs {
		script := "#!/bin/sh\n{ echo \"" + name + " $*\"; /bin/cat; } > '" + out + ".new' && /bin/mv '" + out + ".new' '" + out + "'\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	return out
}

func TestLinuxClipboard(t *testing.T) {
	r := linuxTestRoot(t)
	for _, tc := range []struct {
		name, x11, wayland string
		programs           []string
		want               string // the program and its arguments; "" = the copy fails
	}{
		{"Wayland", ":0", "wayland-0", []string{"wl-copy", "xclip"}, "wl-copy --type text/plain"},
		{"X11", ":0", "", []string{"wl-copy", "xclip"}, "xclip -selection clipboard"},
		{"XWayland only", ":0", "wayland-0", []string{"xclip"}, "xclip -selection clipboard"},
		{"no program", ":0", "wayland-0", nil, ""},
		{"no display", "", "", []string{"wl-copy", "xclip"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DISPLAY", tc.x11)
			t.Setenv("WAYLAND_DISPLAY", tc.wayland)
			out := linuxDesktop(t, tc.programs...)
			res, err := BuildConfig(t.Context(), r, ConfigOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if res.Clipboard != "failed" || res.ClipboardError == "" || res.Message != clipboardError {
					t.Fatalf("answered %+v", res)
				}
				return
			}
			copied, err := os.ReadFile(out)
			if err != nil || res.Clipboard != "copied" || string(copied) != tc.want+"\n"+res.Text {
				t.Fatalf("copied %q (%v), answered %s %s", copied, err, res.Clipboard, res.ClipboardError)
			}
		})
	}
}

// The real sources of this computer, whatever it has.
func TestLinuxCollect(t *testing.T) {
	r := linuxTestRoot(t)
	collect := func() *CollectResult {
		t.Helper()
		res, err := Collect(t.Context(), r, CollectOptions{OutDir: testutil.TempDir(t), StageDir: testutil.TempDir(t)})
		if err != nil {
			t.Fatal(err)
		}
		summary := string(readZipEntries(t, res.ZipPath)["summary.txt"])
		if !strings.Contains(summary, "ModAVD Linux 问题信息") || !strings.Contains(summary, "硬件加速：KVM：") || !strings.Contains(summary, "实例 1（4096 MiB）") || strings.Contains(summary, "系统：读不到") {
			t.Fatalf("summary:\n%s", summary)
		}
		return res
	}
	linuxDesktop(t) // no xdg-open: the report is still there
	collect()
	out := linuxDesktop(t, "xdg-open")
	res := collect()
	var opened []byte
	for deadline := time.Now().Add(5 * time.Second); opened == nil && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		opened, _ = os.ReadFile(out)
	}
	if want := "xdg-open " + filepath.Dir(res.ZipPath) + "\n"; string(opened) != want {
		t.Errorf("opened %q, want %q", opened, want)
	}
}

func TestLinuxDesktopFolder(t *testing.T) {
	home := testutil.TempDir(t)
	t.Setenv("HOME", home)
	check := func(want string) {
		t.Helper()
		if got, err := desktopDir(); err != nil || got != want {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
	linuxDesktop(t)
	check(home)
	if err := os.MkdirAll(filepath.Join(home, "Desktop"), 0o700); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(home, "Desktop"))
	localized := filepath.Join(home, "桌面")
	bin := testutil.TempDir(t)
	if err := os.WriteFile(filepath.Join(bin, "xdg-user-dir"), []byte("#!/bin/sh\n[ \"$1\" = DESKTOP ] && echo \"$HOME/桌面\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	check(home) // it names a folder that is not there
	if err := os.Mkdir(localized, 0o700); err != nil {
		t.Fatal(err)
	}
	check(localized)
}
