//go:build windows

package gameimport

import (
	"context"
	"slices"
	"testing"

	"modavd/internal/engine"
)

// A new-engine target also sees this root's classic instances (not its
// new-engine ones), through the real instance listing, which only Windows has
// (the lifecycle platform check refuses elsewhere). The filtering itself is
// TestImportSourceList, which runs on every platform.
func TestSourcePlayersNewEngineTargetListsTheClassicInstances(t *testing.T) {
	external := fakeExternalSources(t)
	m, _ := previewTestManager(t, 1, 2, 3, 4)
	markPreviewTestEngine(t, m, 3, engine.Next)
	markPreviewTestEngine(t, m, 4, engine.Next)
	for _, target := range []int{3, 4} {
		got, err := m.SourcePlayers(context.Background(), target)
		if err != nil {
			t.Fatalf("target %d: %v", target, err)
		}
		if !slices.Equal(got[:len(external)], external) || !slices.Equal(localPlayers(got), []int{1, 2}) {
			t.Fatalf("target %d (new engine): sources = %+v, want the external ones and local 1, 2", target, got)
		}
	}
}
