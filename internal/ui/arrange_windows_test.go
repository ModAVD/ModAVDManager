//go:build windows

package ui

import (
	"net/http"
	"testing"
)

func TestArrangeWindowsReturnsCount(t *testing.T) {
	h := newHarness(t, nil)
	var result struct {
		Count int `json:"count"`
	}
	expect(t, h.do(http.MethodPost, "/api/windows/arrange", nil), http.StatusOK, &result)
	if result.Count != 2 {
		t.Fatalf("arranged %d windows, want 2", result.Count)
	}
}
