package logx

import (
	"strings"
	"testing"
)

func TestStripPrivate(t *testing.T) {
	mark := Private("小米 14，192.168.1.50")
	line := "2026-12-23 10:00:00.000 [信息] 手机访问：配对成功" + mark + "\n"
	for _, tc := range []struct {
		name, in string
		tail     bool
		want     string
	}{
		{"nothing", "a\nb\n", false, "a\nb\n"},
		{"one", line, false, "2026-12-23 10:00:00.000 [信息] 手机访问：配对成功〔仅本机〕\n"},
		{"two in a line", "x" + mark + "y" + mark + "z\n", false, "x〔仅本机〕y〔仅本机〕z\n"},
		{"cut at the front", "168.1.50〕 later\n" + line, true, " later\n2026-12-23 10:00:00.000 [信息] 手机访问：配对成功〔仅本机〕\n"},
		{"cut elsewhere", "log\n", true, "log\n"},
		{"whole first line of a tail", "x" + mark + "\n", true, "x〔仅本机〕\n"},
		{"still being written", "a" + strings.TrimSuffix(mark, privateClose), false, "a〔仅本机〕"},
		{"no end on its line", "a" + strings.TrimSuffix(mark, privateClose) + "\nb〕\n", false, "a〔仅本机〕\nb〕\n"},
	} {
		if got := string(StripPrivate([]byte(tc.in), tc.tail)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// What a phone sends as its name cannot end the mark early or begin a new line.
func TestPrivateCannotBeLeft(t *testing.T) {
	evil := Private("a〕b\n2026-12-23 〔仅本机：c\x1b")
	if strings.Count(evil, privateClose) != 1 || strings.ContainsAny(evil, "\n\x1b") {
		t.Fatalf("%q", evil)
	}
	if got := string(StripPrivate([]byte(evil+"\n"), false)); got != privateGone+"\n" {
		t.Fatalf("%q", got)
	}
}
