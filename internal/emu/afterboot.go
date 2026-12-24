package emu

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	emudiag "modavd/internal/emu/diag"
	"modavd/internal/emu/guestfix"
	"modavd/internal/emu/guesttune"
	"modavd/internal/emu/hostsched"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guest"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

// allowInstallSourcesScript lets every app that asks for REQUEST_INSTALL_PACKAGES install APKs while that app op is
// still in its default mode (`android` itself excluded), printing each package allowed this time along with its prior
// state (`<package>(unset)` or `<package>(default)`). Modes set otherwise (toggled by the user, set on the UID, or
// allowed at an earlier boot) are left alone; an app whose mode cannot be read or parsed is not written and counts as
// failed. Enumeration prefers `dumpsys package perm`'s `AppOp Permissions` index (Android 17 omitted `requested
// permissions:` from bulk `dumpsys package packages`) and falls back to `dumpsys package packages` when `AppOp
// Permissions:` is absent. Enumeration failure exits 2; a failed app prints "failed: <package>", the rest go on, and
// the exit code is 1. dumpsys also exits 0 when the service is missing, so finding neither permission nor package
// headers counts as an enumeration failure.
//
// After a change the modes are written to /data/system/appops.xml at once (`appops write-settings`, a failure prints
// "write-settings failed" and exits 1): system_server only writes them about 30 minutes later, and the guest Vulkan
// fix (step 11) restarts system_server seconds after this step, so a new instance never kept them and the system
// installer, finding the mode back at default, set it to deny on the first APK install (11-15).
const allowInstallSourcesScript = `set -o pipefail; ` +
	`list=$(dumpsys package perm 2>/dev/null` +
	` | awk '/^Permissions:/ || /^  Permission \[/ { ok = 1 }` +
	` /^AppOp Permissions:/ { appop = 1 }` +
	` /^  AppOp Permission android\.permission\.REQUEST_INSTALL_PACKAGES:/ { req = 1; appop = 1; next }` +
	` req && /^    [^ ]/ { if ($1 != "" && $1 != "android") print $1; next }` +
	` req { req = 0 }` +
	` END { if (!ok && !appop) exit 3; if (!appop) exit 4 }'` +
	` | sort -u); rc=$?; ` +
	`if [ $rc = 4 ]; then` +
	` list=$(dumpsys package packages 2>/dev/null` +
	` | awk '/^  Package \[/ { n++; p = substr($2, 2, length($2) - 2) }` +
	` /android\.permission\.REQUEST_INSTALL_PACKAGES/ { if (p != "" && p != "android") print p }` +
	` END { if (n == 0) exit 3 }'` +
	` | sort -u); rc=$?;` +
	` fi; ` +
	`if [ $rc != 0 ]; then echo "dumpsys package failed"; exit 2; fi; ` +
	`fail=0; changed=0; ` +
	`for p in $list; do` +
	` m=$(appops get "$p" REQUEST_INSTALL_PACKAGES 2>&1)` +
	` || { echo "failed: $p"; fail=1; continue; };` +
	` uid_def=0;` +
	` case "$m" in` +
	` *"Uid mode: REQUEST_INSTALL_PACKAGES: default"*) uid_def=1 ;;` +
	` *"Uid mode: REQUEST_INSTALL_PACKAGES: "*) continue ;; esac;` +
	` pm=$(printf '%s\n' "$m" | grep -v '^Uid mode:' | grep -v '^Default mode:' || true);` +
	` case "$pm" in` +
	` *"REQUEST_INSTALL_PACKAGES: default"*) prev=default ;;` +
	` *"REQUEST_INSTALL_PACKAGES: "*) continue ;;` +
	` *"No operations."*) prev=unset ;;` +
	` *) if [ $uid_def = 1 ] && [ -z "$pm" ]; then prev=default; else echo "failed: $p"; fail=1; continue; fi ;; esac;` +
	` if appops set "$p" REQUEST_INSTALL_PACKAGES allow; then echo "$p($prev)"; changed=1;` +
	` else echo "failed: $p"; fail=1; fi;` +
	` done; ` +
	`if [ $changed = 1 ] && ! appops write-settings >/dev/null 2>&1; then echo "write-settings failed"; fail=1; fi; ` +
	`exit $fail`

type afterBootResult struct {
	nextRestart     bool
	bootTraceReason string
	// translatorFallback: the restart goes back to the Google translator (translator.go)
	translatorFallback bool
	nextServices       nextServiceExpect
	FirstBoot          bool
	HostIME            bool
	ZygoteRestarted    bool
	// GuestFixes: the guest library fixes this boot's setup mounted (their short names); the boot's early pass may
	// have mounted some before this (Start unions the two).
	GuestFixes      []string
	LogcatFile      string
	LanguagePending bool
	// SetupPending: a guest library fix this boot still needs was left out (an app was in the foreground or an install
	// was running, see ensureGuestFixes); the setup marker has to stay so that a later start mounts it.
	SetupPending bool
	// LinkerAliasUnknown: the linker64 symbol-name alias mount was sent, but the guest could not be checked after
	// it (guestfix.go): the guest may have it, so this start must not report ready.
	LinkerAliasUnknown bool
	// SDCardChecked: the lanes waited for /sdcard alongside (waitSDCardUntil); SDCardReady is what came of it
	SDCardChecked, SDCardReady bool
}

// bootSetup is how much of a boot's one-time setup a start owes.
type bootSetup int

const (
	// setupAdopted: the instance was already running and nothing is owed: the guest library fixes are only checked
	// (the zygote restart of mounting them would end the game running there). Windows can identify the IME channel by
	// its build; other hosts cannot confirm it from an unverified old emulator log.
	setupAdopted bootSetup = iota
	// setupLaunched: this call launched qemu; nobody can have used the guest yet, so everything runs.
	setupLaunched
	// setupOwed: this call adopts the qemu of an earlier start that ended before finishing (the setup marker, see
	// Start). Everything runs as after a launch, except that the guest may be in use meanwhile: the guest library
	// fixes are mounted only while no app is in the foreground and no install holds the guest lock (owedMountGate).
	setupOwed
	// setupNextRebooted is setupOwed with a confirmed guest reboot on the next engine.
	// A setup marker alone is not enough to disable apps on an adopted instance.
	setupNextRebooted
)

// afterBoot is AUTO-MAS _after_boot: the per-boot tuning (gone after a reboot, also one of the guest alone: the boot
// watch then runs it again, see bootwatch.go) plus the one-time first-boot setup.
// Ordinary failures are only warnings; an unsupported host API stops the boot. ctx is checked between the steps
// (errs.Canceled then). mode
// says what this boot is owed (bootSetup); until is the deadline of its setup marker (zero without one), which the
// warning of a deferred guest library fix names. settings is the instance's modavd.toml as this start read it.
//
// Not done any more (as in AUTO-MAS): `gsm meter on|off` (each call makes the image's MeterService install a 2 GB
// test plan, i.e. it creates the limit), and /data nobarrier (replaced by disk write-through at launch).
func (m *Manager) afterBoot(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, mode bootSetup, orientation string,
	until time.Time, logPath, prefetchPackage string,
	prog *progressor) (afterBootResult, error) {
	var r afterBootResult
	i := inst.Index
	setupMode := inst.Engine.Runtime().Setup
	if setupMode == engine.SetupModules {
		// The new engine's setup is its own, much smaller one (afterboot_next.go).
		trace := bootTiming(ctx)
		rooted := !inst.NextPlay() || settings.NextKernelSU != "off"
		r, err := m.afterBootNext(ctx, inst, mode, orientation, logPath, prog, rooted, guestfix.PatchOptions(settings), settings)
		if err != nil {
			return r, err
		}
		if err := ctxErr(ctx); err != nil {
			return r, err
		}
		if !r.nextRestart {
			// Windows Next Play advertises the virtual display mode through QEMU,
			// but Android can still select its default 60 Hz render vote.
			if inst.NextPlay() && (mode != setupAdopted || r.FirstBoot) {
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
		}
		if rooted && !r.nextRestart {
			if inst.NextPlay() {
				trace.Run("data-space-check", func() { m.checkDataSpace(ctx, i) })
				if err := ctxErr(ctx); err != nil {
					return r, err
				}
			}
			// A create shuts down without launching any apps. Start the
			// per-boot prefetch watcher on the first real start instead.
			creating := m.creationAttempt().IsCreating(i)
			if !creating {
				trace.Run("launch-prefetch", func() { m.setupLaunchPrefetch(ctx, inst, settings, prefetchPackage) })
			}
			if !m.autoTrimSkipped(i, r.FirstBoot) {
				trace.Run("auto-trim", func() { m.autoTrim(ctx, i, mode) })
			}
			// Not under autoTrimSkipped: a normal first boot still gets its download disk. A create's boot does
			// not: it is shut down right after the setup, and the script's wait for the shared storage would come
			// out of create's deadline (setupNew).
			if !creating {
				disk := trace.Begin("download-disk")
				err := m.setupDownloadDisk(ctx, i, settings)
				if err != nil {
					disk.End("error")
					return r, err
				}
				disk.End("returned")
				// The resource watch after the download disk, as 12a after 12 on classic.
				trace.Run("resource-watch", func() { m.setupResWatch(ctx, i, settings) })
				if err := ctxErr(ctx); err != nil {
					return r, err
				}
			}
		}
		if !r.nextRestart {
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
			trace.Run("logcat", func() { r.LogcatFile = m.ensureLogcat(ctx, i) })
			// The clock source, step 13 of the classic setup and late for the same reason. Windows only, as
			// tsc=nowatchdog is: under KVM the launcher passes tsc=reliable, a Mac guest has no tsc. A cancelled start
			// must not replace the record of a good boot.
			if inst.Engine.Runtime().Process == engine.WindowsNextProcess && ctx.Err() == nil {
				trace.Run("clock-source", func() { m.recordNextClocksource(ctx, inst, rooted, logPath) })
			}
		}
		if rooted && inst.NextPlay() && !r.nextRestart {
			// The receipt comes last: an optional worker must not skip the
			// normal setup, and untuned boots must not appear proxy-enabled.
			expect := r.nextServices
			var bootID []string
			if tracked, ok := ctx.Value(nextServiceBootKey{}).(*nextServiceBootRecord); ok {
				expect = tracked.Expect
				bootID = []string{tracked.BootID}
				if tracked.Verified && expect.Proxy {
					if err := ctxErr(ctx); err != nil {
						return r, err
					}
					// Once rechecking begins, a failed receipt must not
					// leave the old confirmation visible to status.
					tracked.Verified = false
					if err := m.writeNextServiceBoot(i, *tracked); err != nil {
						return r, err
					}
				}
			}
			var receipt bootSpan
			if expect.Proxy || expect.Cleanup {
				// Both receipts are read by one guest command: do not invent
				// separate timings for the two services.
				receipt = trace.Begin("service-receipts")
			}
			cleanupUnconfirmed := false
			err := expect.verify(m.linkerIO(ctx, inst).guestIO, func() {
				cleanupUnconfirmed = true
				m.Log.Warnf("实例 %d 的新引擎后台应用清理未就绪，本次继续开机", i)
			}, bootID...)
			if cerr := ctxErr(ctx); cerr != nil {
				receipt.End("canceled")
				return r, cerr
			}
			if err != nil {
				receipt.End("error")
				return r, err
			}
			if cleanupUnconfirmed {
				receipt.End("cleanup-unconfirmed")
			} else {
				receipt.End("confirmed")
			}
		}
		return r, nil
	}
	ports := m.Root.Ports()
	port := ports.Console(i)
	cores, ok := inst.CPU()
	if !ok || cores <= 0 {
		cores = avd.DefaultCPU
	}
	spare := 0                       // set by step 1
	var chainBefore directChainState // set by step 0a-
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	p, running, err := afterBootFindQemu(m, i)
	if err != nil {
		return r, err
	}

	// Install only on a cold boot we launched with explicit settings. Never
	// restart an adopted VM because its settings changed while it was running.
	if mode == setupLaunched && (launchWithProfile(inst, settings) || launchWithDigitalis(inst, settings) || launchWithLinker(inst, settings)) {
		if !running || m.bootStopped(i, p) {
			return r, errBootStopped
		}
		reason, err := m.prepareStockModules(ctx, inst, settings)
		if err != nil {
			return r, err
		}
		if reason != "" {
			r.nextRestart = true
			r.bootTraceReason = reason
			return r, nil
		}
	}
	steps := []func(){
		// 0) the notification tone off, once per instance and not in the first boot of a new one (notifysound.go,
		//    ModAVD/ModAVD#280): first of all, before the guest posts a notification the sound would play for (the
		//    Safety Center's, about 18 s after the boot)
		func() { m.setupNotificationSound(ctx, i) },
		// 0a-) direct chaining for the games in modavd.toml's ndk_direct_chain (guestfix.go, ModAVD/ModAVD#489): zygote
		//      reads the chainer's master switch when it starts, so before the zygote restart of 0a (a launched boot of
		//      an instance set up before has set it already, before earlyGuestFixes' restart). Every mode: an adopted
		//      instance gets an edited list too; reported after 0a, which may restart zygote
		func() { chainBefore = m.setDirectChain(ctx, inst, settings) },
		func() {
			// 0a) the guest library fixes (Vulkan driver, ARM translation layer, graphics library). A launched boot of an
			//     initialized instance has mounted them while it booted already (earlyGuestFixes): this only
			//     finds them mounted. Otherwise mounting them restarts zygote, system_server and every app, so it comes
			//     first: everything below then runs on the framework that stays, and a change the package manager
			//     writes with a delay (the stock launcher removed by the first-boot setup) is not lost with the restart.
			//     The progress step keeps its name vulkan_fix (API, GUI, create)
			prog.emit("vulkan_fix", fmt.Sprintf("实例 %d 客体库补丁（Vulkan 驱动、ARM 转译层、图形库）", i), progressVulkanFix)
			restarted, pending, mounted := m.ensureGuestFixes(ctx, inst, settings, mode, until)
			r.SetupPending = pending
			r.ZygoteRestarted = restarted
			r.GuestFixes = mounted
			// 0a+) an API 37 image's linker64 symbol-name alias (guestfix.go, ModAVD/ModAVD#580): no zygote
			//      restart of its own, so after 0a's; it does nothing on any other image.
			if m.EnsureLinkerAlias(ctx, inst) == linkerAliasUnknown {
				r.LinkerAliasUnknown = true
			}
		},
		// 0a') the execution bridge's games from modavd.toml's bridge_games (emubridge.go, ModAVD/ModAVD#506), and
		//      accurate-sigsegv off for the games in its ndk_fast_sigsegv (guestfix.go, ModAVD/ModAVD#488): the bridge
		//      reads both when a game's process starts, so right after the framework restart of 0a, before anything
		//      below can start a game. Every mode: an adopted instance gets an edited list too
		func() { m.setupBridgeGames(ctx, inst, settings) },
		func() { m.setupNoSigsegv(ctx, inst, settings) },
		func() { m.reportDirectChain(ctx, inst, settings, chainBefore) },
		func() {
			// the time zone this boot was to set once is set: later boots keep Android's (ModAVD/ModAVD#372)
			if err := m.applyZoneOnce(i, mode); err != nil {
				m.Log.Warnf("实例 %d 没能记下时区已设置，下次开机再设一次: %v", i, err)
			}
			if err := m.applyRegional(ctx, i, mode); err != nil {
				m.Log.Warnf("实例 %d 语言设置未完成，下次继续: %v", i, err)
				r.LanguagePending = true
			}
		},
		// 0) per-app proxy (appproxy.go): first, so the listed apps meet its rules from their first connection
		func() { m.setupAppProxy(ctx, i) },
		// 0b) the system's data warning and limit off, once per instance (quietnotifs.go, ModAVD/ModAVD#359).
		//     Next to the tone (0) in kind, but after 0a: its framework restart would kill the phone process the
		//     carrier config is set through; after the proxy, which it would otherwise hold up (up to its 60 s)
		func() { m.setupQuietNotifications(ctx, i) },
		// 0c) launch prefetch (prefetch.go, ModAVD/ModAVD#509): as early as it can, so that the replay is done before a
		//     script starts the game; after 0a and 0b, whose framework restarts would drop what it read through the
		//     FUSE view. Every mode: the script replays once per boot and starts no second watcher
		func() { m.setupLaunchPrefetch(ctx, inst, settings, prefetchPackage) },
		func() { prog.emit("tune", fmt.Sprintf("实例 %d 开机后调优", i), progressTune) },
	}

	// The tuning below runs after the framework restarts of 0a and 0b. Each step is a few adb round trips (an adb.exe,
	// a guest shell, often a Java command) that wait on nothing but the guest; run one after another they took about
	// 5 s of every boot (12-11, ModAVD/ModAVD#521). On an initialized instance they run in parallel lanes, a lane
	// keeping the order its steps need; the first boot of a new instance keeps the serial order of tail (its setup
	// installs, removes and restarts things the other steps would race with).
	hostTuning := hostsched.BootSession{Root: m.Root, Index: i, LogPath: logPath, Log: m.Log}
	tune := func() { spare = hostTuning.Tune(p, running, cores, settings) }
	shot := func() {
		if !root.CurrentPlatform().Windows() {
			return
		}
		// 2) screenshot shared memory: SHM_videmulator<port> only exists while streaming, and a static screen
		//    stays black in it, so force one SurfaceFlinger repaint afterwards (1004 needs root)
		if _, err := adb.Console(ctx, port, "screenrecord webrtc start", 10*time.Second); err != nil {
			m.Log.Warnf("实例 %d 开启截图共享内存失败: %v", i, err)
		}
		m.shell(ctx, i, "su 0 service call SurfaceFlinger 1004", 0)
	}
	diskLog := func() {
		// 3) disk and screenshot channel state into the log (write_cache is root-only); after 2, whose memory it names
		wc := m.su(ctx, i, "cat /sys/block/vd*/queue/write_cache | sort -u", 0)
		if !root.CurrentPlatform().Windows() {
			m.Log.Infof("实例 %d 磁盘缓存: %s", i, orText(joinNonEmptyLines(wc.Out, " / "), "读不到"))
			return
		}
		shm := "缺失"
		if host.SharedMemoryExists(emudiag.ScreenshotShmName(ports.Console(i))) {
			shm = "在"
		}
		m.Log.Infof("实例 %d 磁盘缓存: %s；截图共享内存 %s: %s", i, orText(joinNonEmptyLines(wc.Out, " / "), "读不到"),
			emudiag.ScreenshotShmName(ports.Console(i)), shm)
	}
	// 3b) data partition raised by `set --data-gb` or the automatic growth: the emulator grew the disk, grow the
	//     file system (online); then record /data's free space for the next start's automatic growth (autogrow.go)
	dataSpace := func() { m.checkDataSpace(ctx, i) }
	// 4) shorter guest dirty writeback (less lost on a hard kill; not persistent, so every boot)
	writeback := func() { m.guestTune().SetupWriteback(ctx, i) }
	// 5) free page reporting: binding the driver resets the order to pageblock_order, set it afterwards
	balloon := func() { m.guestTune().SetupBalloon(ctx, i) }
	cpuinfo := func() {
		// 6) cpuinfo of the ARM translation layer: one entry per vCPU, or Unity picks the lowest quality
		if !bridgeGuestSupported(inst.Config) {
			return // native ARM64 guests have no x86-to-ARM translation layer
		}
		if remote, ok := m.pushGuestScript(ctx, i, guest.CPUInfoBind); ok {
			res := m.shell(ctx, i, "su 0 sh "+remote, 0)
			m.Log.Infof("实例 %d ARM 转译 cpuinfo: %s 核", i, orText(strings.TrimSpace(res.Out), "?"))
		}
	}
	// 7, 7b) crash dialogs hidden, NetworkWatchlistService off (persistent; one shell)
	persistent := func() { m.setupPersistentSettings(ctx, i) }
	// 7c) installing APKs from any source (persistent; every boot covers newly installed apps; see
	//     allowInstallSources)
	installSources := func() { m.allowInstallSources(ctx, i) }
	// 7d) host input method: install, enable, make it the default by the rules (every boot)
	// (logPath is this boot's emulator log unless the instance was simply adopted)
	ime := func() {
		r.HostIME = m.setupHostIme(ctx, i, mode != setupAdopted, logPath, prog)
		m.setupGuestInstaller(ctx, i)
		prog.readyStep(readyStepTune)
	}
	// 8) network: Wi-Fi always on (games then skip "not on Wi-Fi" prompts); fastpath sends bulk traffic over
	//    eth0 (the virtual Wi-Fi alone does about 6 MB/s). The Wi-Fi switch persists in /data: set every boot
	httpsProbe := func() { m.setupCaptivePortalHTTPSURL(ctx, i, settings.CaptivePortalHTTPSURL) }
	network := func() {
		httpsProbe()
		m.guestTune().SetupNetwork(ctx, i)
	}
	// 8b) no vCPU halts while the data disk is busy with small requests (see the script's header); after 1 (spare)
	idlepoll := func() { m.guestTune().SetupIdlepoll(ctx, i, guesttune.IdlepollCap(cores, spare)) }
	logs := func() {
		// 9) guest logs follow the latest per-instance policy, including after a guest-only reboot.
		if _, err := m.applyDiagnosticGuest(ctx, i); err != nil {
			m.Log.Warnf("实例 %d 设置日志缓冲区失败: %v", i, err)
		}
		r.LogcatFile = m.ensureLogcat(ctx, i)
	}
	firstBoot := func() {
		trackGPU := setupMode == engine.SetupStock && mode == setupLaunched
		if !m.initialized(i) {
			prog.needReady()
			prog.emit("first_boot", fmt.Sprintf("实例 %d 首次开机初始化", i), progressFirstBoot)
			gpuMode := ""
			if trackGPU {
				gpuMode = inst.Config.Value("hw.gpu.mode")
			}
			m.firstBootInit(ctx, i, gpuMode)
			r.FirstBoot = true
			prog.readyStep(readyStepTune)
			return
		}
		if trackGPU {
			m.guestTune().RecheckRenderer(ctx, inst)
		}
		// 9a) a resumed setup may already have a game in front. Only migrate HOME on a fresh launch.
		home := m.guestHome()
		home.EnsureClassic(i, mode == setupLaunched, home.GuestAt(ctx, i))
		// 9b) the stock launcher stays removed (pixellauncher.go): an older start lost its removal to a restart
		if mode != setupAdopted {
			m.guestHome().EnsureClassicStockRemoved(ctx, i)
		}
	}
	keepalive := func() {
		// Changing the switch while running takes effect after reboot. Adopting an
		// already configured boot must keep the current watcher and its timers.
		if mode != setupAdopted {
			m.setupAppKeepalive(ctx, i)
		}
	}
	// 10) A plain adopt keeps this boot's orientation, including a turn made after boot. After firstBoot in tail (it
	//     reads r.FirstBoot); in the lanes the instance is initialized, so r.FirstBoot stays false.
	orient := func() {
		if mode != setupAdopted || r.FirstBoot {
			m.setupOrientation(ctx, inst, orientation)
		}
	}
	// 10b) hand the clusters the guest freed back to the host, at most once a day (best effort, see autotrim.go)
	trim := func() { m.autoTrim(ctx, i, mode) }
	// 12) download disks (dldisk.go). After the guest library fixes (0a): the framework restart there remounts the
	//     shared storage, and a disk mounted on it before would be gone with it. Not in a create's boot, which is
	//     shut down right after the setup (see the next-engine branch above)
	dlDisk := func() {
		if !m.creationAttempt().IsCreating(i) {
			_ = m.setupDownloadDisk(ctx, i, settings)
		}
	}
	// 12a) Arknights' resource files watched, and what they hold when the game cannot load them (reswatch.go,
	//      ModAVD/ModAVD#89). Also after 0a: a scene compares /data/media with the FUSE view, which the framework
	//      restart there mounts anew. Every mode, an adopted instance too: the script starts no second watcher. After 12
	resWatch := func() { m.setupResWatch(ctx, i, settings) }
	// 12b) listed games that have not chosen a display mode start in Vulkan (vkmode.go, ModAVD#222); after 12
	vkMode := func() { m.setupVulkanMode(ctx, i) }
	// 12c) the guest library fixes of 0a written into the instance's own overlay when it boots with a writable system
	//      image (guestbake.go, ModAVD/ModAVD#520): its next boots skip the mount and the zygote restart. After 0a;
	//      nothing else of this boot needs it, so a lane of its own
	bake := func() { m.bakeGuestFixes(ctx, inst, settings, mode) }
	// 13) the guest's clock source into the log, its kernel log's clock lines saved when an x86_64 guest is not on
	//     tsc (clocksource.go, ModAVD#110). Last: the later the one read, the more of a fallback during boot it sees
	clock := func() { m.recordClocksource(ctx, inst) }

	tail := []func(){tune, shot, diskLog, dataSpace, writeback, balloon, cpuinfo, persistent, installSources, ime,
		network, idlepoll, logs, firstBoot, keepalive, orient, trim, dlDisk, resWatch, vkMode, bake, clock}
	// The stock Linux emulator only needs unprivileged setup steps.
	stock := setupMode == engine.SetupStock
	if stock {
		refresh := func() {
			// Finish a cancelled cold boot, but leave ordinary adoption alone.
			// Resumes read QEMU's hardware snapshot. A guest-only reboot keeps
			// the settings and loses only the runtime policy.
			var ok bool
			switch {
			case mode == setupLaunched || mode == setupOwed || r.FirstBoot:
				ok = m.guestTune().SyncRefresh(ctx, inst, mode == setupLaunched)
			case mode == setupNextRebooted:
				ok = m.guestTune().RestoreRenderMode(ctx, inst)
			default:
				return
			}
			if !ok && ctx.Err() == nil {
				m.Log.Warnf("实例 %d 未能同步 Android 刷新率，下次开机重试", i)
			}
		}
		steps, tail = nil, []func(){firstBoot, orient, refresh}
		if settings.CaptivePortalHTTPSURL != "" {
			steps = []func(){httpsProbe}
		}
	}
	total := len(steps) + len(tail)
	checkSerial := func() error {
		if m.bootStopped(i, p) {
			return errBootStopped
		}
		return ctxErr(ctx)
	}
	if err := emuboot.RunSteps(steps, 0, total, checkSerial, prog.readyPercent); err != nil {
		return r, err
	}
	if stock || !afterBootParallel || !m.initialized(i) {
		if err := emuboot.RunSteps(tail, len(steps), total, checkSerial, prog.readyPercent); err != nil {
			return r, err
		}
		prog.readyPercent(total, total)
		return r, ctxErr(ctx)
	}

	// Every lane holds the order its steps need: 8b sizes its loops by 1's spare; 3 names the memory 2 opened; the
	// download disk's first round (12) judges free space on the file system 3b grew; 12a and 12b come after 12. Steps
	// of different lanes have no order between them. The clock source (13) is read after all of them.
	lanes := [][]func(){
		{tune, idlepoll, writeback, balloon, trim},
		{shot, diskLog, cpuinfo},
		{persistent, installSources, ime, firstBoot, keepalive},
		{network},
		{logs},
		{orient},
		{dataSpace, dlDisk, resWatch, vkMode},
		{bake},
	}
	// The storage wait overlaps only the after-framework lanes; the caller
	// rechecks it against the same QEMU after they finish.
	r.SDCardChecked = true
	r.SDCardReady, err = emuboot.RunLanes(lanes, len(steps), total, emuboot.LaneEffects{
		Check: func() error {
			if err := ctxErr(ctx); err != nil {
				return err
			}
			if m.bootStopped(i, p) {
				return errBootStopped
			}
			return nil
		},
		Progress:      prog.readyPercent,
		WaitStorage:   func(halt func() bool) bool { return m.waitSDCardUntil(ctx, i, halt) },
		ReportStorage: prog.readySDCard,
	})
	if err != nil {
		return r, err
	}
	// The answer the sdcard lane got may be seconds old: Android can restart under the same QEMU while the lanes run
	// (bootwatch.go). Ask once more now; only a no sends start back to its own timed wait.
	if r.SDCardReady && m.shell(ctx, i, sdcardProbe, statusAdbTimeout).Code != 0 {
		r.SDCardChecked, r.SDCardReady = false, false
	}
	if m.bootStopped(i, p) {
		return r, errBootStopped
	}
	if err := ctxErr(ctx); err != nil {
		return r, err
	}
	clock()
	prog.readyPercent(total, total)
	return r, ctxErr(ctx)
}

// afterBootFindQemu is how afterBoot finds the qemu it tunes and checks for a stop (m.findQemu, the real scan; a
// variable for the tests).
var afterBootFindQemu = (*Manager).findQemu

// afterBootParallel: the tuning steps of afterBoot run in lanes (false: one after another, as before 12-11; a
// variable for the tests).
var afterBootParallel = true

// allowInstallSources is step 7c, on every boot of both engines: it lets every app that asks for
// REQUEST_INSTALL_PACKAGES install APKs while its app op is still in the default mode (allowInstallSourcesScript;
// toggles the user changed stay, and every install still asks in the system installer). An emulator is no phone.
// A failure is only a warning, as before: a slow or dropped adb shell right after boot must not fail the boot.
func (m *Manager) allowInstallSources(ctx context.Context, i int) {
	span := bootTiming(ctx).Begin("appops-install-sources")
	res := m.shell(ctx, i, allowInstallSourcesScript, 0)
	if res.Code != 0 {
		span.End("error")
		m.Log.Warnf("实例 %d 放开「安装未知应用」没做完（这些来源装 APK 仍会被拦）: %s",
			i, orText(tail(strings.Join(strings.Fields(res.Out), " "), 300), fmt.Sprintf("退出码 %d", res.Code)))
	} else {
		span.End("ok")
		if strings.TrimSpace(res.Out) != "" {
			m.Log.Infof("实例 %d 本次允许安装未知应用: %s", i, strings.Join(strings.Fields(res.Out), " "))
		}
	}
}

// setupPersistentSettings is steps 7 and 7b in one guest shell: nobody taps crash / ANR dialogs on an unattended
// instance and they cover the game; NetworkWatchlistService hashes every APK in full once a day has passed since the
// last boot (about 4 GB into the page cache, the whole guest RAM then stays resident on the host), read when
// system_server starts, so effective from the next boot. Both persistent. The exit code is the watchlist's.
func (m *Manager) setupPersistentSettings(ctx context.Context, i int) {
	res := m.shell(ctx, i, persistentSettingsCommand, 0)
	if res.Code != 0 {
		m.Log.Warnf("实例 %d 关闭 NetworkWatchlistService 失败（下次开机仍会把安装包整个读一遍）: %s",
			i, orText(tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
	}
}

const persistentSettingsCommand = "settings put global hide_error_dialogs 1; settings put global network_watchlist_enabled 0"

// statusMarker separates what a guest script printed when started from its `status` output, the two run in one shell.
const statusMarker = contract.GuestStatusMarker

// cutStatus splits the output of "<start>; echo statusMarker; <status>": before is the start's output, status the
// status's ("" when the marker is missing: the shell failed before it).
func cutStatus(out string) (before, status string) {
	return contract.CutGuestStatus(out)
}

// withStatus is "<start>; echo statusMarker; su 0 sh <remote> status".
func withStatus(start, remote string) string {
	return contract.WithGuestStatus(start, remote)
}

// waitSDCardUntil is waitSDCard that also gives up once halt says the boot is being stopped.
func (m *Manager) waitSDCardUntil(ctx context.Context, i int, halt func() bool) bool {
	return pollUntil(ctx, sdcardMountWait, 500*time.Millisecond, func() bool {
		return halt() || m.shell(ctx, i, sdcardProbe, statusAdbTimeout).Code == 0
	}) && !halt()
}

// initialized: mas-avd.json instances.<i>.initialized is truthy (Python `if not meta.get("initialized")`).
func (m *Manager) initialized(i int) bool {
	return emuboot.Initialized(m.Root, i)
}

// joinNonEmptyLines joins the trimmed non-empty lines of out.
func joinNonEmptyLines(out, sep string) string {
	var lines []string
	for _, line := range outputLines(out) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, sep)
}

// lastNonEmptyLine is the last trimmed non-empty line, "" when none.
func lastNonEmptyLine(out string) string {
	return contract.LastNonEmptyLine(out)
}

func orText(s, def string) string {
	return contract.OrText(s, def)
}
