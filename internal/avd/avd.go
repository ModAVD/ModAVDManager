// Package avd is the instance files: avd\mas_<i>.ini and avd\mas_<i>.avd\config.ini, plus the per-instance part of
// mas-avd.json. File operations only; nothing here looks at processes or ports (callers pass a busy-port check).
//
// Port of AUTO-MAS app/utils/common/emulator2/avd/instances.py (+ the choices in constants.py). Files must come out
// compatible with AUTO-MAS, with display presets and custom sizes managed here.
package avd

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/regional"
	"modavd/internal/root"
)

// Classic resource options are fixed steps; Next advertises suggestions and inclusive limits.
var (
	MemoryChoicesMB   = []int{3072, 4096, 5120, 6144, 8192}
	CPUChoices        = []int{2, 4, 6}
	ResolutionChoices = []int{1080, 720}
	// DPIChoices are the densities an instance can be given instead of its resolution's (DPIKey; ModAVD/ModAVD#247).
	DPIChoices = []int{160, 240, 280, 320, 400, 480}
	// OrientationChoices: landscape (the default; what AUTO-MAS and MAA expect) or portrait (the same wide canvas, turned).
	OrientationChoices = []string{OrientationLandscape, OrientationPortrait}
	// FPSChoices are the frame rates an instance can have (ModAVD/ModAVD#286): 60 (the default), 30 for games locked
	// at 30 (every frame shown for the same time; at 36 or 45 they alternate one and two refreshes), 15 for idling.
	FPSChoices = []int{60, 30, 15}
)

const (
	OrientationLandscape = "landscape"
	OrientationPortrait  = "portrait"
	// DPIKey is instances.<i>.dpi in mas-avd.json: one of DPIChoices, written as hw.lcd.density before every boot;
	// absent (or anything else) = the resolution's own density (720p 240, 1080p 280), as before it existed.
	DPIKey = "dpi"
)

const (
	DefaultMemoryMB = 6144
	DefaultCPU      = 6
	DefaultFPS      = 60
	// The frame rate (hw.lcd.vsync, the display's refresh rate) is one of FPSChoices (ModAVD/ModAVD#286; 1–60 since
	// ModAVD#180 before that). Any other value from MinFPS up is taken to a step (SnapFPS), above MaxFPS to MaxFPS.
	MinFPS = 1
	MaxFPS = 60
	// AutoDataPartitionGB is the data partition of an instance whose data disk grows by itself (自动扩盘, the default,
	// ModAVD#153): the disk image is sparse, so the host only pays for what the guest writes (64 -> 256 GB took about
	// 1 GB more host disk on 11-11, the new block groups' inode tables), and the guest always has room.
	AutoDataPartitionGB = 256
	// DefaultDataPartitionGB is the size a new instance gets: automatic.
	DefaultDataPartitionGB = AutoDataPartitionGB
	MinDataPartitionGB     = 16
	MaxDataPartitionGB     = 512
	// DataDiskModeKey is instances.<i>.dataDiskMode in mas-avd.json: DataDiskManual for a size the user set, anything
	// else (DataDiskAuto, or absent: instances made before it) automatic. The size itself stays in config.ini
	// (disk.dataPartition.size, read by AUTO-MAS too).
	DataDiskModeKey = "dataDiskMode"
	DataDiskAuto    = "auto"
	DataDiskManual  = "manual"
	// DataEncryptionKey is instances.<i>.dataEncryption. Missing means the
	// legacy/default encrypted userdata path; the only opt-out is "none".
	DataEncryptionKey       = "dataEncryption"
	DataEncryptionEncrypted = "encrypted"
	DataEncryptionNone      = "none"
	// SoundKey is instances.<i>.sound in mas-avd.json: the instance's sound mode (SoundMode, ModAVD/ModAVD#373),
	// "always", "window" or "off". Before #373 it was a boolean (ModAVD/ModAVD#226): true reads as "always", false
	// as "off"; absent (an instance made before new ones got DefaultSound) is "off". The boot reads only this key (SoundModeMeta)
	// and writes config.ini's hw.audioInput / hw.audioOutput to match what that boot gets (ApplySound).
	SoundKey = "sound"
	// BridgeKey is the instance's execution bridge preference; only false opts out.
	BridgeKey = "bridge"
	// The classic preference (including true) is not consent to a Next bridge.
	NextBridgeKey = "nextBridge"
	// New instances default to 1080p. Existing instances are identified by their dimensions.
	DefaultResolution = 1080
	TargetAPI         = "android-34"
	// SystemImageSysdir is the Windows/AUTO-MAS value of image.sysdir.1.
	// Create uses the host platform's system-image directory and path separator.
	SystemImageSysdir = `system-images\android-34\google_apis\x86_64\`
)

// MemoryChoicesFor lists memory presets (suggestions on Next); the classic list
// when the engine is unknown or this host has no description of it.
func MemoryChoicesFor(k engine.Kind) []int {
	if s, _ := engine.For(k); len(s.MemoryChoices) > 0 {
		return s.MemoryChoices
	}
	return MemoryChoicesMB
}

// DefaultMemoryFor is an engine's default memory, DefaultMemoryMB when unknown.
func DefaultMemoryFor(k engine.Kind) int {
	if s, _ := engine.For(k); s.DefaultMemoryMB > 0 {
		return s.DefaultMemoryMB
	}
	return DefaultMemoryMB
}

// ConfigTemplate is config.ini of a new instance before the per-instance keys (AUTO-MAS _CONFIG_TEMPLATE, same
// order). Taken from the tuned mas_p0: landscape, host GPU, no device frame, sound keys hw.audioInput / hw.audioOutput
// set to no (the real switch is -feature -VirtioSndCard; a boot with sound, SoundKey, writes them yes),
// hw.mainKeys=yes (no on-screen
// navigation bar; ModAVD #1).
var ConfigTemplate = [][2]string{
	{"PlayStore.enabled", "no"},
	{"abi.type", "x86_64"},
	{"avd.ini.encoding", "UTF-8"},
	{"disk.cachePartition", "yes"},
	{"disk.cachePartition.size", "66MB"},
	{"fastboot.forceColdBoot", "yes"},
	{"fastboot.forceFastBoot", "no"},
	{"hw.accelerometer", "yes"},
	{"hw.arc", "false"},
	{"hw.audioInput", "no"},
	{"hw.audioOutput", "no"},
	{"hw.battery", "yes"},
	{"hw.camera.back", "none"},
	{"hw.camera.front", "none"},
	{"hw.cpu.arch", "x86_64"},
	{"hw.dPad", "no"},
	{"hw.gps", "no"},
	{"hw.gpu.enabled", "yes"},
	{"hw.gpu.mode", "host"},
	{"hw.gsmModem", "yes"},
	{"hw.gyroscope", "yes"},
	{"hw.initialOrientation", "landscape"},
	{"hw.keyboard", "yes"},
	{"hw.keyboard.lid", "yes"},
	{"hw.lcd.depth", "32"},
	{"hw.lcd.vsync", "60"},
	{"hw.mainKeys", "yes"},
	{"hw.sdCard", "no"},
	{"hw.sensors.orientation", "yes"},
	{"hw.sensors.proximity", "no"},
	{"hw.trackBall", "no"},
	{"hw.useext4", "yes"},
	{"showDeviceFrame", "no"},
	{"tag.display", "Google APIs"},
	{"tag.id", "google_apis"},
	{"target", "android-34"},
	{"vm.heapSize", "192M"},
}

// nextConfigOverrides are the config.ini keys the new engine's template takes
// from a working next instance (ENGINE-DESIGN §2.1) where the classic template
// has another value or no key. New keys land at the end of the template block.
var nextConfigOverrides = [][2]string{
	{"hw.gltransport", "asg"},
	{"PlayStore.enabled", "yes"},
	{"tag.id", "google_apis_playstore"},
	{"tag.display", "Google Play"},
	{"vm.heapSize", "192"},
}

// nextImageTag reads the actual SDK image directory. In particular, the
// editable tag.id and an Android 14 google_apis image cannot retire a guest.
func (in *Instance) nextImageTag() string {
	if in == nil || in.Engine != engine.Next || in.Config == nil {
		return ""
	}
	if in.Engine.Runtime().Process == engine.DarwinNextProcess && imageDirectory(in.Config.Value("image.sysdir.1")) == root.MacOSNextImageDir {
		return "google_apis_playstore"
	}
	return nextImageTag(in.Config)
}

// The image path is also authoritative when checking whether old files can be
// removed: absent metadata must not turn a reference into a classic instance.
func imageDirectory(path string) string {
	return filepath.ToSlash(filepath.Clean(strings.ReplaceAll(path, "\\", "/")))
}

func nextImageTag(cfg *Ini) string {
	dir := imageDirectory(cfg.Value("image.sysdir.1"))
	parts := strings.Split(strings.ToLower(dir), "/")
	n := len(parts)
	if n < 3 || parts[n-3] != "android-37.0" || parts[n-1] != "x86_64" {
		return ""
	}
	return parts[n-2]
}

func (in *Instance) NextPlay() bool   { return in.nextImageTag() == "google_apis_playstore" }
func (in *Instance) LegacyNext() bool { return in.nextImageTag() == "google_apis" }

// nowISO stamps createdAt; a variable so tests can compare with Python byte for byte.
var nowISO = root.NowISO

// ---- ini files -------------------------------------------------------------------------------------------------

// Ini is a flat key=value file in file order. Lines without '=' or with an empty key are dropped on read (AUTO-MAS
// read_ini); keys and values are trimmed.
type Ini struct {
	keys []string
	m    map[string]string
}

func NewIni() *Ini { return &Ini{m: map[string]string{}} }

func (c *Ini) Get(key string) (string, bool) {
	if c == nil {
		return "", false
	}
	v, ok := c.m[key]
	return v, ok
}

func (c *Ini) Value(key string) string { v, _ := c.Get(key); return v } // "" when absent

// Delete removes the key and reports whether it was there.
func (c *Ini) Delete(key string) bool {
	if _, ok := c.Get(key); !ok {
		return false
	}
	delete(c.m, key)
	c.keys = slices.DeleteFunc(c.keys, func(k string) bool { return k == key })
	return true
}

// Set changes the value in place, or appends the key (a Python dict assignment).
func (c *Ini) Set(key, value string) {
	if c.m == nil {
		c.m = map[string]string{}
	}
	if _, ok := c.m[key]; !ok {
		c.keys = append(c.keys, key)
	}
	c.m[key] = value
}

// Keys is a copy of the keys in order.
func (c *Ini) Keys() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.keys...)
}

// Len is the number of keys (0 for nil): AUTO-MAS treats an empty config as unreadable.
func (c *Ini) Len() int {
	if c == nil {
		return 0
	}
	return len(c.keys)
}

// ReadIni reads a file as UTF-8 (invalid bytes replaced). A missing / unreadable file is an error (errs.NotFound /
// errs.Internal).
//
// List reads every config.ini on each status poll, so the read must not get in AUTO-MAS's way: the file is opened
// with delete sharing (root.ReadFileShared), else AUTO-MAS deleting the instance at that moment would stop half-way
// (sharing violation), and it is read in one go and closed, since nothing makes a replace over an open file work
// (write_ini, which does not retry; see root.OpenShared).
func ReadIni(path string) (*Ini, error) {
	data, err := root.ReadFileShared(path)
	if err != nil {
		code, reason := errs.Internal, err.Error()
		switch {
		case errors.Is(err, fs.ErrNotExist):
			code, reason = errs.NotFound, "文件不存在"
		case errors.Is(err, fs.ErrPermission):
			reason = "拒绝访问（可能正被别的程序独占）"
		}
		return nil, errs.Wrap(code, err, fmt.Sprintf("%s 读不出：%s", path, reason))
	}
	return parseIni(data), nil
}

// parseIni is AUTO-MAS read_ini on the bytes: read_text(encoding="utf-8", errors="replace"), splitlines, partition
// at the first '=', strip, skip empty keys. A BOM is not skipped (Python's "utf-8" keeps it in the first key).
func parseIni(data []byte) *Ini {
	keys, values := root.ReadKeyValues(data, true)
	return &Ini{keys: keys, m: values}
}

// Encode is "key=value\n" for every key, in order.
func (c *Ini) Encode() []byte {
	var b bytes.Buffer
	for _, k := range c.Keys() {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(c.m[k])
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// WriteIni writes <path>.modavd-<pid>.tmp then renames it over path. Callers of an instance's files hold its
// root.LockInstanceConfig (one temp name per process is enough then).
//
// The bytes are what AUTO-MAS's Path.write_text(encoding="utf-8") writes on Windows: text mode turns every "\n" into
// "\r\n" (the files in production are CRLF), no BOM. Unlike AUTO-MAS the temp file is flushed before the rename and
// the rename is retried for up to 3 s while the target is open elsewhere (root.ReplaceWithRetry); both only matter
// where AUTO-MAS would leave a damaged file or fail.
//
// Two more differences, both because AUTO-MAS writes the same files without our lock:
//   - The temp name is not AUTO-MAS's <path>.tmp. Both open it truncating with write sharing, so two writers at once
//     would interleave their bytes in one temp file and rename the mix over config.ini.
//   - The parent directory is never created (errs.NotFound when it is missing). An instance deleted meanwhile must not
//     come back as a directory holding only config.ini, which neither tool lists and Create refuses.
func WriteIni(path string, c *Ini) error {
	data := bytes.ReplaceAll(c.Encode(), []byte("\n"), []byte("\r\n"))
	tmp := fmt.Sprintf("%s.modavd-%d.tmp", path, os.Getpid())
	if err := writeFileSync(tmp, data); err != nil {
		os.Remove(tmp)
		if errors.Is(err, fs.ErrNotExist) {
			return errs.Wrap(errs.NotFound, err, "实例文件夹不存在，无法保存设置").WithOutput(fmt.Sprintf("写不了 %s：目录 %s 不存在（实例可能刚被删除）", path,
				filepath.Dir(path)))
		}
		return errs.Wrap(errs.Internal, err, "无法保存新的实例设置").WithOutput(fmt.Sprintf("写 %s 失败：%v", tmp, err))
	}
	if err := root.ReplaceWithRetry(tmp, path); err != nil {
		os.Remove(tmp)
		return errs.Wrap(errs.Internal, err, "无法替换原来的实例设置").WithOutput(fmt.Sprintf("替换 %s 失败：%v", path, err)).
			WithAdvice("可能正被别的程序独占；关掉占用它的程序后再试")
	}
	return nil
}

func writeFileSync(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// ---- instances ---------------------------------------------------------------------------------------------------

// Instance is one mas_<i> found on disk.
type Instance struct {
	StorageUnavailable bool
	StorageRootMoved   bool
	StorageRemoving    bool
	LocalRemovalID     string
	DeletePendingID    string
	Index              int
	Name               string // mas_<i>
	Title              string // avd.ini.displayname, or Name
	Dir                string // <root>\avd\mas_<i>.avd
	Config             *Ini
	// Engine is instances.<i>.engine, read from mas-avd.json: Classic when the
	// key is absent (every instance before it). A key that is there but not a
	// string is Unknown, never Classic; an unknown value is kept as it is.
	// engine.For says whether this host can run it.
	Engine engine.Kind
	// BridgeDisabled is the opt-out from the same snapshot as Engine. An unreadable
	// file keeps the instance listed but must not opt it into a bridge on start.
	BridgeDisabled bool   `json:"-"`
	NextBridge     string `json:"-"`
}

// intOrNone is AUTO-MAS _int_or_none: int(str(raw).strip()); ok=false where Python gets None.
func intOrNone(s string) (int, bool) {
	v, ok := root.PyInt(root.PyStrip(s))
	return int(v), ok
}

// mul1024 is v*1024, ok=false when it does not fit (Python's int would just grow).
func mul1024(v int) (int, bool) {
	if v > (1<<62)/512 || v < -(1<<62)/512 {
		return 0, false
	}
	return v * 1024, true
}

// floorDiv1024 is Python's v // 1024 (rounds toward minus infinity, unlike Go's /).
func floorDiv1024(v int) int {
	q := v / 1024
	if v%1024 != 0 && v < 0 {
		q--
	}
	return q
}

// parseRAMSize is AUTO-MAS parse_memory_mb: "4096" / "4096M" / "4096MB" / "4G" (case-insensitive) -> MB.
func parseRAMSize(raw string) (int, bool) {
	text := strings.ToUpper(root.PyStrip(raw))
	if text == "" {
		return 0, false
	}
	if strings.HasSuffix(text, "G") {
		v, ok := intOrNone(text[:len(text)-1])
		if !ok {
			return 0, false
		}
		return mul1024(v)
	}
	if strings.HasSuffix(text, "M") || strings.HasSuffix(text, "MB") {
		// text.rstrip("B").rstrip("M"): every trailing B, then every trailing M
		return intOrNone(strings.TrimRight(strings.TrimRight(text, "B"), "M"))
	}
	return intOrNone(text)
}

func (in *Instance) MemoryMB() (int, bool) { return parseRAMSize(in.Config.Value("hw.ramSize")) } // 4096 / 4096M / 4096MB / 4G
func (in *Instance) CPU() (int, bool)      { return intOrNone(in.Config.Value("hw.cpu.ncore")) }  // hw.cpu.ncore

// FPS is the requested rate on Next, or the Classic rate snapped to its existing steps.
func (in *Instance) FPS() int {
	fps, _ := in.FPSSetting()
	return fps
}

// FPSSetting also reports if a saved Next value needs repair before boot.
// The numeric default is retained for existing callers and as a suggested repair.
func (in *Instance) FPSSetting() (fps int, invalid bool) {
	if in.Engine == engine.Next {
		fps, err := nextFPSSetting(in.Config.Value("hw.lcd.vsync"))
		return fps, err != nil
	}
	return fpsFor(in.Config), false
}

func nextFPSSetting(raw string) (int, error) {
	if raw == "" {
		return DefaultFPS, nil
	}
	n, err := strconv.Atoi(raw)
	if err == nil && n == 0 {
		return DefaultFPS, nil
	}
	if err != nil || n < MinFPS || n > engine.NextLegacyMaxFPS {
		return DefaultFPS, errs.Newf(errs.InvalidArgument, "帧率只能是 %d–%d 之间的整数", MinFPS, engine.NextLegacyMaxFPS)
	}
	return n, nil
}

func fpsFor(cfg *Ini) int {
	if v, ok := intOrNone(cfg.Value("hw.lcd.vsync")); ok && v >= MinFPS {
		return SnapFPS(v)
	}
	return DefaultFPS
}

// DataPartitionGB is disk.dataPartition.size: 64G / 65536M (M rounded down to whole GB); anything else, "64GB"
// included, is ok=false (AUTO-MAS data_partition_gb).
func (in *Instance) DataPartitionGB() (int, bool) {
	raw := strings.ToUpper(root.PyStrip(in.Config.Value("disk.dataPartition.size")))
	switch {
	case strings.HasSuffix(raw, "G"):
		return intOrNone(raw[:len(raw)-1])
	case strings.HasSuffix(raw, "M"):
		v, ok := intOrNone(raw[:len(raw)-1])
		if !ok {
			return 0, false
		}
		return floorDiv1024(v), true
	}
	return 0, false
}

// DataDiskAutoMeta: the data disk of the instance with metadata meta grows by itself (DataDiskModeKey is not
// DataDiskManual; nil metadata too).
func DataDiskAutoMeta(meta *jsonord.Obj) bool {
	s, _ := meta.Get(DataDiskModeKey).Str()
	return s != DataDiskManual
}

// DataEncryptionMeta returns the persisted mode. Missing or malformed values
// deliberately mean encrypted so older instances keep their old behavior.
func DataEncryptionMeta(meta *jsonord.Obj) string {
	if meta != nil {
		if s, ok := meta.Get(DataEncryptionKey).Str(); ok && s == DataEncryptionNone {
			return DataEncryptionNone
		}
	}
	return DataEncryptionEncrypted
}

// NormalizeDataEncryption accepts the shared HTTP/MCP/CLI spellings. An empty
// result means the historical encrypted default; only none is persisted.
func NormalizeDataEncryption(value string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(value))
	switch v {
	case "", DataEncryptionEncrypted:
		return "", nil
	case DataEncryptionNone:
		return DataEncryptionNone, nil
	default:
		return "", errs.Newf(errs.InvalidArgument, "%s 只能是 %q 或 %q", DataEncryptionKey, DataEncryptionEncrypted, DataEncryptionNone)
	}
}

// AutoDataTarget is the configured target for auto, which never lowers a
// valid larger requested size.
func AutoDataTarget(current int, ok bool) int {
	if ok && current > AutoDataPartitionGB && current <= MaxDataPartitionGB {
		return current
	}
	return AutoDataPartitionGB
}

// BridgeDisabledMeta preserves the default for older instances with no bridge key.
func BridgeDisabledMeta(meta *jsonord.Obj) bool {
	on, ok := meta.Get(BridgeKey).BoolVal()
	return ok && !on
}

// DPIMeta is the density set for the instance with metadata meta (DPIKey), 0 when none is: the resolution's own.
func DPIMeta(meta *jsonord.Obj) int {
	if n, ok := meta.Get(DPIKey).Int(); ok && slices.Contains(DPIChoices, int(n)) {
		return int(n)
	}
	return 0
}

// Display returns the size and density the instance will boot with (after DisplayChanges) when its metadata sets
// density dpi (DPIMeta; 0 = the resolution's).
func (in *Instance) Display(dpi int) (width, height, density int) {
	ch := DisplayChanges(in.Config, dpi)
	width, _ = strconv.Atoi(ch[0][1])
	height, _ = strconv.Atoi(ch[1][1])
	density, _ = strconv.Atoi(ch[2][1])
	return width, height, density
}

// Orientation is the instance's display orientation, config.ini's hw.initialOrientation (as the emulator reads it:
// portrait or landscape, case-insensitive). Without either (no key, "natural") the emulator takes the size's natural
// orientation: portrait when the height is larger.
func (in *Instance) Orientation() string { return orientationFor(in.Config) }

func orientationFor(cfg *Ini) string {
	v, _ := cfg.Get("hw.initialOrientation")
	for _, o := range OrientationChoices {
		if strings.EqualFold(strings.TrimSpace(v), o) {
			return o
		}
	}
	w, _ := intOrNone(cfg.Value("hw.lcd.width"))
	h, _ := intOrNone(cfg.Value("hw.lcd.height"))
	if h > w {
		return OrientationPortrait
	}
	return OrientationLandscape
}

func IniPath(r *root.Root, i int) string    { return filepath.Join(r.AvdHome(), root.AvdName(i)+".ini") } // <root>\avd\mas_<i>.ini
func Dir(r *root.Root, i int) string        { return r.InstanceDir(i) }
func ConfigPath(r *root.Root, i int) string { return filepath.Join(Dir(r, i), "config.ini") } // <root>\avd\mas_<i>.avd\config.ini

// indexOfIniName matches AUTO-MAS's glob "mas_*.ini" (case-insensitive, as pathlib globs on Windows) and its
// stem[len("mas_"):].isdecimal() check: "mas_3.ini" and "MAS_03.INI" are both index 3. Only ASCII digits are taken
// (Python's isdecimal also takes other scripts' digits, which no tool writes).
func indexOfIniName(name string) (int, bool) {
	const prefix, suffix = root.AvdNamePrefix, ".ini"
	if len(name) <= len(prefix)+len(suffix) ||
		!asciiEqualFold(name[:len(prefix)], prefix) || !asciiEqualFold(name[len(name)-len(suffix):], suffix) {
		return 0, false
	}
	digits := name[len(prefix) : len(name)-len(suffix)]
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil
}

// asciiEqualFold compares ignoring ASCII case only (strings.EqualFold would also match "ſ" with "s", which
// Windows' and Python's case folding do not).
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

func isRegularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// List scans avd\mas_<digits>.ini that have a config.ini, sorted by index.
// Unavailable external registrations also appear for recovery, including
// interrupted copies that never got as far as writing an INI. No avd dir = empty list.
//
// Like AUTO-MAS list_instances: any number counts (also 5 or 12, which no tool creates), and an unreadable
// config.ini still lists the instance, with an empty config. An avd directory that exists but cannot be listed is
// an error here (AUTO-MAS's glob would silently find nothing).
func List(r *root.Root) ([]*Instance, error) {
	return listInstances(r, nil, false)
}

// ListForStatus also includes recovery cards for registered, empty local
// directories. Do not offer them to callers looking for usable instances.
func ListForStatus(r *root.Root) ([]*Instance, error) {
	return listInstances(r, nil, true)
}

// Get and List recognize the same registrations, including noncanonical INI
// names. For a single slot, skip other storage roots and config files.
func listInstances(r *root.Root, only *int, includeLocalRemoval bool) ([]*Instance, error) {
	home := r.AvdHome()
	if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
		return []*Instance{}, nil
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法读取实例文件夹").WithOutput(fmt.Sprintf("读不了实例目录 %s：%v", home, err))
	}
	// One metadata snapshot for the whole list: an unreadable mas-avd.json reads
	// as no metadata (every instance classic), and it never hides an instance.
	metadata, metaErr := r.ReadMetadata()
	instancesMeta := metadata.Obj().Get("instances").Obj()
	// Record-only slots must not turn a partial copy into a bootable instance.
	registered := map[int]bool{}
	for _, e := range entries {
		i, hasINI := indexOfIniName(e.Name())
		if !hasINI {
			var ok bool
			if i, ok = root.StorageRecordIndex(e.Name()); !ok {
				continue
			}
		}
		if only != nil && i != *only {
			continue
		}
		registered[i] = registered[i] || hasINI
	}
	out := make([]*Instance, 0, len(registered))
	for i, hasINI := range registered {
		dir, storageErr := r.ResolveInstanceDir(i)
		if storageErr != nil {
			name := root.AvdName(i)
			reason := errs.DetailsOf(storageErr)[errs.Reason]
			out = append(out, &Instance{Index: i, Name: name, Title: name, Dir: r.InstanceDir(i), Engine: engine.Next, Config: NewIni(),
				StorageUnavailable: true, StorageRootMoved: reason == "storage_root_moved", StorageRemoving: reason == "storage_removing"})
			continue
		}
		if id, pendingErr := r.DeletePendingID(i, dir); id != "" || pendingErr != nil {
			name := root.AvdName(i)
			kind, _ := engine.Of(instancesMeta.Get(strconv.Itoa(i)).Obj())
			out = append(out, &Instance{Index: i, Name: name, Title: name, Dir: dir, Engine: kind, Config: NewIni(),
				StorageUnavailable: true, StorageRemoving: id != "", DeletePendingID: id})
			continue
		}
		if !hasINI {
			continue
		}
		cfgPath := filepath.Join(dir, "config.ini")
		if !isRegularFile(cfgPath) {
			if includeLocalRemoval && dir == r.DefaultInstanceDir(i) && metaErr == nil {
				if id := r.LocalRemovalID(i); id != "" {
					name := root.AvdName(i)
					kind, _ := engine.Of(instancesMeta.Get(strconv.Itoa(i)).Obj())
					out = append(out, &Instance{Index: i, Name: name, Title: name, Dir: dir, Engine: kind, Config: NewIni(),
						StorageUnavailable: true, StorageRemoving: true, LocalRemovalID: id})
				}
			}
			continue
		}
		cfg, err := ReadIni(cfgPath)
		if err != nil {
			cfg = NewIni() // read_ini: unreadable = {}
		}
		showPinnedSize(cfg, dir)
		name := root.AvdName(i)
		title := cfg.Value("avd.ini.displayname")
		if title == "" {
			title = name
		}
		meta := instancesMeta.Get(strconv.Itoa(i)).Obj()
		eng, _ := engine.Of(meta)
		var nextBridge string
		if eng == engine.Next && metaErr == nil {
			nextBridge, _ = meta.Get(NextBridgeKey).Str()
		}
		out = append(out, &Instance{Index: i, Name: name, Title: title, Dir: dir, Config: cfg, Engine: eng,
			BridgeDisabled: metaErr != nil || BridgeDisabledMeta(meta), NextBridge: nextBridge})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Index < out[b].Index })
	return out, nil
}

// LegacyImageUsers is the strict counterpart of List for component cleanup.
// Include orphaned .avd directories as well as .ini registrations. Missing,
// incomplete or unreadable instance state is not proof that an image is unused.
func LegacyImageUsers(r *root.Root) ([]int, error) {
	if fi, err := os.Lstat(r.MetadataPath()); !errors.Is(err, fs.ErrNotExist) && (err != nil || !fi.Mode().IsRegular()) {
		return nil, errs.New(errs.MetadataUnreadable, "无法确认实例引用的系统镜像，请检查 mas-avd.json")
	}
	meta, err := r.ReadMetadata()
	if err != nil {
		return nil, err
	}
	instances := meta.Obj().Get("instances")
	if instances != nil && instances.Kind() != jsonord.Object {
		return nil, errs.New(errs.MetadataUnreadable, "无法确认实例引用的系统镜像，请检查 mas-avd.json")
	}
	home := r.AvdHome()
	var entries []os.DirEntry
	if fi, statErr := os.Lstat(home); !errors.Is(statErr, fs.ErrNotExist) {
		if statErr != nil || !fi.IsDir() || fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil, errs.Newf(errs.NotReady, "无法确认实例目录，请检查 %s", home)
		}
		entries, err = os.ReadDir(home)
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法读取实例文件夹").WithOutput(fmt.Sprintf("读不了实例目录 %s：%v", home, err))
		}
	}
	indices := map[int]bool{}
	for _, key := range instances.Obj().Keys() {
		entry := instances.Obj().Get(key)
		kind, known := engine.Of(entry.Obj())
		if entry.Kind() != jsonord.Object || !known {
			return nil, errs.New(errs.MetadataUnreadable, "无法确认实例引用的系统镜像，请检查 mas-avd.json")
		}
		if kind == engine.Next {
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || key != strconv.Itoa(i) {
				return nil, errs.New(errs.MetadataUnreadable, "无法确认实例引用的系统镜像，请检查 mas-avd.json")
			}
			indices[i] = true
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		ext := filepath.Ext(name)
		isDirName := strings.EqualFold(ext, ".avd")
		if isDirName {
			name = strings.TrimSuffix(name, ext) + ".ini"
		}
		if i, ok := indexOfIniName(name); ok {
			// A second name like mas_01.avd must not be silently folded
			// into mas_1.avd: those could hold two different configs.
			if isDirName && !strings.EqualFold(entry.Name(), root.AvdName(i)+".avd") {
				return nil, errs.Newf(errs.NotReady, "无法确认实例目录，请检查 %s", home)
			}
			indices[i] = true
		}
	}
	users := []int{}
	for i := range indices {
		entry := instances.Obj().Get(strconv.Itoa(i))
		kind, _ := engine.Of(entry.Obj())
		if dir, err := os.Lstat(Dir(r, i)); err != nil || !dir.IsDir() || dir.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil, errs.Newf(errs.NotReady, "无法确认实例目录，请检查 %s", Dir(r, i))
		}
		if file, err := os.Lstat(ConfigPath(r, i)); err != nil || !file.Mode().IsRegular() {
			return nil, errs.Newf(errs.NotReady, "无法确认实例 %d 使用的系统镜像，请检查 config.ini", i)
		}
		cfg, err := ReadIni(ConfigPath(r, i))
		if err != nil {
			return nil, err
		}
		tag := nextImageTag(cfg)
		switch {
		case tag == "google_apis":
			users = append(users, i)
		case tag == "google_apis_playstore":
			// The current image does not depend on either legacy component.
		default:
			dir := imageDirectory(cfg.Value("image.sysdir.1"))
			if kind == engine.Next || (!strings.EqualFold(dir, imageDirectory(root.SystemImageDir)) &&
				!strings.EqualFold(dir, root.MacOSSystemImageDir)) {
				return nil, errs.Newf(errs.NotReady, "无法确认实例 %d 使用的系统镜像，请检查 config.ini", i)
			}
		}
	}
	sort.Ints(users)
	return users, nil
}

// Get is one instance; errs.NotFound when it does not exist. It is List's entry for i, so it finds exactly what
// AUTO-MAS's _instance finds.
func Get(r *root.Root, i int) (*Instance, error) {
	list, err := listInstances(r, &i, false)
	if err != nil {
		return nil, err
	}
	for _, in := range list {
		if in.Index == i {
			if in.StorageUnavailable {
				if in.DeletePendingID != "" {
					return nil, root.StorageRemovingError(i)
				}
				if _, err := r.ResolveInstanceDir(i); err != nil {
					return nil, err
				}
				return nil, errs.Newf(errs.NotReady, "实例 %d 的登记路径与存放目录不符", i)
			}
			return in, nil
		}
	}
	return nil, notFound(i)
}

func notFound(i int) error { return errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i) }

// lockInstance takes root.LockInstanceConfig of i. noDir: the avd directory does not exist (no lock taken, nothing on
// disk to guard); err is nil then.
func lockInstance(r *root.Root, i int) (l *root.InstanceLock, noDir bool, err error) {
	l, err = r.LockInstanceConfig(i)
	if errs.CodeOf(err) == errs.NotFound {
		return nil, true, nil
	}
	return l, false, err
}

// ---- options -----------------------------------------------------------------------------------------------------

// ParseMemoryMB accepts user input "4096", "4096M", "4096MB", "4G", "4GB" (case-insensitive) and returns MB.
// Validation against MemoryChoicesMB is separate.
func ParseMemoryMB(s string) (int, error) {
	bad := errs.Newf(errs.InvalidArgument, "内存要写成 6144、6144M 或 6G，收到「%s」", s)
	t := strings.ToUpper(strings.TrimSpace(s))
	gb := false
	switch {
	case strings.HasSuffix(t, "GB"):
		t, gb = t[:len(t)-2], true
	case strings.HasSuffix(t, "G"):
		t, gb = t[:len(t)-1], true
	case strings.HasSuffix(t, "MB"):
		t = t[:len(t)-2]
	case strings.HasSuffix(t, "M"):
		t = t[:len(t)-1]
	}
	t = strings.TrimSpace(t)
	// at most 7 digits: no overflow below, and nothing near that size is a memory choice anyway
	if t == "" || len(t) > 7 {
		return 0, bad
	}
	for i := 0; i < len(t); i++ {
		if t[i] < '0' || t[i] > '9' {
			return 0, bad
		}
	}
	n, _ := strconv.Atoi(t)
	if gb {
		n *= 1024
	}
	return n, nil
}

// MemoryFor reports the memory passed at boot. Old "auto by game" instances
// without an explicit value use their engine's default.
func MemoryFor(r *root.Root, i int) int {
	return MemoryForMeta(r.InstanceMeta(i))
}

// NextMemoryMB keeps an explicit memory setting visible even when an edited
// or copied instance is out of range. Missing means default; malformed means
// zero, which launch validation rejects instead of silently allocating 6 GB.
func NextMemoryMB(meta *jsonord.Obj) int {
	if v := meta.Get("memoryMb"); v != nil {
		n, _ := v.Int()
		return int(n)
	}
	return DefaultMemoryFor(engine.Next)
}

// MemoryForMeta reads the memory setting from one instance record.
// Classic preserves AUTO-MAS memory_for: only integer literals from its presets.
func MemoryForMeta(meta *jsonord.Obj) int {
	kind, _ := engine.Of(meta)
	if kind == engine.Next {
		return NextMemoryMB(meta)
	}
	if n, ok := meta.Get("memoryMb").Int(); ok && slices.Contains(MemoryChoicesFor(kind), int(n)) {
		return int(n)
	}
	return DefaultMemoryFor(kind)
}

func joinInts(values []int, format string, div int) string {
	parts := make([]string, len(values))
	for k, v := range values {
		parts[k] = fmt.Sprintf(format, v/div)
	}
	return strings.Join(parts, " / ")
}

// ValidateOptions applies defaults to nil and checks the steps; errs.InvalidArgument with the AUTO-MAS wording.
// It is the classic engine's; other engines use ValidateOptionsFor.
func ValidateOptions(memoryMB, cpu, dataGB *int) (int, int, int, error) {
	return ValidateOptionsFor(engine.Classic, memoryMB, cpu, dataGB)
}

// ValidateOptionsFor uses the resource limits and defaults of
// engine k (the classic ones for an engine this host does not describe).
func ValidateOptionsFor(k engine.Kind, memoryMB, cpu, dataGB *int) (int, int, int, error) {
	memory, cores, data := DefaultMemoryFor(k), DefaultCPU, DefaultDataPartitionGB
	if memoryMB != nil {
		memory = *memoryMB
	}
	if cpu != nil {
		cores = *cpu
	}
	if dataGB != nil {
		data = *dataGB
	}
	if k == engine.Next {
		if memory < engine.NextMinMemoryMB || memory > engine.NextMaxMemoryMB {
			return 0, 0, 0, errs.Newf(errs.InvalidArgument, "内存只能是 %d–%d MB 之间的整数", engine.NextMinMemoryMB, engine.NextMaxMemoryMB)
		}
		if cpu := engine.NextCPURange(k.Runtime().Process); cores < cpu.Min || cores > cpu.Max {
			return 0, 0, 0, errs.Newf(errs.InvalidArgument, "CPU 核数只能是 %d–%d 之间的整数", cpu.Min, cpu.Max)
		}
	} else {
		if choices := MemoryChoicesFor(k); !slices.Contains(choices, memory) {
			return 0, 0, 0, errs.New(errs.InvalidArgument, "ModAVD 的内存只能选 "+joinInts(choices, "%d GB", 1024))
		}
		if !slices.Contains(CPUChoices, cores) {
			return 0, 0, 0, errs.New(errs.InvalidArgument, "ModAVD 的 CPU 核数只能选 "+joinInts(CPUChoices, "%d", 1))
		}
	}
	if data < MinDataPartitionGB || data > MaxDataPartitionGB {
		return 0, 0, 0, errs.Newf(errs.InvalidArgument, "数据盘上限只能在 %d–%d GB 之间", MinDataPartitionGB,
			MaxDataPartitionGB)
	}
	return memory, cores, data, nil
}

// SnapFPS is the step of FPSChoices a frame rate of at least MinFPS falls to (ModAVD/ModAVD#286): down to the nearest
// step (31–59 -> 30, 16–29 -> 15), 1–14 up to 15, above MaxFPS MaxFPS.
func SnapFPS(v int) int {
	switch {
	case v >= 60:
		return 60
	case v >= 30:
		return 30
	}
	return 15
}

// FPSAdjusted is the note said when a frame rate was moved to a step: "帧率 36 已调整为 30（只有 15 / 30 / 60 三档）".
func FPSAdjusted(from, to int) string {
	return fmt.Sprintf("帧率 %d 已调整为 %d（只有 15 / 30 / 60 三档）", from, to)
}

// ValidateFPS: nil means DefaultFPS; below MinFPS is errs.InvalidArgument; any other value is taken to its step
// (SnapFPS) without an error, so a tool that still writes another frame rate keeps working. adjusted: the value given
// was not one of FPSChoices.
func ValidateFPS(fps *int) (value int, adjusted bool, err error) {
	value = DefaultFPS
	if fps != nil {
		value = *fps
	}
	if value < MinFPS {
		return 0, false, errs.Newf(errs.InvalidArgument, "帧率只能是 15、30 或 60")
	}
	snapped := SnapFPS(value)
	return snapped, snapped != value, nil
}

// ValidateFPSFor preserves the Classic adjustment contract. Next never snaps.
func ValidateFPSFor(k engine.Kind, fps *int) (int, bool, error) {
	if k != engine.Next {
		return ValidateFPS(fps)
	}
	if fps == nil {
		return DefaultFPS, false, nil
	}
	if !slices.Contains(engine.NextFPSChoices, *fps) {
		return 0, false, errs.Newf(errs.InvalidArgument, "请选择支持的刷新率（Hz）：%v", engine.NextFPSChoices)
	}
	return *fps, false, nil
}

// CheckNextResources validates explicit CPU and memory settings before launch,
// without rewriting them. A saved refresh rate that is not usable (FPSSetting
// reports it as invalid) does not stop the boot: it runs at DefaultFPS and the
// settings page asks for a repair. The authoritative memory is the -memory arg.
func (in *Instance) CheckNextResources(memoryMB int) error {
	var cpu *int
	if raw := in.Config.Value("hw.cpu.ncore"); raw != "" {
		n, _ := strconv.Atoi(raw)
		cpu = &n
	}
	_, _, _, err := ValidateOptionsFor(engine.Next, &memoryMB, cpu, nil)
	return err
}

// ValidateResolution defaults new instances to 1080p; DPI is part of the preset.
func ValidateResolution(resolution *int) (int, error) {
	value := DefaultResolution
	if resolution != nil {
		value = *resolution
	}
	if !slices.Contains(ResolutionChoices, value) {
		return 0, errs.New(errs.InvalidArgument, "分辨率只能选 1080 或 720")
	}
	return value, nil
}

// DisplaySize is the unrotated canvas. Portrait is an independent setting.
type DisplaySize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

const (
	MinDisplayEdge = instsettings.MinDisplayEdge
	MaxDisplayEdge = instsettings.MaxDisplayEdge
)

func (s DisplaySize) Valid() bool { return instsettings.ValidResolution(s.Width, s.Height) }

// Preset preserves the numeric API. Zero denotes a custom size, never a request for a preset.
func (s DisplaySize) Preset() int {
	switch s {
	case DisplaySize{1920, 1080}:
		return 1080
	case DisplaySize{1280, 720}:
		return 720
	}
	return 0
}

func (s DisplaySize) String() string { return instsettings.FormatResolution(s.Width, s.Height) }

// DisplayRequest keeps missing width/height distinct from omitted display settings.
func DisplayRequest(preset, width, height *int) (*DisplaySize, error) {
	if width == nil && height == nil {
		return nil, nil
	}
	if width == nil || height == nil {
		return nil, errs.New(errs.InvalidArgument, "请同时指定分辨率的宽度和高度")
	}
	size := DisplaySize{*width, *height}
	if _, err := ValidateDisplay(preset, &size); err != nil {
		return nil, err
	}
	return &size, nil
}

// ValidateDisplay returns a preset or zero when size supplies the dimensions.
func ValidateDisplay(preset *int, size *DisplaySize) (int, error) {
	if size == nil {
		return ValidateResolution(preset)
	}
	if preset != nil {
		return 0, errs.New(errs.InvalidArgument, "分辨率预设和自定义宽高只能选一种")
	}
	if !size.Valid() {
		return 0, errs.New(errs.InvalidArgument, "宽高须为 160 到 4096 的偶数，宽度不能小于高度。竖屏请修改方向")
	}
	return 0, nil
}

// ValidateDPI takes 0 (the resolution's own density) or one of DPIChoices.
func ValidateDPI(dpi int) error {
	if dpi != 0 && !slices.Contains(DPIChoices, dpi) {
		return errs.Newf(errs.InvalidArgument, "DPI 只能选 %s，或 0（跟随分辨率）", joinInts(DPIChoices, "%d", 1))
	}
	return nil
}

// ValidateOrientation takes "landscape" or "portrait" ("" = landscape).
func ValidateOrientation(orientation string) (string, error) {
	if orientation == "" {
		return OrientationLandscape, nil
	}
	if !slices.Contains(OrientationChoices, orientation) {
		return "", errs.New(errs.InvalidArgument, "方向只能选 landscape（横屏）或 portrait（竖屏）")
	}
	return orientation, nil
}

// isLineBreak is every character str.splitlines() splits at: a title holding one would break config.ini apart.
func isLineBreak(r rune) bool {
	switch r {
	case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

// validateTitle refuses line breaks (AUTO-MAS does not check; its UI cannot type them, a command line can).
func validateTitle(title string) error {
	if strings.ContainsFunc(title, isLineBreak) {
		return errs.New(errs.InvalidArgument, "实例标题不能包含换行")
	}
	return nil
}

// ---- create / update / delete ------------------------------------------------------------------------------------

// StockInstallerKey records that a new instance should keep Android's stock installer.
const StockInstallerKey = "stockInstaller"

// ClassicCreationRetired is the refusal of every entry point that would make
// another Android 14 instance (create, clone) or download its image.
const ClassicCreationRetired = "不再支持新建安卓 14 实例，已有的安卓 14 实例照常能用"

// NewInstanceSpec applies the host default only to new instances.
func NewInstanceSpec(k engine.Kind) (engine.Spec, error) {
	spec, reason := engine.HostPolicy().Select(k)
	return checkedEngineSpec(k, spec, reason)
}

const LinuxNextOnly = "Linux 仅支持 Android 17（API 37）Google Play x86_64 实例"

// VisibleOnHost applies the same image policy to the list, lookup and boot.
// A Next-only host must not claim a foreign package or a legacy image.
func (in *Instance) VisibleOnHost() bool {
	if !engine.NextOnlyHost() {
		return true
	}
	p := root.CurrentPlatform()
	return in != nil && in.Engine == engine.Next && in.Config != nil &&
		in.Config.Value("target") == p.TargetAPI &&
		filepath.Clean(in.Config.Value("image.sysdir.1")) == p.SystemImageDir &&
		in.Config.Value("trampoline.force_version") == ""
}

// CreateSpec resolves low-level SDK creation. CLI, GUI and MCP apply
// NewInstanceSpec first, including the Windows policy for new instances.
func CreateSpec(k engine.Kind) (engine.Spec, error) {
	if k == "" {
		k = engine.Kind(root.CurrentPlatform().SDKEngine())
	}
	return EngineSpec(k)
}

// EngineSpec checks an engine choice for an existing instance: a known engine,
// allowed by the preview mechanism (ENGINE-DESIGN §7.8; no engine is behind it
// in this version) and runnable on this host. It returns the engine's
// description so callers write the same values.
func EngineSpec(k engine.Kind) (engine.Spec, error) {
	spec, reason := engine.HostPolicy().Check(k)
	return checkedEngineSpec(k, spec, reason)
}

func checkedEngineSpec(k engine.Kind, spec engine.Spec, reason engine.Refusal) (engine.Spec, error) {
	switch reason {
	case engine.Allowed:
		return spec, nil
	case engine.CreationRetired:
		return engine.Spec{}, errs.New(errs.Usage, ClassicCreationRetired)
	case engine.UnknownEngine:
		return engine.Spec{}, errs.Newf(errs.InvalidArgument, "未知引擎 %q（只能是 classic 或 next）", k)
	case engine.PreviewDisabled:
		return spec, errs.New(errs.Unsupported, "这个引擎还是预览功能，还没有打开").
			WithAdvice("设置环境变量 " + engine.PreviewEnv + "=1 后再试")
	}
	if engine.NextOnlyHost() {
		return spec, errs.New(errs.Unsupported, NextOnlyAdvice())
	}
	return spec, errs.Newf(errs.Unsupported, "这台电脑上跑不了%s（新引擎第一版只支持 Windows）", spec.Name)
}

// requireNextParts refuses a create whose new engine or system image is not
// ready (ENGINE-DESIGN §7.16): the image is fetched with components fetch
// --engine next, the engine itself only comes with the ModAVD package. Each
// missing part gets its own advice.
func requireNextParts(r *root.Root, spec engine.Spec) error {
	var missing []string
	if fi, err := os.Stat(filepath.Join(r.RuntimeSDK(), spec.ImageSysdir)); err != nil || !fi.IsDir() {
		missing = append(missing, root.NextSystemImageName)
	}
	if !r.EmulatorPresentFor(root.NextEngineName) {
		missing = append(missing, root.EmulatorName)
	} else if ok, _ := r.EmulatorSelfBuiltFor(root.NextEngineName); !ok {
		missing = append(missing, root.EmulatorName)
	}
	if len(missing) == 0 {
		return nil
	}
	return r.MissingErrorFor(root.NextEngineName, missing)
}

type CreateOptions struct {
	StorageDir string
	// RegisterStorage binds a freshly created external directory and returns
	// its rollback. The manager supplies it only for external storage.
	RegisterStorage func(index int, dir string) (rollback func() error, err error)
	// Engine is the instance's engine: "" (or Classic) is the classic engine,
	// Next the new one. It is fixed for the instance's life.
	Engine          engine.Kind
	StockInstaller  bool
	Regional        *regional.Settings // already resolved by emu; stored before the instance becomes visible
	Title           string             // "" = the AVD name
	MemoryMB        int
	CPU             int
	DataPartitionGB int
	FPS             int
	Resolution      int // 0 = DefaultResolution unless Size is set
	Size            *DisplaySize
	DPI             int    // 0 = the resolution's density; else one of DPIChoices (DPIKey)
	Orientation     string // "" = landscape; OrientationChoices
	// DataDiskManual: DataPartitionGB is a size the user chose (dataDiskMode manual); otherwise the data disk grows by
	// itself (dataDiskMode auto; the caller passes AutoDataPartitionGB).
	DataDiskManual bool
	// DataEncryption is empty for the default encrypted userdata, or "none"
	// for a new Windows Next Play instance with plaintext /data.
	DataEncryption string
	// DataEncryptionAuto: the caller did not choose. A supported combination (see ValidateDataEncryption) then
	// gets "none"; any other keeps encrypted without an error. Ignored when DataEncryption is "none"; an explicit
	// "encrypted" is DataEncryption "" with Auto false.
	DataEncryptionAuto bool
	// Creating also sets instances.<i>.creationState = "creating" (emu's create setup), in the same write as the other
	// keys: the instance is never listed without it.
	Creating bool
}

// ConfigForArchivedInstance builds a host-local configuration, accepting an existing Next
// refresh rate that is valid for boot even if it is no longer offered for new instances.
func ConfigForArchivedInstance(i int, spec engine.Spec, opt CreateOptions) (*Ini, error) {
	return configForNewInstance(i, spec, &opt, true)
}

func configForNewInstance(i int, spec engine.Spec, opt *CreateOptions, saved bool) (*Ini, error) {
	memory, cpu, dataGB, err := ValidateOptionsFor(spec.Kind, &opt.MemoryMB, &opt.CPU, &opt.DataPartitionGB)
	if err != nil {
		return nil, err
	}
	var fps int
	if saved && spec.Kind == engine.Next {
		fps, err = nextFPSSetting(strconv.Itoa(opt.FPS))
	} else {
		fps, _, err = ValidateFPSFor(spec.Kind, &opt.FPS)
	}
	if err != nil {
		return nil, err
	}
	var resolutionArg *int
	if opt.Resolution != 0 {
		resolutionArg = &opt.Resolution
	}
	resolution, err := ValidateDisplay(resolutionArg, opt.Size)
	if err != nil {
		return nil, err
	}
	if err := ValidateDPI(opt.DPI); err != nil {
		return nil, err
	}
	orientation, err := ValidateOrientation(opt.Orientation)
	if err != nil {
		return nil, err
	}
	display := displayChanges(nil, resolution, orientation, opt.DPI, opt.Size)
	if err := validateTitle(opt.Title); err != nil {
		return nil, err
	}
	name := root.AvdName(i)
	title := opt.Title
	if title == "" {
		title = name
	}
	cfg := baseCreateConfig(spec)
	if opt.DataEncryption, err = resolveDataEncryption(spec.Kind, cfg, opt.DataEncryption, opt.DataEncryptionAuto, root.CurrentPlatform().Windows()); err != nil {
		return nil, err
	}
	// in the template's place (landscape there): the emulator turns its window when this and the size disagree
	cfg.Set(display[4][0], display[4][1])
	if len(spec.ConfigKeys) > 0 {
		keys := make([]string, 0, len(spec.ConfigKeys))
		for k := range spec.ConfigKeys {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cfg.Set(k, spec.ConfigKeys[k])
		}
	}
	ramSize := strconv.Itoa(memory)
	if spec.Launch == engine.LaunchSDK {
		ramSize += "M" // the new engine reads a plain number (ENGINE-DESIGN §2.1)
	}
	for _, kv := range [][2]string{
		{"avd.id", name},
		{"avd.name", name},
		{"avd.ini.displayname", title},
		{"disk.dataPartition.size", strconv.Itoa(dataGB) + "G"},
		{"hw.cpu.ncore", strconv.Itoa(cpu)},
		{"hw.ramSize", ramSize},
		{"hw.lcd.width", display[0][1]},
		{"hw.lcd.height", display[1][1]},
		{"hw.lcd.density", display[2][1]},
		{"hw.lcd.vsync", strconv.Itoa(fps)},
		{"image.sysdir.1", spec.ImageSysdir},
	} {
		cfg.Set(kv[0], kv[1])
	}
	return cfg, nil
}

// Create writes mas_<i>.ini and mas_<i>.avd\config.ini exactly like AUTO-MAS create_instance_files (template +
// avd.id, avd.name, avd.ini.displayname, disk.dataPartition.size=<n>G, hw.cpu.ncore, hw.ramSize=<n>M (the new engine: a plain
// <n>), hw.lcd.width,
// hw.lcd.height, hw.lcd.density, hw.lcd.vsync, image.sysdir.1 appended in that order; the .ini holds
// avd.ini.encoding, path=<absolute dir>, path.rel=avd\mas_<i>.avd, target) and sets instances.<i> = memoryMb,
// initialized=false, createdAt (local ISO seconds). Options must already be validated. errs.InvalidArgument for a
// bad index, errs.AlreadyExists when the .ini or the directory exists.
//
// "Appended" is a dict update: hw.lcd.vsync is already in the template, so it keeps its place there. The options are
// checked again anyway (same rules as ValidateOptions / ValidateFPS; zero values fail). Before writing anything
// mas-avd.json must be readable, and when it cannot be updated (or the .ini written after it fails) the new files
// are removed again, so a failed Create leaves nothing behind (AUTO-MAS would keep the files, or overwrite an
// unreadable mas-avd.json).
func Create(r *root.Root, i int, opt CreateOptions) (*Instance, error) {
	if !root.ValidIndex(i) {
		return nil, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
	}
	spec, err := CreateSpec(opt.Engine)
	if err != nil {
		return nil, err
	}
	if opt.DataEncryption, err = NormalizeDataEncryption(opt.DataEncryption); err != nil {
		return nil, err
	}
	cfg, err := configForNewInstance(i, spec, &opt, false)
	if err != nil {
		return nil, err
	}
	memory, _ := (&Instance{Config: cfg}).MemoryMB()
	title := cfg.Value("avd.ini.displayname")
	name := root.AvdName(i)
	dir, iniPath := r.DefaultInstanceDir(i), IniPath(r, i)
	if pathExists(iniPath) || pathExists(dir) || pathExists(r.StorageRecord(i)) {
		return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", name)
	}
	if _, err := r.ReadMetadata(); err != nil {
		return nil, err
	}
	external := opt.StorageDir != ""
	if external {
		if !spec.Features.StorageDir {
			return nil, errs.New(errs.Unsupported, "只有 Windows 新引擎支持选择实例存放目录")
		}
		if opt.RegisterStorage == nil {
			return nil, fs.ErrInvalid
		}
		parent, err := r.StorageParent(opt.StorageDir)
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(parent, name+".avd")
	}
	if spec.Setup == engine.SetupModules {
		if err := requireNextParts(r, spec); err != nil {
			return nil, err
		}
	}

	ini := NewIni()
	ini.Set("avd.ini.encoding", "UTF-8")
	ini.Set("path", dir)
	if !external {
		ini.Set("path.rel", filepath.Join(root.AvdDir, name+".avd"))
	} else {
		ini.Set(root.ExternalStorageKey, "true")
	}
	ini.Set("target", spec.TargetAPI)

	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建用于存放实例的文件夹").WithOutput(fmt.Sprintf("建不了目录 %s：%v", r.AvdHome(), err))
	}
	// Held until instances.<i> is written: an update or delete of the same index waits for the whole instance.
	l, err := r.LockInstanceConfig(i)
	if err != nil {
		return nil, err
	}
	defer l.Unlock()
	if pathExists(iniPath) || pathExists(r.StorageRecord(i)) || pathExists(r.DefaultInstanceDir(i)) {
		return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", name)
	}
	// Mkdir, not MkdirAll: a second creator racing for the same index loses here instead of sharing the directory.
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", name)
		}
		return nil, errs.Wrap(errs.Internal, err, "无法创建此实例的文件夹").WithOutput(fmt.Sprintf("建不了目录 %s：%v", dir, err))
	}
	var undoStorage func() error
	if external {
		undoStorage, err = opt.RegisterStorage(i, dir)
		if err != nil {
			os.Remove(dir)
			return nil, err
		}
	}
	rollback := func(cause error) error {
		if external {
			if left := undoStorage(); left != nil {
				return errors.Join(cause, left)
			}
		} else {
			RemoveTree(dir)
			os.Remove(iniPath)
		}
		return cause
	}
	if err := WriteIni(filepath.Join(dir, "config.ini"), cfg); err != nil {
		return nil, rollback(err)
	}
	opt.Engine = spec.Kind
	if err := SaveNewSize(dir, opt); err != nil {
		return nil, rollback(err)
	}
	// instances.<i> before mas_<i>.ini, which makes the instance listed: a list in between must not find it without
	// its metadata (a create's "creating" in particular).
	createdAt := nowISO()
	err = r.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set("memoryMb", jsonord.NewInt(int64(memory)))
		meta.Set("initialized", jsonord.NewBool(false))
		meta.Set("createdAt", jsonord.NewString(createdAt))
		if opt.StockInstaller {
			meta.Set(StockInstallerKey, jsonord.NewBool(true))
		}
		if opt.Regional != nil {
			opt.Regional.Set(meta)
		}
		mode := DataDiskAuto
		if opt.DataDiskManual || spec.Kind == engine.Next && (!spec.Disk.Grow || nextImageTag(cfg) != "google_apis_playstore") {
			mode = DataDiskManual
		}
		meta.Set(DataDiskModeKey, jsonord.NewString(mode))
		meta.Set(SoundKey, jsonord.NewString(string(DefaultSound)))
		if opt.DataEncryption == DataEncryptionNone {
			meta.Set(DataEncryptionKey, jsonord.NewString(DataEncryptionNone))
		}
		if opt.DPI != 0 {
			meta.Set(DPIKey, jsonord.NewInt(int64(opt.DPI)))
		}
		if opt.Creating {
			meta.Set("creationState", jsonord.NewString("creating"))
		}
		if spec.Kind != engine.Classic {
			meta.Set(root.InstanceEngineKey, jsonord.NewString(string(spec.Kind)))
		}
		return nil
	})
	if err != nil {
		return nil, rollback(err)
	}
	if err := WriteIni(iniPath, ini); err != nil {
		err = rollback(err)
		r.RemoveInstanceMeta(i)
		return nil, err
	}
	if in, err := Get(r, i); err == nil {
		return in, nil
	}
	return &Instance{Index: i, Name: name, Title: title, Dir: dir, Config: cfg, Engine: spec.Kind}, nil
}

// ValidateTitle refuses a title Create and Update would refuse (line breaks).
func ValidateTitle(title string) error { return validateTitle(title) }

// ValidateDataEncryption accepts the opt-out only for the supported Windows
// Next Android 17 Google Play image. An empty value preserves the historical
// encrypted userdata behavior for every engine and existing caller.
func ValidateDataEncryption(kind engine.Kind, cfg *Ini, value string) error {
	return validateDataEncryption(kind, cfg, value, root.CurrentPlatform().Windows())
}

func validateDataEncryption(kind engine.Kind, cfg *Ini, value string, windows bool) error {
	normalized, err := NormalizeDataEncryption(value)
	if err != nil {
		return err
	}
	if normalized == "" {
		return nil
	}
	if !windows || kind != engine.Next || cfg == nil ||
		cfg.Value("target") != "android-37.0" || cfg.Value("tag.id") != "google_apis_playstore" ||
		!strings.EqualFold(cfg.Value("PlayStore.enabled"), "yes") ||
		!strings.EqualFold(cfg.Value("abi.type"), "x86_64") || !strings.EqualFold(cfg.Value("hw.cpu.arch"), "x86_64") {
		return errs.New(errs.Unsupported, "只有 Windows 新引擎 Android 17 Google Play 新建实例支持 dataEncryption=none")
	}
	return nil
}

// baseCreateConfig is the config.ini a new instance of the engine starts from, before the per-instance values.
func baseCreateConfig(spec engine.Spec) *Ini {
	cfg := NewIni()
	for _, kv := range ConfigTemplate {
		cfg.Set(kv[0], kv[1])
	}
	if spec.Launch == engine.LaunchPackage {
		for _, kv := range nextConfigOverrides {
			cfg.Set(kv[0], kv[1])
		}
	}
	cfg.Set("abi.type", spec.GuestABI)
	cfg.Set("hw.cpu.arch", spec.GuestArch)
	cfg.Set("target", spec.TargetAPI)
	return cfg
}

// DataEncryptionConfigurable: a new instance of the engine can have plaintext /data on host p, i.e. the create
// form may offer the encryption switch (and an omitted choice means plaintext).
func DataEncryptionConfigurable(p root.Platform, kind engine.Kind) bool {
	spec, ok := engine.ForPlatform(p, kind)
	return ok && validateDataEncryption(spec.Kind, baseCreateConfig(spec), DataEncryptionNone, p.Windows()) == nil
}

// resolveDataEncryption returns the mode Create persists: "none" or "" (encrypted). An explicit "none" must be
// supported (error otherwise); with auto and no explicit "none" the new default applies: "none" where supported,
// encrypted elsewhere.
func resolveDataEncryption(kind engine.Kind, cfg *Ini, value string, auto, windows bool) (string, error) {
	normalized, err := NormalizeDataEncryption(value)
	if err != nil {
		return "", err
	}
	if normalized == "" && auto {
		if validateDataEncryption(kind, cfg, DataEncryptionNone, windows) == nil {
			return DataEncryptionNone, nil
		}
		return "", nil
	}
	if err := validateDataEncryption(kind, cfg, normalized, windows); err != nil {
		return "", err
	}
	return normalized, nil
}

// registerCopySpec describes the engine a copy is registered as. A variable so a
// test can exercise the capability check with an engine that cannot copy.
var registerCopySpec = EngineSpec

// RegisterCopy makes instance i out of a directory the caller already copied to Dir(r, i) (emu's Clone,
// ModAVD/ModAVD#239): config.ini becomes src's keys with avd.id / avd.name of i and avd.ini.displayname title ("" =
// the AVD name), instances.<i> becomes meta (replacing whatever was there), and mas_<i>.ini is written last, which
// makes the instance listed. Like Create, a failure takes back the metadata and the .ini; the directory is the
// caller's to remove. errs.AlreadyExists when mas_<i>.ini exists, errs.NotFound when the directory does not.
func RegisterCopy(r *root.Root, i int, src *Ini, title string, meta *jsonord.Obj) (*Instance, error) {
	if !root.ValidIndex(i) {
		return nil, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
	}
	if err := validateTitle(title); err != nil {
		return nil, err
	}
	name := root.AvdName(i)
	dir, iniPath := Dir(r, i), IniPath(r, i)
	if title == "" {
		title = name
	}
	cfg := NewIni()
	for _, k := range src.Keys() {
		cfg.Set(k, src.Value(k))
	}
	cfg.Set("avd.id", name)
	cfg.Set("avd.name", name)
	cfg.Set("avd.ini.displayname", title)
	kind, known := engine.Of(meta)
	if !known {
		return nil, errs.New(errs.Unsupported, "实例的引擎这一版不认识，不能复制").
			WithAdvice("升级 ModAVD，或者删掉 mas-avd.json 里不认识的 engine 值")
	}
	// Only within one engine type (ENGINE-DESIGN §7.13): a copy must not turn a
	// classic instance into a next one or the other way round.
	if got := configEngine(cfg); got != kind {
		return nil, errs.Newf(errs.Unsupported, "只能在同类型之间复制：实例记录的是 %s，配置却是 %s",
			engineName(kind), engineName(got))
	}
	spec, err := registerCopySpec(kind)
	if err != nil {
		return nil, err
	}
	// The same capability check Clone's entry makes, again here: even if the
	// entry let a copy through, an engine that cannot copy is not registered.
	if err := engine.RequireFeature(spec, spec.Features.Clone, "复制实例"); err != nil {
		return nil, err
	}
	target := cfg.Value("target")
	if target == "" {
		target = spec.TargetAPI
	}
	ini := NewIni()
	ini.Set("avd.ini.encoding", "UTF-8")
	ini.Set("path", dir)
	if dir == r.DefaultInstanceDir(i) {
		ini.Set("path.rel", filepath.Join(root.AvdDir, name+".avd"))
	} else {
		ini.Set(root.ExternalStorageKey, "true")
	}
	ini.Set("target", target)

	l, err := r.LockInstanceConfig(i)
	if err != nil {
		return nil, err
	}
	defer l.Unlock()
	if pathExists(iniPath) {
		return nil, errs.Newf(errs.AlreadyExists, "实例 %s 已存在", name)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil, errs.Newf(errs.NotFound, "实例目录 %s 不存在", dir)
	}
	if err := WriteIni(filepath.Join(dir, "config.ini"), cfg); err != nil {
		return nil, err
	}
	err = r.EditInstanceMeta(i, func(o *jsonord.Obj) error {
		for _, k := range o.Keys() {
			o.Delete(k)
		}
		for _, k := range meta.Keys() {
			o.Set(k, meta.Get(k).Clone())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := WriteIni(iniPath, ini); err != nil {
		os.Remove(iniPath)
		r.RemoveInstanceMeta(i)
		return nil, err
	}
	if in, err := Get(r, i); err == nil {
		return in, nil
	}
	return &Instance{Index: i, Name: name, Title: title, Dir: dir, Config: cfg}, nil
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// configEngine is the engine a config.ini belongs to, read from the image it
// names: the new engine's target/image is the only non-classic one this
// version knows. An old classic config (any android-34/35 image) stays classic.
func configEngine(cfg *Ini) engine.Kind {
	if strings.HasPrefix(cfg.Value("target"), "android-37") ||
		strings.Contains(cfg.Value("image.sysdir.1"), "android-37.0") {
		return engine.Next
	}
	return engine.Classic
}

// ConfigEngine is the engine the image named by a config.ini belongs to: Next for the new engine's image or target,
// Classic for anything else. It looks at the config only, not at mas-avd.json, so it can tell that the two disagree.
func ConfigEngine(cfg *Ini) engine.Kind { return configEngine(cfg) }

// engineName names a kind in a message, including one this version does not know.
func engineName(k engine.Kind) string {
	if s, _ := engine.For(k); s.Kind != "" {
		return s.Name
	}
	if k == "" || k == engine.Unknown {
		return "引擎不明"
	}
	return fmt.Sprintf("引擎 %q", k)
}

// FreeIndex is the first valid index above the highest one in existing that has no instance and whose three ports in
// plan busy() reports free; when there is none, the smallest such gap below it. With no instance it starts at 0, so a
// new instance goes after the last one instead of filling a gap left by a deleted one. Only valid indexes raise the
// highest: a leftover at the reserved 5 does not push a new instance to 6.
// errs.Busy "ModAVD 实例已满（端口段 20000–20100 最多 9 台）" (the root's plan) when there is none. A nil busy skips
// the port check.
func FreeIndex(plan root.PortPlan, existing map[int]bool, busy func(ports []int) []int) (int, error) {
	highest := -1
	for i, used := range existing {
		if used && root.ValidIndex(i) && i > highest {
			highest = i
		}
	}
	free := func(i int) bool {
		if !root.ValidIndex(i) || existing[i] {
			return false
		}
		c := plan.Console(i)
		return busy == nil || len(busy([]int{c, c + 1, c + 2})) == 0
	}
	for i := highest + 1; i <= root.MaxIndex; i++ {
		if free(i) {
			return i, nil
		}
	}
	for i := 0; i < highest && i <= root.MaxIndex; i++ {
		if free(i) {
			return i, nil
		}
	}
	return 0, errs.Newf(errs.Busy, "ModAVD 实例已满（端口段 %d–%d 最多 9 台）", plan.Base, plan.Base+100)
}

type UpdateOptions struct {
	// DeviceNames ("" clears one) and GraphicsBackend are written to modavd.toml, so the caller holds the instance's
	// start lock. The keys that earlier versions kept in config.ini go.
	DeviceNames
	GraphicsBackend *string

	DeviceProfile *string
	Title         *string
	MemoryMB      *int
	CPU           *int
	FPS           *int
	Resolution    *int
	Size          *DisplaySize
	// DPI sets the density (DPIKey; 0 = the resolution's own again); Orientation turns the display ("landscape" /
	// "portrait": hw.initialOrientation on the wide canvas, see displayChanges). Both are written into config.ini with
	// the resolution's size, and again before every boot (ApplyDisplay).
	DPI         *int
	Orientation *string
	// DataPartitionGB raises disk.dataPartition.size (modavd only; AUTO-MAS cannot change it): within
	// MinDataPartitionGB..MaxDataPartitionGB and never below the current value. The classic emulator or the manager
	// (Next) grows the disk image at the next launch, and the after-boot step grows the file system.
	// It makes the data disk manual (dataDiskMode manual).
	DataPartitionGB *int
	// DataDiskAuto makes the data disk automatic (dataDiskMode auto) and raises it to AutoDataPartitionGB unless it is
	// larger already. Not together with DataPartitionGB.
	DataDiskAuto bool
	// growIfAuto is the automatic boot-time update, not a user selecting auto.
	growIfAuto bool
	// DataDiskExistingGB is the ceil of a verified Next qcow2 capacity. The
	// manager supplies it only with the instance stopped and start lock held.
	// It permits reducing a failed *requested* target, never the existing disk.
	DataDiskExistingGB int
	// Sound sets the instance's sound mode from its next boot (ModAVD/ModAVD#373): instances.<i>.sound (SoundKey) and
	// config.ini's hw.audioInput / hw.audioOutput as a windowed boot has them (SoundConfig; each boot writes its own,
	// ApplySound).
	Sound *SoundMode
}

// GrowAutomaticDataDisk raises a currently automatic disk for the next boot.
// A zero size means nothing was applied. A user explicitly selecting auto
// uses Update with DataDiskAuto instead.
func GrowAutomaticDataDisk(r *root.Root, i int) (int, error) {
	applied, err := Update(r, i, UpdateOptions{DataDiskAuto: true, growIfAuto: true})
	to, _ := applied["data_partition_gb"].(int)
	return to, err
}

// Update validates requested settings and returns the applied values for the next boot.
// Memory, CPU, and FPS are written only when supplied. A memory update writes both hw.ramSize
// and instances.<i>.memoryMb. An empty Title resets the display name to the AVD name.
// Except for a sound-only update, the resulting data partition size must be within range.
// The whole update runs under the instance's root.LockInstanceConfig.
func Update(r *root.Root, i int, opt UpdateOptions) (map[string]any, error) {
	l, noDir, err := lockInstance(r, i)
	if err != nil {
		return nil, err
	}
	if noDir {
		return nil, notFound(i)
	}
	defer l.Unlock()
	in, err := Get(r, i)
	if err != nil {
		return nil, err
	}
	if in.Engine != engine.Classic && in.Engine != engine.Next {
		return nil, errs.Newf(errs.Unsupported, "实例 %d 的引擎 %q 这一版不认识，不能修改设置", i, in.Engine)
	}
	if in.Engine == engine.Next && (opt.DataPartitionGB != nil || opt.DataDiskAuto) {
		spec, err := EngineSpec(in.Engine)
		if err != nil {
			return nil, err
		}
		if !spec.Disk.Grow || !in.NextPlay() {
			return nil, errs.New(errs.Unsupported, "这个系统镜像不支持改数据盘大小或磁盘模式")
		}
	}
	if opt.DeviceNames.Changed() {
		if in.Engine != engine.Next || !DeviceNamesSupported(in.Engine.Runtime().Process) {
			return nil, errs.New(errs.Unsupported, "CPU 和 GPU 名称设置仅适用于 Windows 和 Linux 新引擎")
		}
		if err := opt.DeviceNames.Validate(); err != nil {
			return nil, err
		}
	}
	if opt.DeviceProfile != nil {
		if in.Engine != engine.Next {
			return nil, errs.New(errs.Unsupported, "机型预设仅适用于新引擎")
		}
		if _, ok := LookupDeviceProfile(*opt.DeviceProfile); *opt.DeviceProfile != DefaultDeviceProfile && !ok {
			return nil, errs.New(errs.InvalidArgument, "请选择内置机型，或恢复系统默认机型")
		}
	}
	if opt.Sound != nil && !opt.Sound.Valid() {
		return nil, soundModeInvalid()
	}
	// Sound alone also works with an old out-of-range data disk.
	if opt.Sound != nil && !opt.DeviceNames.Changed() && opt.GraphicsBackend == nil && opt.DeviceProfile == nil && opt.Title == nil && opt.MemoryMB == nil && opt.CPU == nil && opt.FPS == nil &&
		opt.Resolution == nil && opt.Size == nil && opt.DPI == nil && opt.Orientation == nil && opt.DataPartitionGB == nil && !opt.DataDiskAuto {
		if _, err := r.ReadMetadata(); err != nil {
			return nil, err
		}
		if err := writeInstanceConfig(r, i, SoundConfig(opt.Sound.On())); err != nil {
			return nil, err
		}
		if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{SoundKey: jsonord.NewString(string(*opt.Sound))}); err != nil {
			return nil, err
		}
		return soundApplied(map[string]any{}, *opt.Sound), nil
	}
	if opt.Title != nil {
		if err := validateTitle(*opt.Title); err != nil {
			return nil, err
		}
	}
	var fps int
	if opt.FPS != nil {
		if fps, _, err = ValidateFPSFor(in.Engine, opt.FPS); err != nil {
			return nil, err
		}
	}
	resolution, err := ValidateDisplay(opt.Resolution, opt.Size)
	if err != nil {
		return nil, err
	}
	if opt.DPI != nil {
		if err := ValidateDPI(*opt.DPI); err != nil {
			return nil, err
		}
	}
	var orientation string
	if opt.Orientation != nil {
		if orientation, err = ValidateOrientation(*opt.Orientation); err != nil {
			return nil, err
		}
	}
	if opt.DataDiskAuto && opt.DataPartitionGB != nil {
		return nil, errs.New(errs.InvalidArgument, "数据盘只能二选一：自动扩盘，或者指定大小")
	}
	var dataArg *int
	currentData, currentOK := in.DataPartitionGB()
	if opt.growIfAuto {
		// The loose preview at launch can look automatic when metadata is
		// briefly unreadable. Only a fresh strict read under the config lock
		// can authorize this write. A valid legacy record has no mode key.
		meta, err := r.ReadInstanceMeta(i)
		if err != nil {
			return nil, err
		}
		if meta == nil {
			return nil, nil
		}
		mode := meta.Get(DataDiskModeKey)
		if mode != nil {
			s, ok := mode.Str()
			if !ok || s != DataDiskAuto {
				return nil, nil
			}
		}
		if !currentOK || currentData >= AutoDataPartitionGB {
			return nil, nil
		}
	}
	if currentOK {
		dataArg = &currentData
	}
	if opt.DataPartitionGB != nil {
		dataArg = opt.DataPartitionGB
	}
	if opt.DataDiskAuto {
		auto := AutoDataTarget(currentData, currentOK)
		if in.Engine == engine.Next {
			auto = max(auto, opt.DataDiskExistingGB)
		}
		dataArg = &auto
	}
	memory, cpu, data, err := ValidateOptionsFor(in.Engine, opt.MemoryMB, opt.CPU, dataArg)
	if err != nil {
		return nil, err
	}
	// The image can only grow: the emulator never shrinks it, and a file system cannot be shrunk online.
	floor, floorOK := currentData, currentOK
	if in.Engine == engine.Next && opt.DataDiskExistingGB > 0 {
		floor, floorOK = opt.DataDiskExistingGB, true
	}
	if opt.DataPartitionGB != nil && floorOK && data < floor {
		return nil, errs.Newf(errs.InvalidArgument, "数据盘上限只能改大：实例 %d 现在是 %d GB，不能改成 %d GB", i,
			floor, data)
	}
	if _, err := r.ReadMetadata(); err != nil {
		return nil, err
	}

	var changes, settings [][2]string // of config.ini and of modavd.toml
	var moved []string                // the config.ini keys that settings replaces
	for _, f := range opt.DeviceNames.Fields() {
		if f.Value != nil {
			settings = append(settings, [2]string{"guest.next_" + f.Key, cmp.Or(*f.Value, instsettings.AutoValue)})
			moved = append(moved, "modavd."+f.Key)
		}
	}
	if opt.GraphicsBackend != nil {
		settings = append(settings, [2]string{instsettings.KeyNextGraphics, *opt.GraphicsBackend})
		moved = append(moved, graphicsBackendKey)
	}
	if value, write := ResolutionSetting(in.Dir, opt.Resolution, opt.Size); write {
		settings = append(settings, [2]string{instsettings.KeyResolution, value})
	}
	if opt.DeviceProfile != nil {
		changes = append(changes, [2]string{deviceProfileKey, *opt.DeviceProfile})
	}
	if opt.MemoryMB != nil {
		ram := strconv.Itoa(memory)
		if in.Engine == engine.Classic {
			ram += "M"
		}
		changes = append(changes, [2]string{"hw.ramSize", ram})
	}
	if opt.CPU != nil {
		changes = append(changes, [2]string{"hw.cpu.ncore", strconv.Itoa(cpu)})
	}
	if opt.FPS != nil {
		changes = append(changes, [2]string{"hw.lcd.vsync", strconv.Itoa(fps)})
	}
	if opt.Resolution != nil || opt.Size != nil || opt.DPI != nil || opt.Orientation != nil {
		res := resolution
		if opt.Resolution == nil && opt.Size == nil {
			res = resolutionFor(in.Config)
		}
		dpi := DPIMeta(r.InstanceMeta(i))
		if opt.DPI != nil {
			dpi = *opt.DPI
		}
		changes = append(changes, displayChanges(in.Config, res, orientation, dpi, opt.Size)...)
	}
	if opt.DataPartitionGB != nil || opt.DataDiskAuto {
		changes = append(changes, [2]string{"disk.dataPartition.size", strconv.Itoa(data) + "G"})
	}
	if opt.Sound != nil {
		changes = append(changes, SoundConfig(opt.Sound.On())...)
	}
	title := ""
	if opt.Title != nil {
		title = *opt.Title
		if title == "" {
			title = in.Name
		}
		changes = append(changes, [2]string{"avd.ini.displayname", title})
	}
	// modavd.toml first: until it is written the old keys keep their values.
	if len(settings) > 0 {
		if err := instsettings.Save(in.Dir, in.Engine, settings); err != nil {
			return nil, err
		}
	}
	if err := writeInstanceConfig(r, i, changes, moved...); err != nil {
		return nil, err
	}
	metaChanges := map[string]*jsonord.Value{}
	if opt.MemoryMB != nil {
		metaChanges["memoryMb"] = jsonord.NewInt(int64(memory))
	}
	switch {
	case opt.DataDiskAuto:
		metaChanges[DataDiskModeKey] = jsonord.NewString(DataDiskAuto)
	case opt.DataPartitionGB != nil:
		metaChanges[DataDiskModeKey] = jsonord.NewString(DataDiskManual)
	}
	if opt.Sound != nil {
		metaChanges[SoundKey] = jsonord.NewString(string(*opt.Sound))
	}
	if opt.DPI != nil && *opt.DPI != 0 {
		metaChanges[DPIKey] = jsonord.NewInt(int64(*opt.DPI))
	}
	if len(metaChanges) > 0 {
		if err := r.UpdateInstanceMeta(i, metaChanges); err != nil {
			return nil, err
		}
	}
	if opt.DPI != nil && *opt.DPI == 0 {
		if err := r.EditInstanceMeta(i, func(meta *jsonord.Obj) error { meta.Delete(DPIKey); return nil }); err != nil {
			return nil, err
		}
	}
	applied := map[string]any{}
	for _, f := range opt.DeviceNames.Fields() {
		if f.Value != nil {
			applied[f.Key] = *f.Value
		}
	}
	if opt.GraphicsBackend != nil {
		applied["graphics_backend"] = *opt.GraphicsBackend
	}
	if opt.DeviceProfile != nil {
		applied["device_profile"] = *opt.DeviceProfile
	}
	if opt.Title != nil {
		applied["title"] = title
	}
	if opt.MemoryMB != nil {
		applied["memory_mb"] = memory
	}
	if opt.CPU != nil {
		applied["cpu"] = cpu
	}
	if opt.FPS != nil {
		applied["fps"] = fps
	}
	if opt.Resolution != nil {
		applied["resolution"] = resolution
	} else if opt.Size != nil {
		applied["width"], applied["height"] = opt.Size.Width, opt.Size.Height
	}
	if opt.DPI != nil {
		applied["dpi"] = *opt.DPI
	}
	if opt.Orientation != nil {
		applied["orientation"] = orientation
	}
	if opt.DataPartitionGB != nil || opt.DataDiskAuto {
		applied["data_partition_gb"] = data
		applied["data_disk_mode"] = DataDiskManual
		if opt.DataDiskAuto {
			applied["data_disk_mode"] = DataDiskAuto
		}
	}
	if opt.Sound != nil {
		soundApplied(applied, *opt.Sound)
	}
	return applied, nil
}

// soundApplied adds the sound mode to Update's applied values as its string (ModAVD/ModAVD#373).
func soundApplied(applied map[string]any, m SoundMode) map[string]any {
	applied["sound"] = string(m)
	return applied
}

// SaveUserOrientation records a successful title-bar click while the instance runs.
func SaveUserOrientation(r *root.Root, i int, orientation string) error {
	l, err := r.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer l.Unlock()
	return SaveUserOrientationLocked(r, i, orientation)
}

// SaveUserOrientationLocked updates only the orientation while the caller holds
// LockInstanceConfig, including callers coordinating a turn with boot setup.
func SaveUserOrientationLocked(r *root.Root, i int, orientation string) error {
	if !slices.Contains(OrientationChoices, orientation) {
		return errs.New(errs.InvalidArgument, "方向只能选 landscape（横屏）或 portrait（竖屏）")
	}
	path := ConfigPath(r, i)
	cfg, err := ReadIni(path)
	if err != nil || cfg.Len() == 0 {
		return configUnreadable(i, err)
	}
	cfg.Set("hw.initialOrientation", orientation)
	return WriteIni(path, cfg)
}

// configUnreadable is AUTO-MAS's "实例 mas_<i> 的配置读不出" (raised for a missing, unreadable or empty config.ini).
// The code is errs.NotFound when the file (or the instance directory) is not there, else errs.Internal.
func configUnreadable(i int, cause error) error {
	code := errs.Internal
	if errs.CodeOf(cause) == errs.NotFound {
		code = errs.NotFound
	}
	return errs.Wrap(code, cause, fmt.Sprintf("实例 %s 的配置读不出", root.AvdName(i)))
}

// writeInstanceConfig reads a nonempty config.ini, writes the supplied changes in order and removes the keys in drop.
// The caller holds the instance's root.LockInstanceConfig.
func writeInstanceConfig(r *root.Root, i int, changes [][2]string, drop ...string) error {
	path := ConfigPath(r, i)
	cfg, err := ReadIni(path)
	if err != nil || cfg.Len() == 0 {
		return configUnreadable(i, err)
	}
	write := len(changes) > 0
	for _, kv := range changes {
		cfg.Set(kv[0], kv[1])
	}
	for _, key := range drop {
		write = cfg.Delete(key) || write
	}
	if !write {
		return nil
	}
	return WriteIni(path, cfg)
}

// ResumeLocalRemoval never enters the recursive delete path. Windows
// checks the registration and removes only the confirmed empty directory.
func ResumeLocalRemoval(r *root.Root, i int, id string) error {
	l, noDir, err := lockInstance(r, i)
	if err != nil {
		return err
	}
	if noDir {
		return notFound(i)
	}
	err = r.FinishLocalRemoval(i, id)
	l.Unlock()
	if err == nil {
		os.Remove(r.ConfigLockPath(i)) // Windows only, as in Delete
	} else if errs.CodeOf(err) == errs.Internal {
		return deleteFolderError(r.DefaultInstanceDir(i), err)
	}
	return err
}

// StorageRemoval selects one storage backend before taking the config lock.
// A local backend may decline a legacy or incomplete registration, in which
// case Delete cleans up the leftovers as usual.
type StorageRemoval struct {
	PendingID string
	Local     func(int) (handled bool, err error)
	External  func(int, string) error
}

// Delete removes mas_<i>.avd\ (with the data disk), mas_<i>.ini and instances.<i>. The caller checks it is stopped.
// Like AUTO-MAS delete_instance_files it takes whatever of the three is there, so it also clears what a delete or a
// create that stopped half-way left behind (an .ini without the directory, a directory without config.ini).
//
// mas-avd.json must be readable first (it is never overwritten when it is not, so instances.<i> could not go). An
// instance directory that is a link or junction is refused, as Python's shutil.rmtree refuses it: deleting through it
// would wipe data stored elsewhere. Runs under the instance's root.LockInstanceConfig, whose file goes too once the
// delete succeeded. The manager supplies the selected storage operation to verify the registration under the
// same lock. Never switch between local and external deletion on a retry.
func Delete(r *root.Root, i int, storage *StorageRemoval) error {
	if storage == nil {
		storage = &StorageRemoval{}
	}
	if i < 0 {
		return errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
	}
	if _, err := r.ReadMetadata(); err != nil {
		return err
	}
	l, noDir, err := lockInstance(r, i)
	if err != nil {
		return err
	}
	if noDir {
		if storage.External != nil || storage.PendingID != "" {
			return notFound(i)
		}
		// no avd directory: only instances.<i> can be left
		return r.RemoveInstanceMeta(i)
	}
	platform := root.CurrentPlatform()
	if !platform.Windows() {
		storage = &StorageRemoval{External: storage.External}
	}
	err = deleteInstanceFiles(r, i, storage)
	l.Unlock()
	// On Linux unlinking a lock under a waiting writer creates two independent flocks.
	if err == nil && !platform.Linux() {
		// Best effort, and only once nobody holds it: a lock file another writer still has open cannot be deleted
		// (that writer then finds no instance).
		os.Remove(r.ConfigLockPath(i))
	}
	return err
}

var errStorageOwner = errors.New("external instance ownership marker present")

// RemoveTree deletes dir and what is in it. Windows does not delete a file that somebody has open, and one of an instance may
// be open for a moment: the list of instances is read all the time, and virus scanners look at what has just changed. So it is
// tried again for a good second before that is an error; what is gone by then stays gone.
func RemoveTree(dir string) error {
	for wait := 20 * time.Millisecond; ; wait *= 2 {
		// A different bundle may own this directory. Recheck on every retry,
		// including broken links, and never treat a failed lookup as absence.
		_, err := os.Lstat(filepath.Join(dir, root.StorageOwner))
		if err == nil {
			return errStorageOwner
		}
		if errors.Is(err, fs.ErrNotExist) {
			err = os.RemoveAll(dir)
		}
		if err == nil || wait > 700*time.Millisecond {
			return err
		}
		time.Sleep(wait)
	}
}

// Under the config lock, repair only registrations whose local identity
// is clear: the old bundle has gone, or a matching path lacks path.rel.
// Keep the empty-directory recovery checks just as strict after a failure.
func prepareLocalDelete(r *root.Root, i int, dir string) error {
	path := IniPath(r, i)
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 32768 {
		return fs.ErrInvalid
	}
	reg, err := ReadIni(path)
	if err != nil {
		return err
	}
	if _, external := reg.Get(root.ExternalStorageKey); external {
		return fs.ErrInvalid
	}
	_, hasRel := reg.Get("path.rel")
	legacy := !hasRel && ManagedPathEqual(reg.Value("path"), dir)
	if !legacy && MovedRoot(r, i, reg) == "" {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(dir, root.StorageOwner)); !errors.Is(err, fs.ErrNotExist) {
		return errs.Newf(errs.NotReady, "实例 %d 的默认目录中有外部实例归属标记，无法删除", i)
	}
	if home, err := os.Lstat(r.AvdHome()); err != nil || !home.IsDir() {
		return fs.ErrInvalid
	}
	if !r.HasInstanceMeta(i) {
		return nil
	}
	reg.Set("path", dir)
	reg.Set("path.rel", filepath.Join(root.AvdDir, root.AvdName(i)+".avd"))
	return WriteIni(path, reg)
}

func deleteInstanceFiles(r *root.Root, i int, storage *StorageRemoval) error {
	dir, err := r.ResolveDeleteDir(i)
	if err != nil {
		return err
	}
	if storage.PendingID != "" {
		if err := r.CheckPendingRemoval(i, dir, storage.PendingID); err != nil {
			return err
		}
	}
	if dir != r.DefaultInstanceDir(i) {
		if reg, e := ReadIni(IniPath(r, i)); e == nil && !ManagedPathEqual(reg.Value("path"), dir) {
			return errs.Newf(errs.NotReady, "实例 %d 的登记路径与存放目录不符，无法删除", i)
		} else if e != nil && !errors.Is(e, fs.ErrNotExist) {
			return e
		}
		if storage.External == nil || storage.Local != nil {
			return fs.ErrInvalid
		}
		if err := storage.External(i, dir); err != nil {
			if errs.CodeOf(err) != errs.Internal {
				return err
			}
			return deleteFolderError(dir, err)
		}
		return nil // the external backend removes the slot metadata before releasing its record
	}
	if storage.External != nil {
		return errs.Newf(errs.NotReady, "实例 %d 的登记路径与存放目录不符，无法删除", i)
	}
	if fi, err := os.Lstat(dir); err == nil {
		if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return errs.New(errs.Unsupported, "实例文件夹是链接，不能通过它删除数据").WithOutput(dir).
				WithAdvice("请先核对链接实际指向的文件夹")
		}
		if storage.Local != nil {
			if err := prepareLocalDelete(r, i, dir); err != nil {
				return err
			}
			handled, err := storage.Local(i)
			if err != nil && errs.CodeOf(err) == errs.Internal {
				return deleteFolderError(dir, err)
			}
			if handled || err != nil {
				return err
			}
		}
		if err := RemoveTree(dir); err != nil {
			if errors.Is(err, errStorageOwner) {
				return errs.Newf(errs.NotReady, "实例 %d 的默认目录中有外部实例归属标记，无法删除", i)
			}
			return deleteFolderError(dir, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return deleteFolderError(dir, err)
	}
	// Even an incomplete registration holds the index until its settings
	// are cleared. Never release the last name before committing metadata.
	if err := r.RemoveInstanceMeta(i); err != nil {
		return err
	}
	if err := os.Remove(IniPath(r, i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errs.Wrap(errs.Internal, err, "无法删除实例的登记文件").WithOutput(fmt.Sprintf("删除 %s 失败：%v", IniPath(r, i), err))
	}
	return nil
}

func deleteFolderError(dir string, err error) *errs.Error {
	return errs.Wrap(errs.Internal, err, "无法删除实例的数据文件夹").WithOutput(fmt.Sprintf("删除 %s 失败：%v", dir, err)).
		WithAdvice("可能有文件正被占用（实例还开着？）；关掉占用它的程序后再试")
}

// ---- display -----------------------------------------------------------------------------------------------------

// Resolution returns 0 for a custom canvas. The actual dimensions are in Display.
func (in *Instance) Resolution() int { return resolutionFor(in.Config) }

func configuredSize(cfg *Ini) DisplaySize {
	w, _ := intOrNone(cfg.Value("hw.lcd.width"))
	h, _ := intOrNone(cfg.Value("hw.lcd.height"))
	return DisplaySize{max(w, h), min(w, h)}
}

func resolutionFor(cfg *Ini) int {
	size := configuredSize(cfg)
	if !size.Valid() {
		return 720 // missing or malformed legacy configuration
	}
	return size.Preset()
}

// DisplayChanges keeps the configured canvas, including a legacy tall canvas.
func DisplayChanges(cfg *Ini, dpi int) [][2]string {
	return displayChanges(cfg, resolutionFor(cfg), "", dpi, nil)
}

// displayChanges: dpi 0 is the resolution's own density. orientation "" leaves the orientation alone: the size keeps
// cfg's (an old instance whose height is larger stays that way) and hw.initialOrientation is not written. A given
// orientation writes the landscape canvas of the resolution and hw.initialOrientation: portrait is the same wide
// canvas turned (ModAVD/ModAVD#247).
func displayChanges(cfg *Ini, resolution int, orientation string, dpi int, size *DisplaySize) [][2]string {
	width, height, density := 1280, 720, 240
	if resolution == 1080 {
		width, height, density = 1920, 1080, 280
	} else if resolution == 0 {
		if size == nil {
			stored := configuredSize(cfg)
			size = &stored
		}
		width, height = size.Width, size.Height
		if height > 720 {
			density = 280
		}
	}
	if dpi != 0 {
		density = dpi
	}
	if orientation == "" {
		w, _ := intOrNone(cfg.Value("hw.lcd.width"))
		h, _ := intOrNone(cfg.Value("hw.lcd.height"))
		if h > w {
			width, height = height, width
		}
	}
	changes := [][2]string{
		{"hw.lcd.width", strconv.Itoa(width)},
		{"hw.lcd.height", strconv.Itoa(height)},
		{"hw.lcd.density", strconv.Itoa(density)},
		{"hw.mainKeys", "yes"},
	}
	if orientation != "" {
		changes = append(changes, [2]string{"hw.initialOrientation", orientation})
	}
	return changes
}

// ApplyDisplay writes DisplayChanges (with the size modavd.toml and the density instances.<i>.dpi set) into config.ini when any differs;
// returns whether it wrote. Only while stopped. Under the instance's root.LockInstanceConfig, like Update.
func ApplyDisplay(r *root.Root, i int) (bool, error) {
	l, noDir, err := lockInstance(r, i)
	if err != nil {
		return false, err
	}
	if noDir {
		return false, configUnreadable(i, notFound(i))
	}
	defer l.Unlock()
	path := ConfigPath(r, i)
	cfg, err := ReadIni(path)
	if err != nil || cfg.Len() == 0 {
		return false, configUnreadable(i, err)
	}
	dpi := DPIMeta(r.InstanceMeta(i))
	changes := DisplayChanges(cfg, dpi)
	if size := pinnedSize(filepath.Dir(path)); size != nil {
		changes = displayChanges(cfg, size.Preset(), "", dpi, size)
	}
	same := true
	for _, kv := range changes {
		if v, ok := cfg.Get(kv[0]); !ok || v != kv[1] {
			same = false
			break
		}
	}
	if same {
		return false, nil
	}
	for _, kv := range changes {
		cfg.Set(kv[0], kv[1])
	}
	if err := WriteIni(path, cfg); err != nil {
		return false, err
	}
	return true, nil
}

// ApplyNextFPS is the Next counterpart of ApplyFPS for a boot. The emulator reads hw.lcd.vsync from config.ini as it
// is, so a saved value FPSSetting reports as invalid (-1, text, outside 1-1000) is written as DefaultFPS before the
// start and the emulator gets the 60 Hz the settings page shows. Only that key changes; an absent, 0 or valid
// value (a historical 173 included) is left as it is. from is the text found, wrote whether it wrote. Only while
// stopped. Under the instance's root.LockInstanceConfig, like Update.
func ApplyNextFPS(r *root.Root, i int) (from string, wrote bool, err error) {
	l, noDir, err := lockInstance(r, i)
	if err != nil {
		return "", false, err
	}
	if noDir {
		return "", false, configUnreadable(i, notFound(i))
	}
	defer l.Unlock()
	path := ConfigPath(r, i)
	cfg, err := ReadIni(path)
	if err != nil || cfg.Len() == 0 {
		return "", false, configUnreadable(i, err)
	}
	from = cfg.Value("hw.lcd.vsync")
	if _, err := nextFPSSetting(from); err == nil {
		return from, false, nil
	}
	cfg.Set("hw.lcd.vsync", strconv.Itoa(DefaultFPS))
	if err := WriteIni(path, cfg); err != nil {
		return from, false, err
	}
	return from, true, nil
}

// ApplyFPS takes a frame rate that is not one of FPSChoices (an instance from before ModAVD/ModAVD#286 set to 36, or
// a tool that wrote config.ini itself) to its step (SnapFPS) in config.ini: from is the value found, to the one
// written, wrote whether it wrote. An absent, 0 or unreadable hw.lcd.vsync is left alone (the emulator boots at 60
// Hz, FPS says DefaultFPS). Only while stopped. Under the instance's root.LockInstanceConfig, like Update.
func ApplyFPS(r *root.Root, i int) (from, to int, wrote bool, err error) {
	l, noDir, err := lockInstance(r, i)
	if err != nil {
		return 0, 0, false, err
	}
	if noDir {
		return 0, 0, false, configUnreadable(i, notFound(i))
	}
	defer l.Unlock()
	path := ConfigPath(r, i)
	cfg, err := ReadIni(path)
	if err != nil || cfg.Len() == 0 {
		return 0, 0, false, configUnreadable(i, err)
	}
	v, ok := intOrNone(cfg.Value("hw.lcd.vsync"))
	if !ok || v < MinFPS {
		return v, DefaultFPS, false, nil
	}
	to = SnapFPS(v)
	if to == v {
		return v, v, false, nil
	}
	cfg.Set("hw.lcd.vsync", strconv.Itoa(to))
	if err := WriteIni(path, cfg); err != nil {
		return v, to, false, err
	}
	return v, to, true, nil
}
