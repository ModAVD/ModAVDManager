package appicons

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"modavd/internal/root"
)

// testPNG is a plain picture of the given edge; shade tells pictures apart.
func testPNG(t *testing.T, edge int, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, edge, edge))
	for y := range edge {
		for x := range edge {
			img.Set(x, y, color.RGBA{shade, 0, 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func line(pkg, system, name string, icon []byte) string {
	return "modavd-app\t" + pkg + "\t" + system + "\t" + b64([]byte(name)) + "\t" + b64(icon)
}

// The command goes through adb.exe on Windows, whose command line holds 32767 characters in all; the rest of it
// (adb's path, -P, -s, shell) is far less than what is left here.
func TestCommandFitsAWindowsCommandLine(t *testing.T) {
	cmd := Command()
	if len(cmd) > 24000 {
		t.Fatalf("the command is %d characters", len(cmd))
	}
	// Quoting the argument for Windows adds a backslash before every double quote.
	if quoted := len(cmd) + strings.Count(cmd, `"`); quoted > 24000 {
		t.Fatalf("the quoted command is %d characters", quoted)
	}
	for _, want := range []string{b64(dex), "umask 077", "mktemp -d /data/local/tmp/", "trap ", "chmod 400",
		"app_process / org.modavd.icons.AppIcons"} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("the command lacks %.40q", want)
		}
	}
	if !bytes.HasPrefix(dex, []byte("dex\n")) {
		t.Fatal("classes.dex is not a dex")
	}
}

func TestParse(t *testing.T) {
	icon := testPNG(t, IconEdge, 1)
	out := strings.Join([]string{
		"WARNING: linker: something unrelated",
		"",
		line("com.example.one", "0", "一号应用", icon),
		"java.lang.RuntimeException: a drawable of another app\r",
		line("com.example.two", "1", "  Two\nlines\u202e \x01", nil) + "\r",
		line("com.example.same", "0", "com.example.same", nil),
		line("com.example.one", "0", "second line of one", nil),
		line("not a package", "0", "x", nil),
		line("com.example.flag", "2", "x", nil),
		"modavd-app\tcom.example.badname\t0\t!!!\t!!!",
		"modavd-app\tcom.example.nonutf8\t0\t" + b64([]byte{0xff, 0xfe}) + "\t",
		"modavd-app\tcom.example.cut\t0\tYWJ",                        // truncated: a field is missing
		"  modavd-app\tcom.example.indented\t0\t\t",                  // not at the start of a line
		"modavd-app\tcom.example.extra\t0\t\t\tmore",                 // a field too many
		line("com.example.long", "0", strings.Repeat("长", 500), nil), //
		line("com.example.bigname", "0", strings.Repeat("a", 5000), nil),
		line("com.example.bigicon", "0", "Big", bytes.Repeat([]byte{1}, MaxIconBytes+1)),
		line(root.OwnPackages[0], "1", "ModAVD's own", nil),
		endLine,
		line("com.example.after", "0", "after the end", nil),
	}, "\n")
	apps, ok := Parse(out)
	if !ok {
		t.Fatal("not whole")
	}
	got := map[string]App{}
	var order []string
	for _, a := range apps {
		got[a.Package] = a
		order = append(order, a.Package)
	}
	want := "com.example.one com.example.two com.example.same com.example.badname com.example.nonutf8 " +
		"com.example.long com.example.bigname com.example.bigicon"
	if strings.Join(order, " ") != want {
		t.Fatalf("apps: %v", order)
	}
	if a := got["com.example.one"]; a.Name != "一号应用" || a.System || !bytes.Equal(a.Icon, icon) {
		t.Fatalf("one: %q %v %d", a.Name, a.System, len(a.Icon))
	}
	if a := got["com.example.two"]; a.Name != "Two lines" || !a.System || a.Icon != nil {
		t.Fatalf("two: %q %v", a.Name, a.System)
	}
	for _, pkg := range []string{"com.example.same", "com.example.badname", "com.example.nonutf8", "com.example.bigname"} {
		if a := got[pkg]; a.Name != "" || a.Icon != nil {
			t.Fatalf("%s: %q %d", pkg, a.Name, len(a.Icon))
		}
	}
	if n := len([]rune(got["com.example.long"].Name)); n != maxNameRunes {
		t.Fatalf("long name: %d", n)
	}
	if got["com.example.bigicon"].Icon != nil {
		t.Fatal("an oversize icon was taken")
	}
}

func TestParseNeedsAWholeList(t *testing.T) {
	one := line("com.example.one", "0", "One", nil)
	for name, out := range map[string]string{
		"nothing":       "",
		"no end line":   one + "\n",
		"cut end line":  one + "\nmodavd-apps-",
		"no app at all": endLine,
		"only junk":     "app_process: not found\n" + endLine,
	} {
		if apps, ok := Parse(out); ok || apps != nil {
			t.Errorf("%s: %v %d", name, ok, len(apps))
		}
	}
}

func TestParseHundredsOfApps(t *testing.T) {
	icon := testPNG(t, IconEdge, 2)
	var out strings.Builder
	for i := range 700 {
		out.WriteString(line(fmt.Sprintf("com.example.app%d", i), "0", fmt.Sprintf("App %d", i), icon) + "\n")
	}
	out.WriteString(endLine)
	if apps, ok := Parse(out.String()); !ok || len(apps) != 700 {
		t.Fatal(ok, len(apps))
	}
	// No more than maxApps are taken.
	out.Reset()
	for i := range maxApps + 100 {
		out.WriteString(line(fmt.Sprintf("com.example.app%d", i), "0", "", nil) + "\n")
	}
	out.WriteString(endLine)
	if apps, ok := Parse(out.String()); !ok || len(apps) != maxApps {
		t.Fatal(ok, len(apps))
	}
}
