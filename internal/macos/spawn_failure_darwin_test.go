//go:build darwin && cgo

package macos

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/errs"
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
		exit  int
		want  bool
	}{
		{`{"error":"failed","not_started":true}`, 1, true},
		{`{"error":"failed","not_started":true}`, 0, false},
		{`{"error":"failed","not_started":true}`, 2, false},
		{`{"error":"ambiguous"}`, 1, false},
		{`{"error":"ambiguous","not_started":true,"pid":1}`, 1, false},
		{`{"error":"","not_started":true,"pid":1}`, 0, false},
		{`{"error":"","not_started":true,"pid":1,"created":1}`, 0, false},
		{"broken", 1, false},
	} {
		helper := filepath.Join(dir, "helper")
		if err := os.WriteFile(helper, []byte("#!/bin/sh\necho '"+tc.reply+"'\nexit "+strconv.Itoa(tc.exit)+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := StartOrphan("/usr/bin/true", nil, StartOptions{}, helper); err == nil || errs.DidNotStart(err) != tc.want {
			t.Fatalf("reply %s: %v", tc.reply, err)
		}
	}
}

func TestHelperInvalidRequestNeverExecuted(t *testing.T) {
	for _, args := range [][]string{nil, {"bad"}, {"{}"}, {"{}", "{}"}} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		status := SpawnHelperMain(args, w)
		w.Close()
		var reply darwinSpawnReply
		err = json.NewDecoder(r).Decode(&reply)
		r.Close()
		if err != nil || status != 1 || reply.Error == "" || !reply.NotStarted || reply.PID != 0 || reply.Created != 0 {
			t.Fatalf("args %q: %+v %v", args, reply, err)
		}
	}
}

// The caller only sees the helper's reply: it has to name the program and carry the system's error.
func TestHelperReportsLaunchCause(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "not-a-program")
	if err := os.WriteFile(exe, []byte{0x7f, 'E', 'L', 'F'}, 0o700); err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(map[string]any{"exe": exe})
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	status := SpawnHelperMain([]string{string(request)}, w)
	w.Close()
	var reply darwinSpawnReply
	err = json.NewDecoder(r).Decode(&reply)
	r.Close()
	if err != nil || status != 1 || !strings.Contains(reply.Error, "not-a-program") || !strings.Contains(reply.Error, "exec format error") {
		t.Fatalf("status %d, %+v %v", status, reply, err)
	}
}
