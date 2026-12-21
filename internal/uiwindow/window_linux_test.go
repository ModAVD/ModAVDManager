// Copyright 2026 3265204

//go:build linux && amd64 && gtk3 && cgo

package uiwindow

import (
	"strings"
	"testing"
)

func TestPrivateLogin(t *testing.T) {
	const good = "http://127.0.0.1:24680/?t=example"
	if !validLogin(good) {
		t.Fatal("rejected the manager's loopback address")
	}
	for _, raw := range []string{
		"", "http://localhost:24680/?t=example", "https://127.0.0.1:24680/?t=example",
		"http://127.0.0.1:24680@other/?t=example", "http://127.0.0.1:0/?t=example",
		"http://127.0.0.1:65536/?t=example", "http://127.0.0.1:24680/api/?t=example",
		"http://127.0.0.1:24680/?t=", good + "&t=second", good + "#fragment",
	} {
		if validLogin(raw) || Run(strings.NewReader(raw+"\n")) != 2 {
			t.Errorf("accepted %q", raw)
		}
	}
}
