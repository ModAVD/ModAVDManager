// Package sharedisk manages immutable data-disk objects shared by sibling
// instances. The emulator reads a native qcow2 chain; only offline operations
// build or search the index.
package sharedisk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"runtime"
	"sort"
	"sync"
)

// The guest offset matters. A backing file can supply a block only at the
// same logical address. Host offsets, qcow2 metadata and holes are not data.
const (
	cluster     = 64 << 10
	batch       = 4 << 20
	maxDisk     = 512 << 30
	magic       = "MAVDIDX1"
	headerBytes = int64(len(magic) + 8)
	recordBytes = 4 + sha256.Size
)

type block struct {
	slot uint32
	hash [sha256.Size]byte
}

type index struct {
	size int64
	// Independent workers fill disjoint 4 MiB ranges. Leave holes nil and
	// traverse in guest order regardless of the physical map or CPU count.
	parts [][]block
	count int
	id    string
}

type extent struct {
	Start, Length          int64
	Depth                  int
	Data, Zero, Compressed bool
	Offset                 *int64
}

// Logical ranges are also useful for estimating rebase writes when the
// underlying data is compressed and cannot be read by physical offset.
func mapRanges(data []byte, size int64, layers int) ([]extent, error) {
	var runs []extent
	if err := json.Unmarshal(data, &runs); err != nil {
		return nil, err
	}
	var end int64
	for _, r := range runs {
		if r.Start != end || r.Length <= 0 || r.Length > size-end || r.Depth < 0 || r.Depth >= layers || !r.Zero && !r.Data {
			return nil, errors.New("invalid qemu-img map range")
		}
		end += r.Length
	}
	if end != size {
		return nil, errors.New("incomplete qemu-img map")
	}
	return runs, nil
}

var errEncoded = errors.New("qcow2 data requires decoding")

func parseMap(data []byte, size int64, files []*os.File) ([]extent, error) {
	runs, err := mapRanges(data, size, len(files))
	if err != nil {
		return nil, err
	}
	ends := make([]int64, len(files))
	for i, f := range files {
		stat, err := f.Stat()
		if err != nil {
			return nil, err
		}
		ends[i] = stat.Size()
	}
	for _, r := range runs {
		if r.Zero {
			continue
		}
		// qemu-img 2.12 omits the offset for compressed data. Newer
		// versions can report compression explicitly.
		if r.Offset != nil && (*r.Offset < 0 || *r.Offset >= ends[r.Depth]) {
			return nil, errors.New("out-of-bounds data")
		}
		if r.Compressed || r.Offset == nil {
			err = errEncoded
		} else if *r.Offset > ends[r.Depth]-r.Length {
			return nil, errors.New("out-of-bounds data")
		}
	}
	return runs, err
}

func scan(ctx context.Context, size int64, runs []extent, files []*os.File, progress func(int, int)) (*index, error) {
	if size <= 0 || size > maxDisk || size%cluster != 0 {
		return nil, errors.New("unsupported disk size")
	}
	n := int((size + batch - 1) / batch)
	idx := &index{size: size, parts: make([][]block, n)}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	var mu sync.Mutex
	var first error
	jobs := make(chan int)
	done := 0
	for range min(6, runtime.GOMAXPROCS(0), n) {
		workers.Go(func() {
			buf := make([]byte, batch)
			for i := range jobs {
				off := int64(i) * batch
				end := min(off+batch, size)
				b, err := readBatch(buf[:end-off], off, end, runs, files)
				idx.parts[i] = b
				mu.Lock()
				if err != nil && first == nil {
					first = err
					cancel()
				}
				done++
				idx.count += len(b)
				if progress != nil && (done%32 == 0 || done == n) {
					progress(done, n)
				}
				mu.Unlock()
			}
		})
	}
send:
	for i := range n {
		select {
		case <-ctx.Done():
			break send
		case jobs <- i:
		}
	}
	close(jobs)
	workers.Wait()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h := sha256.New()
	if err := idx.write(ctx, h); err != nil {
		return nil, err
	}
	idx.id = hex.EncodeToString(h.Sum(nil))
	return idx, nil
}

var emptyCluster [cluster]byte

func readBatch(buf []byte, off, end int64, runs []extent, files []*os.File) ([]block, error) {
	at := sort.Search(len(runs), func(i int) bool { return runs[i].Start+runs[i].Length > off })
	if at == len(runs) {
		return nil, io.ErrUnexpectedEOF
	}
	if r := runs[at]; r.Zero && r.Start+r.Length >= end {
		return nil, nil
	}
	for _, r := range runs[at:] {
		if r.Start >= end {
			break
		}
		start, stop := max(off, r.Start), min(end, r.Start+r.Length)
		piece := buf[start-off : stop-off]
		if r.Zero {
			clear(piece)
		} else if _, err := files[r.Depth].ReadAt(piece, *r.Offset+(start-r.Start)); err != nil {
			return nil, err
		}
	}
	var result []block
	for j := 0; j < len(buf); j += cluster {
		data := buf[j : j+cluster]
		if bytes.Equal(data, emptyCluster[:]) {
			continue
		}
		if result == nil {
			result = make([]block, 0, len(buf)/cluster)
		}
		result = append(result, block{uint32((off + int64(j)) / cluster), sha256.Sum256(data)})
	}
	return result, nil
}

// write is the canonical, endian-independent serialization. An ID is the
// SHA-256 of the entire stream, including version, virtual length and slots.
func (x *index) write(ctx context.Context, w io.Writer) error {
	buf := make([]byte, 0, 128<<10)
	buf = append(buf, magic...)
	buf = binary.BigEndian.AppendUint64(buf, uint64(x.size))
	for _, part := range x.parts {
		for _, b := range part {
			if cap(buf)-len(buf) < recordBytes {
				if err := ctx.Err(); err != nil {
					return err
				}
				if _, err := w.Write(buf); err != nil {
					return err
				}
				buf = buf[:0]
			}
			buf = binary.BigEndian.AppendUint32(buf, b.slot)
			buf = append(buf, b.hash[:]...)
		}
	}
	_, err := w.Write(buf)
	return err
}

// The key space is bounded and every guest slot has at most one digest.
// A direct-address SHA-256 table avoids hashing the 36-byte key again. A
// sparse page stores its occupancy mask and reuses the sorted digests from
// the scan. Rank within the mask gives the exact position in constant time.
// The lookup uses no per-probe allocation and no collision chains.
const slotsPerPage = batch / cluster

type hashPage struct {
	used   uint64
	blocks []block
}
type lookup []hashPage

func (x *index) table() lookup {
	t := make(lookup, len(x.parts))
	for i, part := range x.parts {
		var used uint64
		for j := range part {
			used |= uint64(1) << (part[j].slot % slotsPerPage)
		}
		t[i] = hashPage{used: used, blocks: part}
	}
	return t
}

func (t lookup) contains(b block) bool {
	page := b.slot / slotsPerPage
	if int(page) >= len(t) {
		return false
	}
	p := &t[page]
	bit := uint64(1) << (b.slot % slotsPerPage)
	if p.used&bit == 0 {
		return false
	}
	pos := bits.OnesCount64(p.used & (bit - 1))
	return p.blocks[pos].hash == b.hash
}

func (t lookup) match(ctx context.Context, r io.Reader, id string, size, length int64) (int, error) {
	if length < headerBytes || (length-headerBytes)%recordBytes != 0 || (length-headerBytes)/recordBytes > size/cluster {
		return 0, errors.New("invalid index length")
	}
	h := sha256.New()
	stream := io.TeeReader(r, h)
	var head [headerBytes]byte
	if _, err := io.ReadFull(stream, head[:]); err != nil {
		return 0, err
	}
	if string(head[:len(magic)]) != magic || binary.BigEndian.Uint64(head[len(magic):]) != uint64(size) {
		return 0, errors.New("invalid index header")
	}
	hits := 0
	var next uint32
	buf := make([]byte, recordBytes*4096)
	for left := length - headerBytes; left > 0; {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		data := buf[:min(int64(len(buf)), left)]
		if _, err := io.ReadFull(stream, data); err != nil {
			return 0, err
		}
		left -= int64(len(data))
		for len(data) > 0 {
			b := block{binary.BigEndian.Uint32(data), [32]byte(data[4:recordBytes])}
			if b.slot < next || int64(b.slot) >= size/cluster {
				return 0, errors.New("invalid index slot")
			}
			next = b.slot + 1
			if t.contains(b) {
				hits++
			}
			data = data[recordBytes:]
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != id {
		return 0, fmt.Errorf("index checksum mismatch for %s", id)
	}
	return hits, nil
}
