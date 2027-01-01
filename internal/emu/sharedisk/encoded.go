package sharedisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// Consecutive physical ranges can hit the same output cluster.
type clusterCount struct{ bytes, end int64 }

func (c *clusterCount) add(start, length int64) {
	first := max(c.end, start/cluster)
	c.end = (start + length + cluster - 1) / cluster
	c.bytes += (c.end - first) * cluster
}

// Count whole destination clusters touched by data at this depth.
func mappedBytes(runs []extent, depth int) int64 {
	var count clusterCount
	for _, r := range runs {
		if r.Zero || r.Depth != depth {
			continue
		}
		count.add(r.Start, r.Length)
	}
	return count.bytes
}

// Windows may describe the entire sparse raw seed as data. Charge its
// allocated ranges once instead of treating every hole as a guest write.
func snapshotBytes(ctx context.Context, runs []extent, depth int, seed string) (int64, error) {
	n := mappedBytes(runs, depth)
	if seed == "" {
		return n, nil
	}
	format, err := localFormat(seed)
	if err != nil {
		return 0, err
	}
	if format == "raw" {
		raw, err := rawClusterBytes(ctx, seed)
		return n + min(raw, mappedBytes(runs, depth+1)), err
	}
	return n + mappedBytes(runs, depth+1), nil
}

// Materialize only for indexing when qemu-img cannot map guest bytes to
// physical offsets. The source and its backing chain stay read-only. The
// pool lock protects this scratch directory from other cleanup attempts.
func (v Volume) indexEncoded(ctx context.Context, size int64, runs []extent, paths []string) (x *index, err error) {
	var seed string
	if len(paths) > 1 {
		seed = paths[1]
	}
	n, err := snapshotBytes(ctx, runs, 0, seed)
	if err != nil {
		return nil, err
	}
	if err = v.space(min(n, size)); err != nil {
		return nil, err
	}
	pool, err := v.ensurePool()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(pool, ".build-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, removeStage(dir)) }()
	image := filepath.Join(dir, objectImage)
	if err = v.convertStandalone(ctx, paths[0], image, size); err != nil {
		return nil, err
	}
	if _, err = v.command(ctx, "compare", "-q", "-f", "qcow2", "-F", "qcow2", paths[0], image); err != nil {
		return nil, err
	}
	return v.scanImage(ctx, size, []string{image}, false)
}

func (v Volume) diskMap(ctx context.Context, path string, size int64, layers int) ([]extent, error) {
	out, err := v.command(ctx, "map", "-f", "qcow2", "--output=json", path)
	if err != nil {
		return nil, err
	}
	return mapRanges(out, size, layers)
}

// Rebase can expand compressed data in any layer, including an unindexed
// shared snapshot. Inspect the logical map before creating the destination.
func (v Volume) rebaseBytes(ctx context.Context, obj object, target, format string) (int64, error) {
	base, err := obj.estimate()
	if err != nil {
		return 0, err
	}
	layers := 2
	if obj.Seed != "" {
		layers++
	}
	runs, err := v.diskMap(ctx, v.Overlay, obj.Virtual, layers)
	if err != nil {
		return 0, err
	}
	if obj.checksum() == "" {
		expanded, err := snapshotBytes(ctx, runs, 1, obj.path(obj.Seed))
		if err != nil {
			return 0, err
		}
		base = max(base, expanded)
	}
	var local int64
	if format == "raw" {
		local, err = rawClusterBytes(ctx, target)
		if err != nil {
			return 0, err
		}
	} else {
		h, err := header(target)
		if err != nil {
			return 0, err
		}
		seed, err := v.diskMap(ctx, target, h.size, 1)
		if err != nil {
			return 0, err
		}
		local = mappedBytes(seed, 0)
	}
	return min(obj.Virtual, base+mappedBytes(runs, 0)+local), nil
}
