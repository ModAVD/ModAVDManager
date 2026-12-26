// Package instancearchive carries one stopped packaged Next guest, not its host installation.
// The ZIP contains a manifest, sparse raw data disk ranges, and per-layer overrides. A zero
// override does not inherit from the backing file. Entry names are never filesystem paths.
package instancearchive

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/disk"
	"modavd/internal/errs"
	"modavd/internal/host"
)

// A v1 reader ignores unknown settings. Use a version it rejects for a non-default disk.
const (
	Version          = 1
	plaintextVersion = 2
)
const MaxDisk = 512 << 30
const maxMan = 16 << 10
const maxMembers = 1 << 20
const spaceReserve = 2 << 30

var errExportSpace = errors.New("磁盘空间不足，无法同时容纳归档和临时磁盘")
var errImportSpace = errors.New("磁盘空间不足，无法同时容纳还原数据和临时磁盘")

var streams = [...]string{"base", "data", "key"}

type Settings struct {
	DataEncryption string `json:"data_encryption,omitempty"`
	Title          string `json:"title"`
	MemoryMB       int    `json:"memory_mb"`
	CPU            int    `json:"cpu"`
	FPS            int    `json:"fps"`
	Resolution     int    `json:"resolution"`
	DPI            int    `json:"dpi"`
	Orientation    string `json:"orientation"`
	DataGB         int    `json:"data_gb"`
	Initialized    bool   `json:"initialized"`
	Manual         bool   `json:"manual_size"`
}

// Only v1 permits a missing mode, for archives written before the setting existed.
func (s Settings) archiveVersion() int {
	switch s.DataEncryption {
	case "", avd.DataEncryptionEncrypted:
		return Version
	case avd.DataEncryptionNone:
		return plaintextVersion
	}
	return 0
}

type Manifest struct {
	Version  int      `json:"version"`
	Image    string   `json:"image"`
	Settings Settings `json:"settings"`
	Sizes    [3]int64 `json:"sizes"`
}
type Tool func(context.Context, time.Duration, ...string) ([]byte, []byte, int, error)
type Codec struct {
	Tool     Tool
	DiskFree func(string) (uint64, error) // defaults to the host filesystem
	// The shared image path and pins are provided by the installed SDK, never by the archive.
	KeyBase, KeyPin, ImageID string
}

func (c Codec) checkSpace(dir string, need uint64, shortage error) error {
	free := c.DiskFree
	if free == nil {
		free = host.DiskFree
	}
	n, e := free(dir)
	if e != nil {
		return e
	}
	if n < need+spaceReserve {
		return shortage
	}
	return nil
}

func (c Codec) cmd(ctx context.Context, args ...string) ([]byte, error) {
	out, se, code, err := c.Tool(ctx, 3*time.Hour, args...)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, errs.New(errs.Internal, "处理归档中的实例磁盘时出错，没能识别原因").WithOutput(fmt.Sprintf("qemu-img %s (exit %d): %s", args[0], code, disk.QemuImgFail(out, se)))
	}
	return out, nil
}
func regular(path string) (*os.File, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, errs.New(errs.Internal, "实例文件不是可归档的普通文件").WithOutput(path)
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	now, e := f.Stat()
	if e != nil || !os.SameFile(st, now) {
		f.Close()
		return nil, errs.New(errs.Internal, "读取期间实例文件发生变化，无法安全归档").WithOutput(path)
	}
	return f, nil
}
func (c Codec) keySize() (int64, error) {
	f, e := regular(c.KeyBase)
	if e != nil {
		return 0, e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	if e != nil {
		return 0, e
	}
	if n == 0 || hex.EncodeToString(h.Sum(nil)) != c.KeyPin {
		return 0, errors.New("本机 Google Play 系统镜像与整包不符")
	}
	return n, nil
}

// Validate the two-file layout without letting an image header select a host file.
// QCOW2 v3 incompatible feature bit 2 means an external data file; it is not a packaged instance disk.
func standardBacking(overlay, base string) bool {
	f, e := regular(overlay)
	if e != nil {
		return false
	}
	defer f.Close()
	var h [104]byte
	if _, e = io.ReadFull(f, h[:]); e != nil {
		return false
	}
	u := binary.BigEndian
	ver := u.Uint32(h[4:])
	hdr, e := disk.ParseQcow2Header(h[:])
	if e != nil || (ver != 2 && ver != 3) || (ver == 3 && u.Uint64(h[72:])&(1<<2) != 0) {
		return false
	}
	off, n := u.Uint64(h[8:]), uint64(u.Uint32(h[16:]))
	if n == 0 || n > 32768 || off < uint64(72) || off > uint64(hdr.ClusterSize) || n > uint64(hdr.ClusterSize)-off {
		return false
	}
	name := make([]byte, n)
	if _, e = f.ReadAt(name, int64(off)); e != nil {
		return false
	}
	recorded := string(name)
	if !filepath.IsAbs(recorded) {
		recorded = filepath.Join(filepath.Dir(overlay), recorded)
	}
	if filepath.Clean(recorded) == filepath.Clean(base) {
		return true
	}
	// Accept equivalent case only when Windows confirms that both spellings name the same file.
	if !strings.EqualFold(filepath.Clean(recorded), filepath.Clean(base)) {
		return false
	}
	a, ae := os.Stat(recorded)
	b, be := os.Stat(base)
	return ae == nil && be == nil && os.SameFile(a, b)
}
func (c Codec) info(ctx context.Context, overlay, base string) (int64, error) {
	if !standardBacking(overlay, base) {
		return 0, fmt.Errorf("不支持 %s 使用的基础磁盘配置", filepath.Base(overlay))
	}
	b, e := c.cmd(ctx, "info", "-f", "qcow2", "--output=json", overlay)
	if e != nil {
		return 0, e
	}
	var x struct {
		disk.QemuImgInfoResult
		Specific struct {
			Data struct {
				External string `json:"data-file"`
			} `json:"data"`
		} `json:"format-specific"`
	}
	if e = json.Unmarshal(b, &x); e != nil {
		return 0, e
	}
	recorded := x.BackingFilename
	if !filepath.IsAbs(recorded) {
		recorded = filepath.Join(filepath.Dir(overlay), recorded)
	}
	if x.Format != "qcow2" || x.BackingFilename == "" || x.BackingFilenameFmt != "raw" || x.Specific.Data.External != "" || len(x.Snapshots) != 0 || !strings.EqualFold(filepath.Clean(recorded), filepath.Clean(base)) || x.VirtualSize <= 0 || x.VirtualSize > MaxDisk {
		return 0, fmt.Errorf("不支持 %s 使用的基础磁盘配置", filepath.Base(overlay))
	}
	return x.VirtualSize, nil
}

type Progress func(done, total int64)

func copyN(ctx context.Context, to io.Writer, from io.Reader, n int64, buf []byte, added func(int64)) error {
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		z := min(n, int64(len(buf)))
		b := buf[:int(z)]
		if _, e := io.ReadFull(from, b); e != nil {
			return e
		}
		w, e := to.Write(b)
		if e != nil {
			return e
		}
		if w != len(b) {
			return io.ErrShortWrite
		}
		n -= z
		if added != nil {
			added(z)
		}
	}
	return nil
}

type Reader struct {
	Manifest Manifest
	runs     [3][]run
	file     *os.File
	Bytes    int64
}

func (r *Reader) Close() error { return r.file.Close() }

type run struct {
	byteRange
	f *zip.File // nil is an explicit zero override
}

func hexRange(raw string) (int64, bool) {
	n, e := strconv.ParseInt(raw, 16, 64)
	return n, e == nil && n >= 0 && raw == fmt.Sprintf("%016x", n)
}

func (c Codec) Open(path string) (*Reader, error) {
	file, e := regular(path)
	if e != nil {
		return nil, e
	}
	st, e := file.Stat()
	if e != nil {
		file.Close()
		return nil, e
	}
	z, e := zip.NewReader(file, st.Size())
	if e != nil {
		file.Close()
		return nil, e
	}
	r := &Reader{file: file}
	ok := false
	defer func() {
		if !ok {
			file.Close()
		}
	}()
	if len(z.File) == 0 || len(z.File) > maxMembers {
		return nil, errors.New("不是有效的实例归档")
	}
	m := z.File[0]
	if m.Name != "instance.json" || m.UncompressedSize64 > maxMan || m.Method != zip.Store {
		return nil, errors.New("缺少实例归档清单")
	}
	f, e := m.Open()
	if e != nil {
		return nil, e
	}
	b, e := io.ReadAll(io.LimitReader(f, maxMan+1))
	f.Close()
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(b, &r.Manifest); e != nil {
		return nil, e
	}
	g := r.Manifest.Sizes
	version := r.Manifest.Settings.archiveVersion()
	if version == 0 || r.Manifest.Version != version || r.Manifest.Image != c.ImageID ||
		g[0] <= 0 || g[0] > g[1] || g[1] > MaxDisk {
		return nil, errors.New("不支持这份归档的版本、系统镜像或磁盘容量")
	}
	k, e := c.keySize()
	if e != nil {
		return nil, e
	}
	if g[2] != k {
		return nil, errors.New("本机基础系统镜像的容量与归档记录不一致")
	}
	var end [3]int64
	badRange := errors.New("归档包含无效或重叠的磁盘数据区间")
	for _, a := range z.File[1:] {
		tag, suffix, found := strings.Cut(a.Name, "/")
		i := -1
		for n, t := range streams {
			if t == tag {
				i = n
				break
			}
		}
		h, zeroLen, zero := strings.Cut(suffix, "/")
		off, canonical := hexRange(h)
		if i < 0 || !found || !canonical || off < end[i] || off >= g[i] ||
			a.Method != zip.Store || a.Mode()&os.ModeType != 0 || a.UncompressedSize64 != a.CompressedSize64 {
			return nil, badRange
		}
		var span run
		switch {
		case zero:
			n, canonical := hexRange(zeroLen)
			if i == 0 || !canonical || n == 0 || n > g[i]-off || a.UncompressedSize64 != 0 || a.CRC32 != 0 {
				return nil, badRange
			}
			span = run{byteRange: byteRange{off, n}}
		default:
			if a.UncompressedSize64 == 0 || a.UncompressedSize64 > uint64(g[i]-off) {
				return nil, badRange
			}
			span = run{byteRange{off, int64(a.UncompressedSize64)}, a}
			r.Bytes += span.size
		}
		end[i] = span.end()
		r.runs[i] = append(r.runs[i], span)
	}
	ok = true
	return r, nil
}
func newSparse(path string, size int64) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e == nil {
		e = makeSparse(f)
		if e == nil {
			e = f.Truncate(size)
		}
		if e != nil {
			f.Close()
		}
	}
	return f, e
}

type backing struct {
	f      *os.File
	ranges []byteRange
}

// Copy inherited ranges only where the overlay supplied no override, so a zero
// override stays a hole in the reconstructed sparse raw image.
func (b backing) inherit(ctx context.Context, out *os.File, delta []run, buf []byte) error {
	i := 0
	for _, span := range b.ranges {
		for cur := span.off; cur < span.end(); {
			for i < len(delta) && delta[i].end() <= cur {
				i++
			}
			n := span.end()
			if i < len(delta) {
				n = min(n, delta[i].off)
			}
			if cur < n {
				if _, e := out.Seek(cur, 0); e != nil {
					return e
				}
				if e := copyN(ctx, out, io.NewSectionReader(b.f, cur, n-cur), n-cur, buf, nil); e != nil {
					return e
				}
			}
			if i >= len(delta) || delta[i].off >= span.end() {
				break
			}
			cur = delta[i].end()
		}
	}
	return nil
}

func (r *Reader) extract(ctx context.Context, which int, path string, buf []byte, added func(int64), from backing) (err error) {
	out, e := newSparse(path, r.Manifest.Sizes[which])
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	if e = from.inherit(ctx, out, r.runs[which], buf); e != nil {
		return e
	}
	for _, run := range r.runs[which] {
		if e = ctx.Err(); e != nil {
			return e
		}
		if run.f == nil {
			continue
		}
		if _, e = out.Seek(run.off, 0); e != nil {
			return e
		}
		src, e := run.f.Open()
		if e != nil {
			return e
		}
		e = copyN(ctx, out, src, run.size, buf, added)
		if e == nil {
			var check [1]byte
			var n int
			n, e = src.Read(check[:])
			if n != 0 || e != io.EOF {
				if e == nil {
					e = errors.New("磁盘数据超出归档区间")
				}
			} else {
				e = nil
			}
		}
		src.Close()
		if e != nil {
			return e
		}
	}
	return out.Sync()
}

func (r *Reader) payloadRanges(which int) []byteRange {
	out := make([]byteRange, 0, len(r.runs[which]))
	for _, p := range r.runs[which] {
		if p.f != nil {
			out = append(out, p.byteRange)
		}
	}
	return out
}

func (r *Reader) restoreBytes() uint64 {
	// Disk runs written by the archive may start/end inside an allocation unit.
	// Bound base + merged raw scratch + newly allocated qcow2; at most one raw
	// merge file exists at a time. Zero overrides need no storage.
	const block = 64 << 10
	var n uint64
	for i := range streams {
		for _, p := range r.runs[i] {
			if p.f != nil {
				n += uint64((p.end()+block-1)/block*block - p.off/block*block)
			}
		}
	}
	return 3 * (n + uint64((r.Manifest.Sizes[2]+block-1)/block*block))
}

// Restore writes only fixed names under a NEW caller-owned directory. Both local writable overlays
// are generated from raw bytes against the expected raw backing. Never open an archive member as qcow2.
func (c Codec) Restore(ctx context.Context, r *Reader, dir string, progress Progress, beforeRebuild func()) (err error) {
	if _, e := filepath.Rel(dir, c.KeyBase); e != nil {
		return errors.New("还原要求实例目录和原版系统镜像在同一磁盘")
	}
	parent := filepath.Dir(dir)
	if e := c.checkSpace(parent, r.restoreBytes(), errImportSpace); e != nil {
		return e
	}
	// Keep transient merge data inside the unpublished, slot-owned stage.
	base := filepath.Join(dir, "userdata.img")
	buf := make([]byte, transferBlock)
	var done int64
	added := func(n int64) {
		done += n
		if progress != nil {
			progress(done, r.Bytes)
		}
	}
	if e := r.extract(ctx, 0, base, buf, added, backing{}); e != nil {
		return e
	}
	names := [2]string{base, c.KeyBase}
	overlays := [2]string{base + ".qcow2", filepath.Join(dir, "encryptionkey.img.qcow2")}
	raw := filepath.Join(dir, "merge.raw")
	for j, external := range names {
		i := j + 1
		in, e := regular(external)
		if e != nil {
			return e
		}
		var ranges []byteRange
		if j == 0 {
			ranges = r.payloadRanges(0)
		} else {
			ranges = []byteRange{{0, r.Manifest.Sizes[2]}}
		}
		e = r.extract(ctx, i, raw, buf, added, backing{in, ranges})
		in.Close()
		if e != nil {
			return e
		}
		// Rebuilding the data disk takes most of the time. Announce it
		// before the first conversion and keep later key reads from moving
		// the progress display back to the transfer phase.
		if j == 0 && beforeRebuild != nil {
			beforeRebuild()
			progress = nil
		}
		rel, e := filepath.Rel(dir, external)
		if e != nil {
			return e
		}
		// With convert -B, the packaged qemu-img 2.12 allocates clusters
		// in large holes. Create the final chain first. The overlay may
		// have grown beyond the original backing disk.
		size := strconv.FormatInt(r.Manifest.Sizes[i], 10)
		if _, e = c.cmd(ctx, "create", "-f", "qcow2", "-F", "raw", "-b", filepath.ToSlash(rel), overlays[j], size); e != nil {
			return e
		}
		input := rawInput(raw)
		if _, e = c.cmd(ctx, "convert", "-n", "-f", "raw", "-O", "qcow2", input, overlays[j]); e != nil {
			return e
		}
		if _, e = c.info(ctx, overlays[j], external); e != nil {
			return e
		}
		if _, e = c.cmd(ctx, "compare", "-f", "raw", "-F", "qcow2", input, overlays[j]); e != nil {
			return e
		}
		if e = disk.SyncFile(overlays[j]); e != nil {
			return e
		}
		if e = os.Remove(raw); e != nil {
			return e
		}
	}
	return ctx.Err()
}
