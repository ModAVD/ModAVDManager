package emu

import (
	"context"
	"runtime"
	"sync"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/instsettings"
)

// afterBootNextLanes runs the last steps of the new engine's setup. Each of them talks to the guest over adb, a round
// trip or several, and none of a lane needs anything from another lane: side by side they take as long as the slowest
// lane instead of all of them together. Within a lane the order counts. All of them have returned when this does.
func (m *Manager) afterBootNextLanes(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, mode bootSetup,
	logPath, prefetchPackage string, rooted bool, r *afterBootResult) error {
	i, trace := inst.Index, bootTiming(ctx)
	firstBoot := r.FirstBoot
	// A create shuts down without launching any apps. Start the
	// per-boot prefetch watcher on the first real start instead.
	creating := m.creationAttempt().IsCreating(i)
	var diskErr error
	runLanes(func() {
		// Windows Next Play advertises the virtual display mode through QEMU,
		// but Android can still select its default 60 Hz render vote.
		if inst.NextPlay() && (mode != setupAdopted || firstBoot) {
			trace.Run("guest-refresh", func() {
				if !m.guestTune().SyncRefresh(ctx, inst, mode == setupLaunched) && ctx.Err() == nil {
					m.Log.Warnf("实例 %d 未能同步 Android 刷新率，下次开机重试", i)
				}
			})
		}
		if captivePortalFallback(runtime.GOOS == "windows", inst.NextPlay(), settings) {
			trace.Run("captive-portal", func() { m.startCaptivePortalFallback(ctx, i) })
		} else {
			trace.Run("captive-portal", func() { m.setupCaptivePortalHTTPSURL(ctx, i, settings.CaptivePortalHTTPSURL) })
		}
		// The clock source, step 13 of the classic setup. Windows only, as tsc=nowatchdog is: under KVM the launcher
		// passes tsc=reliable, a Mac guest has no tsc. A cancelled start must not replace the record of a good boot.
		if inst.Engine.Runtime().Process == engine.WindowsNextProcess && ctx.Err() == nil {
			trace.Run("clock-source", func() { m.recordNextClocksource(ctx, inst, rooted, logPath) })
		}
	}, func() {
		if !rooted {
			return
		}
		if inst.NextPlay() {
			trace.Run("data-space-check", func() { m.checkDataSpace(ctx, i) })
		}
		if ctx.Err() == nil && !creating {
			trace.Run("launch-prefetch", func() { m.setupLaunchPrefetch(ctx, inst, settings, prefetchPackage) })
		}
		if ctx.Err() == nil && !m.autoTrimSkipped(i, firstBoot) {
			trace.Run("auto-trim", func() { m.autoTrim(ctx, i, mode) })
		}
	}, func() {
		// Not under autoTrimSkipped: a normal first boot still gets its download disk. A create's boot does
		// not: it is shut down right after the setup, and the script's wait for the shared storage would come
		// out of create's deadline (setupNew).
		if !rooted || creating {
			return
		}
		disk := trace.Begin("download-disk")
		if diskErr = m.setupDownloadDisk(ctx, i, settings); diskErr != nil {
			disk.End("error")
			return
		}
		disk.End("returned")
		// The resource watch after the download disk, as 12a after 12 on classic.
		trace.Run("resource-watch", func() { m.setupResWatch(ctx, i, settings) })
	}, func() {
		// Diagnostic policy is live and host-owned; ordinary host logcat
		// capture runs on every boot without requiring diagnostics or root.
		if rooted && inst.NextPlay() {
			diagnostic := trace.Begin("diagnostic-guest")
			_, err := m.applyDiagnosticGuest(ctx, i)
			diagnostic.Finish(err)
			if err != nil {
				m.Log.Warnf("实例 %d 设置日志缓冲区失败: %v", i, err)
			}
		}
		if ctx.Err() == nil {
			trace.Run("logcat", func() { r.LogcatFile = m.ensureLogcat(ctx, i) })
		}
	})
	if diskErr != nil {
		return diskErr
	}
	return ctxErr(ctx)
}

// runLanes runs every lane in a goroutine of its own and returns when all are done. A panic in one is raised again in
// the caller, where the start's own handling is.
func runLanes(lanes ...func()) {
	var wg sync.WaitGroup
	panics := make(chan any, len(lanes))
	for _, lane := range lanes {
		wg.Go(func() {
			defer func() {
				if p := recover(); p != nil {
					panics <- p
				}
			}()
			lane()
		})
	}
	wg.Wait()
	select {
	case p := <-panics:
		panic(p)
	default:
	}
}
