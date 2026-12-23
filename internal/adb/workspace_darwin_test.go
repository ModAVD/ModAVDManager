//go:build darwin && arm64 && cgo

package adb

import (
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/root"
)

func TestWorkspaceADBEnvironment(t *testing.T) {
	r, err := root.OpenWorkspaceDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.SDK(), 0700); err != nil {
		t.Fatal(err)
	}
	bound, err := r.WithProgram("work", strings.Repeat("a", 64), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{"ADB_MDNS", "ADB_USB", "ADB_MDNS_AUTO_CONNECT"}
	for _, key := range keys {
		t.Setenv(key, "1")
	}
	env := New(bound, nil).Env()
	for _, key := range keys {
		if !slices.Contains(env, key+"=0") || slices.Contains(env, key+"=1") {
			t.Errorf("workspace inherited %s", key)
		}
	}
	if !slices.Contains(env, "ANDROID_SDK_ROOT="+r.SDK()) || !slices.Contains(env, "ANDROID_HOME="+r.SDK()) {
		t.Fatal("workspace SDK changed")
	}
}
