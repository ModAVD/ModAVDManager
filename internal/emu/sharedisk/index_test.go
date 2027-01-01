package sharedisk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestLogicalIndex(t *testing.T) {
	// The first cluster spans two files. The next cluster is an explicit
	// zero, followed by the same nonzero bytes at a different address.
	half := cluster / 2
	a := bytes.Repeat([]byte{0xa5}, half)
	b := bytes.Repeat([]byte{0x5a}, half)
	head := append(append([]byte{}, a...), b...)
	file := func(name string, data []byte) *os.File {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	physical := []*os.File{file("layer", append(append([]byte{}, head...), a...)), file("base", b)}
	raw := append(append(append([]byte{}, head...), make([]byte, cluster)...), head...)
	views := []*os.File{file("flat", raw)}
	layered := []byte(`[{"start":0,"length":32768,"depth":0,"data":true,"offset":65536},
        {"start":32768,"length":32768,"depth":1,"data":true,"offset":0},
        {"start":65536,"length":65536,"depth":0,"zero":true},
        {"start":131072,"length":65536,"depth":0,"data":true,"offset":0}]`)
	const size = 3 * cluster
	indexOf := func(data []byte, files []*os.File) *index {
		t.Helper()
		runs, err := parseMap(data, size, files)
		if err != nil {
			t.Fatal(err)
		}
		x, err := scan(t.Context(), size, runs, files, nil)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	x := indexOf(layered, physical)
	y := indexOf([]byte(`[{"start":0,"length":196608,"data":true,"offset":0}]`), views)
	if x.count != 2 || x.id != y.id {
		t.Fatalf("different logical content: %+v %+v", x, y)
	}
	h := sha256.Sum256(head)
	table := x.table()
	if !table.contains(block{0, h}) || !table.contains(block{2, h}) || table.contains(block{1, h}) {
		t.Fatal("wrong cluster position")
	}
	// Independently encode the durable wire format.
	want := binary.BigEndian.AppendUint64([]byte("MAVDIDX1"), size)
	for _, pos := range []uint32{0, 2} {
		want = binary.BigEndian.AppendUint32(want, pos)
		want = append(want, h[:]...)
	}
	if x.id != digest(want) {
		t.Fatalf("format changed: %s", x.id)
	}
	n, err := table.match(t.Context(), bytes.NewReader(want), x.id, size, int64(len(want)))
	if err != nil || n != 2 {
		t.Fatalf("hits %d, %v", n, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = table.match(canceled, bytes.NewReader(want), x.id, size, int64(len(want))); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, tc := range []string{"format", "size", "order", "bounds", "duplicate", "digest", "truncated", "length"} {
		t.Run(tc, func(t *testing.T) {
			buf := bytes.Clone(want)
			length := int64(len(buf))
			switch tc {
			case "format":
				buf[0] ^= 1
			case "size":
				buf[10] ^= 1
			case "order":
				binary.BigEndian.PutUint32(buf[headerBytes:], 2)
				binary.BigEndian.PutUint32(buf[headerBytes+recordBytes:], 1)
			case "bounds":
				binary.BigEndian.PutUint32(buf[headerBytes+recordBytes:], 3)
			case "duplicate":
				binary.BigEndian.PutUint32(buf[headerBytes+recordBytes:], 0)
			case "digest":
				buf[len(buf)-1] ^= 1
			case "truncated":
				buf = buf[:len(buf)-1]
			case "length":
				length--
			}
			id := digest(buf)
			if tc == "digest" {
				id = x.id
			}
			if _, e := table.match(t.Context(), bytes.NewReader(buf), id, size, length); e == nil {
				t.Error("accepted damaged index")
			}
		})
	}
}

func TestMapRejectsUnsafeRanges(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.Truncate(cluster); err != nil {
		t.Fatal(err)
	}
	for _, desc := range []string{
		`[]`, `[{"length":1,"zero":true}]`, `[{"start":1,"length":65535,"zero":true}]`,
		`[{"length":-1,"zero":true}]`, `[{"length":65537,"zero":true}]`,
		`[{"length":65536,"depth":1,"data":true,"offset":0}]`,
		`[{"length":65536,"data":true,"offset":-1}]`, `[{"length":65536,"data":true,"offset":1}]`,
		`[{"length":65536,"data":true}]`, `[{"length":65536,"data":true,"offset":0,"compressed":true}]`,
		`[{"length":65536,"data":false,"zero":false,"offset":0}]`,
	} {
		if _, err = parseMap([]byte(desc), cluster, []*os.File{f}); err == nil {
			t.Errorf("accepted %s", desc)
		}
	}
	offset := int64(0)
	_, err = scan(t.Context(), int64(cluster*2), []extent{{Start: 0, Length: cluster * 2, Data: true, Offset: &offset}}, []*os.File{f}, nil)
	if err == nil {
		t.Fatal("read beyond input succeeded")
	}
}

func TestScanCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const size = 129 * batch
	_, err := scan(ctx, size, []extent{{Length: size, Zero: true}}, nil, func(done, total int) {
		if done >= 32 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, size := range []int64{0, -cluster, cluster + 1, maxDisk + cluster} {
		if _, err := scan(t.Context(), size, nil, nil, nil); err == nil {
			t.Fatalf("accepted size %d", size)
		}
	}
}

func TestObjectID(t *testing.T) {
	id := digest([]byte("image"))
	if ObjectID(backing(id)) != id {
		t.Fatal("valid ID refused")
	}
	for _, p := range []string{backing(".."), backing(id[1:]), backing(id) + "x", backing(id) + "/../data.qcow2", "/" + backing(id), backing("Z" + id[1:]), "./" + backing(id)} {
		if ObjectID(p) != "" {
			t.Fatal("bad reference accepted", p)
		}
	}
}

// Keys include the complete SHA-256 and the logical cluster number. Vary
// the working set and use a deterministic permutation, with 50% misses.
// Construction and digest computation are outside the measured loop.
func BenchmarkLookup(b *testing.B) {
	for _, n := range []int{1 << 12, 1 << 16, 1 << 19, 1 << 20} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			keys := make([]block, n)
			for i := range keys {
				var raw [8]byte
				binary.LittleEndian.PutUint64(raw[:], uint64(i))
				keys[i] = block{uint32(i), sha256.Sum256(raw[:])}
			}
			x := &index{size: int64(n) * cluster, count: n, parts: make([][]block, n/slotsPerPage)}
			for i := range x.parts {
				x.parts[i] = keys[i*slotsPerPage : (i+1)*slotsPerPage]
			}
			table := x.table()
			keys = append([]block(nil), keys...)
			for i := 1; i < n; i += 2 {
				keys[i].hash[0] ^= 1
			}
			b.ReportAllocs()
			b.ResetTimer()
			var hits int
			for i := 0; i < b.N; i++ {
				if table.contains(keys[(i*8191)&(n-1)]) {
					hits++
				}
			}
			if hits != (b.N+1)/2 {
				b.Fatal(hits)
			}
		})
	}
}

// Compare sparse and dense pages against an ordinary map, including holes,
// the high bit in each mask and the final partial page.
func TestHashPages(t *testing.T) {
	source := &index{size: cluster * 257, parts: make([][]block, 5)}
	want := make(map[block]bool)
	for i := range 257 {
		if i/64 == 2 || i/64 == 1 && i%3 == 1 {
			continue
		}
		key := block{uint32(i), sha256.Sum256([]byte{byte(i % 19)})}
		source.parts[i/64] = append(source.parts[i/64], key)
		want[key] = true
	}
	table := source.table()
	for i := range 385 {
		key := block{uint32(i), sha256.Sum256([]byte{byte(i % 19)})}
		if table.contains(key) != want[key] {
			t.Fatalf("mismatch at slot %d", i)
		}
		key.hash[31] ^= 1
		if table.contains(key) {
			t.Fatalf("accepted a different digest at slot %d", i)
		}
	}
}
