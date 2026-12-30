package keymap

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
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

const FileName = "modavd-keymap.json"

func Path(r *root.Root, index int) string {
	return filepath.Join(avd.Dir(r, index), FileName)
}

func Load(r *root.Root, index int) (Document, error) {
	if _, err := avd.Get(r, index); err != nil {
		return Document{}, err
	}
	return read(Path(r, index))
}

func read(path string) (Document, error) {
	f, err := root.OpenShared(path)
	if errors.Is(err, fs.ErrNotExist) {
		return emptyDocument(), nil
	}
	if err != nil {
		return Document{}, errs.Wrap(errs.Internal, err, "读不了实例的按键映射文件")
	}
	defer f.Close()
	doc, err := DecodeDocument(f)
	if err == nil {
		restoreReplacementSelection(path, &doc)
	}
	return doc, err
}

func Save(ctx context.Context, r *root.Root, index int, expected int64, next Document) (Document, error) {
	return WriteOptions{}.Save(ctx, r, index, expected, next)
}

func (o WriteOptions) Save(ctx context.Context, r *root.Root, index int, expected int64, next Document) (Document, error) {
	if next.Revision != expected {
		return Document{}, invalid("revision", "草稿版本必须与预期版本一致")
	}
	next.ReplacementBackup = nil
	return update(ctx, r, index, expected, func(doc *Document) error {
		if next.SchemaVersion != doc.SchemaVersion && !(o.Upgrade && next.SchemaVersion == MacroVersion && doc.SchemaVersion == SchemaVersion) {
			return invalid("schemaVersion", "请先确认升级到 v2，回退请使用恢复操作")
		}
		next.V1BackupRevision = doc.V1BackupRevision
		// On explicit disable, let the next window start without a gated
		// selection and publish its own receipt. Keep the profile. Replace
		// disables automatically and needs the selection for undo.
		i := findProfile(next.Profiles, next.ActiveProfileID)
		if !next.Enabled && i >= 0 && requiresWindowFeature(next.Profiles[i]) {
			if kind, ok := engine.Of(r.InstanceMeta(index)); ok && kind == engine.Next {
				next.ActiveProfileID = ""
			}
		}
		*doc = next
		return nil
	})
}

func Import(ctx context.Context, r *root.Root, index int, expected int64, exchange Exchange) (Document, error) {
	return WriteOptions{}.Import(ctx, r, index, expected, exchange)
}

func (o WriteOptions) Import(ctx context.Context, r *root.Root, index int, expected int64, exchange Exchange) (Document, error) {
	return update(ctx, r, index, expected, func(doc *Document) error {
		if len(doc.Profiles)+len(exchange.Profiles) > maxProfiles {
			return invalid("profiles", "导入后最多可保留 128 套方案")
		}
		doc.ReplacementBackup = nil
		profiles, err := o.importDefinitions(doc, exchange)
		if err != nil {
			return err
		}
		for _, profile := range profiles {
			profile.ID = rand.Text()
			profile.Name = availableName(doc.Profiles, profile.Name)
			doc.Profiles = append(doc.Profiles, profile)
		}
		return nil
	})
}

func Replace(ctx context.Context, r *root.Root, index int, expected int64, profileID string, exchange Exchange) (Document, error) {
	return WriteOptions{}.Replace(ctx, r, index, expected, profileID, exchange)
}

func (o WriteOptions) Replace(ctx context.Context, r *root.Root, index int, expected int64, profileID string, exchange Exchange) (Document, error) {
	if len(exchange.Profiles) != 1 {
		return Document{}, invalid("profiles", "替换时需要一套方案")
	}
	return update(ctx, r, index, expected, func(doc *Document) error {
		i := findProfile(doc.Profiles, profileID)
		if i < 0 {
			return errs.New(errs.NotFound, "要替换的方案不存在")
		}
		originalMacros := len(doc.Macros)
		profiles, err := o.importDefinitions(doc, exchange)
		if err != nil {
			return err
		}
		next := profiles[0]
		next.ID = profileID
		others := slices.Delete(slices.Clone(doc.Profiles), i, i+1)
		next.Name = availableName(others, next.Name)
		doc.ReplacementBackup = &ReplacementBackup{
			Profile: doc.Profiles[i], ReplacedRevision: doc.Revision + 1, Enabled: new(doc.Enabled),
		}
		for _, m := range doc.Macros[originalMacros:] {
			doc.ReplacementBackup.AddedMacroIDs = append(doc.ReplacementBackup.AddedMacroIDs, m.ID)
		}
		doc.Profiles[i] = next
		if doc.ActiveProfileID == profileID {
			doc.Enabled = false
			if kind, ok := engine.Of(r.InstanceMeta(index)); ok && kind == engine.Next && requiresWindowFeature(next) {
				// Reopening can now obtain a fresh live receipt before undo
				// restores the prior selection and enabled state.
				doc.ReplacementBackup.ActiveProfileID = doc.ActiveProfileID
				doc.ActiveProfileID = ""
			}
		}
		return nil
	})
}

func UndoReplacement(ctx context.Context, r *root.Root, index int, expected int64) (Document, error) {
	return update(ctx, r, index, expected, func(doc *Document) error {
		if doc.ReplacementBackup == nil {
			return errs.New(errs.NotFound, "没有可以撤销的方案替换")
		}
		backup := doc.ReplacementBackup
		// No other successful write can keep this undo record. The added
		// macros are the same suffix checked by Document.validate.
		doc.Macros = doc.Macros[:len(doc.Macros)-len(backup.AddedMacroIDs)]
		profile := backup.Profile
		i := findProfile(doc.Profiles, profile.ID)
		doc.Profiles[i] = profile
		if backup.Enabled != nil {
			doc.Enabled = *backup.Enabled
		}
		if backup.ActiveProfileID != "" {
			doc.ActiveProfileID = backup.ActiveProfileID
		}
		doc.ReplacementBackup = nil
		return nil
	})
}

func findProfile(profiles []Profile, id string) int {
	return slices.IndexFunc(profiles, func(p Profile) bool { return p.ID == id })
}

func withFreshBindings(p Profile) Profile {
	p.Bindings = slices.Clone(p.Bindings)
	for i := range p.Bindings {
		p.Bindings[i].ID = rand.Text()
	}
	return p
}

func Export(doc Document, profileID string) (Exchange, error) {
	profiles := doc.Profiles
	if profileID != "" {
		i := findProfile(profiles, profileID)
		if i < 0 {
			return Exchange{}, errs.New(errs.NotFound, "要导出的方案不存在")
		}
		profiles = profiles[i : i+1]
	}
	if len(profiles) == 0 {
		if len(doc.Macros) > 0 {
			return ExportMacro(doc, "")
		}
		return Exchange{}, errs.New(errs.NotFound, "没有可以导出的按键方案")
	}
	x := Exchange{Format: ExchangeFormat, SchemaVersion: SchemaVersion, Profiles: profiles}
	if len(doc.Macros) == 0 {
		return x, nil
	}
	if profileID == "" {
		x.Macros = doc.Macros
	} else {
		for _, m := range doc.Macros {
			if slices.ContainsFunc(profiles[0].Bindings, func(b Binding) bool { return b.Action.MacroID == m.ID }) {
				x.Macros = append(x.Macros, m)
			}
		}
	}
	if x.Macros != nil {
		x.SchemaVersion = MacroVersion
	}
	return x, nil
}

func availableName(profiles []Profile, name string) string {
	return uniqueName(name, func(candidate string) bool {
		return slices.ContainsFunc(profiles, func(p Profile) bool { return strings.EqualFold(p.Name, candidate) })
	})
}

func uniqueName(name string, contains func(string) bool) string {
	if !contains(name) {
		return name
	}
	runes := []rune(name)
	for n := 2; ; n++ {
		suffix := " (" + strconv.Itoa(n) + ")"
		candidate := string(runes[:min(len(runes), maxName-len(suffix))]) + suffix
		if !contains(candidate) {
			return candidate
		}
	}
}

func requiresGuestKey(p Profile) bool {
	return slices.ContainsFunc(p.Bindings, func(b Binding) bool { return b.Action.Type == "guestKey" })
}

func (p Profile) usesCursorSwipe() bool {
	return slices.ContainsFunc(p.Bindings, func(b Binding) bool { return b.Action.Type == swipeToCursorAction })
}

func wheelCode(code string) bool {
	return code == "MouseWheelUp" || code == "MouseWheelDown"
}

func (p Profile) usesWheelAim() bool {
	return slices.ContainsFunc(p.Bindings, func(b Binding) bool {
		return wheelCode(b.Trigger.Code) || b.Action.Type == aimAction
	})
}

func (p Profile) usesExtendedKeys() bool {
	return slices.ContainsFunc(p.Bindings, func(b Binding) bool {
		t := b.Trigger
		return t.Code == "MouseMiddle" || extendedKeyboardKey(t.Code) ||
			extendedKeyboardKey(t.Up) || extendedKeyboardKey(t.Down) ||
			extendedKeyboardKey(t.Left) || extendedKeyboardKey(t.Right)
	})
}

func requiresWindowFeature(p Profile) bool {
	return requiresGuestKey(p) || p.usesCursorSwipe() || p.usesExtendedKeys() || p.usesWheelAim()
}

func (p Profile) supportsGuestKeys(supported func(string) bool) bool {
	for _, b := range p.Bindings {
		if b.Action.Type == "guestKey" && !supported(b.Action.Key) {
			return false
		}
	}
	return true
}

func documentRequiresWindowFeature(d Document) bool {
	return slices.ContainsFunc(d.Profiles, requiresWindowFeature) || d.ReplacementBackup != nil && requiresWindowFeature(d.ReplacementBackup.Profile)
}

// On downgrade keep unsupported profiles available for export. They must match
// the stored profiles, even when the draft disables mapping in the same write.
func (c Capabilities) checkFeatureWrite(before Document, after *Document, kind engine.Kind) error {
	// Only RestoreV1 can cross this boundary. A validated snapshot may
	// contain profiles since edited or removed in v2. Keeping them dormant
	// is safe even offline. A later activation is a normal v1 write.
	restore := kind == engine.Next && before.SchemaVersion == MacroVersion && after.SchemaVersion == SchemaVersion
	if restore && !after.Enabled && after.ActiveProfileID == "" {
		return nil
	}
	canSwipe := c.canSaveKeymapFeature(SwipeToCursorFeature)
	canExtend := c.canSaveKeymapFeature(ExtendedKeysFeature)
	canWheelAim := c.canSaveKeymapFeature(WheelAimFeature)
	check := func(p Profile) error {
		var problem *errs.Error
		switch {
		case !canWheelAim && p.usesWheelAim():
			problem = errs.New(errs.NotReady, "请打开支持滚轮映射和方向技能的新引擎窗口")
		case !canExtend && p.usesExtendedKeys():
			problem = errs.New(errs.NotReady, "当前窗口未确认支持扩展键位，请打开配套的新引擎窗口后重试")
		case !canSwipe && p.usesCursorSwipe():
			problem = errs.New(errs.NotReady, "当前窗口未确认支持滑动到鼠标位置，请打开配套的新引擎窗口后重试")
		case p.supportsGuestKeys(c.canSaveGuestKey):
			return nil
		case restore:
			problem = errs.New(errs.NotReady, "当前窗口无法确认备份中的 Android 返回操作")
		case kind == engine.Next:
			return errs.New(errs.NotReady, "当前窗口组件未确认支持执行和编辑 Android 返回，无法保存该方案")
		default:
			return errs.New(errs.NotReady, "当前窗口组件未确认支持执行和编辑客体 Escape，无法保存该方案")
		}
		if restore {
			problem.WithAdvice("请打开配套的新引擎窗口后重试，或停用映射并恢复（命令行加 --disable-mapping）")
			return errs.WithDetail(problem, errs.Reason, "restore_requires_disable")
		}
		return problem
	}
	for _, p := range after.Profiles {
		err := check(p)
		if err == nil {
			continue
		}
		i := findProfile(before.Profiles, p.ID)
		if i < 0 || !reflect.DeepEqual(p, before.Profiles[i]) {
			return err
		}
		if p.ID == after.ActiveProfileID {
			if after.Enabled {
				return err
			}
			// A disabled selection would still be parsed by an older window.
			after.ActiveProfileID = ""
		}
	}
	if b := after.ReplacementBackup; b != nil {
		i := findProfile(before.Profiles, b.Profile.ID)
		if i < 0 || !reflect.DeepEqual(before.Profiles[i], b.Profile) {
			return check(b.Profile)
		}
	}
	return nil
}

func update(ctx context.Context, r *root.Root, index int, expected int64, change func(*Document) error) (Document, error) {
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	lock, err := r.LockInstanceConfig(index)
	if err != nil {
		return Document{}, err
	}
	defer lock.Unlock()
	doc, err := Load(r, index)
	if err != nil {
		return Document{}, err
	}
	if expected != doc.Revision {
		return Document{}, errs.WithDetails(errs.Newf(errs.Busy, "按键映射已更新（当前版本 %d，草稿版本 %d）", doc.Revision, expected).
			WithAdvice("重新加载最新方案，再应用草稿修改"), map[string]string{
			errs.Reason: "revision_conflict", "current_revision": strconv.FormatInt(doc.Revision, 10),
		})
	}
	if doc.Revision == MaxRevision {
		return Document{}, invalid("revision", "版本号超出范围")
	}
	// Replace and undo can modify the profile slice in place.
	prior := doc
	prior.Profiles = slices.Clone(doc.Profiles)
	if err := change(&doc); err != nil {
		return Document{}, err
	}
	doc.Revision = expected + 1
	if doc.SchemaVersion == MacroVersion && prior.SchemaVersion == SchemaVersion {
		doc.V1BackupRevision = new(prior.Revision)
	}
	if err := doc.validate(); err != nil {
		return Document{}, err
	}
	if documentRequiresWindowFeature(doc) || doc.SchemaVersion == MacroVersion {
		caps, err := CapabilitiesFor(r, index)
		if err != nil {
			return Document{}, err
		}
		kind, _ := engine.Of(r.InstanceMeta(index))
		if doc.SchemaVersion == MacroVersion && !preservesMacros(prior, doc) {
			if !doc.supportsMacroControls(caps.Execute) || !doc.supportsMacroControls(caps.Edit) {
				return Document{}, errs.New(errs.NotReady, "请打开支持循环宏、系统按键和重按设置的新引擎窗口")
			}
			if !doc.supportsPhases(caps.Execute) || !doc.supportsPhases(caps.Edit) {
				return Document{}, errs.New(errs.NotReady, "请打开支持按下与松开两段宏的新引擎窗口，再重新加载方案")
			}
			if !caps.canWriteMacros() {
				return Document{}, errs.New(errs.NotReady, "请打开支持单次宏的新引擎窗口，再重新加载方案")
			}
		}
		if err := caps.checkFeatureWrite(prior, &doc, kind); err != nil {
			return Document{}, err
		}
	}
	if prior.SchemaVersion != doc.SchemaVersion {
		if err := saveMigrationBackup(ctx, Path(r, index), prior); err != nil {
			return Document{}, errs.Wrap(errs.Internal, err, "无法备份原有方案，未切换格式")
		}
	}
	if err := write(ctx, Path(r, index), doc); err != nil {
		return Document{}, errs.Wrap(errs.Internal, err, "保存实例的按键映射失败")
	}
	return doc, nil
}

func write(ctx context.Context, path string, doc Document) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	compatible, originalEnabled := compatibleReplacement(doc)
	blob, err := json.Marshal(compatible)
	if err != nil {
		return err
	}
	if len(blob)+1 > MaxBytes {
		return fmt.Errorf("serialized keymap exceeds the size limit")
	}
	if originalEnabled != nil {
		extension := replacementSelection{DocumentSHA256: documentSHA256(blob), Enabled: originalEnabled}
		meta, err := json.Marshal(extension)
		if err != nil {
			return err
		}
		// Publish the optional extension first, in the other revision's slot.
		// Until the document is committed its digest cannot match the extension.
		if err := writeKeymapFile(ctx, replacementSelectionPath(path, doc.Revision), append(meta, '\n')); err != nil {
			return err
		}
	}
	return writeKeymapFile(ctx, path, append(blob, '\n'))
}

func writeKeymapFile(ctx context.Context, path string, blob []byte) error {
	// The file is in the target directory so the rename commits on one volume.
	temp, err := os.CreateTemp(filepath.Dir(path), FileName+".modavd-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(blob)
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.ReplaceWithRetryContext(ctx, temp.Name(), path)
}
