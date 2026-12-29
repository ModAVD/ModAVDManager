// Package host exposes a common API over the win, macos and linux backends.
// Build constraints select the implementation. Linux and macOS share Unix
// file locking and manager root identity checks here.
package host

import (
	"context"
	"time"
)

// WaitProcessExit waits until p exits or ctx is canceled. Keep the caller's
// polling interval on platforms without a cancellable process wait.
func WaitProcessExit(ctx context.Context, p Process, poll time.Duration) {
	if waitExitOrCancel(ctx, p) {
		return
	}
	for ctx.Err() == nil && !p.Wait(poll) {
	}
}
