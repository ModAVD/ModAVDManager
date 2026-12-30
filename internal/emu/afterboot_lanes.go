package emu

import (
	"context"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/engine"
	"modavd/internal/guestctl"
	"modavd/internal/instsettings"
)

// afterBootNextLanes runs the last steps of the new engine's setup. Each of them is an adb round trip to the guest or
// several, so they run in parallel lanes, like the classic engine's (afterBoot). A lane holds the order its steps need;
// steps of different lanes have no order between them. All of them have returned when this does.
func (m *Manager) afterBootNextLanes(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, mode bootSetup,
	logPath, prefetchPackage string, rooted bool, r *afterBootResult, capture func() string) error {
	i, trace := inst.Index, bootTiming(ctx)
	play, firstBoot := inst.NextPlay(), r.FirstBoot
	windows := inst.Engine.Runtime().Process == engine.WindowsNextProcess
	// A create shuts down without launching any apps. Start the
	// per-boot prefetch watcher on the first real start instead.
	creating := m.creationAttempt().IsCreating(i)

	work := m.guestWork(ctx, i, mode)

	// Windows Next Play advertises the virtual display mode through QEMU,
	// but Android can still select its default 60 Hz render vote.
	refresh := func() {
		if !play || mode == setupAdopted && !firstBoot {
			return
		}
		trace.Run("guest-refresh", func() {
			if !m.guestTune().SyncRefresh(ctx, inst, mode == setupLaunched) && ctx.Err() == nil {
				m.Log.Warnf("实例 %d 未能同步 Android 刷新率，下次开机重试", i)
			}
		})
	}
	captivePortal := func() {
		if captivePortalFallback(windows, play, settings) {
			// The check turns mobile data and Wi-Fi off and on again. A create that does its setup in one boot is
			// shut down about when that happens, and Android keeps a radio that is off. The first start checks.
			if creating && m.createSingleBoot(inst, settings) {
				return
			}
			trace.Run("captive-portal", func() {
				if part, mine := work(guestctl.NetProbe); !mine {
					m.startCaptivePortalFallback(ctx, i)
				} else if !part.Pending {
					m.guestTune().ReportCaptivePortalFallback(i, part.Code)
				}
			})
		} else {
			trace.Run("captive-portal", func() { m.setupCaptivePortalHTTPSURL(ctx, i, settings.CaptivePortalHTTPSURL) })
		}
	}
	// The clock source, step 13 of the classic setup. Windows only, as tsc=nowatchdog is: under KVM the launcher
	// passes tsc=reliable, a Mac guest has no tsc.
	clock := func() {
		if windows {
			trace.Run("clock-source", func() { m.recordNextClocksource(ctx, inst, rooted, logPath) })
		}
	}
	dataSpace := func() {
		if rooted && play {
			trace.Run("data-space-check", func() { m.checkDataSpace(ctx, i) })
		}
	}
	// Not under autoTrimSkipped: a normal first boot still gets its download disk. A create's boot does
	// not: it is shut down right after the setup, and the script's wait for the shared storage would come
	// out of create's deadline (setupNew).
	dlDisk := func() {
		if rooted && !creating {
			disk := trace.Begin("download-disk")
			part, mine := work(guestctl.DownloadDisk)
			switch {
			case !mine:
				disk.Finish(m.setupDownloadDisk(ctx, i, settings)) // fails only when the start is canceled
				return
			case !part.Pending:
				m.diskService().ReportDownloadDisk(i, settings, part.Code, part.Out, part.Status)
			}
			disk.Finish(ctxErr(ctx))
		}
	}
	resWatch := func() {
		if rooted && !creating {
			trace.Run("resource-watch", func() {
				if part, mine := work(guestctl.ResourceWatch); !mine {
					m.setupResWatch(ctx, i, settings)
				} else if !part.Pending {
					m.watchService().ReportResWatch(i, settings, part.Out, part.Status)
				}
			})
		}
	}
	prefetch := func() {
		if rooted && !creating {
			trace.Run("launch-prefetch", func() {
				if part, mine := work(guestctl.Prefetch); !mine {
					m.setupLaunchPrefetch(ctx, inst, settings, prefetchPackage)
				} else if !part.Pending {
					m.prefetcher().ReportLaunchPrefetch(i, settings, part.Out, part.Status)
				}
			})
		}
	}
	trim := func() {
		if rooted && !m.autoTrimSkipped(i, firstBoot) {
			trace.Run("auto-trim", func() { m.autoTrim(ctx, i, mode) })
		}
	}
	logs := func() { r.LogcatFile = capture() }

	// The download disk's first round judges free space on the file system that the data space check grew, and the
	// resource watch comes after the disk, as on classic (12, 12a). The buffer size is set before logcat reads.
	lanes := [][]func(){
		{refresh, captivePortal, clock},
		{dataSpace, dlDisk, resWatch},
		{prefetch, trim},
		{logs},
	}
	if _, err := emuboot.RunLanes(lanes, 0, 0, emuboot.LaneEffects{
		Check:         func() error { return ctxErr(ctx) },
		Progress:      func(int, int) {},
		WaitStorage:   func(func() bool) bool { return true }, // Setup waits for it later (emuboot.Complete)
		ReportStorage: func() {},
	}); err != nil {
		return err
	}
	return ctxErr(ctx)
}

// Configure the guest buffer before opening the host stream. Ordinary
// logcat capture also runs on boots without diagnostics or root.
func (m *Manager) nextBootLogcat(ctx context.Context, i int, configureBuffer bool) string {
	trace := bootTiming(ctx)
	capture := func() string { return m.ensureLogcat(ctx, i) }
	if configureBuffer && ctx.Err() == nil {
		span := trace.Begin("diagnostic-guest")
		var err error
		capture, err = m.diagService().PrepareBootLogcat(ctx, i)
		span.Finish(err)
		if err != nil {
			m.Log.Warnf("实例 %d 设置日志缓冲区失败: %v", i, err)
		}
	}
	var path string
	if ctx.Err() == nil {
		trace.Run("logcat", func() { path = capture() })
	}
	return path
}
