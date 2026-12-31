package ui

import (
	"strings"
	"testing"

	"modavd/internal/appicons"
	"modavd/internal/emu"
)

func TestShortcutName(t *testing.T) {
	long := strings.Repeat("长", 80)
	for _, tc := range []struct{ app, pkg, title, want string }{
		{"明日方舟", "a.b", "主号", "明日方舟 - 主号"},
		{"", "com.example.app", "", "com.example.app - emu-3"},
		{"明日方舟", "a.b", "mas_3", "明日方舟 - emu-3"},
		{`A<B>C:D"E/F\G|H?I*J`, "a.b", "x\t\r\n\x00y", "ABCDEFGHIJ - xy"},
		{" Game. . ", "a.b", " 小号 . ", "Game - 小号"},
		{"...", "a.b", "???", "a.b - emu-3"}, // nothing is left of dots and of marks no file name has
		{`?<>`, "com.example.app", ". .", "com.example.app - emu-3"},
		{"a\u202egpj.exe", "a.b", "1", "agpj.exe - 1"},
		{"CON", "a.b", "1", "CON - 1"}, // not the device's name with more after it
		{"con.game", "a.b", "1", "_con.game - 1"},
		{"LPT1 .x", "a.b", "1", "_LPT1 .x - 1"},
		{"COM².x", "a.b", "1", "_COM².x - 1"},
		{"COM10.x", "a.b", "1", "COM10.x - 1"},
		{long, "a.b", long, strings.Repeat("长", 60) + " - " + strings.Repeat("长", 60)},
		// two UTF-16 code units each, and a pair is never cut apart
		{strings.Repeat("😀", 40), "a.b", "a" + strings.Repeat("😀", 40), strings.Repeat("😀", 30) + " - a" + strings.Repeat("😀", 29)},
	} {
		in := emu.InstanceInfo{Index: 3, Name: "mas_3", Title: tc.title}
		got := shortcutName(appicons.Entry{Package: tc.pkg, Name: tc.app}, in)
		if got != tc.want {
			t.Errorf("%q of %q: %q, want %q", tc.app, tc.title, got, tc.want)
		}
	}
}
