package instancearchive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

type extent struct {
	Start, Length          int64
	Depth                  int
	Zero, Data, Compressed bool
	Offset                 *int64
}

type byteRange struct{ off, size int64 }

func (r byteRange) end() int64 { return r.off + r.size }

type mappedRun struct {
	byteRange           // guest range
	offset        int64 // physical offset, or guest offset when convert is true
	zero, convert bool
}

type diskPlan struct {
	path    string
	format  string
	size    int64
	runs    []mappedRun
	bytes   uint64
	members uint64
	scratch bool
}

const transferBlock = 1 << 20

// Export the local raw data disk once. Overlay records are only the guest ranges
// contributed by the top layer; a missing record means "inherit from the base".
func (c Codec) plan(ctx context.Context, path, format string, size int64) (diskPlan, error) {
	p := diskPlan{path: path, format: format, size: size}
	data, e := c.cmd(ctx, "map", "-f", format, "--output=json", path)
	if e != nil {
		return p, e
	}
	var extents []extent
	if e = json.Unmarshal(data, &extents); e != nil {
		return p, e
	}
	var ranges []byteRange
	var allocated bool
	if format == "raw" {
		f, e := regular(path)
		if e != nil {
			return p, e
		}
		ranges, allocated, e = rawAllocation(f, size)
		f.Close()
		if e != nil {
			return p, e
		}
	}
	add := func(r mappedRun) {
		p.runs = append(p.runs, r)
		if r.zero {
			p.members++
		} else {
			p.bytes += uint64(r.size)
			// Non-zero and zero chunks may alternate within a coarse map range.
			p.members += uint64((r.size + transferBlock - 1) / transferBlock)
		}
		p.scratch = p.scratch || r.convert
	}
	var end int64
	at := 0
	for _, r := range extents {
		if e := ctx.Err(); e != nil {
			return p, e
		}
		if r.Start != end || r.Length <= 0 || r.Length > size-end {
			return p, errors.New("磁盘数据区间不合法")
		}
		end += r.Length
		if r.Depth > 0 && format != "raw" {
			continue // inherited data is not copied twice
		}
		if r.Zero {
			if format != "raw" {
				add(mappedRun{byteRange: byteRange{r.Start, r.Length}, zero: true})
			}
			continue
		}
		if r.Depth != 0 || !r.Data || (r.Offset != nil && (*r.Offset < 0 || *r.Offset > (1<<63-1)-r.Length)) {
			return p, errors.New("无法读取映射的磁盘数据")
		}
		if r.Offset == nil || r.Compressed {
			if format == "raw" {
				return p, errors.New("qemu-img 无法定位原始磁盘的数据")
			}
			add(mappedRun{byteRange: byteRange{r.Start, r.Length}, offset: r.Start, convert: true})
			continue
		}
		off := *r.Offset
		if !allocated {
			add(mappedRun{byteRange: byteRange{r.Start, r.Length}, offset: off})
			continue
		}
		// Intersect QEMU's mapping with the actual allocation of the raw file.
		// For a raw image the mapping is ordered and identity at the byte level.
		if off != r.Start {
			return p, errors.New("无法读取映射的磁盘数据")
		}
		for at < len(ranges) && ranges[at].end() <= off {
			at++
		}
		for n := at; n < len(ranges) && ranges[n].off < end; n++ {
			a, b := max(off, ranges[n].off), min(end, ranges[n].end())
			if a < b {
				add(mappedRun{byteRange: byteRange{a, b - a}, offset: a})
			}
		}
	}
	if end != size {
		return p, errors.New("磁盘数据映射不完整")
	}
	return p, nil
}

type archiveZip struct {
	*zip.Writer
	members int
}

func (z *archiveZip) member(name string) (io.Writer, error) {
	if z.members >= maxMembers {
		return nil, errors.New("实例归档的数据区间过多")
	}
	z.members++
	return z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
}

func (c Codec) writeDisk(ctx context.Context, z *archiveZip, tag string, p diskPlan, scratch string, buf, zeros []byte, progress Progress) (err error) {
	f, e := regular(p.path)
	if e != nil {
		return e
	}
	defer f.Close()
	var raw *os.File
	if p.scratch {
		// The one case where QEMU cannot supply a readable byte offset. The export
		// volume has already budgeted the entire logical length of this scratch disk.
		tmp, e := os.MkdirTemp(scratch, ".modavd-image-*")
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
		path := filepath.Join(tmp, "disk.raw")
		out, e := newSparse(path, p.size)
		if e != nil {
			return e
		}
		if e = out.Close(); e != nil {
			return e
		}
		if _, e = c.cmd(ctx, "convert", "-n", "-f", p.format, "-O", "raw", p.path, path); e != nil {
			return e
		}
		raw, e = regular(path)
		if e != nil {
			return e
		}
		defer raw.Close()
	}
	zero := func(off, size int64) error {
		_, e := z.member(fmt.Sprintf("%s/%016x/%016x", tag, off, size))
		return e
	}
	for _, r := range p.runs {
		if e := ctx.Err(); e != nil {
			return e
		}
		if r.zero {
			if e := zero(r.off, r.size); e != nil {
				return e
			}
			continue
		}
		in := f
		if r.convert {
			in = raw
		}
		reader := io.NewSectionReader(in, r.offset, r.size)
		var w io.Writer
		zeroStart := int64(-1)
		for next := r.off; next < r.end(); {
			if e := ctx.Err(); e != nil {
				return e
			}
			n := min(int64(len(buf)), r.end()-next)
			if _, e := io.ReadFull(reader, buf[:n]); e != nil {
				return e
			}
			if bytes.Equal(buf[:n], zeros[:n]) {
				w = nil
				if p.format != "raw" && zeroStart < 0 {
					zeroStart = next
				}
			} else {
				if zeroStart >= 0 {
					if e := zero(zeroStart, next-zeroStart); e != nil {
						return e
					}
					zeroStart = -1
				}
				if w == nil {
					w, e = z.member(fmt.Sprintf("%s/%016x", tag, next))
					if e != nil {
						return e
					}
				}
				if _, e := w.Write(buf[:n]); e != nil {
					return e
				}
			}
			next += n
			if progress != nil {
				progress(next, p.size)
			}
		}
		if zeroStart >= 0 {
			if e := zero(zeroStart, r.end()-zeroStart); e != nil {
				return e
			}
		}
	}
	if progress != nil {
		progress(p.size, p.size)
	}
	return nil
}

func (c Codec) Write(ctx context.Context, dir, path string, settings Settings, progress Progress) error {
	version := settings.archiveVersion()
	if version == 0 {
		return errors.New("不支持这份归档的版本、系统镜像或磁盘容量")
	}
	keyLen, e := c.keySize()
	if e != nil {
		return e
	}
	base := filepath.Join(dir, "userdata.img")
	overlay := base + ".qcow2"
	key := filepath.Join(dir, "encryptionkey.img.qcow2")
	f, e := regular(base)
	if e != nil {
		return e
	}
	st, e := f.Stat()
	f.Close()
	if e != nil {
		return e
	}
	baseSize := st.Size()
	n, e := c.info(ctx, overlay, base)
	if e != nil {
		return e
	}
	k, e := c.info(ctx, key, c.KeyBase)
	if e != nil {
		return e
	}
	if baseSize <= 0 || baseSize > n || k != keyLen {
		return errors.New("实例磁盘容量与后备镜像不匹配")
	}
	if _, e = os.Lstat(path); !errors.Is(e, fs.ErrNotExist) {
		if e == nil {
			e = fs.ErrExist
		}
		return e
	}
	sizes := [3]int64{baseSize, n, k}
	var plans [3]diskPlan
	var need, scratch uint64
	for i, p := range []string{base, overlay, key} {
		format := "qcow2"
		if i == 0 {
			format = "raw"
		}
		plan, e := c.plan(ctx, p, format, sizes[i])
		if e != nil {
			return e
		}
		plans[i] = plan
		// Allow for the local/central ZIP64 headers and the one manifest.
		need += plan.bytes + 256*min(maxMembers, plan.members)
		if plan.scratch {
			scratch = max(scratch, uint64(plan.size))
		}
	}
	parent := filepath.Dir(path)
	if e := c.checkSpace(parent, need+scratch+maxMan, errExportSpace); e != nil {
		return e
	}
	f, e = os.CreateTemp(parent, ".modavd-export-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	z := archiveZip{Writer: zip.NewWriter(f)}
	w, e := z.member("instance.json")
	if e != nil {
		return e
	}
	m := Manifest{version, c.ImageID, settings, sizes}
	manifest, e := json.Marshal(m)
	if e != nil {
		return e
	}
	if len(manifest) > maxMan {
		return errors.New("不是有效的实例归档")
	}
	if _, e = w.Write(manifest); e != nil {
		return e
	}
	buf, zeros := make([]byte, transferBlock), make([]byte, transferBlock)
	off, total := int64(0), baseSize+n+k
	for i, p := range plans {
		if e = c.writeDisk(ctx, &z, streams[i], p, parent, buf, zeros, func(done, _ int64) {
			if progress != nil {
				progress(off+done, total)
			}
		}); e != nil {
			return e
		}
		off += p.size
	}
	if e = z.Close(); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return publishNew(f.Name(), path)
}
