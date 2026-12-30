package keymap

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/root"
)

type WriteOptions struct {
	// Only the user-facing import/save confirmation can authorize v1 -> v2.
	Upgrade bool
}

func supportsMacros(features []string) bool {
	return slices.Contains(features, "keymap.v2") && slices.Contains(features, "macro.once.v2")
}

func (d Document) supportsPhases(features []string) bool {
	return slices.Contains(features, PressReleaseFeature) ||
		!slices.ContainsFunc(d.Macros, func(m Macro) bool { return m.Mode == "pressRelease" })
}

func (d Document) supportsMacroControls(features []string) bool {
	if slices.Contains(features, MacroControlsFeature) {
		return true
	}
	nav := func(step MacroStep) bool { return step.Op == "systemKey" }
	for _, m := range d.Macros {
		if m.LoopIntervalMS != nil || m.Reentry == "restart" ||
			slices.ContainsFunc(m.OnPress, nav) || slices.ContainsFunc(m.OnRelease, nav) {
			return false
		}
	}
	for _, p := range d.Profiles {
		for _, b := range p.Bindings {
			if b.Action.Type == "macroRef" && b.Trigger.Type == "modifier" {
				return false
			}
		}
	}
	return true
}

func (c Capabilities) canWriteMacros() bool {
	return c.target.Engine == engine.Next && c.Runtime != nil && c.Source == "live" && c.Protocol == 1 &&
		supportsMacros(c.Execute) && supportsMacros(c.Edit)
}

// A missing window must never prevent disabling a profile. It also must
// not authorize a new reference or re-enable an existing macro.
func preservesMacros(before, after Document) bool {
	if before.SchemaVersion != MacroVersion || !reflect.DeepEqual(before.Macros, after.Macros) {
		return false
	}
	for _, p := range after.Profiles {
		if !slices.ContainsFunc(p.Bindings, func(b Binding) bool { return b.Action.Type == "macroRef" }) {
			continue
		}
		i := findProfile(before.Profiles, p.ID)
		if i < 0 || !reflect.DeepEqual(before.Profiles[i], p) ||
			after.Enabled && after.ActiveProfileID == p.ID && (!before.Enabled || before.ActiveProfileID != p.ID) {
			return false
		}
	}
	return true
}

// Allocate every macro ID once, before visiting profiles. References shared
// in the source stay shared within the copy, never with a destination macro.
func (o WriteOptions) importDefinitions(doc *Document, x Exchange) ([]Profile, error) {
	if x.SchemaVersion == MacroVersion && doc.SchemaVersion != MacroVersion {
		if !o.Upgrade {
			return nil, invalid("schemaVersion", "请先确认升级到 v2，回退请使用恢复操作")
		}
		doc.SchemaVersion, doc.Macros = MacroVersion, []Macro{}
	}
	if err := validateReferences(x.Profiles, x.Macros); err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for _, m := range x.Macros {
		ids[m.ID] = rand.Text()
		m.ID = ids[m.ID]
		m.Name = uniqueName(m.Name, func(name string) bool {
			return slices.ContainsFunc(doc.Macros, func(other Macro) bool { return strings.EqualFold(other.Name, name) })
		})
		doc.Macros = append(doc.Macros, m)
	}
	profiles := make([]Profile, len(x.Profiles))
	for i, p := range x.Profiles {
		p = withFreshBindings(p)
		for j, b := range p.Bindings {
			if b.Action.Type == "macroRef" {
				p.Bindings[j].Action.MacroID = ids[b.Action.MacroID]
			}
		}
		profiles[i] = p
	}
	return profiles, nil
}

func ExportMacro(doc Document, id string) (Exchange, error) {
	x := Exchange{Format: MacroFormat, SchemaVersion: MacroVersion}
	for _, m := range doc.Macros {
		if id == "" || m.ID == id {
			x.Macros = append(x.Macros, m)
		}
	}
	if len(x.Macros) == 0 {
		return Exchange{}, errs.New(errs.NotFound, "没有可以导出的宏")
	}
	return x, nil
}

func migrationPath(path string, version int, revision int64) string {
	return fmt.Sprintf("%s.v%d-r%d.json", path, version, revision)
}

func backupRevision(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0 && n <= MaxRevision && strconv.FormatInt(n, 10) == s
}

// MacroBackups lists candidates newest first. Decode only the selected
// snapshot, so opening the picker never parses every historical document.
func MacroBackups(r *root.Root, index int) ([]int64, error) {
	if _, err := avd.Get(r, index); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(filepath.Dir(Path(r, index)))
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法列出宏库备份")
	}
	revisions := []int64{}
	for _, file := range files {
		name, ok := strings.CutPrefix(file.Name(), FileName+".v2-r")
		if !ok || !file.Type().IsRegular() {
			continue
		}
		number, ok := strings.CutSuffix(name, ".json")
		if n, valid := backupRevision(number); ok && valid {
			revisions = append(revisions, n)
		}
	}
	slices.Sort(revisions)
	slices.Reverse(revisions)
	return revisions, nil
}

// ExportBackupMacros only exposes the library. Importing it as copies uses
// the normal upgrade confirmation, revision check and live window checks.
func ExportBackupMacros(r *root.Root, index int, revision, id string) (Exchange, error) {
	n, ok := backupRevision(revision)
	if !ok {
		return Exchange{}, errs.New(errs.InvalidArgument, "宏库备份版本号无效")
	}
	if _, err := avd.Get(r, index); err != nil {
		return Exchange{}, err
	}
	unavailable := errs.New(errs.NotReady, "无法读取该版本的宏库备份，请重新选择")
	path := migrationPath(Path(r, index), MacroVersion, n)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxBytes {
		return Exchange{}, unavailable
	}
	f, err := root.OpenShared(path)
	if err != nil {
		return Exchange{}, unavailable
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return Exchange{}, unavailable
	}
	doc, err := DecodeDocument(io.LimitReader(f, MaxBytes+1))
	if err != nil || doc.SchemaVersion != MacroVersion || doc.Revision != n {
		return Exchange{}, unavailable
	}
	return ExportMacro(doc, id)
}

// Keep replacement selection metadata in the snapshot itself. It must
// survive reuse of the two sidecar slots by future instance revisions.
func saveMigrationBackup(ctx context.Context, path string, doc Document) error {
	path = migrationPath(path, doc.SchemaVersion, doc.Revision)
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(b)+1 > MaxBytes {
		return fmt.Errorf("snapshot exceeds the size limit")
	}
	b = append(b, '\n')
	if st, err := os.Lstat(path); err == nil {
		if st.Mode().IsRegular() && st.Size() == int64(len(b)) {
			if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
				return nil
			}
		}
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return writeKeymapFile(ctx, path, b)
}

// RestoreV1 is a new write, not a rollback of the concurrency counter. A
// pre-existing v1 replacement remains undoable at the restored revision.
func RestoreV1(ctx context.Context, r *root.Root, index int, expected int64) (Document, error) {
	return restoreV1(ctx, r, index, expected, false)
}

// RestoreV1Disabled keeps the bindings without selecting a profile for a
// window that cannot verify the snapshot's guest keys.
func RestoreV1Disabled(ctx context.Context, r *root.Root, index int, expected int64) (Document, error) {
	return restoreV1(ctx, r, index, expected, true)
}

func restoreV1(ctx context.Context, r *root.Root, index int, expected int64, disabled bool) (Document, error) {
	return update(ctx, r, index, expected, func(doc *Document) error {
		missing := errs.New(errs.NotReady, "没有可用的升级前 v1 备份")
		if doc.SchemaVersion != MacroVersion || doc.V1BackupRevision == nil {
			return missing
		}
		f, err := root.OpenShared(migrationPath(Path(r, index), SchemaVersion, *doc.V1BackupRevision))
		if err != nil {
			return missing
		}
		defer f.Close()
		v1, err := DecodeDocument(io.LimitReader(f, MaxBytes+1))
		if err != nil || v1.SchemaVersion != SchemaVersion || v1.Revision != *doc.V1BackupRevision {
			return missing
		}
		if v1.ReplacementBackup != nil {
			v1.ReplacementBackup.ReplacedRevision = expected + 1
		}
		if disabled {
			v1.Enabled, v1.ActiveProfileID = false, ""
			// Undo must not revive a selection the user just cleared.
			if b := v1.ReplacementBackup; b != nil {
				b.Enabled, b.ActiveProfileID = new(false), ""
			}
		}
		*doc = v1
		return nil
	})
}
