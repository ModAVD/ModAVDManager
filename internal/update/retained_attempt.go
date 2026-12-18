package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The work tree and journal are outside the verified-stage fingerprint. Only
// complete, verified files become visible in stage/emulator. The journal lets
// retries and staged/begin recovery restore the original publisher stage.
func (l layout) retainedWork() string    { return filepath.Join(l.stage(), "retained-copy-work") }
func (l layout) retainedJournal() string { return filepath.Join(l.stage(), "retained-copy.json") }

func retainedAttemptPlan(files map[string]fileSpec, fingerprint string) *jsonord.Obj {
	p := jsonord.NewObject().Obj()
	p.Set("fingerprint", jsonord.NewString(fingerprint))
	entries := jsonord.NewObject()
	for rel, spec := range files {
		e := jsonord.NewObject()
		e.Obj().Set("size", jsonord.NewInt(spec.size))
		e.Obj().Set("sha256", jsonord.NewString(spec.sha256))
		entries.Obj().Set(emulatorPrefix+rel, e)
	}
	p.Set("files", entries)
	return p
}

func (l layout) publishRetainedAttempt(ctx context.Context, files map[string]fileSpec, fingerprint string) ([]string, error) {
	names := make([]string, 0, len(files))
	for rel := range files {
		names = append(names, rel)
	}
	sort.Strings(names)
	// Assert every destination is absent before recording intent. Never replace
	// legitimate staged content, even if it happens to have the same bytes.
	for _, rel := range names {
		dst, err := retainedPath(l.stageEmulator(), rel, true)
		if err != nil {
			return nil, err
		}
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			return nil, packageError("暂存区已包含经典引擎文件：%s", rel)
		}
	}
	if err := l.writeJSON(l.retainedJournal(), retainedAttemptPlan(files, fingerprint)); err != nil {
		return nil, err
	}
	var paths []string
	for _, rel := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		src := filepath.Join(l.retainedWork(), filepath.FromSlash(rel))
		dst, err := retainedPath(l.stageEmulator(), rel, true)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return nil, err
		}
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			return nil, packageError("暂存区已包含经典引擎文件：%s", rel)
		}
		if err := renameRetainedFile(src, dst); err != nil {
			return nil, err
		}
		if rel != retainedClassicFile {
			paths = append(paths, dst)
		}
	}
	return paths, nil
}

func (l layout) discardRetainedAttempt(st *jsonord.Obj) error {
	meta := l.retainedJournal()
	if fi, err := os.Lstat(meta); err == nil {
		if !fi.Mode().IsRegular() || isReparsePoint(fi) || fi.Size() > 256<<10 {
			return fmt.Errorf("invalid retained-copy journal")
		}
		plan, ok, err := loadManifest(meta)
		if err != nil || !ok {
			return fmt.Errorf("unreadable retained-copy journal: %v", err)
		}
		expected, _ := st.Get("staged").Obj().Get("fingerprint").Str()
		if expected == "" || manifestString(plan, "fingerprint") != expected {
			return fmt.Errorf("retained-copy journal does not belong to this stage")
		}
		// The installed receipt uses a reserved name which the package verifier
		// always rejects. Parse it separately from ordinary manifest paths.
		input := plan.Get("files").Obj()
		key := emulatorPrefix + retainedClassicFile
		special := input.Get(key)
		size, sizeOK := special.Obj().Get("size").Int()
		sum, sumOK := special.Obj().Get("sha256").Str()
		if !sizeOK || size <= 0 || !sumOK || !sha256Hex.MatchString(sum) {
			return fmt.Errorf("invalid retained-copy receipt entry")
		}
		input.Delete(key)
		files, err := manifestFiles(plan)
		if err != nil {
			return err
		}
		files[key] = fileSpec{size: size, sha256: sum}
		for name, spec := range files {
			if name != key && !rootRetainedPath(name) {
				return fmt.Errorf("invalid retained-copy journal entry")
			}
			rel := name[len(emulatorPrefix):]
			src, err := retainedPath(l.retainedWork(), rel, true)
			if err != nil {
				return err
			}
			if _, err := os.Lstat(src); err == nil {
				continue /* this file was not published */
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			dst, err := retainedPath(l.stageEmulator(), rel, true)
			if err != nil {
				return err
			}
			if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
				continue /* already undone */
			} else if err != nil {
				return err
			}
			if err := verifyRetainedFile(dst, spec); err != nil {
				return err
			}
			if err := os.Remove(dst); err != nil {
				return err
			}
		}
		if err := os.Remove(meta); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return l.toTrash(l.retainedWork())
}

func rootRetainedPath(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), emulatorPrefix) && root.RetainableClassicPath(name)
}
