package components

import (
	"context"
	"testing"

	"modavd/internal/errs"
	"modavd/internal/root"
)

func TestInstalledDoesNotTreatCancellationAsAMissingComponent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f := &fetcher{r: &root.Root{Dir: t.TempDir()}}
	got, err := f.installed(ctx, root.SDKComponent{KeyFiles: []string{"missing"}}, f.r.SDK(), "")
	if got || errs.CodeOf(err) != errs.Canceled {
		t.Fatalf("installed=%v err=%v", got, err)
	}
}
