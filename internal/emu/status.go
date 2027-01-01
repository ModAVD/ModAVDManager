package emu

// Queries: list / info and the InstanceInfo every result carries. Port of AUTO-MAS manager.py getInfo / _status_of /
// _device_info / instance_options.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	emubridge "modavd/internal/emu/bridge"
	emudiag "modavd/internal/emu/diag"
	"modavd/internal/emu/guesttune"
	emuinstallerx "modavd/internal/emu/installerx"
	"modavd/internal/emu/instancearchive"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/engine"
	"modavd/internal/guestctl"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// LastTranslatorStatus is the status recorded in instance directory dir.
func LastTranslatorStatus(dir string) *TranslatorStatus {
	return (*TranslatorStatus)(ksu.LastTranslatorStatus(dir))
}

// LastInstallerStatus is the package installer recorded in instance directory dir.
func LastInstallerStatus(dir string) *InstallerStatus {
	return (*InstallerStatus)(emuinstallerx.LastNextStatus(dir))
}

// statusBooted is the getprop of instanceInfo; a test replaces it. answered: adb reached the guest at all (the
// getprop ran, whatever it printed); false when the device is offline or unknown to the server.
var statusBooted = func(m *Manager, ctx context.Context, i int) (booted, answered bool) {
	return m.ADB.BootStatus(ctx, m.Root.Ports().Serial(i), statusAdbTimeout, true)
}

// guestAskTimeout covers connecting as well. A stop may have to wait for this connection to end first (directProbeShared).
const guestAskTimeout = 700 * time.Millisecond

// askGuest asks the control program behind socket for the state of its Android (a variable for the tests).
var askGuest = func(ctx context.Context, socket string) (guestctl.State, error) {
	ctx, cancel := context.WithTimeout(ctx, guestAskTimeout)
	defer cancel()
	c, err := guestctl.Dial(ctx, socket)
	if err != nil {
		return guestctl.State{}, err
	}
	defer c.Close()
	r, err := c.Call(ctx, guestctl.Status, guestAskTimeout)
	return r.State(), err
}

// answersWithoutADB: in can have a control program whose word counts for its state. Every other instance is judged by adb
// alone.
func answersWithoutADB(in *avd.Instance, meta *jsonord.Obj) bool {
	return in.Engine.Runtime().Process == engine.WindowsNextProcess && in.NextPlay() &&
		avd.DataEncryptionMeta(meta) == avd.DataEncryptionNone
}

// guestState is what the Android of instance in, running in qemu q, says about itself. For when adb gives no answer:
// refused, offline or never registered. The zero State when nothing is known. A window that the user has closed shuts
// Android down, and needs the channel for that: this is known without a question, and what the guest said before is over.
func (m *Manager) guestState(ctx context.Context, in *avd.Instance, q host.Process) guestctl.State {
	i := in.Index
	socket := guestctl.Find(m.Root.Dir, i)
	if socket == "" || m.stopping(i) { // the stop needs the channel for itself
		return guestctl.State{}
	}
	if m.bootWindowClosingFor(i, q) {
		m.guests.Forget(i)
		return guestctl.State{Known: true, Booted: true, Down: true}
	}
	return m.guests.Ask(ctx, i, q, func() string {
		if mk, ok := m.readSetupMarker(i); ok && mk.Matches(q) && regularFile(mk.LogFile) {
			return mk.LogFile
		}
		return openLogFile(m.Root.LogsDir(), in.Name+"-", ".log")
	}, func() (guestctl.State, error) { return askGuest(ctx, socket) })
}

// closingItself: a running, not booted instance that no modavd is starting, stopping or bridging is going down by
// itself (its window was closed, Android was powered off inside): no unfinished modavd boot of this qemu (setup
// marker; a start in progress holds the start lock anyway) and adb no longer reaches the guest. Measured 11-13 on a
// windowed instance: after WM_CLOSE the guest says sys.powerctl=shutdown, adb loses it at ~3 s and qemu exits at
// ~7.5 s; that gap read as "starting" (开机中). A guest reboot reads the same until its adbd is back (seconds), then
// "starting" again; so does a qemu launched outside modavd until its adbd is up. So does an emulator that hangs, for as
// long as it hangs (no longer ended for it, ModAVD/ModAVD#352): InstanceInfo.ClosingItself tells this from a stop that
// some modavd runs, so the manager keeps 强制关机 open.
func (m *Manager) closingItself(i int, p host.Process, answered bool, now time.Time) bool {
	if answered {
		return false
	}
	mk, ok := m.readSetupMarker(i)
	use, _ := emuboot.Use(mk, ok, p, now)
	return !use
}

// List is every instance with its status (one process scan, getprop only for running ones).
func (m *Manager) List(ctx context.Context) (*ListResult, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	insts, err := avd.ListForStatus(m.Root)
	if err != nil {
		return nil, err
	}
	insts = slices.DeleteFunc(insts, func(in *avd.Instance) bool {
		return !in.VisibleOnHost() || in.LocalRemovalID != "" && instancearchive.StageOccupied(in.Dir)
	})
	indexes := make([]int, len(insts))
	for k, in := range insts {
		indexes[k] = in.Index
	}
	procs, err := m.qemus(indexes)
	if err != nil {
		return nil, err
	}
	res := &ListResult{RootInfo: m.RootInfo(), Instances: make([]InstanceInfo, len(insts))}
	// AUTO-MAS asks the running instances one after another; each getprop may take up to statusAdbTimeout, so ask them
	// all at once (re-registration is serialized per serial inside adb.Client anyway). A private server that is down
	// is started once here first, not by every getprop at the same time. Its failure shows in the getprops.
	if len(procs) > 0 {
		m.ADB.EnsureServer(ctx, privateServerWait)
	}
	// Only the displayed settings share this read. Locks, processes and
	// guest probes remain live, and no snapshot outlives this poll.
	instances := m.Root.MetadataLoose().Obj().Get("instances").Obj()
	var wg sync.WaitGroup
	for k, in := range insts {
		var p *host.Process
		if q, ok := procs[in.Index]; ok {
			p = &q
		}
		wg.Go(func() {
			meta := instances.Get(strconv.Itoa(in.Index)).Obj()
			if state, _ := meta.Get("creationState").Str(); state == creationCreating {
				// A create may have finished and released its lock since the list read.
				meta = m.Root.InstanceMeta(in.Index)
			}
			settings := rowSettings{ports: root.PortPlan{Base: res.PortBase}, meta: meta}
			res.Instances[k] = m.instanceInfoSnapshot(ctx, in, p, nil, settings)
		})
	}
	wg.Wait()
	return res, nil
}

// Info is one instance. errs.NotFound when it does not exist.
func (m *Manager) Info(ctx context.Context, i int) (*InstanceInfo, error) {
	if err := requireLifecycle(); err != nil {
		return nil, err
	}
	in, err := m.instance(i)
	if err != nil {
		return nil, err
	}
	var p *host.Process
	q, ok, err := m.qemuOf(i)
	if err != nil {
		return nil, err
	}
	if ok {
		p = &q
	}
	info := m.instanceInfo(ctx, in, p, nil)
	return &info, nil
}

type rowSettings struct {
	ports         root.PortPlan
	meta          *jsonord.Obj
	startComplete bool
	display       *host.Process
}

func (m *Manager) rowSettings(i int) rowSettings {
	return rowSettings{ports: m.Root.Ports(), meta: m.Root.InstanceMeta(i)}
}

// instanceInfo builds the InstanceInfo of in. p is its qemu process when running. booted, when not nil, is the
// already known boot state (skips the getprop).
func (m *Manager) instanceInfo(ctx context.Context, in *avd.Instance, p *host.Process, booted *bool) InstanceInfo {
	return m.instanceInfoSnapshot(ctx, in, p, booted, m.rowSettings(in.Index))
}

// instanceInfoAfterStart snapshots committed metadata after setup, while this
// Start still owns its lock. An ordinary List/Info must keep treating that
// lock as busy until Start releases it.
func (m *Manager) instanceInfoAfterStart(ctx context.Context, in *avd.Instance, p, display *host.Process) InstanceInfo {
	if fresh, err := m.instance(in.Index); err == nil {
		in = fresh
	}
	booted := true
	settings := m.rowSettings(in.Index)
	settings.startComplete, settings.display = true, display
	info := m.instanceInfoSnapshot(ctx, in, p, &booted, settings)
	if info.Busy == "starting" {
		// Preserve the existing Classic Start result behavior.
		info.Busy = ""
	}
	return info
}

func (m *Manager) instanceInfoSnapshot(ctx context.Context, in *avd.Instance, p *host.Process, booted *bool, settings rowSettings) InstanceInfo {
	i := in.Index
	ports, meta := settings.ports, settings.meta
	if meta == nil {
		meta = jsonord.NewObject().Obj()
	}
	info := InstanceInfo{
		Index:      i,
		Name:       in.Name,
		Title:      in.Title,
		Serial:     ports.Serial(i),
		AdbAddress: fmt.Sprintf("127.0.0.1:%d", ports.Adb(i)),
		Ports:      Ports{Console: ports.Console(i), Adb: ports.Adb(i), Grpc: ports.Grpc(i)},
		Screencap:  Screencap{Shm: emudiag.ScreenshotShmName(ports.Console(i))},
		Path:       in.Dir,
	}
	if in.StorageUnavailable {
		info.Engine = string(in.Engine)
		info.StorageUnavailable = true
		info.StorageRootMoved = in.StorageRootMoved
		info.StorageRemoving = in.StorageRemoving
		info.LocalRemovalID = in.LocalRemovalID
		info.DeletePendingID = in.DeletePendingID
		info.Status = StatusOffline
		if p != nil {
			info.Running, info.PID, info.Status = true, int(p.PID), StatusStarting
		}
		info.Busy = emuboot.BusyOf(m.stopping(i), m.lockHeld(i, "start"), m.lockHeld(i, "bridge"))
		if m.lockHeld(i, "create") {
			info.Creation, info.Status = creationCreating, StatusCreating
		}
		info.EngineCaps = &EngineCaps{}
		info.Path = ""
		return info
	}
	info.CreatedAt, _ = meta.Get("createdAt").Str()
	if ksu.WindowsTranslator(in) {
		info.Translator = LastTranslatorStatus(in.Dir)
	}
	if emuinstallerx.SupportsNext(in) {
		info.Installer = LastInstallerStatus(in.Dir)
	}
	runtimeMode := in.Engine.Runtime()
	// Classic omits these fields for wire compatibility.
	if in.Engine != engine.Classic {
		info.Engine = string(in.Engine)
		caps := engineCaps(in.Engine)
		if runtimeMode.Setup == engine.SetupModules {
			caps.PlayStore = false
			caps.AppRoot = caps.AppRoot && in.NextPlay()
			caps.Disk.Grow = caps.Disk.Grow && in.NextPlay()
			caps.SmartMemoryOptimization = smartMemorySupported(in)
			if !in.NextPlay() {
				caps.AppProxy, caps.ProxyNextBoot, caps.Diagnostics, caps.AppKeepalive = false, false, false, false
			} else {
				caps.Diagnostics = m.nextDiagnosticsAvailable(in, p)
			}
		}
		if in.LegacyNext() {
			caps.Boot, caps.Resume = false, false
			info.LegacyNextImage = true
		}
		info.EngineCaps = &caps
	}
	// create's setup (createinit.go) is read before the getprop, which may wait up to statusAdbTimeout: its shutdown
	// is what makes the getprop wait, and a setup that ends meanwhile would leave the qemu of the snapshot with no
	// creation state, read as "starting"
	info.Creation, info.CreationError, info.CreationLog = m.creationAttempt().StateFrom(i, meta)
	if info.Creation == creationCreating {
		info.CreationProgress, info.CreateETA = m.createPercent(i)
	}
	closing := false
	var guest guestctl.State
	if p != nil {
		info.Running = true
		m.RecoverOverlay(i) // layer 4 of overlay.go: windows left disabled by an overlay that is gone
		if display := settings.display; display != nil {
			info.Window, info.WindowPID = true, int(display.PID)
		} else {
			pid, windowed, _ := m.windowTargetOf(i, *p)
			info.Window = windowed
			if runtimeMode.Window != engine.WindowEmulator && windowed {
				info.WindowPID = int(pid)
			}
		}
		info.PID = int(p.PID)
		// The new engine's ports are the ones its runtime file names (it is the only
		// ownership evidence there is; ENGINE-DESIGN §7.5). Without one the plan's stay.
		if runtimeMode.Launch == engine.LaunchPackage {
			if rt, ok := adb.NextRuntimeOf(m.Root, *p, i); ok {
				if rt.Console > 0 {
					info.Ports.Console = rt.Console
					info.Serial = "emulator-" + strconv.Itoa(rt.Console)
					info.Screencap.Shm = emudiag.ScreenshotShmName(rt.Console)
				}
				if rt.Adb > 0 {
					info.Ports.Adb = rt.Adb
					info.AdbAddress = fmt.Sprintf("127.0.0.1:%d", rt.Adb)
				}
				if rt.Grpc > 0 {
					info.Ports.Grpc = rt.Grpc
				}
			}
		}
		if t := p.StartedAt(); !t.IsZero() {
			info.StartedAt = t.Format(time.RFC3339)
			info.StartedAtMS = t.UnixMilli()
		}
		answered := true
		if booted != nil {
			info.Booted = *booted
		} else {
			info.Booted, answered = statusBooted(m, ctx, i)
			if answered {
				m.guests.Forget(i)
			} else if info.Creation != creationCreating && answersWithoutADB(in, meta) && !m.lockHeld(i, "start") {
				// (a start that runs finds out by itself, waitBoot)
				guest = m.guestState(ctx, in, *p)
				info.Booted, info.AdbUnavailable = guest.Up(), guest.Up()
			}
		}
		if guest.Known && !guest.Crashed() { // without its framework Android may never come back: judged as without an answer
			closing = guest.Down
		} else {
			closing = !info.Booted && m.closingItself(i, *p, answered, time.Now())
		}
		// Only for a running instance: the name is per console port, not per root, so an offline instance would
		// report another root's mapping on the same port.
		if runtimeMode.Process != engine.DarwinNextProcess {
			info.Screencap.ShmReady = host.SharedMemoryExists(info.Screencap.Shm)
		}
	}
	startHeld := m.lockHeld(i, "start")
	view := emuboot.Project(emuboot.Observation{
		Running: info.Running, Booted: info.Booted, KnownBoot: booted != nil, WithoutADB: info.AdbUnavailable,
		Closing: closing, StartHeld: startHeld, OwnCompletedStart: settings.startComplete && in.Engine == engine.Next,
		Creation: info.Creation,
	}, emuboot.Readers{
		Ready: func() (bootSetupState, bool) {
			guestBootID := sync.OnceValue(m.guestBootIDOf(ctx, i))
			if info.AdbUnavailable {
				guestBootID = func() string { return guest.BootID }
			}
			setup := m.readiness().State(i, *p, startHeld, time.Now(), guestBootID, "")
			return setup, runtimeMode.Setup == engine.SetupModules && in.NextPlay() && m.nextBootProxyPending(i, *p, guestBootID)
		},
		Locks:    func() (bool, bool) { return m.stopping(i), m.lockHeld(i, "bridge") },
		Bridge:   func() (bridgeBootState, bool) { return m.readBridgeBoot(i) },
		Progress: func() int { return m.startBar(i, startHeld) },
	})
	info.Status, info.Busy, info.ClosingItself = Status(view.Status), view.Busy, view.ClosingItself
	info.SetupStep, info.SetupProgress, info.SetupUnfinished = view.SetupStep, view.SetupProgress, view.SetupUnfinished
	info.BootProgress = view.BootProgress
	if runtimeMode.Process == engine.DarwinNextProcess {
		info.Screencap = Screencap{}
		if p == nil && info.Status == StatusOffline && m.nextLeasePresent(i) {
			info.Status, info.Busy = StatusStarting, "starting"
			if lease, err := m.Root.ReadNextLease(i); err == nil && lease.Phase == "draining" {
				info.Busy = "stopping"
			}
		}
	}

	fileSettings, _ := instsettings.Load(in.Dir, nil)
	cfg := instanceConfig(in, meta, fileSettings)
	info.Config = cfg
	info.Regional = regionalConfig(meta)

	// The render setting the instance has now (ModAVD/ModAVD#612): what the user chose, shown apart from the renderer
	// the last detection found (Renderer, SoftwareRenderer, below).
	// Classic ignores this key, even though its config.ini normally contains "host".
	if in.Engine == engine.Next {
		info.GpuMode = in.GPUMode(fileSettings)
	}

	if meta != nil {
		info.Diagnostics, _ = meta.Get("diagnostics").BoolVal()
		info.DiagnosticsSince = metaText(meta.Get("diagnosticsSince"))
		if in.Engine == engine.Next && !info.EngineCaps.Diagnostics {
			info.Diagnostics, info.DiagnosticsSince = false, ""
		}
		info.Initialized = metaTruthy(meta.Get("initialized"))
		info.Launcher = metaText(meta.Get("launcher"))
		info.Renderer = metaText(meta.Get("renderer"))
		info.SoftwareRenderer = metaTruthy(meta.Get("softwareRenderer"))
		info.RendererStale = guesttune.RendererRecordStale(in.Engine, info.Renderer, info.SoftwareRenderer,
			metaText(meta.Get("gpuMode")), info.GpuMode, metaText(meta.Get("graphicsBackend")), in.BootGraphics(fileSettings))
		info.AppProxy = appProxySummary(meta)
		store := playStoreRecord(meta)
		info.PlayStore, info.PlayStorePartial = store == playStoreInstalled, store == playStorePartial
		ramdisk := kernelSURamdiskPath(m.Root, i)
		info.KernelSU = kernelSURecord(meta) && regularFile(ramdisk) && regularFile(ramdisk+".json")
		info.KernelSUData = kernelSUHasGuestData(meta)
		info.KernelSUPartial = !info.KernelSU && (kernelSURecord(meta) || info.KernelSUData || regularFile(ramdisk))
		info.GLES32 = gles32Record(meta)
	}
	if in.NextPlay() {
		info.PlayStore, info.PlayStorePartial = true, false
		// List and Info are polled every few seconds. Keep package queries
		// on demand via app-root status, even for an enabled instance.
		if runtimeMode.Setup == engine.SetupModules {
			info.NextAppRoot = m.appRootStatus(ctx, in, p, false)
		}
	}
	info.BossKey = m.bossKeyOf(i, meta)
	hostFree := int64(-1)
	if n, err := hostDiskFree(in.Dir); err == nil {
		hostFree = int64(min(n, uint64(1)<<62))
	}
	currentDiskGB := cfg.DataPartitionGB
	if hdr, ok := nextDiskHeader(in); ok {
		currentDiskGB = int(hdr.VirtualSize >> 30)
		info.DataGrowth = nextGrowthStatus(in, meta, startHeld, hdr.VirtualSize)
	}
	var usage sharedisk.Usage
	var shared bool
	if spec, ok := engine.For(in.Engine); ok {
		usage, shared = sharedisk.Measure(in.Dir, spec.DataDiskBacking(), spec.DataDiskOverlay())
	}
	info.DataSpace = dataSpaceInfo(i, meta, currentDiskGB, hostFree, shared)
	if shared {
		info.DataSpace.HostBytes = usage.HostBytes
		info.DataSpace.SharedBytes = usage.SharedBytes
		info.DataSpace.SharedObject = usage.Object
		info.DataGrowth.PauseSharedGrowth(i)
	} else {
		info.DataSpace.HostBytes = hostDataBytes(in.Dir, in.Engine)
	}
	if in.Engine == engine.Next {
		info.Bridge = bridgeStateOff
		if nextBridgeSupported(in) && in.NextBridge != "" {
			info.EngineCaps.Bridge = true
			info.Bridge = bridgeStatePending
			info.BridgeRecovery = in.NextBridge != m.nextBridgeID() && info.Busy == ""
			if !info.BridgeRecovery {
				info.Bridge = bridgeStateUnknown
				if info.AdbReady() && m.guestBridgeWithin(ctx, i, statusAdbTimeout) == bridgeProp {
					info.Bridge = bridgeStateInstalled
				}
			}
		}
		return info
	}
	info.Bridge = m.bridgeState(ctx, i, in.Config, meta, info.Booted, info.Initialized)
	info.BridgeRecovery = info.Bridge != bridgeStateOff && info.Busy == "" && m.bridgeRecoveryPending(i) && !m.installerXPending(i)
	if info.BridgeRecovery {
		snap := emubridge.Read(in.Dir)
		info.BridgeRetry = snap != nil && (snap.Retry || snap.RetryBoot)
	}
	return info
}

// Bridge states (InstanceInfo.Bridge).
const (
	bridgeStateOff       = "off"       // instances.<i>.bridge is false: no start installs it
	bridgeStatePending   = "pending"   // wanted and not there yet: the next start modavd launches installs it
	bridgeStateInstalled = "installed" // the booted guest runs it
	bridgeStateUnknown   = "unknown"   // off or still booting with the marker: installed, or not yet (see bridgeState)
)

// bridgeState is InstanceInfo.Bridge. Only a booted guest tells installed from not (one getprop, statusAdbTimeout).
// The boot marker stays for as long as the bridge is installed (it keeps the system writable), so on an instance that
// is off or still booting the marker alone means "installed, or the last install failed": unknown. Pending there is
// what a start would install for sure: no marker yet (it places one first), or the marker of an instance whose first
// boot (which comes before the install) has not run. cfg is the instance's config.ini as List read it: a poll opens no
// file of its own for this (bridgeGuestSupported).
func (m *Manager) bridgeState(ctx context.Context, i int, cfg *avd.Ini, meta *jsonord.Obj, booted, initialized bool) string {
	if !bridgeGuestSupported(cfg) || !bridgeWantedFrom(meta) {
		return bridgeStateOff
	}
	if booted {
		switch b := m.guestBridgeWithin(ctx, i, statusAdbTimeout); {
		case b == bridgeProp:
			return bridgeStateInstalled
		case b != "":
			return bridgeStatePending
		}
		return bridgeStateUnknown
	}
	if !regularFile(bridgeMarker(m.Root, i)) || !initialized {
		return bridgeStatePending
	}
	return bridgeStateUnknown
}

// metaTruthy is Python's bool() of a JSON value: AUTO-MAS reads these flags with bool(meta.get(key, False)).
func metaTruthy(v *jsonord.Value) bool {
	switch v.Kind() {
	case jsonord.Bool:
		b, _ := v.BoolVal()
		return b
	case jsonord.Number:
		if n, ok := v.Int(); ok {
			return n != 0
		}
		if num, ok := v.ToGo().(json.Number); ok {
			f, err := num.Float64()
			return err != nil || f != 0
		}
		return true
	case jsonord.String:
		s, _ := v.Str()
		return s != ""
	case jsonord.Array:
		return len(v.Items()) > 0
	case jsonord.Object:
		o := v.Obj()
		return o != nil && o.Len() > 0
	default:
		return false
	}
}

// metaText is a string value, "" for anything else (AUTO-MAS meta.get(key) or "").
func metaText(v *jsonord.Value) string {
	if v.Kind() != jsonord.String {
		return ""
	}
	s, _ := v.Str()
	return s
}
