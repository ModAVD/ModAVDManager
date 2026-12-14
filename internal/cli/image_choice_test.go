package cli

import (
	"bytes"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/root"
)

// check's text output with the system_image field (ModAVD/ModAVD#576): the two images and which is there. Without the
// field the output is what it was, so a root with Android 14 prints the same lines.
func TestFormatCheckSystemImage(t *testing.T) {
	yes := true
	base := &emu.CheckResult{Ready: true,
		Items:      []emu.CheckItem{{ID: "path", Title: "目录路径", OK: &yes, Blocking: true, Reason: "E:\\r"}},
		Components: []emu.ComponentStatus{{ID: "system-image", Name: root.SystemImageName}}}
	var plain bytes.Buffer
	formatCheck(&plain, base)
	if strings.Contains(plain.String(), "二选一") {
		t.Fatalf("a result without the field prints it: %q", plain.String())
	}

	withField := *base
	withField.SystemImage = emu.SystemImageInfoFor(root.ImageChoice{Available: true, Next: true})
	var got bytes.Buffer
	formatCheck(&got, &withField)
	if !strings.HasPrefix(got.String(), plain.String()) {
		t.Fatalf("the field changes the lines before it:\n%q\n%q", plain.String(), got.String())
	}
	extra := strings.TrimPrefix(got.String(), plain.String())
	want := "系统镜像（二选一，装一种就行）：\n  ✗ " + root.SystemImageName + " 未安装\n  ✓ " + root.NextSystemImageName + "\n"
	if extra != want {
		t.Fatalf("extra lines:\n%q\nwant\n%q", extra, want)
	}
}
