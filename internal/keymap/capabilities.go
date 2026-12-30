package keymap

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/windowrec"
)

const (
	capabilityLimit            = 16 << 10
	guestKeyV1                 = "guestKey.v1"
	guestKeyEscape             = "ESCAPE"
	ExtendedKeysFeature        = "extendedKeys.v1"
	WheelAimFeature            = "wheelAim.v1"
	SwipeToCursorFeature       = "swipeToCursor.v1"
	nextWindowKeymapUnverified = "未核验新引擎窗口的按键映射能力"
)

type Capabilities struct {
	Source string `json:"source"`
	// Reason: why Source cannot offer anything, for a target that cannot report
	// its capabilities yet (the new engine's window program). Omitted when there
	// is nothing to explain, so the classic output does not change.
	Reason    string         `json:"reason,omitempty"`
	Protocol  int            `json:"protocol"`
	Execute   []string       `json:"execute"`
	Edit      []string       `json:"edit"`
	GuestKeys []string       `json:"guestKeys"`
	Runtime   *WindowRuntime `json:"runtime,omitempty"`

	// Determined by the manager, never by the capability report. This is
	// part of a reviewed import, not the public protocol 1 key table.
	target windowTarget
}

type windowTarget struct {
	Engine  engine.Kind
	PID     uint32
	Created uint64
	Session string
	Epoch   uint32
}

func (c Capabilities) supportsGuestKey(features []string, key string) bool {
	return c.Protocol == 1 && slices.Contains(features, guestKeyV1) && slices.Contains(c.GuestKeys, key)
}

func (c Capabilities) CanExecuteGuestKey(key string) bool { return c.supportsGuestKey(c.Execute, key) }
func (c Capabilities) CanEditGuestKey(key string) bool    { return c.supportsGuestKey(c.Edit, key) }

func (c Capabilities) canSaveGuestKey(key string) bool {
	return c.CanExecuteGuestKey(key) && c.CanEditGuestKey(key)
}

func supportsKeymapFeature(features []string, feature string) bool {
	return slices.Contains(features, "keymap.v1") && slices.Contains(features, feature)
}

func (c Capabilities) canSaveKeymapFeature(feature string) bool {
	return c.target.Engine == engine.Next && c.Source == "live" && c.Runtime != nil && c.Protocol == 1 &&
		supportsKeymapFeature(c.Execute, feature) && supportsKeymapFeature(c.Edit, feature)
}

type capabilityRecord struct {
	Protocol  int      `json:"protocol"`
	Execute   []string `json:"execute"`
	Edit      []string `json:"edit"`
	GuestKeys []string `json:"guestKeys"`
}

func (c capabilityRecord) result(source string) Capabilities {
	result := Capabilities{Source: source, Protocol: 1, Execute: []string{}, Edit: []string{}, GuestKeys: []string{}}
	if c.Protocol == 1 && c.Execute != nil && c.Edit != nil {
		result.Execute, result.Edit = c.Execute, c.Edit
		if c.GuestKeys != nil {
			result.GuestKeys = c.GuestKeys
		}
	}
	return result
}

// keymapSnapshot is one look at the process table plus the identity queries a
// keymap target finder needs. Tests replace it to run the same path as
// CapabilitiesFor with a fixed table.
type keymapSnapshot struct {
	processes      []host.Process
	listErr        bool
	command        func(host.Process) ([]string, error)
	image          func(host.Process) (string, error)
	nextQemu       func(host.Process) (ours, other bool)
	classicQemu    func(host.Process) (ours, other bool)
	windowProtocol func(pid, epoch uint32) bool
	findProcess    func(uint32) (host.Process, bool)
}

var snapshotForKeymap = systemKeymapSnapshot

func CapabilitiesFor(r *root.Root, index int) (Capabilities, error) {
	if _, err := avd.Get(r, index); err != nil {
		return Capabilities{}, err
	}
	if !root.CurrentPlatform().Windows() {
		return capabilityRecord{}.result("unknown"), nil
	}
	_, c := capabilitiesForSnapshot(r, index, snapshotForKeymap(r, index))
	return c, nil
}

// capabilitiesForSnapshot runs the whole decision for one instance: read its
// engine once, let that engine choose the finder, get the target process and
// build its capabilities. It also returns the process so tests can check which
// one the finder picked.
func capabilitiesForSnapshot(r *root.Root, index int, s keymapSnapshot) (host.Process, Capabilities) {
	kind, ok := engine.Of(r.InstanceMeta(index))
	if !ok {
		// Unknown engine: report nothing rather than read the classic qemu
		// capability report, which would describe a different engine.
		return host.Process{}, capabilityRecord{}.result("unknown")
	}
	var process host.Process
	source := "unknown"
	if !s.listErr {
		process, source = findKeymapTarget(r, index, kind, s)
	}
	c := capabilitiesForProcess(r, index, kind, process, source, s)
	c.target.Engine = kind
	if c.Source == "live" {
		c.target.PID, c.target.Created = process.PID, process.Created
	}
	return process, c
}

func capabilitiesForProcess(r *root.Root, index int, kind engine.Kind, p host.Process, source string, s keymapSnapshot) Capabilities {
	if source == "live" {
		c := liveCapabilities(Path(r, index), index, p)
		if (len(c.Execute) > 0 || len(c.Edit) > 0) &&
			(c.Runtime == nil || c.currentSession(r, index, kind, p, s)) &&
			liveWindowSupportsProtocol(kind, p, s, c.target.Epoch) {
			return c
		}
	}
	if kind == engine.Next {
		// Old Fishtank binaries carry the classic .mdkey even though the
		// gRPC window cannot execute mappings. No static or stale live report
		// can establish Next support for another launch.
		if source != "offline" {
			source = "unknown"
		}
		c := capabilityRecord{}.result(source)
		c.Reason = nextWindowKeymapUnverified
		return c
	}
	if source == "offline" {
		target, err := r.PreviewLaunchRuntime()
		if err != nil {
			return capabilityRecord{}.result("unknown")
		}
		return diskCapabilities(target.EmulatorExe())
	}
	return capabilityRecord{}.result(source)
}

// The finder has verified this instance's process. Require its own live main
// HWND property and recheck process identity after reading that property.
func liveWindowSupportsProtocol(kind engine.Kind, p host.Process, s keymapSnapshot, epoch uint32) bool {
	exe := root.CurrentPlatform().QEMU
	if kind == engine.Next {
		exe = windowrec.ProgramName
	}
	if p.PID == 0 || p.Created == 0 || !strings.EqualFold(p.Name, exe) ||
		s.windowProtocol == nil || s.findProcess == nil || !s.windowProtocol(p.PID, epoch) {
		return false
	}
	current, ok := s.findProcess(p.PID)
	return ok && current.PID == p.PID && current.Created == p.Created && strings.EqualFold(current.Name, exe)
}

// The editor writes beside its own document. Its report must describe this
// launch, including the full FILETIME (a JSON number would lose precision).
func liveCapabilities(document string, index int, p host.Process) Capabilities {
	var report struct {
		capabilityRecord
		PID           uint32 `json:"pid"`
		CreationTime  string `json:"creationTime"`
		Instance      *int   `json:"instance"`
		Document      string `json:"document"`
		WindowSession *struct {
			Version int    `json:"version"`
			Session string `json:"session"`
			WindowRuntime
		} `json:"windowSession"`
	}
	f, err := root.OpenShared(document + ".capabilities.json")
	unavailable := capabilityRecord{}.result("live")
	if err != nil {
		return unavailable
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > capabilityLimit {
		return unavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, capabilityLimit+1))
	if err != nil || len(data) > capabilityLimit || decodeJSON(data, &report, true) != nil {
		return unavailable
	}
	if p.PID == 0 || report.PID != p.PID || p.Created == 0 || report.CreationTime != strconv.FormatUint(p.Created, 10) ||
		report.Instance == nil || *report.Instance != index || !sameDocumentPath(report.Document, document) {
		return unavailable
	}
	c := report.capabilityRecord.result("live")
	if next := report.WindowSession; next != nil {
		if next.Version != 1 || !idPattern.MatchString(next.Session) || !next.valid() {
			return unavailable
		}
		c.Runtime = &next.WindowRuntime
		c.target.Session, c.target.Epoch = next.Session, next.GuestEpoch
	}
	return c
}

// Both the launch root and the Manager root can name this instance through
// a junction. The document itself need not exist until the first save.
func sameDocumentPath(a, b string) bool {
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) || !strings.EqualFold(filepath.Base(a), filepath.Base(b)) {
		return false
	}
	left, right := filepath.Dir(a), filepath.Dir(b)
	if left == right {
		return true
	}
	l, err := os.Stat(left)
	if err != nil || !l.IsDir() {
		return false
	}
	r, err := os.Stat(right)
	return err == nil && r.IsDir() && os.SameFile(l, r)
}

func diskCapabilities(emulatorExe string) Capabilities {
	platform := root.CurrentPlatform()
	qemu := filepath.Join(filepath.Dir(emulatorExe), "qemu", platform.QemuDir, platform.QEMU)
	f, err := root.OpenShared(qemu)
	if err != nil {
		return capabilityRecord{}.result("offline")
	}
	defer f.Close()
	return readPECapabilities(f).result("offline")
}

// Read only the section table and the bounded manifest. A QEMU image can
// have a large COFF symbol table, which debug/pe.NewFile reads eagerly.
func readPECapabilities(r io.ReaderAt) capabilityRecord {
	var dos [64]byte
	if _, err := r.ReadAt(dos[:], 0); err != nil || string(dos[:2]) != "MZ" {
		return capabilityRecord{}
	}
	offset := int64(binary.LittleEndian.Uint32(dos[60:]))
	const maxSections = 96 // Windows PE loader limit
	headers := io.NewSectionReader(r, offset, 1<<20)
	var signature [4]byte
	var hdr pe.FileHeader
	if _, err := io.ReadFull(headers, signature[:]); err != nil || string(signature[:]) != "PE\x00\x00" ||
		binary.Read(headers, binary.LittleEndian, &hdr) != nil || hdr.Machine != pe.IMAGE_FILE_MACHINE_AMD64 ||
		hdr.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || hdr.Characteristics&pe.IMAGE_FILE_DLL != 0 ||
		hdr.NumberOfSections > maxSections || hdr.SizeOfOptionalHeader < 2 {
		return capabilityRecord{}
	}
	var magic uint16
	if binary.Read(headers, binary.LittleEndian, &magic) != nil || magic != 0x20b {
		return capabilityRecord{}
	}
	headers.Seek(int64(hdr.SizeOfOptionalHeader)-2, io.SeekCurrent)
	var record capabilityRecord
	found := false
	for range hdr.NumberOfSections {
		var section pe.SectionHeader32
		if binary.Read(headers, binary.LittleEndian, &section) != nil {
			return capabilityRecord{}
		}
		if string(section.Name[:]) != ".mdkey\x00\x00" {
			continue
		}
		if found || section.VirtualSize == 0 || section.VirtualSize > capabilityLimit || section.VirtualSize > section.SizeOfRawData || section.PointerToRawData == 0 {
			return capabilityRecord{}
		}
		found = true
		data := make([]byte, section.VirtualSize)
		if _, err := r.ReadAt(data, int64(section.PointerToRawData)); err != nil || data[len(data)-1] != 0 {
			return capabilityRecord{}
		}
		if decodeJSON(bytes.TrimRight(data, "\x00"), &record, true) != nil {
			return capabilityRecord{}
		}
	}
	return record
}

// CheckLaunch says whether to pass the keymap context to the next window.
// Older Qt versions parse the selected profile even when mapping is disabled.
// In that case omit the context for this boot without rewriting the document.
func CheckLaunch(r *root.Root, index int, emulatorExe string) (attach bool, err error) {
	doc, err := read(Path(r, index))
	if err != nil {
		// Qt already handles invalid or unreadable keymaps by leaving mapping off.
		return true, nil
	}
	if doc.SchemaVersion != SchemaVersion {
		return false, nil
	}
	i := findProfile(doc.Profiles, doc.ActiveProfileID)
	if i < 0 {
		return true, nil
	}
	p := doc.Profiles[i]
	if p.usesExtendedKeys() || p.usesCursorSwipe() || p.usesWheelAim() {
		// Classic cannot use features negotiated with the Next window.
		if !doc.Enabled {
			return false, nil
		}
		problem := errs.New(errs.Unsupported, "当前模拟器组件无法执行滑动到鼠标位置")
		if p.usesWheelAim() {
			problem = errs.New(errs.Unsupported, "当前模拟器组件不支持滚轮映射或方向技能")
		} else if p.usesExtendedKeys() {
			problem = errs.New(errs.Unsupported, "当前模拟器组件不支持扩展键位")
		}
		return false, problem.WithAdvice("请更新模拟器组件，或在管理器中停用按键映射或切换方案后再启动")
	}
	if !requiresGuestKey(p) || p.supportsGuestKeys(diskCapabilities(emulatorExe).CanExecuteGuestKey) {
		return true, nil
	}
	if !doc.Enabled {
		return false, nil
	}
	return false, errs.New(errs.Unsupported, "当前模拟器组件无法执行所选按键方案的 Escape 动作").WithAdvice("请更新模拟器组件，或在管理器中停用按键映射或切换方案后再启动")
}

// CheckNextLaunch validates the document before launching and reports
// whether the legacy path is also safe. Profiles using window-specific features
// need the paired callback even when the profile is disabled.
func CheckNextLaunch(r *root.Root, index int) (bool, error) {
	doc, err := read(Path(r, index))
	if err != nil {
		// Do not hand unchecked data to Qt. The two parsers do not
		// necessarily reject the same errors (e.g. duplicate JSON keys).
		// The caller still opens the window and logs the reason.
		return false, err
	}
	i := findProfile(doc.Profiles, doc.ActiveProfileID)
	return doc.SchemaVersion == SchemaVersion && (i < 0 || !requiresWindowFeature(doc.Profiles[i])), nil
}
