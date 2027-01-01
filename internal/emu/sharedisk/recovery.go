package sharedisk

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"modavd/internal/errs"
	"modavd/internal/root"
)

const swapName = ".modavd-share.pending"

// The source rename is the commit point. No sibling can be registered until
// the source transaction is complete. An interrupted swap therefore needs
// only the source lifecycle lock and the pool lock, in that order.
type swapRecord struct {
	Seed, From, To       string
	Before, Ready, Local fileStamp
	// Only a fresh snapshot has a temporary second name for the source.
	Build       string
	Image, Meta fileStamp
}

type fileStamp struct {
	Number           uint64
	Length, Modified int64
}

func stamp(path string, fi os.FileInfo) fileStamp {
	return fileStamp{fileNumber(path, fi), fi.Size(), fi.ModTime().UnixNano()}
}

func recoveryError(err error) error {
	return errs.Wrap(errs.PrecheckFailed, err, fmt.Sprintf("上次共享数据盘操作尚未完成，无法安全恢复（%v）", err)).
		WithAdvice("请保持关机，保留整个 avd 目录和 mas-avd.json，检查磁盘后重试")
}

// Publish a complete, flushed record, never a partially written marker.
func publishRecord(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return errors.New("unexpected existing disk record")
	}
	f, err := os.CreateTemp(dir, ".modavd-share-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return publish(f.Name(), path)
}

func (p *Plan) beginSwap() error {
	r := swapRecord{Seed: filepath.Base(p.Local), From: p.previous, To: p.Result.Object,
		Before: stamp(p.Overlay, p.before), Ready: stamp(p.stage, p.ready), Local: stamp(p.Local, p.base)}
	if p.pending != nil {
		if err := flush(p.Overlay); err != nil {
			return err
		}
		if err := unchanged(p.Overlay, p.before); err != nil {
			return err
		}
		meta := p.pending.path(objectMeta)
		st, err := regular(meta)
		if err != nil {
			return err
		}
		r.Meta = stamp(meta, st)
		r.Build = filepath.Base(p.pending.dir)
		r.Image = r.Before
		// APFS makes an independent clone. Its identity can be recorded
		// before publication without creating another name for a live file.
		if !linksSource {
			if err := p.stageImage(); err != nil {
				return err
			}
			r.Image = stamp(p.pending.path(objectImage), p.acquired)
		}
	}
	if !r.valid() {
		return errors.New("cannot identify disk files for swap")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err = publishRecord(filepath.Dir(p.Overlay), swapName, data); err != nil {
		return err
	}
	p.swap = &r
	return nil
}

func (r swapRecord) valid() bool {
	if !validSeed(r.Seed) || r.Local.Number == 0 || r.Before.Number == 0 || r.Ready.Number == 0 || r.Ready.Number == r.Before.Number {
		return false
	}
	if r.Build == "" && (r.Image != (fileStamp{}) || r.Meta != (fileStamp{})) {
		return false
	}
	if r.From != "" {
		return validID(r.From) && r.To == "" && r.Build == ""
	}
	return validID(r.To) && (r.Build == "" || (tempName(r.Build, ".build-", "") && r.Image.Number != 0 && r.Meta.Number != 0 &&
		r.Image.Length == r.Before.Length && r.Image.Modified == r.Before.Modified && (!linksSource || r.Image == r.Before)))
}

// Recover is called with the instance stopped under its lifecycle lock.
// A normal launch does not lock the pool or scan sibling instances.
func Recover(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, swapName)); os.IsNotExist(err) {
		return nil
	}
	lock, err := poolLock(filepath.Dir(dir))
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if err = recoverLocked(dir); err != nil {
		return recoveryError(err)
	}
	return nil
}

func recoverLocked(dir string) error {
	path := filepath.Join(dir, swapName)
	st, err := regular(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = directory(dir); err != nil {
		return err
	}
	if st.Size() > 4096 {
		return errors.New("oversized disk swap record")
	}
	data, err := root.ReadFileShared(path)
	if err != nil {
		return err
	}
	var r swapRecord
	if json.Unmarshal(data, &r) != nil || !r.valid() {
		return errors.New("invalid disk swap record")
	}
	return r.reconcile(dir)
}

// Commit and crash recovery use the same checks and the same finalization.
// The only authoritative decision is which layer occupies the live path.
func (r swapRecord) reconcile(dir string) error {
	overlay := filepath.Join(dir, r.Seed+".qcow2")
	fi, err := os.Lstat(overlay)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("invalid layer at disk swap")
	}
	id, err := marker(dir)
	if err != nil {
		return err
	}
	if id != "" && id != r.From && id != r.To {
		return errors.New("unexpected disk marker")
	}
	h, err := header(overlay)
	if err != nil {
		return err
	}
	actual := stamp(overlay, fi)
	expected := r.From
	switch actual {
	case r.Before:
	case r.Ready:
		expected = r.To
	default:
		return errors.New("disk replaced or modified during swap")
	}
	local := filepath.Join(dir, r.Seed)
	seed, err := regular(local)
	if err != nil {
		return err
	}
	if stamp(local, seed) != r.Local {
		return errors.New("local seed changed during swap")
	}
	if expected == "" && r.Build != "" {
		if h.base != r.Seed {
			return errors.New("unexpected snapshot backing")
		}
		if err = r.undoLink(filepath.Dir(dir), fi); err != nil {
			return err
		}
	}
	if _, err = regular(overlay); err != nil {
		return err
	}
	if expected == "" {
		if h.base != r.Seed && h.base != local {
			return errors.New("unexpected private backing")
		}
		if id != "" {
			if err = os.Remove(filepath.Join(dir, Marker)); err != nil {
				return err
			}
		}
	} else {
		if h.base != backing(expected) {
			return errors.New("unexpected shared backing")
		}
		obj, err := inspectForSeal(filepath.Dir(dir), expected, r.Image)
		if err != nil {
			return err
		}
		if obj.Virtual != h.size {
			return errors.New("unexpected shared disk size")
		}
		if r.Build != "" {
			if err = sealImage(obj, r.Image); err != nil {
				return err
			}
		}
		if id == "" {
			if err = mark(dir, expected); err != nil {
				return err
			}
		}
	}
	return finishSwap(dir)
}

// Before the rename the original path still owns every byte. Only unlink
// the second name recorded for this attempt. Never chmod a linked source.
func (r swapRecord) undoLink(parent string, original os.FileInfo) error {
	pool := filepath.Join(parent, poolName)
	if err := directory(pool); err != nil {
		return err
	}
	for _, name := range []string{r.Build, r.To} {
		dir := filepath.Join(pool, name)
		if err := directory(dir); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		image := filepath.Join(dir, objectImage)
		st, err := os.Lstat(image)
		missing := os.IsNotExist(err) && name == r.Build
		if err != nil && !missing {
			return err
		}
		meta := filepath.Join(dir, objectMeta)
		info, err := regular(meta)
		if missing && os.IsNotExist(err) {
			return syncDir(pool)
		} // interrupted while discarding
		if err != nil {
			return err
		}
		if stamp(meta, info) != r.Meta || !missing && (!st.Mode().IsRegular() || stamp(image, st) != r.Image || !transferred(original, st)) {
			// A second instance may have published the same content ID
			// after our crash. Never touch its independent, sealed image.
			if name == r.To {
				if _, e := inspect(parent, name); e == nil {
					return nil
				}
			}
			return errors.New("unexpected snapshot during rollback")
		}
		// Remove from the published namespace first, so cleanup is retryable.
		if name == r.To {
			tmp := filepath.Join(pool, r.Build)
			if err = publish(dir, tmp); err != nil {
				return err
			}
			dir = tmp
		}
		if !missing {
			if err = os.Remove(filepath.Join(dir, objectImage)); err != nil {
				return err
			}
		}
		if err = checkMembers(dir, objectMeta, objectIndex, r.Seed); err != nil {
			return err
		}
		if err = syncDir(dir); err != nil {
			return err
		}
		discard(dir)
		break
	}
	return syncDir(pool)
}

func finishSwap(dir string) error {
	if err := syncDir(dir); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, swapName)); err != nil {
		return err
	}
	return syncDir(dir)
}
