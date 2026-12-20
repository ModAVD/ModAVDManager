import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { t } from './i18n.js';
import { instance, S } from './store.js';
import { quoted } from './format.js';
import { openDialog, toastError } from './ui.js';
import { inspectBindings, macroSummary } from './keymap-bindings.js';

function reference(config = {}) {
  const { width, height, orientation } = config;
  const portrait = orientation === 'portrait';
  const naturalPortrait = height > width;
  if (portrait === naturalPortrait) return { width, height, rotation: 0 };
  return { width: height, height: width, rotation: portrait ? 90 : 270 };
}

function copyName(name, profiles) {
  const names = new Set(profiles.map(p => p.name.toLowerCase()));
  for (let n = 2; ; n++) {
    const suffix = ' (' + n + ')';
    const candidate = [...name].slice(0, 128 - suffix.length).join('') + suffix;
    if (!names.has(candidate.toLowerCase())) return candidate;
  }
}

function confirmChange(title, action) {
  return new Promise(resolve => {
    let accepted = false;
    const ok = btn('btn btn-danger', action, () => { accepted = true; dialog.close(); });
    const dialog = openDialog({ title, alert: true, focus: '.btn-ghost', actions: { ok } });
    dialog.onClose.push(() => resolve(accepted));
  });
}

export async function openKeymap(i) {
  const path = '/api/instances/' + i + '/keymap';
  const next = instance(i)?.engine === 'next';
  const capabilities = () => next ? api.get(path + '/capabilities').catch(() => null) : null;
  let saved, caps;
  try { [saved, caps] = await Promise.all([api.get(path), capabilities()]); } catch (e) { toastError(e); return; }
  let draft = structuredClone(saved);
  let editingId = draft.activeProfileId;
  let conflict = false;
  const list = h('select', { class: 'input' });
  const active = h('select', { class: 'input' });
  const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const status = h('p', { class: 'dlg-sub', role: 'status' });
  const vendorWarning = h('p', { class: 'dlg-sub', role: 'status', hidden: true });
  const windowStatus = h('p', { class: 'dlg-sub', role: 'status', hidden: true });
  const clearSelection = btn('btn btn-secondary', t('清除停用方案的选择'), () => {
    draft.activeProfileId = '';
    updateButtons();
  });
  const file = h('input', { type: 'file', accept: '.modavd-keymap.json,.modavd-macro.json,.json', hidden: true });
  const add = btn('btn btn-secondary', t('新建方案…'), () => editProfile('new'));
  const inspect = btn('btn btn-secondary', t('查看点位…'), () => inspectBindings(selected(), draft.macros));
  const duplicate = btn('btn btn-secondary', t('复制方案…'), () => editProfile('duplicate'));
  const rename = btn('btn btn-secondary', t('重命名方案…'), () => editProfile('rename'));
  const remove = btn('btn btn-danger-ghost', t('删除方案…'), async () => {
    const profile = selected();
    if (!profile) return;
    const question = next && draft.enabled && draft.activeProfileId === profile.id
      ? t('删除正在使用的方案“{name}”？保存时将停用映射。', profile)
      : t('从草稿中删除方案“{name}”？', { name: profile.name });
    if (!await confirmChange(question, t('删除方案'))) return;
    draft.profiles = draft.profiles.filter(p => p.id !== profile.id);
    if (draft.activeProfileId === profile.id) {
      draft.activeProfileId = '';
      draft.enabled = false;
    }
    render();
  });
  let replacing;
  const importBtn = btn('btn btn-secondary', next ? t('导入方案或宏') : t('导入方案'), () => {
    replacing = null;
    file.click();
  });
  const replace = btn('btn btn-secondary', t('从文件替换…'), () => {
    replacing = selected();
    file.click();
  });
  const undo = btn('btn btn-secondary', t('撤销替换…'), () => run(async () => {
    const backup = saved.replacementBackup;
    if (!backup || !await confirmChange(t('恢复方案“{name}”和替换前的启用状态？', backup.profile), t('撤销替换'))) return;
    const doc = await api.post(path + '/undo-replace?revision=' + saved.revision, new Blob([]));
    editingId = backup.profile.id;
    saved = doc;
    draft = structuredClone(doc);
    caps = await capabilities();
    render(t('已撤销替换。'));
  }));
  const sources = next ? (S.list?.instances || []).filter(p => p.index !== i && p.engine_caps?.known !== false) : [];
  const fromInstance = btn('btn btn-secondary', t('从其他实例复制…'), () => run(async () => {
    const data = await chooseSource(sources);
    if (data) await importNative(data);
  }));
  const library = btn('btn btn-secondary', t('宏库…'), () => run(async () => {
    const { openMacroLibrary } = await import('./keymap-macros.js');
    caps = await capabilities();
    const profile = selected();
    const viewport = profile?.viewport || { displayId: 0, ...reference(instance(i)?.config) };
    openMacroLibrary({
      saved, viewport, copyName, download, confirmChange, path, writable: canSaveMacros(false),
      releaseWritable: canSaveMacros(true),
      async save(doc, profileId) {
        const upgrade = saved.schemaVersion === 1;
        if (upgrade && !await confirmChange(upgradeNotice(), t('备份并升级到 v2'))) return false;
        saved = await api.put(path + '?revision=' + saved.revision + (upgrade ? '&upgrade=2' : ''), doc);
        draft = structuredClone(saved);
        editingId = profileId || editingId;
        caps = await capabilities();
        conflict = false;
        render(t('已保存'));
        return true;
      },
    });
  }));
  const restore = btn('btn btn-danger-ghost', t('恢复 v1…'), () => run(async () => {
    if (!await confirmChange(t('恢复升级前的 v1 方案？当前 v2 方案和宏会先备份。'), t('恢复 v1'))) return;
    const url = path + '/restore-v1?revision=' + saved.revision;
    let disabled = false;
    try {
      saved = await api.post(url, new Blob([]));
    } catch (e) {
      if (e.details?.reason !== 'restore_requires_disable') throw e;
      if (!await confirmChange(t('当前窗口无法确认备份中的 Android 返回操作。保留原按键并停用映射？也可以取消，打开配套窗口后重试。'),
        t('停用映射并恢复'))) return;
      saved = await api.post(url + '&disabled=1', new Blob([]));
      disabled = true;
    }
    draft = structuredClone(saved);
    editingId = saved.activeProfileId;
    caps = await capabilities();
    conflict = false;
    render(disabled ? t('已恢复原方案，按键映射已停用。') : t('已恢复升级前的方案。'));
  }));
  const importVendor = btn('btn btn-secondary', t('导入厂商方案…'), async () => {
    const { openVendorKeymapImport } = await import('./keymap-vendor.js');
    if (!ctl.closed && !ctl.busy && !dirty()) openVendorKeymapImport(path, saved.revision, imported, download, next);
  });
  const exportBtn = btn('btn btn-secondary', t('导出所选方案'), () => run(async () => {
    const res = await api.get(path + '/export?profile=' + encodeURIComponent(editingId) + '&revision=' + saved.revision, { raw: true });
    await download(res, 'profile.modavd-keymap.json');
  }));
  const exportDraft = btn('btn btn-secondary', t('导出草稿'), () => run(async () => {
    const res = await api.post('/api/keymap/draft-export', draft, { raw: true });
    await download(res, draft.profiles.length ? 'draft.modavd-keymap.json' : 'draft.modavd-macro.json');
    status.textContent = t('已导出草稿。重新加载后可导入为副本。');
  }));
  const save = btn('btn btn-primary', t('保存'), () => run(async () => {
    saved = await api.put(path + '?revision=' + saved.revision, draft);
    caps = await capabilities();
    draft = structuredClone(saved);
    conflict = false;
    render(t('已保存'));
  }));
  const reload = btn('btn btn-secondary', t('重新加载'), async () => {
    if (!await canDiscard()) return;
    return run(async () => {
      [saved, caps] = await Promise.all([api.get(path), capabilities()]);
      draft = structuredClone(saved);
      conflict = false;
      render();
    });
  });
  const controls = h('fieldset', { class: 'keymap-profiles', 'aria-label': t('方案') },
    h('label', null, t('编辑方案'), list),
    h('div', { class: 'keymap-actions' }, next && inspect, add, duplicate, rename, next && replace, next && undo, remove),
    h('label', null, t('启用的方案'), active),
    vendorWarning, next && windowStatus, next && clearSelection, file,
    h('div', { class: 'keymap-actions' }, importBtn, importVendor, next && library, sources.length > 0 && fromInstance,
      exportBtn, exportDraft, reload, next && restore));
  const ctl = openDialog({ title: t('按键映射'), cls: next ? 'dlg-next-keymap' : '', sub: quoted(instance(i), i),
    beforeClose: () => !ctl.busy && canDiscard(),
    body: h('div', { class: 'dlg-body' }, controls, status, error),
    actions: { cancel: false, ok: save } });

  async function download(response, filename) {
    const url = URL.createObjectURL(response.blob ? await response.blob() : response);
    h('a', { href: url, download: filename }).click();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  }
  function selected() {
    return draft.profiles.find(p => p.id === editingId);
  }
  function imported(doc) {
    // The store appends copies. Move the editor to the first copy without
    // changing which profile the window should run.
    const added = doc.profiles[saved.profiles.length];
    editingId = added?.id || editingId;
    saved = doc;
    draft = structuredClone(doc);
    conflict = false;
    render(added ? t('已导入方案副本。') : t('宏已导入宏库，尚未绑定按键。'));
  }
  function usesEscape(profile) {
    return profile?.bindings.some(b => b.action.type === 'guestKey' && b.action.key === 'ESCAPE');
  }
  function canSaveEscape() {
    return caps?.source === 'live' && caps.protocol === 1 && caps.execute?.includes('guestKey.v1')
      && caps.edit?.includes('guestKey.v1') && caps.guestKeys?.includes('ESCAPE');
  }
  function canSaveMacros(release = draft.macros?.some(m => m.onRelease)) {
    const required = ['keymap.v2', 'macro.once.v2'];
    if (release) required.push('macro.pressRelease.v2');
    return caps?.source === 'live' && caps.protocol === 1 && !!caps.runtime &&
      required.every(feature => caps.execute.includes(feature) && caps.edit.includes(feature));
  }
  function upgradeNotice() {
    return t('首次使用宏会备份当前方案并升级到 v2。旧版无法读取 v2，可在此恢复升级前的方案。');
  }
  function restricted(profile) {
    return next && !!profile && ((usesEscape(profile) && !canSaveEscape()) ||
      (profile.bindings.some(b => b.action.type === 'macroRef') && !canSaveMacros()));
  }
  function needsAdaptation(profile) {
    const v = profile?.viewport, target = reference(instance(i)?.config);
    return v && target.width && target.height && (v.rotation !== target.rotation ||
      Math.abs(v.width * target.height - v.height * target.width) > Math.max(v.width, v.height));
  }
  function checkedStatus() {
    const state = caps?.source === 'live' && caps.runtime;
    if (!state) return '';
    if (state.state === 'active') {
      const profile = saved.profiles.find(p => p.id === state.activeProfileId);
      if (state.appliedRevision !== saved.revision || state.activeProfileId !== saved.activeProfileId || !saved.enabled) {
        const versions = { saved: saved.revision, applied: state.appliedRevision };
        return profile ? t('已保存版本 {saved}，上次核验时窗口使用「{name}」（版本 {applied}）。', { ...versions, name: profile.name })
          : t('已保存版本 {saved}，上次核验时窗口仍在使用其他方案（版本 {applied}）。', versions);
      }
      return profile ? t('上次核验时「{name}」已生效（版本 {version}）。', { name: profile.name, version: saved.revision }) : '';
    }
    const states = {
      loading: t('正在核验按键方案'), disabled: t('未启用映射'), paused: t('映射已暂停'),
      guest_stopped: t('模拟器已暂停或断开连接'), editing: t('正在编辑方案'), text: t('正在输入文字'),
      incompatible: t('需适配当前画面'), unsupported: t('当前窗口不支持方案需要的动作'),
      unavailable: t('无法读取或应用方案'),
    };
    return states[state.state] ? t('已保存版本 {version} · 上次核验时{state}', { version: saved.revision, state: states[state.state] }) : '';
  }
  function updateWindowStatus(profile) {
    const activeProfile = draft.profiles.find(p => p.id === draft.activeProfileId);
    const back = usesEscape(activeProfile);
    const unverifiedWindow = instance(i)?.window && caps && caps.source !== 'offline' && !caps.runtime;
    clearSelection.hidden = draft.enabled || !back;
    const checked = checkedStatus();
    const notes = checked ? [checked] : [];
    if (back && !draft.enabled) {
      notes.push(t('若旧窗口无法核验返回键，请清除选择并保存，再重新打开窗口。方案会保留。'));
    } else if (back && unverifiedWindow && saved.schemaVersion === 1 && saved.enabled && saved.activeProfileId === activeProfile.id) {
      notes.push(t('无法确认这套方案已生效。旧版窗口不会加载含 Android 返回的方案。请更新窗口组件，或选「不启用」并保存后重新开窗。'));
    } else if (back && !canSaveEscape()) {
      notes.push(t('打开窗口后请重新加载。若旧窗口仍无法核验返回键，可选「不启用」并保存后重新开窗。'));
    } else if (usesEscape(profile) && !canSaveEscape()) {
      notes.push(t('请打开支持 Android 返回的模拟器窗口，再重新加载方案。'));
    } else if (caps?.source !== 'live') {
      if (saved.revision) notes.push(t('已保存版本 {version}。', { version: saved.revision }));
      notes.push(t('窗口待核验，仍可管理基础方案。打开窗口后可重新加载。'));
    } else if (!checked && draft.enabled) {
      notes.push(t('请在模拟器窗口的「按键映射」中查看实际生效状态。'));
    }
    if (usesEscape(profile)) notes.push(t('本方案的客体 Esc 在新引擎中会执行 Android 返回。'));
    if (needsAdaptation(profile)) notes.push(t('参考画面与启动配置不同，请在窗口中检查并适配。'));
    windowStatus.hidden = !notes.length;
    windowStatus.textContent = notes.join(' ');
  }
  function dirty() {
    return JSON.stringify(draft) !== JSON.stringify(saved);
  }
  function canDiscard() {
    return !dirty() || confirmChange(t('放弃未保存的方案修改？'), t('放弃修改'));
  }
  async function run(action) {
    if (ctl.busy) return;
    save.disabled = controls.disabled = ctl.busy = true;
    error.hidden = true;
    status.textContent = '';
    try { await action(); } catch (e) {
      if (e.details?.reason === 'revision_conflict') {
        conflict = true;
        updateButtons();
      }
      showError(error, e);
    } finally {
      controls.disabled = ctl.busy = false;
      save.disabled = !dirty();
    }
  }
  function render(message) {
    const options = (enable = false) => draft.profiles.map(p => h('option', { value: p.id, text: p.name,
      disabled: enable && restricted(p) }));
    list.replaceChildren(...options());
    if (!selected()) editingId = draft.activeProfileId || draft.profiles[0]?.id || '';
    list.value = editingId;
    list.disabled = active.disabled = !draft.profiles.length;
    active.replaceChildren(h('option', { value: '', text: t('不启用') }), ...options(true));
    active.value = draft.enabled ? draft.activeProfileId : '';
    error.hidden = true;
    updateButtons(message);
  }
  function updateButtons(message) {
    const hasSelection = !!editingId;
    const changed = dirty();
    add.disabled = draft.profiles.length >= 128;
    const profile = selected();
    rename.disabled = !hasSelection || restricted(profile);
    inspect.disabled = !profile?.bindings.length;
    duplicate.disabled = rename.disabled || add.disabled;
    remove.disabled = !hasSelection;
    importBtn.disabled = importVendor.disabled = library.disabled = restore.disabled = fromInstance.disabled = changed;
    replace.disabled = changed || !profile || restricted(profile);
    undo.hidden = !saved.replacementBackup;
    undo.disabled = changed;
    library.textContent = draft.macros?.length ? t('宏库（{count}）…', { count: draft.macros.length }) : t('宏库…');
    restore.hidden = !Number.isSafeInteger(saved.v1BackupRevision);
    if (next) updateWindowStatus(profile);
    const omitted = profile?.vendorOrigin?.omitted.length || 0;
    vendorWarning.hidden = !omitted;
    if (omitted) vendorWarning.textContent = t('厂商导入省略了 {count} 项操作。', { count: omitted });
    exportBtn.disabled = !profile || !saved.profiles.some(p => p.id === profile.id && JSON.stringify(p) === JSON.stringify(profile));
    save.disabled = !changed;
    exportDraft.hidden = !conflict || (!draft.profiles.length && !draft.macros?.length);
    status.textContent = message || (changed ? t('有未保存的方案修改。') : '');
  }
  function editProfile(mode) {
    const original = selected();
    if (mode !== 'new' && !original) return;
    const title = mode === 'new' ? t('新建方案') : mode === 'duplicate' ? t('复制方案') : t('重命名方案');
    const name = h('input', { class: 'input', type: 'text', required: true,
      value: mode === 'new' ? '' : mode === 'rename' ? original.name : copyName(original.name, draft.profiles) });
    const inputError = h('div', { class: 'form-error', role: 'alert', hidden: true });
    const viewport = reference(instance(i)?.config);
    const dimension = value => h('input', { class: 'input', type: 'number', min: 1, max: 16384, required: true,
      value: Number.isInteger(value) ? value : '' });
    const width = dimension(viewport.width);
    const height = dimension(viewport.height);
    const rotation = h('select', { class: 'input' },
      ...[0, 90, 180, 270].map(deg => h('option', { value: deg, text: deg + '°' })));
    rotation.value = String(viewport.rotation);
    const form = openDialog({ title, form: true,
      body: h('div', { class: 'dlg-body keymap-profiles' },
        h('label', null, t('方案名称'), name),
        mode === 'new' && h('div', { class: 'keymap-view' },
          h('label', null, t('参考宽度'), width), h('label', null, t('参考高度'), height),
          h('label', null, t('参考旋转角度'), rotation)),
        inputError),
      actions: { ok: h('button', { class: 'btn btn-primary', type: 'submit', text: t('确定') }) },
      onSubmit() {
        const value = name.value.trim();
        if (!value || [...value].length > 128 || /\p{Cc}/u.test(value)) {
          showError(inputError, { message: t('方案名称需要 1 至 128 个字符，且不能包含控制字符。') });
          name.focus();
          return;
        }
        if (draft.profiles.some(p => (mode !== 'rename' || p.id !== original.id) && p.name.toLowerCase() === value.toLowerCase())) {
          showError(inputError, { message: t('方案名称重复') });
          name.focus();
          return;
        }
        if (mode === 'rename') {
          original.name = value;
        } else {
          if (mode === 'new' && (!width.validity.valid || !height.validity.valid)) {
            showError(inputError, { message: t('参考宽高需要是 1 至 16384 的整数。') });
            (!width.validity.valid ? width : height).focus();
            return;
          }
          const profile = mode === 'new'
            ? { viewport: { displayId: 0, width: +width.value, height: +height.value, rotation: +rotation.value }, bindings: [] }
            : { ...structuredClone(original), bindings: original.bindings.map(b => ({ ...b, id: crypto.randomUUID() })) };
          profile.id = crypto.randomUUID();
          profile.name = value;
          draft.profiles.push(profile);
          editingId = profile.id;
        }
        render();
        form.close();
      } });
  }
  file.onchange = () => {
    const source = file.files[0];
    const target = replacing;
    replacing = null;
    file.value = '';
    if (source && !dirty()) return run(() => importNative(source, target));
  };
  async function importNative(source, target) {
    if (source.size > 8 * 1024 * 1024) throw new Error(t('方案文件超过 8 MiB'));
    let data = source, upgrade = false;
    if (next) {
      data = new Blob([await source.arrayBuffer()]);
      const exchange = await api.post('/api/keymap/native-preview', data);
      if (target && exchange.profiles?.length !== 1) throw new Error(t('替换时需要一套方案。'));
      upgrade = exchange.schemaVersion === 2 && saved.schemaVersion === 1;
      if (exchange.schemaVersion === 2 || exchange.profiles?.some(usesEscape)) caps = await capabilities();
      if (!await confirmImport(exchange, upgrade, target)) { render(); return; }
    }
    const route = target ? '/replace?profile=' + encodeURIComponent(target.id) + '&revision=' : '/import?revision=';
    const doc = await api.post(path + route + saved.revision + (upgrade ? '&upgrade=2' : ''), data);
    if (!target) { imported(doc); return; }
    saved = doc;
    draft = structuredClone(doc);
    caps = await capabilities();
    render(t('已替换方案，可在下次保存前撤销。'));
  }
  function confirmImport({ profiles = [], macros = [], schemaVersion }, upgrade, target) {
    return new Promise(resolve => {
      let accepted = false;
      const ok = btn(target ? 'btn btn-danger' : 'btn btn-primary',
        target ? (upgrade ? t('备份、升级并替换') : t('替换方案')) : upgrade ? t('备份、升级并导入') : t('导入副本'),
        () => { accepted = true; dialog.close(); });
      const release = macros.some(m => m.onRelease) || saved.macros?.some(m => m.onRelease);
      const unsupported = schemaVersion === 2 && !canSaveMacros(release);
      ok.disabled = unsupported || (profiles.some(usesEscape) && !canSaveEscape());
      const dialog = openDialog({ title: target ? t('替换方案“{name}”？', target) : profiles.length ? t('导入方案') : t('导入宏'), focus: '.btn-ghost',
        body: h('div', { class: 'dlg-body keymap-profiles' },
          profiles.map(p => h('div', null, h('div', { class: 'keymap-preview-head' },
            h('strong', { text: p.name }), p.bindings.length > 0 && btn('btn btn-ghost', t('查看点位…'),
              () => inspectBindings(p, macros))),
            h('p', { class: 'dlg-sub', text: t('{count} 个按键 · {width} × {height} · {rotation}°',
              { ...p.viewport, count: p.bindings.length }) }),
            usesEscape(p) && h('p', { text: t('本方案的客体 Esc 在新引擎中会执行 Android 返回。') }),
            needsAdaptation(p) && h('p', { text: t('参考画面与启动配置不同，请在窗口中检查并适配。') }))),
          macros.map(m => h('div', null, h('strong', { text: m.name }),
            h('p', { class: 'dlg-sub', text: macroSummary(m) }))),
          upgrade && !ok.disabled && h('p', { text: upgradeNotice() }),
          h('p', { text: unsupported && release ? t('请打开支持两段宏的新引擎窗口，再重新加载方案。')
            : unsupported ? t('请打开支持单次宏的新引擎窗口，再重新加载方案。')
            : ok.disabled ? t('请打开支持 Android 返回的模拟器窗口，再重新加载方案。')
            : target ? t('替换正在使用的方案会停用映射。下次写入前可撤销本次替换。')
            : profiles.length ? t('导入会创建副本，当前启用的方案保持不变。') : t('导入宏库后需手动绑定按键。') })),
        actions: { ok } });
      dialog.onClose.push(() => resolve(accepted));
    });
  }
  list.onchange = () => {
    editingId = list.value;
    error.hidden = true;
    updateButtons();
  };
  active.onchange = () => {
    draft.enabled = !!active.value;
    if (draft.enabled) draft.activeProfileId = active.value;
    else if (next && usesEscape(draft.profiles.find(p => p.id === draft.activeProfileId))) draft.activeProfileId = '';
    error.hidden = true;
    updateButtons();
  };
  render();
}

// Read a single immutable source revision, then use the normal native preview
// and copy path. A slow response from a previous selection cannot replace it.
function chooseSource(sources) {
  return new Promise(resolve => {
    let data, revision, generation = 0;
    const source = h('select', { class: 'input' }, h('option', { value: '', text: t('选择实例') }),
      sources.map(p => h('option', { value: p.index, text: quoted(p, p.index) })));
    const profiles = h('select', { class: 'input', disabled: true });
    const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
    const ok = btn('btn btn-primary', t('预览方案'), async () => {
      if (!profiles.value || dialog.busy) return;
      source.disabled = profiles.disabled = ok.disabled = dialog.busy = true;
      try {
        const url = '/api/instances/' + source.value + '/keymap/export?profile=' + encodeURIComponent(profiles.value);
        data = await (await api.get(url + '&revision=' + revision, { raw: true })).blob();
      } catch (e) { showError(error, e); }
      finally { source.disabled = dialog.busy = false; }
      if (data) dialog.close();
      else source.value = '';
    }, { disabled: true });
    const dialog = openDialog({ title: t('从其他实例复制方案'), actions: { ok },
      beforeClose: () => !dialog.busy, body: h('div', { class: 'dlg-body keymap-profiles' },
        h('label', null, t('源实例'), source), h('label', null, t('方案'), profiles), error) });
    dialog.onClose.push(() => resolve(data));
    source.onchange = async () => {
      const n = ++generation;
      profiles.replaceChildren();
      profiles.disabled = ok.disabled = error.hidden = true;
      if (!source.value) return;
      try {
        const doc = await api.get('/api/instances/' + source.value + '/keymap');
        if (n !== generation || dialog.closed) return;
        if (!doc.profiles.length) throw new Error(t('该实例还没有方案。'));
        revision = doc.revision;
        profiles.replaceChildren(...doc.profiles.map(p => h('option', { value: p.id, text: p.name })));
        profiles.disabled = ok.disabled = false;
      } catch (e) { if (n === generation && !dialog.closed) showError(error, e); }
    };
  });
}
