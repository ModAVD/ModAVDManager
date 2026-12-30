import { api } from './api.js';
import { h, btn, showError } from './dom.js';
import { T } from './copy.js';
import { openDialog } from './ui.js';
import { newStep, stepEditor } from './keymap-macro-steps.js';
import { editCommands } from './keymap-macro-commands.js';
import { isWheel, usesWheelAim, usesExtendedKeys, keys, keyLabel, macroSummary, captureKey, reservedShortcut, takenBy, macroTrigger, needsMacroControls } from './keymap-bindings.js';

export const compatible = (a, b) => a.width === b.width && a.height === b.height && a.rotation === b.rotation;
const references = (doc, macro) => doc.profiles.flatMap(profile =>
  profile.bindings.filter(b => b.action.macroId === macro.id).map(binding => ({ profile, binding })));

export function sequenceMacro(profile, binding) {
  const label = keyLabel(binding.trigger);
  const name = [...profile.name].slice(0, 125 - label.length).join('') + ' · ' + label;
  return { name, viewport: profile.viewport, mode: 'once', reentry: 'ignore',
    onPress: binding.action.steps.map(s => s.type === 'wait' ? { op: 'wait', durationMs: s.durationMs }
      : { op: 'tap', slot: 0, point: [...s.point], durationMs: s.durationMs }) };
}

// Only build the rows for the current profile. A file may hold up to 128
// profiles of 256 bindings each, while the library holds at most 128 macros.
export function chooseMacros({ macros = [], profiles = [] }, capacity) {
  const groups = [];
  if (macros.length) groups.push({ name: T.macroEditor.native, items: macros });
  for (const p of profiles) {
    const items = p.bindings.filter(b => b.action.type === 'sequence');
    if (items.length) groups.push({ name: p.name, profile: p, items });
  }
  if (!groups.length) throw new Error(T.macroEditor.emptyFile);
  if (macros.length === 1 && groups.length === 1) return macros;
  return new Promise(resolve => {
    const selected = new Map();
    const source = h('select', { class: 'input', 'aria-label': T.macroEditor.source },
      groups.map((g, i) => h('option', { value: i, text: g.profile ? T.macroEditor.sequence + ' · ' + g.name : g.name })));
    const list = h('div', { class: 'macro-selection' });
    let result = [];
    const ok = btn('btn btn-primary', '', () => {
      result = [...selected.values()];
      dialog.close();
    });
    function update() {
      ok.disabled = !selected.size;
      ok.textContent = T.macroEditor.extractSelected(selected.size);
      for (const box of list.querySelectorAll('input')) box.disabled = !box.checked && selected.size >= capacity;
    }
    function show() {
      const { profile, items } = groups[source.selectedIndex];
      list.replaceChildren(...items.map(item => {
        const m = profile ? sequenceMacro(profile, item) : item;
        const box = h('input', { type: 'checkbox', checked: selected.has(item) });
        box.onchange = () => {
          if (box.checked) selected.set(item, m);
          else selected.delete(item);
          update();
        };
        return h('label', null, box, ' ', m.name, h('span', { class: 'dlg-sub',
          text: macroSummary(m) }));
      }));
      update();
    }
    source.onchange = show;
    const dialog = openDialog({ title: T.macroEditor.extractAs, body: h('div', { class: 'dlg-body keymap-profiles' },
      source, list, h('p', { class: 'dlg-sub', text: T.macroEditor.copyActions(capacity) })),
      actions: { ok } });
    dialog.onClose.push(() => resolve(result));
    show();
  });
}

function chooseBackup(revisions) {
  if (!revisions.length) throw new Error(T.macroEditor.noBackups);
  if (revisions.length === 1) return revisions[0];
  return new Promise(resolve => {
    const versions = h('select', { class: 'input' }, revisions.map(revision =>
      h('option', { value: revision, text: T.macroEditor.revision(revision) })));
    let selected;
    const ok = btn('btn btn-primary', T.macroEditor.openBackup, () => {
      selected = versions.value;
      dialog.close();
    });
    const dialog = openDialog({ title: T.macroEditor.restore, actions: { ok },
      body: h('div', { class: 'dlg-body keymap-profiles' }, h('label', null, T.macroEditor.backups, versions)) });
    dialog.onClose.push(() => resolve(selected));
  });
}

// start: the macro it opens at
export function openMacroLibrary({ start, saved, viewport, copyName, download, confirmChange, path, writable, releaseWritable, controlsWritable, wheelWritable, extendedWritable, save }) {
  const doc = { ...structuredClone(saved), schemaVersion: 2 };
  doc.macros ||= [];
  delete doc.replacementBackup;
  const base = JSON.stringify(doc);
  const missingControls = () => !controlsWritable && needsMacroControls(doc);
  const changedProfilesUse = uses => doc.profiles.some(p =>
    uses(p) && JSON.stringify(p) !== JSON.stringify(saved.profiles.find(x => x.id === p.id)));
  const missingKeys = () => (!wheelWritable && changedProfilesUse(usesWheelAim) && T.keymap.openWheel)
    || (!extendedWritable && changedProfilesUse(usesExtendedKeys) && T.keymap.openExtended);
  const needsRelease = () => !releaseWritable && doc.macros.some(m => m.onRelease);
  let macro = doc.macros.find(m => m.id === start) || doc.macros[0], editor, profileId, committed = false;
  const dirty = () => JSON.stringify(doc) !== base;
  const picker = h('select', { class: 'input', 'aria-label': T.macroEditor.choose });
  picker.onchange = () => {
    if (!valid()) { picker.value = macro.id; return; }
    macro = doc.macros.find(m => m.id === picker.value);
    render();
  };
  const name = h('input', { type: 'text', class: 'input', required: true, 'aria-label': T.macroEditor.name });
  name.oninput = () => {
    macro.name = name.value;
    picker.selectedOptions[0].textContent = name.value;
    update();
  };
  const external = h('input', { type: 'file', accept: '.modavd-macro.json,.modavd-keymap.json,.json', hidden: true });
  external.onchange = () => {
    const file = external.files[0];
    external.value = '';
    if (file) return run(async () => {
      if (file.size > 8 * 1024 * 1024) throw new Error(T.macroEditor.tooLarge);
      await extract(await api.post('/api/keymap/native-preview', new Blob([await file.arrayBuffer()])));
    });
  };
  async function extract(source) {
    const macros = await chooseMacros(source, 128 - doc.macros.length);
    if (!macros.length) return;
    if (macros.length + doc.macros.length > 128) throw new Error(T.macroEditor.importLimit);
    for (const m of macros) insert(m);
    macro = doc.macros[doc.macros.length - macros.length];
    render();
    notice.textContent = T.macroEditor.extracted(macros.length);
  }
  const convert = btn('btn btn-secondary', T.macroEditor.extract, () => run(() => extract({ profiles: doc.profiles })));
  convert.hidden = !saved.profiles.some(p => p.bindings.some(b => b.action.type === 'sequence'));
  const importFile = btn('btn btn-secondary', T.macroEditor.importFile, () => external.click());
  const recover = btn('btn btn-secondary', T.macroEditor.fromBackup, () => run(async () => {
    const backups = path + '/macro-backups';
    const revision = await chooseBackup(await api.get(backups));
    if (revision) await extract(await api.get(backups + '/' + revision));
  }));
  const create = btn('btn btn-secondary', T.macro.add, () => {
    if (macro && !valid()) return;
    insert({ name: T.macro.add, viewport, mode: 'once', reentry: 'ignore', onPress: [newStep()] });
    render();
    name.select();
  });
  const copy = btn('btn btn-secondary', T.macroEditor.duplicate, () => {
    if (!valid()) return;
    insert(structuredClone(macro));
    render();
    name.select();
  });
  const remove = btn('btn btn-danger-ghost', T.macroEditor.delete, async () => {
    if (!await confirmChange(T.macroEditor.confirmDelete(macro.name), T.macroEditor.delete)) return;
    doc.macros.splice(doc.macros.indexOf(macro), 1);
    macro = doc.macros[0];
    render();
  });
  const exportFile = btn('btn btn-secondary', T.macroEditor.exportSelected, () => run(async () => {
    const data = { format: 'modavd-macro', schemaVersion: 2, macros: [macro] };
    const response = await api.post('/api/keymap/native-preview', data, { raw: true });
    await download(response, 'macro.modavd-macro.json');
  }));
  const exportDraft = btn('btn btn-secondary', T.macroEditor.exportDraft, () => run(async () => {
    const response = await api.post('/api/keymap/draft-export', doc, { raw: true });
    await download(response, doc.profiles.length ? 'draft.modavd-keymap.json' : 'draft.modavd-macro.json');
    notice.textContent = T.macroEditor.exported;
  }));
  const saveButton = btn('btn btn-primary', T.macroEditor.save, () => run(async () => {
    if (!writable || needsRelease() || missingControls() || missingKeys() || !dirty()) return;
    const affected = doc.macros.filter(m => {
      const old = saved.macros?.find(p => p.id === m.id);
      return old && JSON.stringify(old) !== JSON.stringify(m);
    });
    const shared = saved.profiles.filter(p => p.bindings.some(b => affected.some(m => m.id === b.action.macroId)));
    if (shared.length && !await confirmChange(T.macroEditor.confirmShared(shared.map(p => p.name).join(' / ')), T.act.save)) return;
    committed = await save(doc, profileId);
  }));
  const body = h('div', { class: 'macro-content' });
  const notice = h('p', { class: 'dlg-sub', role: 'status' });
  const offline = h('p', { class: 'dlg-sub' });
  const error = h('div', { class: 'form-error', role: 'alert', hidden: true });
  const fields = h('fieldset', { class: 'keymap-profiles' },
    h('div', { class: 'keymap-actions macro-toolbar' }, picker, create, importFile, external, recover, convert, copy, remove), body, notice);
  const ctl = openDialog({ title: T.macro.editor, cls: 'dlg-keymap-macros',
    beforeClose: () => !ctl.busy && (committed || !dirty() || confirmChange(T.macroEditor.confirmDiscard, T.macroEditor.discard)),
    body: h('div', { class: 'dlg-body' }, fields, error, offline),
    actions: { left: h('div', { class: 'keymap-actions left' }, exportFile, exportDraft), ok: saveButton } });
  ctl.onClose.push(() => editor?.stop());
  render();

  function valid() {
    return [...fields.querySelectorAll('input')].every(input => input.reportValidity());
  }

  function insert(m) {
    macro = { ...m, id: crypto.randomUUID() };
    if (doc.macros.some(p => p.name.toLowerCase() === m.name.toLowerCase())) macro.name = copyName(m.name, doc.macros);
    doc.macros.push(macro);
  }

  async function run(fn) {
    if (ctl.busy || !valid()) return;
    editor?.stop();
    error.hidden = true;
    ctl.busy = fields.disabled = true;
    update();
    try { await fn(); }
    catch (e) { showError(error, e); }
    finally {
      ctl.busy = fields.disabled = false;
      if (committed) ctl.close();
      else update(false);
    }
  }
  function update(clear = true) {
    if (clear) error.hidden = true;
    const keyWarning = missingKeys();
    const missing = needsRelease() || missingControls() || !!keyWarning;
    offline.hidden = writable && !missing;
    offline.textContent = keyWarning ? keyWarning
      : missingControls() ? T.macroEditor.needControls
      : missing ? T.macroEditor.needRelease
      : T.macroEditor.needOnce;
    saveButton.disabled = ctl.busy || !writable || missing || !dirty();
    exportFile.disabled = ctl.busy || !macro;
    exportDraft.disabled = ctl.busy || (!doc.profiles.length && !doc.macros.length);
  }
  function runSettings(changePhase) {
    const select = (title, current, options, change) => {
      const input = h('select', { class: 'input', 'aria-label': title },
        options.map(([value, text]) => h('option', { value, text })));
      input.value = current;
      input.onchange = () => {
        if (!valid() || change(input.value) === false) { input.value = current; return; }
        current = input.value;
        editor.stop();
        update();
      };
      return h('label', null, title, input);
    };
    const number = (title, field, min, max) => {
      const input = h('input', { type: 'number', class: 'input', required: true, min, max, step: 1,
        'aria-label': title, value: macro[field] });
      input.oninput = () => { macro[field] = Number(input.value); update(); };
      return h('label', null, title, input);
    };
    const row = h('div', { class: 'macro-run' });
    const options = h('div', { class: 'macro-options' });
    row.append(select(T.macroEditor.mode, macro.mode, [
      ['once', T.macroEditor.once], ['holdLoop', T.macroEditor.holdLoop], ['toggleLoop', T.macroEditor.toggleLoop],
    ], mode => {
      if (mode === 'holdLoop' && references(doc, macro).some(({ binding }) => isWheel(binding.trigger.code))) {
        showError(error, { message: T.macroEditor.wheelHold });
        return false;
      }
      const refs = references(doc, macro).filter(({ binding }) => binding.trigger.type === 'modifier');
      const changes = refs.map(({ profile, binding }) => {
        const trigger = macroTrigger({ mode }, binding.trigger.key, []);
        const conflict = takenBy({ bindings: profile.bindings.filter(b => b !== binding) }, trigger);
        return { binding, trigger, conflict };
      });
      if (changes.some(c => c.conflict)) {
        showError(error, { message: T.macroEditor.conflict });
        return false;
      }
      for (const { binding, trigger } of changes) binding.trigger = trigger;
      macro.mode = mode;
      macro.reentry = 'ignore';
      if (mode === 'once') {
        delete macro.loopIntervalMs;
        delete macro.loopCount;
        delete macro.loopDurationMs;
      } else macro.loopIntervalMs ??= 100;
      fieldsForMode();
    }), options);
    function fieldsForMode() {
      changePhase.hidden = macro.mode !== 'once' || macro.reentry !== 'ignore';
      if (macro.mode === 'once') {
        options.replaceChildren(select(T.macroEditor.reentry, macro.reentry,
          [['ignore', T.macroEditor.ignore], ['restart', T.macroEditor.restart]], v => {
            macro.reentry = v;
            changePhase.hidden = v !== 'ignore';
          }));
        return;
      }
      const limit = macro.loopCount != null ? 'count' : macro.loopDurationMs != null ? 'duration' : 'none';
      const extra = h('div', { class: 'macro-limit' });
      const showLimit = v => {
        extra.replaceChildren();
        if (v === 'count') extra.append(number(T.macroEditor.count, 'loopCount', 1, 10000));
        if (v === 'duration') extra.append(number(T.macroEditor.duration, 'loopDurationMs', 1, 86400000));
      };
      options.replaceChildren(number(T.macroEditor.interval, 'loopIntervalMs', 20, 10000),
        select(T.macroEditor.stop, limit, [['none', T.macroEditor.unlimited], ['count', T.macroEditor.byCount], ['duration', T.macroEditor.byDuration]], v => {
          delete macro.loopCount;
          delete macro.loopDurationMs;
          if (v === 'count') macro.loopCount = 3;
          if (v === 'duration') macro.loopDurationMs = 10000;
          showLimit(v);
        }), extra);
      showLimit(limit);
    }
    fieldsForMode();
    return row;
  }
  function render(phase = 'onPress') {
    editor?.stop();
    notice.textContent = '';
    picker.replaceChildren(...doc.macros.map(m => h('option', { value: m.id, text: m.name })));
    picker.disabled = copy.disabled = remove.disabled = !macro;
    create.disabled = importFile.disabled = recover.disabled = convert.disabled = doc.macros.length >= 128;
    if (!macro) {
      editor = null;
      body.replaceChildren(h('p', { class: 'dlg-sub', text: T.macro.none }));
      update();
      return;
    }
    copy.disabled = create.disabled;
    picker.value = macro.id;
    name.value = macro.name;
    const v = macro.viewport;
    const heading = h('div', { class: 'macro-heading' }, h('label', null, T.macroEditor.name, name),
      h('span', { class: 'dlg-sub', text: v.width + ' × ' + v.height + ' · ' + v.rotation + '°' }));
    const phases = h('select', { class: 'input', 'aria-label': T.macroEditor.phase },
      h('option', { value: 'onPress', text: T.macroEditor.press }), h('option', { value: 'onRelease', text: T.macroEditor.release }));
    phases.value = phase;
    phases.onchange = () => {
      if (valid()) render(phases.value);
      else phases.value = phase;
    };
    const changePhase = btn('btn btn-secondary', macro.onRelease ? T.macroEditor.removeRelease : T.macroEditor.addRelease, async () => {
      if (!valid()) return;
      if (macro.onRelease) {
        if (!await confirmChange(T.macroEditor.confirmRemoveRelease, T.macroEditor.removeRelease)) return;
        macro.mode = 'once';
        delete macro.onRelease;
        render();
      } else {
        if (references(doc, macro).some(({ binding }) => binding.trigger.type === 'modifier')) {
          showError(error, { message: T.macroEditor.unbindModifier });
          return;
        }
        if (references(doc, macro).some(({ binding }) => isWheel(binding.trigger.code))) {
          showError(error, { message: T.macroEditor.wheelHold });
          return;
        }
        macro.mode = 'pressRelease';
        macro.onRelease = [newStep()];
        render('onRelease');
      }
    });
    editor = stepEditor(macro, phase, () => {
      changePhase.disabled = !macro.onRelease && macro.onPress.length >= 256;
      update();
    }, apply => {
      if (valid()) editCommands(macro, phase, apply, confirmChange);
    });
    const stage = macro.onRelease && h('div', { class: 'macro-phases' }, phases,
      h('p', { class: 'dlg-sub', text: T.macroEditor.releaseHint }));
    editor.actions.append(changePhase);
    if (!macro.onRelease) heading.append(runSettings(changePhase));
    body.replaceChildren(h('div', { class: 'macro-grid' },
      h('div', { class: 'macro-main' }, heading, stage, editor.controls),
      h('div', { class: 'macro-side' }, editor.viewBox, bindingEditor())));
    editor.draw(0);
    update();
  }
  function bindingEditor() {
    const links = h('div', { class: 'macro-links' });
    const choices = doc.profiles.filter(p => compatible(p.viewport, macro.viewport));
    const dest = h('select', { class: 'input', 'aria-label': T.macroEditor.profile },
      h('option', { value: '', text: T.macroEditor.sameName }), choices.map(p => h('option', { value: p.id, text: p.name })));
    const code = h('select', { class: 'input', 'aria-label': T.macroEditor.trigger },
      keys().map(([value, text]) => h('option', { value, text })));
    const mods = ['Control', 'Shift', 'Alt'].map(value => h('input', { type: 'checkbox', value }));
    const capture = captureKey(code, mods, error);
    function drawLinks() {
      const refs = references(doc, macro);
      remove.disabled = !!refs.length;
      links.replaceChildren(...refs.map(({ profile, binding }) => h('div', null,
        h('span', { text: profile.name + ' · ' + keyLabel(binding.trigger) }),
        btn('btn btn-ghost', T.macroEditor.unbind, () => {
          profile.bindings.splice(profile.bindings.indexOf(binding), 1);
          if (!profile.bindings.length && !saved.profiles.some(p => p.id === profile.id)) {
            doc.profiles.splice(doc.profiles.indexOf(profile), 1);
            if (profileId === profile.id) profileId = null;
            render();
            return;
          }
          drawLinks();
          update();
        }))));
    }
    const bind = btn('btn btn-secondary', T.macroEditor.bind, () => {
      if (!valid()) return;
      const trigger = macroTrigger(macro, code.value, mods.filter(m => m.checked).map(m => m.value));
      if (!trigger) {
        showError(error, { message: isWheel(code.value) ? T.macroEditor.wheelHold : T.macroEditor.modifierConflict });
        return;
      }
      if (trigger.type === 'button' && reservedShortcut(trigger.code, trigger.modifiers)) {
        showError(error, { message: trigger.code === 'F11' ? T.keymap.f11 : T.macroEditor.reserved });
        return;
      }
      let profile = doc.profiles.find(p => p.id === dest.value);
      if (!profile) {
        if (doc.profiles.length >= 128) { showError(error, { message: T.macroEditor.fullProfiles }); return; }
        const profileName = doc.profiles.some(p => p.name.toLowerCase() === macro.name.toLowerCase()) ? copyName(macro.name, doc.profiles) : macro.name;
        profile = { id: crypto.randomUUID(), name: profileName, viewport: macro.viewport, bindings: [] };
        doc.profiles.push(profile);
        dest.append(h('option', { value: profile.id, text: profile.name }));
        dest.value = profile.id;
      }
      if (profile.bindings.length >= 256) {
        showError(error, { message: T.macroEditor.fullBindings });
        return;
      }
      if (takenBy(profile, trigger)) {
        showError(error, { message: T.macroEditor.conflict });
        return;
      }
      profile.bindings.push({ id: crypto.randomUUID(), trigger, action: { type: 'macroRef', macroId: macro.id } });
      profileId = profile.id;
      drawLinks();
      update();
    });
    drawLinks();
    return h('div', { class: 'macro-bindings' }, h('strong', { text: T.macroEditor.bindings }), links, dest,
      h('div', { class: 'macro-trigger' }, code, capture.record), capture.label,
      h('div', { class: 'macro-trigger' },
        h('div', { class: 'keymap-actions' }, mods.map(m => h('label', null, m, ' ', m.value === 'Control' ? 'Ctrl' : m.value))),
        bind));
  }
}
