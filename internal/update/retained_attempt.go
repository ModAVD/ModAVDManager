package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The work tree and journal are outside the verified-stage fingerprint. Only
// complete, verified files become visible in stage/emulator. The journal lets
// retries and staged/begin recovery restore the original publisher stage.
func (l layout) retainedWork() string    { return filepath.Join(l.stage(), "retained-copy-work") }
func (l layout) retainedJournal() string { return filepath.Join(l.stage(), "retained-copy.json") }

var errBadRetainedJournal = errors.New("invalid retained-copy journal")

func retainedAttemptPlan(files map[string]fileSpec, fingerprint string, dirs []string) *jsonord.Obj {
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
	p.Set("directories", strs(dirs))
	return p
}

func (l layout) publishRetainedAttempt(ctx context.Context, files map[string]fileSpec, fingerprint string) ([]string, error) {
	names := make([]string, 0, len(files))
	for rel := range files {
		names = append(names, rel)
	}
	sort.Strings(names)
	newDirs := map[string]bool{}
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
		for d := filepath.ToSlash(filepath.Dir(rel)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			_, err := os.Lstat(filepath.Join(l.stageEmulator(), filepath.FromSlash(d)))
			if errors.Is(err, os.ErrNotExist) {
				newDirs[d] = true
			} else if err != nil {
				return nil, err
			}
		}
	}
	dirs := make([]string, 0, len(newDirs))
	for d := range newDirs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	if err := l.writeJSON(l.retainedJournal(), retainedAttemptPlan(files, fingerprint, dirs)); err != nil {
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
	fi, err := os.Lstat(meta)
	if errors.Is(err, os.ErrNotExist) {
		return l.toTrash(l.retainedWork())
	}
	if err != nil {
		return err
	}
	const journalCap = 256 << 10
	if !fi.Mode().IsRegular() || isReparsePoint(fi) || fi.Size() > journalCap {
		return errBadRetainedJournal
	}
	f, err := root.OpenShared(meta)
	if err != nil {
		return err
	}
	opened, statErr := f.Stat()
	if statErr != nil || !os.SameFile(fi, opened) {
		f.Close()
		return errBadRetainedJournal
	}
	data, readErr := io.ReadAll(io.LimitReader(f, journalCap+1))
	f.Close()
	if readErr != nil {
		return readErr
	}
	value, err := jsonord.Parse(data)
	if err != nil || len(data) > journalCap || value.Kind() != jsonord.Object {
		return errBadRetainedJournal
	}
	plan := value.Obj()
	expected, _ := st.Get("staged").Obj().Get("fingerprint").Str()
	if expected == "" || manifestString(plan, "fingerprint") != expected {
		return fmt.Errorf("%w: fingerprint", errBadRetainedJournal)
	}

	// The package verifier always rejects the reserved receipt path. Read its
	// entry separately, and validate every ordinary path before any deletion.
	input := plan.Get("files").Obj()
	key := emulatorPrefix + retainedClassicFile
	special := input.Get(key)
	size, sizeOK := special.Obj().Get("size").Int()
	sum, sumOK := special.Obj().Get("sha256").Str()
	if !sizeOK || size <= 0 || !sumOK || !sha256Hex.MatchString(sum) {
		return fmt.Errorf("%w: receipt entry", errBadRetainedJournal)
	}
	input.Delete(key)
	files, err := manifestFiles(plan)
	if err != nil {
		return fmt.Errorf("%w: file entries", errBadRetainedJournal)
	}
	files[key] = fileSpec{size: size, sha256: sum}
	parents := map[string]bool{}
	for name := range files {
		if name != key && !(strings.HasPrefix(strings.ToLower(name), emulatorPrefix) && root.RetainableClassicPath(name)) {
			return fmt.Errorf("%w: unexpected path", errBadRetainedJournal)
		}
		for d := filepath.ToSlash(filepath.Dir(name[len(emulatorPrefix):])); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			parents[d] = true
		}
	}
	var dirs []string
	if d := plan.Get("directories"); d.Kind() != jsonord.Null {
		if d.Kind() != jsonord.Array {
			return fmt.Errorf("%w: directory entries", errBadRetainedJournal)
		}
		for _, item := range d.Items() {
			path, ok := item.Str()
			if !ok || !parents[path] {
				return fmt.Errorf("%w: unexpected directory", errBadRetainedJournal)
			}
			delete(parents, path) // Reject duplicate directory entries.
			dirs = append(dirs, path)
		}
	}

	if work, err := os.Lstat(l.retainedWork()); errors.Is(err, os.ErrNotExist) ||
		err == nil && (!work.IsDir() || isReparsePoint(work)) {
		return fmt.Errorf("%w: missing or invalid work directory", errBadRetainedJournal)
	} else if err != nil {
		return err
	}
	for name, spec := range files {
		rel := name[len(emulatorPrefix):]
		src, err := retainedPath(l.retainedWork(), rel, true)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(src); err == nil {
			continue // This file was not published.
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		dst, err := retainedPath(l.stageEmulator(), rel, true)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
			continue // Already undone.
		} else if err != nil {
			return err
		}
		if err := verifyRetainedFile(dst, spec); errs.CodeOf(err) == errs.UpdateRejected {
			return fmt.Errorf("%w: published copy does not match", errBadRetainedJournal)
		} else if err != nil {
			return err
		}
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	// Only directories proven absent before this attempt, deepest first. Never
	// remove unmanaged entries or established directories from the stage.
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		if err := removeEmptyRetainedDir(l.stageEmulator(), d); err != nil {
			return err
		}
	}
	if err := os.Remove(meta); err != nil {
		return err
	}
	return l.toTrash(l.retainedWork())
}

func removeEmptyRetainedDir(base, rel string) error {
	if fi, err := os.Lstat(base); err != nil || !fi.IsDir() || isReparsePoint(fi) {
		return fmt.Errorf("invalid SDK directory")
	}
	for _, part := range strings.Split(rel, "/") {
		base = filepath.Join(base, part)
		fi, err := os.Lstat(base)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() || isReparsePoint(fi) {
			return fmt.Errorf("unexpected staged directory")
		}
	}
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || len(entries) != 0 {
		return err
	}
	return os.Remove(base)
}
