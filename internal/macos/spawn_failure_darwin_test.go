//go:build darwin && cgo

package macos

import (
	"modavd/internal/errs"
	"os"
	"path/filepath"
	"testing"
)

func TestBeforeTargetExec(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent")
	for _, helper := range []string{"", missing} {
		if _, err := StartOrphan(missing, nil, StartOptions{}, helper); !errs.DidNotStart(err) {
			t.Fatalf("missing executable: %v", err)
		}
	}
	for _, tc := range []struct {
		reply string
		want  bool
	}{
		{`{"error":"failed","not_started":true}`, true},
		{`{"error":"ambiguous"}`, false},
		{`{"error":"ambiguous","not_started":true,"pid":1}`, false},
		{"broken", false},
	} {
		helper := filepath.Join(dir, "helper")
		if err := os.WriteFile(helper, []byte("#!/bin/sh\necho '"+tc.reply+"'\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := StartOrphan("/usr/bin/true", nil, StartOptions{}, helper); err == nil || errs.DidNotStart(err) != tc.want {
			t.Fatalf("reply %s: %v", tc.reply, err)
		}
	}
}
