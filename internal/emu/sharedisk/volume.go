package sharedisk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"modavd/internal/errs"
	"modavd/internal/host"
)

// Result counts allocations, not guaranteed growth in host free space.
// ImageBytes and IndexBytes are charged once across all referencing instances.
type Result struct {
	Object       string `json:"object,omitempty"`
	Content      string `json:"content_id,omitempty"`
	IndexCreated bool   `json:"index_created,omitempty"`
	VirtualBytes int64  `json:"virtual_bytes"`
	OverlayBytes int64  `json:"overlay_bytes"`
	BeforeBytes  int64  `json:"before_bytes"`
	ImageBytes   int64  `json:"image_bytes"`
	IndexBytes   int64  `json:"index_bytes"`
	MatchedBytes int64  `json:"matched_bytes,omitempty"`
	NewObject    bool   `json:"new_object,omitempty"`
	Verified     bool   `json:"verified,omitempty"`
}

// Plan holds the pool lock until the caller has published or rolled back
// the sibling. The old source overlay stays in place until Commit.
type Plan struct {
	Volume
	Result              Result
	lock                *host.FileLock
	stage               string
	before, base, ready os.FileInfo
	acquired            os.FileInfo
	previous            string
	committed           bool
	swap                *swapRecord
	pending             *object
}

// ChangedSource reports a completed layer replacement, even when the
// caller could not subsequently register the new instance.
func (p *Plan) ChangedSource() bool { return p.committed }

func (p *Plan) Image() string {
	if p.stage != "" {
		return p.stage
	}
	return p.Overlay
}

func (p *Plan) Close() {
	if p.lock == nil {
		return
	}
	defer p.lock.Unlock()
	p.lock = nil
	if p.swap != nil {
		// A failed rename may already have changed the live path. Re-read
		// the record instead of using in-memory rollback assumptions.
		if err := recoverLocked(filepath.Dir(p.Overlay)); err != nil {
			p.warn(recoveryError(err))
			return
		}
		p.pending = nil
	}
	if p.stage != "" {
		_ = os.Remove(p.stage)
	}
	if p.Result.NewObject && !p.committed {
		if p.pending != nil {
			p.dropPending()
		} else {
			_ = collect(p.parent(), p.Result.Object)
		}
	}
}

func (p *Plan) stable() error {
	if err := unchanged(p.Overlay, p.before); err != nil {
		return err
	}
	if err := unchanged(p.Local, p.base); err != nil {
		return err
	}
	if p.stage != "" {
		if err := unchanged(p.stage, p.ready); err != nil {
			return err
		}
	}
	if id := p.Result.Object; id != "" && p.pending == nil {
		if _, err := inspect(p.parent(), id); err != nil {
			return err
		}
	}
	return nil
}

// RegisterCopy checks the new layer before the manager publishes it. The
// marker is intentionally not inherited by full copies.
func (p *Plan) RegisterCopy(ctx context.Context, dir string) error {
	if filepath.Dir(dir) != p.parent() {
		return errors.New("not a sibling instance")
	}
	path := filepath.Join(dir, filepath.Base(p.Overlay))
	id := p.Result.Object
	if err := confirmLayer(path, backing(id), p.Result.VirtualBytes); err != nil {
		return broken(err)
	}
	if err := mark(dir, id); err != nil {
		return failed(ctx, err)
	}
	return nil
}

// Commit performs exactly one same-directory replacement. On an error
// following a successful rename the on-disk reference still protects its
// object. Never roll back by deleting or truncating the original path.
func (p *Plan) Commit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return failed(ctx, err)
	}
	if err := p.stable(); err != nil {
		return failed(ctx, err)
	}
	// When a shared clone needs a clean copy of a leaky layer, its
	// staged copy is for the sibling only. Never rewrite the source.
	if p.stage == "" || p.previous != "" && p.previous == p.Result.Object {
		return nil
	}
	dir := filepath.Dir(p.Overlay)
	if err := p.beginSwap(); err != nil {
		return failed(ctx, err)
	}
	if p.pending != nil {
		if err := p.linkSource(ctx); err != nil {
			return failed(ctx, err)
		}
	}
	if p.previous == "" {
		if err := mark(dir, p.Result.Object); err != nil {
			return failed(ctx, err)
		}
	}
	if err := replace(p.stage, p.Overlay); err != nil {
		return errs.Wrap(errs.Internal, err, fmt.Sprintf("无法确认数据盘已保存，请保持关机并检查磁盘（%v）", err))
	}
	p.stage = ""
	p.committed = true
	if err := p.swap.reconcile(dir); err != nil {
		return recoveryError(err)
	}
	p.swap = nil
	if p.previous != "" && p.previous != p.Result.Object {
		p.warn(collect(p.parent(), p.previous))
	}
	return nil
}

// Prepare accepts clone, share, detach, shared (status) and verify-shared. Reusing
// a shared source copies only its private layer. Cleanup reads metadata,
// never game contents.
func (v Volume) Prepare(ctx context.Context, action string) (*Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, failed(ctx, err)
	}
	lock, err := poolLock(v.parent())
	if err != nil {
		return nil, err
	}
	if err = recoverLocked(filepath.Dir(v.Overlay)); err != nil {
		lock.Unlock()
		return nil, recoveryError(err)
	}
	// Status and verification must not collect unrelated objects.
	if action == "clone" || action == "share" || action == "detach" {
		v.warn(sweep(v.parent()))
	}
	p := &Plan{Volume: v, lock: lock}
	if err = p.prepare(ctx, action); err != nil {
		p.Close()
		return nil, failed(ctx, err)
	}
	return p, nil
}

func (p *Plan) prepare(ctx context.Context, action string) (err error) {
	p.before, err = regular(p.Overlay)
	if err != nil {
		return err
	}
	p.base, err = regular(p.Local)
	if err != nil {
		return err
	}
	if action == "share" || action == "clone" || action == "detach" {
		if err = checkVolume(p.Overlay); err != nil {
			return err
		}
	}
	p.previous, err = current(p.Overlay, action == "verify-shared")
	if err != nil {
		return err
	}
	src, err := p.validate(ctx, p.previous)
	if err != nil {
		return err
	}
	h := src.imageHeader
	size, err := allocated(p.Overlay)
	if err != nil {
		return err
	}
	r := &p.Result
	r.BeforeBytes, r.OverlayBytes, r.VirtualBytes = size, size, h.size
	if p.previous != "" && action != "verify-shared" {
		if err = p.describe(p.previous); err != nil {
			return err
		}
	}
	switch action {
	case "shared":
		return nil
	case "clone":
		if p.previous != "" {
			if !src.layerLeaks {
				return nil
			}
			// A clean replacement of a leaking layer can also expand
			// compressed guest data. Only this layer differs from its base.
			runs, err := p.diskMap(ctx, p.Overlay, h.size, 3)
			if err != nil {
				return err
			}
			if err := p.space(max(size, mappedBytes(runs, 0))); err != nil {
				return err
			}
			return p.stageLayer(ctx, backing(p.previous), "qcow2", h.size, false)
		}
		// A snapshot promotes the old overlay directly into the pool.
		// If either input leaks, fall through to a checked conversion.
		if !src.layerLeaks && !src.seedLeaks {
			if ok, err := p.snapshot(ctx, h, nil); ok || err != nil {
				return err
			}
		}
	case "verify-shared":
		if p.previous == "" {
			return errs.New(errs.InvalidArgument, "实例未使用共享数据盘")
		}
		obj, err := inspect(p.parent(), p.previous)
		switch {
		case err == errAttributes:
			err = p.verifyRestored(ctx, obj)
		case err != nil:
			return broken(err)
		case obj.checksum() == "":
			if _, err = p.ensureIndex(ctx, obj); err != nil {
				return err
			}
			r.IndexCreated = true
			return p.describe(p.previous)
		default:
			err = p.verifyContents(ctx, obj)
		}
		if err != nil {
			return err
		}
		if err = p.describe(p.previous); err != nil {
			return err
		}
		r.Verified = true
		return p.stable()
	case "detach":
		if p.previous == "" {
			return errs.New(errs.InvalidArgument, "实例未使用共享数据盘")
		}
		r.Object, r.Content, r.ImageBytes, r.IndexBytes = "", "", 0, 0
		return p.stageLayer(ctx, filepath.Base(p.Local), src.format, h.size, false)
	case "share":
		if p.previous != "" {
			obj, err := inspect(p.parent(), p.previous)
			if err != nil {
				return err
			}
			if obj.checksum() == "" {
				if _, err = p.ensureIndex(ctx, obj); err != nil {
					return err
				}
				r.IndexCreated = true
				return p.describe(p.previous)
			}
			return nil
		}
	default:
		return errs.New(errs.InvalidArgument, "未知的共享数据盘操作")
	}

	x, err := p.buildIndex(ctx, h.size, p.Overlay, p.Local)
	if err != nil {
		return err
	}
	found, hits, err := p.choose(ctx, x)
	if err != nil {
		return err
	}
	if found.ID == "" {
		if action == "share" && !src.layerLeaks && !src.seedLeaks {
			if ok, e := p.snapshot(ctx, h, x); ok || e != nil {
				return e
			}
		}
		found, err = p.publishObject(ctx, x)
		if err != nil {
			return err
		}
		r.NewObject, r.IndexCreated, r.Object = true, true, found.ID
	} else {
		r.MatchedBytes = int64(hits) * cluster
	}
	if err = p.describe(found.ID); err != nil {
		return err
	}
	exact := found.checksum() == x.id
	if !exact {
		if err = p.space(int64(found.Blocks+x.count-2*hits) * cluster); err != nil {
			return err
		}
	}
	return p.stageLayer(ctx, backing(found.ID), "qcow2", h.size, exact)
}

func (p *Plan) describe(id string) error {
	o, err := inspect(p.parent(), id)
	if err != nil {
		return err
	}
	r := &p.Result
	r.Object = id
	if r.ImageBytes, err = o.imageBytes(); err != nil {
		return err
	}
	r.Content = o.checksum()
	r.IndexBytes = 0
	for _, name := range []string{objectMeta, objectIndex} {
		if name == objectIndex && r.Content == "" {
			continue
		}
		n, err := allocated(o.path(name))
		if err != nil {
			return err
		}
		r.IndexBytes += n
	}
	return nil
}

func (p *Plan) stageLayer(ctx context.Context, rel, format string, size int64, exact bool) error {
	f, err := os.CreateTemp(filepath.Dir(p.Overlay), ".modavd-share-*.tmp")
	if err != nil {
		return err
	}
	p.stage = f.Name()
	if err = f.Close(); err != nil {
		return err
	}
	p.report("layer", 0, 1)
	if p.pending != nil {
		err = p.emptyLayer(ctx, p.stage, rel, size)
	} else {
		err = p.makeLayer(ctx, p.stage, rel, format, size, exact, p.previous)
	}
	if err != nil {
		return err
	}
	p.ready, err = regular(p.stage)
	if err != nil {
		return err
	}
	p.Result.OverlayBytes, err = allocated(p.stage)
	if err != nil {
		return err
	}
	return p.stable()
}
