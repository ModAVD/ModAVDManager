//go:build windows

package emu

import (
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
)

// A concurrent explicit create must not tell the user to delete an active copy.
func TestCreateDuringCloneReportsBusy(t *testing.T) {
	m, _, _ := cloneTestSetup(t)
	dst, err := m.FreeIndex()
	if err != nil {
		t.Fatal(err)
	}
	reached := false
	var during error
	copied, err := m.Clone(t.Context(), 0, CloneRequest{Title: "copy", Progress: func(Progress) {
		if reached {
			return
		}
		reached = true
		if !m.creationAttempt().Held(dst) || !fileOrDirExists(avd.Dir(m.Root, dst)) {
			t.Error("test did not reach locked copy target")
		}
		_, during = m.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &dst})
	}})
	if err != nil || copied == nil || copied.Instance.Index != dst || !reached {
		t.Fatalf("copy: %+v %v", copied, err)
	}
	if errs.CodeOf(during) != errs.Busy || strings.Contains(errs.As(during).Advice, "delete") {
		t.Errorf("create while clone holds destination: %v", during)
	}
	_, after := m.Create(t.Context(), CreateRequest{Engine: engine.Next, filesOnly: true, Index: &dst})
	if errs.CodeOf(after) != errs.AlreadyExists || strings.Contains(errs.As(after).Advice, "delete") {
		t.Fatalf("registered copy: %v", after)
	}
}
