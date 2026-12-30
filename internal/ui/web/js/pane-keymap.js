// 按键映射: which scheme is in use, where its keys are, and what can be done with the schemes. Where a key lies and what it does is
// changed in the emulator's window, on the screen itself. Everything here is saved at once and can be taken back (keymap.js).

import { T } from './copy.js';
import * as i18n from './i18n.js';
import { h, icon, btn, attr, setText, keyed } from './dom.js';
import { api } from './api.js';
import { S } from './store.js';
import * as A from './actions.js';
import { openRecordings } from './keymap-recordings.js';
import { label } from './format.js';
import { section, line, choice, tip, entries, question, gate, showIn } from './pane-parts.js';
import { toastError } from './ui.js';
import { inspectBindings, usesWheelAim, usesExtendedKeys, macroMode, needsMacroControls } from './keymap-bindings.js';
import { state, option, roam, minis, fold, moreButton, keyPicture, told, toldFile, attempt, undoing } from './keymap-parts.js';
import { keymapOf, inUse, byId, same, usesBack, usesCursorSwipe, needsLiveSelection, usesMacros, misfit, reference, freeName, isThere, useScheme, useAgain, addedTo, without, swap, applied,
  download, fileName, MOST, MAX_FILE } from './keymap.js';

const isNext = (inst) => inst?.engine === 'next';
// runs without a window: nothing can be done on the screen, and no key arrives
export const isBare = (inst) => inst.status === 'online' && inst.window === false;

// what the page says first
function stateOf(k, inst) {
  const { doc, caps } = k;
  const use = inUse(doc);
  const run = caps?.source === 'live' && caps.runtime;
  const wrong = (text, title) => ({ tone: 'warn', title, text });
  const drawn = run?.state === 'active' && byId(doc.profiles, run.activeProfileId); // the one the window has
  if (!use) return drawn ? wrong(T.keymap.still(drawn.name), T.keymap.off) : { tone: 'idle', title: T.keymap.off };
  const name = i18n.quote(use.name);
  if (!isNext(inst) && (usesCursorSwipe(use) || usesExtendedKeys(use) || usesWheelAim(use))) return wrong(T.keymap.lockedOld, name);
  if (inst.status !== 'online') return { tone: 'idle', title: name, text: T.keymap.boot };
  if (isBare(inst)) return { tone: 'idle', title: name, text: T.keymap.winLater };
  const good = { tone: 'ok', title: T.keymap.using(use.name), text: T.keymap.keys(use.bindings.length) };
  if (!isNext(inst) || applied(k)) return good; // the window of Android 14 does not say
  if (!run) return caps && caps.source !== 'offline' && (needsLiveSelection(use) || usesMacros(use)) ? wrong(T.keymap.oldWin, name) : { tone: 'idle', title: name, text: T.keymap.unsure };
  if (run.state === 'active') return wrong(drawn && drawn.id !== use.id ? T.keymap.still(drawn.name) : T.keymap.later, name);
  return wrong(run.state === 'unsupported' ? T.keymap.oldWin : T.keymap.run[run.state] || T.keymap.unsure, name);
}

// how long a macro is
export function macroInfo(m) {
  const steps = [...m.onPress, ...(m.onRelease || [])];
  const info = T.macro.info(steps.length, (steps.reduce((sum, s) => sum + (s.durationMs || 0), 0) / 1000).toFixed(2));
  return [macroMode(m), info].filter(Boolean).join(' · ');
}

// a file to choose; the same one can be chosen again
export function filePicker(accept, take) {
  const el = h('input', { type: 'file', accept, hidden: true });
  el.addEventListener('change', () => {
    const file = el.files[0];
    el.value = '';
    if (file) take(file);
  });
  return el;
}
export const NATIVE = '.modavd-keymap.json,.modavd-macro.json,.json';
// readNative: the file as it is sent on, and what the server finds in it
export async function readNative(source, signal) {
  if (source.size > MAX_FILE) throw new Error(T.keymap.big);
  const data = new Blob([await source.arrayBuffer()]);
  const { profiles = [], macros = [], schemaVersion } = await api.post('/api/keymap/native-preview', data, { signal });
  return { data, profiles, macros, schemaVersion };
}

export const keymap = {
  title: T.page.keymap,
  open(ctx) {
    const { id: i, signal } = ctx;
    const k = keymapOf(i);
    let opened = ''; // the scheme whose tools are shown
    let doing = ''; // rename | frame | delete: what is asked for in them
    let restoring = ''; // v1 | off
    let checking = null; // a file that is looked at before it is taken
    let was = ''; // how the instance was when the window was asked

    // ---- how it is, and the way into the window
    const now = state();
    const picture = keyPicture(i);
    const fit = tip();
    const need = gate(ctx, 'on', T.keymap.need);
    const bareText = h('p');
    const bareDo = btn('btn', '', () => (isNext(ctx.inst()) ? A.showWindow(i) : A.stopSoon(i)));
    const bare = h('div', { class: 'gate', hidden: true }, h('div', { class: 'gate-box' }, bareText, bareDo));
    const edit = btn('btn btn-primary km-wide', [icon('keymap'), T.keymap.edit], () => void attempt(async () => {
      await api.post(`/api/instances/${i}/window`);
      told('keymap', T.keymap.editing);
    }));
    const top = section('', now.el, picture.el, fit.el, need.el, bare, edit);

    // ---- the schemes
    const none = option(() => void choose(''));
    const list = h('div');
    const rows = new Map();
    const radios = h('div', { role: 'radiogroup', 'aria-label': T.keymap.which }, none.el, list);
    const stops = roam(radios);
    const clearTip = tip();
    const clear = btn('btn btn-secondary btn-sm', T.keymap.clear, () => void choose(''));
    const clearBox = h('div', { class: 'km-clear', hidden: true }, clearTip.el, clear);
    clearTip.set(T.keymap.clearWhy);
    const schemes = section(T.keymap.which, radios, clearBox);

    const makeRow = ({ id }) => {
      const pick = option(() => void choose(id));
      const more = moreButton(() => { opened = opened === id ? '' : id; doing = ''; draw(); inSight(); });
      const slot = h('div');
      return { pick, more, slot, el: h('div', { class: 'km-item' }, h('div', { class: 'km-two' }, pick.el, more), slot) };
    };

    async function choose(id) {
      if (id === (inUse(k.doc)?.id || '') && !(!id && cleared())) return;
      await attempt(async () => {
        const { before, after } = await k.write(useScheme(id, isNext(ctx.inst())));
        // one that cannot be chosen now cannot be gone back to
        const old = inUse(before);
        const back = old && k.locked(old) ? null : undoing(() => k.write(useAgain(before, after)));
        told('keymap', id ? T.keymap.switched(byId(after.profiles, id).name) : T.keymap.off1, back, { slot: 'keymap' + i });
      });
    }
    // switched off, but still selected: an older window could not read the document then
    const cleared = () => !k.doc.enabled && isNext(ctx.inst()) && needsLiveSelection(byId(k.doc.profiles, k.doc.activeProfileId));

    // ---- the tools of the one that is opened: one set of them, it lies under its row
    const facts = [tip(), tip(), tip(), tip()];
    const acts = minis();
    const ask = question(() => { doing = ''; draw(); focusMore(); }, () => void remove());
    const nameIn = h('input', { class: 'input', maxlength: '128', autocomplete: 'off', spellcheck: 'false', 'aria-label': T.keymap.name });
    const nameBad = tip('is-bad');
    const naming = h('form', { class: 'km-form', novalidate: true, hidden: true }, nameIn, h('button', { type: 'submit', class: 'btn btn-primary', text: T.act.save }));
    naming.addEventListener('submit', (e) => { e.preventDefault(); void rename(); });
    nameIn.addEventListener('input', () => nameBad.set(''));
    const number = (text) => h('input', { class: 'input', type: 'number', min: '1', max: '16384', 'aria-label': text, title: text });
    const wide = number(T.keymap.width);
    const high = number(T.keymap.height);
    const turn = choice(T.keymap.turn, () => {});
    const frameBad = tip('is-bad');
    const framing = h('form', { class: 'km-form', novalidate: true, hidden: true }, wide, h('span', { text: '×', 'aria-hidden': 'true' }), high, turn.el, h('button', { type: 'submit', class: 'btn btn-primary', text: T.act.save }));
    framing.addEventListener('submit', (e) => { e.preventDefault(); void reframe(); });
    for (const x of [wide, high]) x.addEventListener('input', () => frameBad.set(''));
    const overPlace = h('div');
    const tools = h('div', { class: 'km-box' }, facts.map((x) => x.el), acts.el, naming, nameBad.el, framing, frameBad.el, ask.el, overPlace);

    const scheme = () => byId(k.doc.profiles, opened);
    const focusMore = () => rows.get(opened)?.more.focus({ preventScroll: true });
    const inSight = () => { if (!tools.hidden) tools.scrollIntoView({ block: 'nearest' }); };
    function start(what, field) {
      doing = doing === what ? '' : what;
      draw();
      if (!doing) return;
      inSight();
      field.focus({ preventScroll: true });
      field.select();
    }

    function startName() {
      nameIn.value = scheme().name;
      nameBad.set('');
      start('rename', nameIn);
    }
    async function rename() {
      const p = scheme();
      const name = nameIn.value.replace(/\p{Cc}/gu, '').trim();
      const taken = k.doc.profiles.some((x) => x.id !== p.id && x.name.toLowerCase() === name.toLowerCase());
      if (!name || taken) { nameBad.set(name ? T.keymap.dup : T.keymap.empty); return void nameIn.focus(); }
      const done = () => { doing = ''; draw(); focusMore(); };
      if (name === p.name) return done();
      return attempt(async () => { await k.write(swap('profiles', p, { ...p, name })); done(); });
    }

    function startFrame() {
      const { width, height, rotation } = scheme().viewport;
      wide.value = width;
      high.value = height;
      turn.set([{ options: [0, 90, 180, 270].map((d) => [d, d + '°']) }], rotation);
      frameBad.set('');
      start('frame', wide);
    }
    async function reframe() {
      const p = scheme();
      const [width, height] = [Number(wide.value), Number(high.value)];
      if (![width, height].every((n) => Number.isInteger(n) && n >= 1 && n <= 16384)) return frameBad.set(T.keymap.frameBad);
      return attempt(async () => {
        await k.write(swap('profiles', p, { ...p, viewport: { ...p.viewport, width, height, rotation: Number(turn.el.value) } }));
        doing = '';
        draw();
        focusMore();
      });
    }

    const copyOf = (p) => ({ ...structuredClone(p), id: crypto.randomUUID(), bindings: p.bindings.map((b) => ({ ...b, id: crypto.randomUUID() })) });
    // add: another scheme, made here
    async function add(profile, said) {
      return attempt(async () => {
        const { after } = await k.write((doc) => (doc.profiles.length < MOST ? { ...doc, profiles: [...doc.profiles, { ...profile, name: freeName(profile.name, doc.profiles) }] } : null));
        const made = byId(after.profiles, profile.id);
        told('keymap', said(made.name), undoing(() => k.write(without({ profiles: [made], macros: [] }))));
        return made;
      });
    }

    async function remove(sure = true) {
      const p = scheme();
      // it could not be put back now: that is asked first
      if (!sure && k.locked(p)) { doing = 'delete'; return draw(); }
      return attempt(async () => {
        const locked = k.locked(p);
        const { before, after } = await k.write((doc) => {
          if (!same(byId(doc.profiles, p.id), p)) return null;
          const off = doc.activeProfileId === p.id ? { enabled: false, activeProfileId: '' } : {};
          return { ...doc, ...off, profiles: doc.profiles.filter((x) => x.id !== p.id) };
        });
        const used = inUse(before)?.id === p.id;
        const at = before.profiles.findIndex((x) => x.id === p.id);
        const back = locked ? null : undoing(() => k.write((doc) => {
          if (byId(doc.profiles, p.id) || doc.profiles.some((x) => x.name === p.name)) return null;
          const again = { ...doc, profiles: doc.profiles.toSpliced(at, 0, p) };
          return used && !doc.enabled && doc.activeProfileId === after.activeProfileId ? { ...again, enabled: true, activeProfileId: p.id } : again;
        }));
        told('trash', used ? T.keymap.deletedUse(p.name) : T.done.deleted(p.name), back);
        opened = doing = '';
        draw();
        stops();
        radios.querySelector('[tabindex="0"]').focus({ preventScroll: true });
      });
    }

    async function save(p) {
      return attempt(async () => {
        await download(await k.exported({ profile: p.id }), fileName(p.name, 'keymap'));
        toldFile(p.name);
      });
    }

    const undoReplace = (backup) => k.post('undo-replace', { still: (doc) => same(doc.replacementBackup, backup) });
    function toolsOf(p) {
      const locked = k.locked(p);
      const why = lockedWhy();
      const full = k.doc.profiles.length >= MOST;
      const backup = k.doc.replacementBackup;
      return [
        { key: 'rename', text: T.act.rename, off: locked, why, run: startName },
        { key: 'copy', text: T.act.copy, off: locked || full, why: locked ? why : T.keymap.full, run: () => void add({ ...copyOf(p) }, T.done.clone) },
        { key: 'over', text: T.keymap.replace, off: locked, why, run: () => { doing = ''; draw(); target = p; file.click(); } },
        backup?.profile.id === p.id && { key: 'unover', text: T.keymap.unreplace, run: () => void attempt(undoing(async () => { await undoReplace(backup); told('undo', T.keymap.replaceBack(backup.profile.name)); })) },
        p.bindings.length ? { key: 'points', text: T.keymap.points, run: () => inspectBindings(p, k.doc.macros) } : { key: 'frame', text: T.keymap.frame, run: startFrame },
        { key: 'exp', text: T.keymap.exp, run: () => void save(p) },
        { key: 'del', text: T.act.del, bad: true, run: () => void remove(false) },
      ];
    }
    const hasWindow = () => ctx.inst().status === 'online' && ctx.inst().window !== false;
    const lockedWhy = () => (isNext(ctx.inst()) && !hasWindow() ? T.keymap.locked : T.keymap.lockedOld);

    // ---- new ones
    let target = null; // the scheme a file is chosen for
    const file = filePicker(NATIVE, (source) => { const over = target; target = null; void attempt(() => take(source, { over }), failed); });
    const making = entries('entries km-do', ctx.go);
    const other = fromOther();
    const others = fold('copy', other.el);
    others.whenOpen(() => { other.begin(); others.el.scrollIntoView({ block: 'nearest' }); });
    const addBad = tip('is-bad');
    const newPlace = h('div');
    const news = section(T.keymap.add, making.el, others.el, addBad.el, newPlace, file);
    const failed = (e) => { if (e?.status) toastError(e); else addBad.set(e.message); };

    async function blank() {
      const made = await add({ id: crypto.randomUUID(), name: T.keymap.newName, viewport: { displayId: 0, ...reference(ctx.inst().config) }, bindings: [] }, T.keymap.added);
      if (made) rows.get(made.id)?.el.scrollIntoView({ block: 'nearest' });
    }

    // from another instance: one of its schemes, as it is saved there now
    function fromOther() {
      let from = '';
      let doc = null;
      let profile = '';
      let asked = 0;
      const source = choice(T.keymap.source, (v) => void ask(v));
      const which = choice(T.keymap.scheme, (v) => { profile = v; });
      const bad = tip('is-bad');
      const go = btn('btn btn-secondary km-wide', T.act.copy, () => {
        if (go.getAttribute('aria-disabled') === 'true') return;
        void importOne(async () => {
          const res = await api.get(`/api/instances/${from}/keymap/export?${new URLSearchParams({ profile, revision: doc.revision })}`, { raw: true });
          if (await take(await res.blob(), { said: T.done.clone })) others.open(false);
        }, (e) => {
          toastError(e);
          if (e.status === 409) void ask(from); // it was changed there
        });
      });
      async function ask(v) {
        const mine = ++asked;
        from = v;
        doc = null;
        bad.set('');
        show();
        try {
          const got = await api.get(`/api/instances/${v}/keymap`, { signal });
          if (mine !== asked) return;
          doc = got.profiles.length ? got : null;
          if (!byId(got.profiles, profile)) profile = got.profiles[0]?.id || '';
          bad.set(doc ? '' : T.keymap.noScheme);
        } catch (e) { if (mine === asked && e.name !== 'AbortError') bad.set(e.message); }
        show();
      }
      function show() {
        source.set([{ options: sources().map((x) => [x.index, label(x)]) }], from);
        which.set([{ options: (doc?.profiles || []).map((p) => [p.id, p.name]) }], doc ? profile : '');
        which.el.disabled = !doc;
        attr(go, 'aria-disabled', doc && !importing ? null : 'true');
        attr(go, 'aria-busy', importing ? 'true' : null);
      }
      const rows = [[T.keymap.source, source], [T.keymap.scheme, which]].map(([name, part]) => line(name, part.el, { even: true }).el);
      return { show, el: h('div', null, rows, bad.el, go), begin() { if (!sources().some((x) => String(x.index) === from)) void ask(String(sources()[0].index)); } };
    }
    const sources = () => (S.list?.instances || []).filter((x) => x.index !== i && x.engine_caps?.known !== false && x.status !== 'creating');

    // ---- a file: what is in it. It is taken at once when there is nothing to know about it
    const check = h('div', { class: 'km-check', role: 'group', hidden: true });
    const checkOff = tip('is-bad');
    const checkYes = btn('btn', '', () => { if (checkYes.getAttribute('aria-disabled') !== 'true') void importOne(bring); });
    // one at a time: a second click while it goes would take the same thing again
    let importing = false;
    async function importOne(fn, wrong) {
      if (importing) return;
      importing = true;
      draw();
      await attempt(fn, wrong);
      importing = false;
      draw();
    }
    const drop = () => { const back = checking?.over ? focusMore : () => making.el.children[1]?.focus({ preventScroll: true }); checking = null; draw(); back(); };

    async function take(source, { over = null, said = T.vendor.done } = {}) {
      addBad.set('');
      const x = await readNative(source, signal);
      if (over && x.profiles.length !== 1) throw new Error(T.keymap.oneOnly);
      if (!over && x.profiles.length && x.profiles.every((p) => isThere(k.doc, p, x.macros))) { told('alert', T.keymap.has, null, { tone: 'warn' }); return false; }
      await k.look(signal);
      const inst = ctx.inst();
      const upgrade = x.schemaVersion === 2 && k.doc.schemaVersion !== 2;
      checking = { ...x, over, said, upgrade };
      const plain = !upgrade && !blockedBy(checking) && x.profiles.length <= 1 && !x.profiles.some((p) => (isNext(inst) && needsLiveSelection(p)) || misfit(p, inst.config));
      if (plain) { await bring(); return true; }
      const fact = (words) => words && h('p', { class: 'tip', text: words });
      check.replaceChildren(h('b', { text: over ? T.keymap.checkOver(over.name) : T.keymap.checkNew }),
        ...x.profiles.map((p) => h('div', { class: 'km-found' },
          h('div', { class: 'km-two' }, h('span', { class: 'line-name' }, h('span', { text: p.name }), h('small', { text: T.keymap.size(p.bindings.length, p.viewport.width, p.viewport.height) })),
            p.bindings.length > 0 && btn('btn btn-sm', T.keymap.points, () => inspectBindings(p, x.macros))),
          fact(isNext(inst) && usesBack(p) && T.keymap.back), fact(usesCursorSwipe(p) && T.keymap.cursorHint), fact(misfit(p, inst.config) && T.keymap.fit))),
        ...x.macros.map((m) => h('div', { class: 'km-found' }, h('span', { class: 'line-name' }, h('span', { text: m.name }), h('small', { text: macroInfo(m) })))),
        fact(over && inUse(k.doc)?.id === over.id && T.keymap.checkUse) || '', fact(upgrade && T.keymap.upgrade) || '', checkOff.el,
        h('div', { class: 'km-answer' }, btn('btn', T.act.cancel, drop), checkYes));
      (over ? overPlace : newPlace).append(check);
      draw();
      check.scrollIntoView({ block: 'nearest' });
      check.querySelector('.km-answer').firstElementChild.focus({ preventScroll: true });
      return true;
    }
    // why it cannot be taken now
    function blockedBy({ profiles, macros, schemaVersion }) {
      const is17 = isNext(ctx.inst());
      if (schemaVersion === 2 && needsMacroControls({ profiles, macros }) && !k.canControls()) return !is17 ? T.keymap.noMacro : hasWindow() ? T.keymap.oldWin : T.keymap.openMacro;
      if (schemaVersion === 2 && !k.canMacro(macros.some((m) => m.onRelease) || !!k.doc.macros?.some((m) => m.onRelease))) return !is17 ? T.keymap.noMacro : hasWindow() ? T.keymap.oldWin : T.keymap.openMacro;
      if (profiles.some(usesBack) && !k.canBack()) return !is17 ? T.keymap.lockedOld : hasWindow() ? T.keymap.oldWin : T.keymap.openBack;
      if (profiles.some(usesWheelAim) && !k.canWheelAim()) return !is17 ? T.keymap.lockedOld : hasWindow() ? T.keymap.oldWin : T.keymap.openWheel;
      if (profiles.some(usesExtendedKeys) && !k.canExtendedKeys()) return !is17 ? T.keymap.lockedOld : hasWindow() ? T.keymap.oldWin : T.keymap.openExtended;
      if (profiles.some(usesCursorSwipe) && !k.canCursorSwipe()) return !is17 ? T.keymap.lockedOld : hasWindow() ? T.keymap.oldWin : T.keymap.openCursor;
      return '';
    }
    async function bring() {
      const { data, over, said, upgrade, profiles } = checking;
      const { schemaVersion } = k.doc;
      try {
        const { before, after } = await k.post(over ? 'replace' : 'import', { body: data, params: { ...(over && { profile: over.id }), ...(upgrade && { upgrade: 2 }) },
          still: (doc) => (!over || same(byId(doc.profiles, over.id), over)) && (upgrade || doc.schemaVersion === schemaVersion) });
        if (over) {
          const used = inUse(before)?.id === over.id;
          const backup = after.replacementBackup;
          told('file', (used ? T.keymap.replacedUse : T.keymap.replaced)(over.name), undoing(() => undoReplace(backup)));
        } else {
          const added = addedTo(before, after);
          told(profiles.length ? 'keymap' : 'bolt', !profiles.length ? T.macro.added : added.profiles.length > 1 ? T.keymap.imported(added.profiles.length) : said(added.profiles[0]?.name || profiles[0].name),
            undoing(() => k.write(without(added))));
        }
        const near = check.contains(document.activeElement);
        checking = null;
        draw();
        if (near) (over ? focusMore : () => making.el.children[1]?.focus({ preventScroll: true }))();
      } catch (e) {
        if (check.hidden) checking = null;
        throw e;
      }
    }

    // ---- macros, and the way back from the first one
    const macros = entries('entries', ctx.go);
    const macroBox = section('', macros.el);
    let openingRecordings = false;
    async function showRecordings() {
      if (openingRecordings) return;
      openingRecordings = true;
      try {
        await attempt(() => openRecordings(i, sources().filter(isNext).map(x => [x.index, label(x)]), signal));
      } finally {
        openingRecordings = false;
      }
    }
    const restore = btn('btn btn-secondary km-wide', T.keymap.v1, () => { restoring = 'v1'; draw(); });
    const endRestore = () => { restoring = ''; draw(); restore.focus({ preventScroll: true }); };
    const restoreAsk = question(endRestore, () => void goBack());
    const restoreBox = section('', restore, restoreAsk.el);
    async function goBack() {
      const off = restoring === 'off';
      await attempt(async () => {
        try { await k.post('restore-v1', off ? { params: { disabled: 1 } } : {}); } catch (e) {
          if (off || e.details?.reason !== 'restore_requires_disable') throw e;
          restoring = 'off'; // the window did not confirm support for the selected profile
          return draw();
        }
        told('undo', off ? T.keymap.v1DoneOff : T.keymap.v1Done);
        restoring = '';
        draw();
        radios.querySelector('[tabindex="0"]').focus({ preventScroll: true });
      });
    }

    // ---- nothing to show yet
    const loadBad = state();
    const again = btn('btn btn-secondary km-wide', T.act.retry, () => void k.read(signal));
    const load = section('', loadBad.el, again);

    const draw = () => { if (ctx.inst()) update(ctx.inst()); };
    void k.read(signal);
    addEventListener('focus', () => void k.read(signal), { signal }); // back from the emulator's window

    function update(inst) {
      const { doc } = k;
      const how = [inst.status, inst.window, inst.pid].join();
      if (was && was !== how) void k.read(signal); // another window, or none
      was = how;
      load.hidden = !!doc || !k.error;
      const is17 = isNext(inst);
      macroBox.hidden = !is17;
      macros.set(is17 ? [
        doc && { key: 'macro', icon: 'bolt', label: T.page.macro, value: T.keymap.macros(doc.macros?.length || 0), page: 'keymap.macro' },
        { key: 'recordings', icon: 'file', label: T.recordings.title, run: showRecordings },
      ].filter(Boolean) : []);
      for (const x of [top, schemes, news, restoreBox]) x.hidden = !doc;
      if (k.error && !doc) loadBad.set({ tone: 'warn', title: T.keymap.bad, text: [k.error.message, k.error.advice].filter(Boolean).join('\n') });
      if (!doc) return;

      const use = inUse(doc);
      now.set(stateOf(k, inst));
      picture.set(use || byId(doc.profiles, doc.activeProfileId), doc.macros, !!use);
      fit.set(use && misfit(use, inst.config) ? T.keymap.fit : '');
      const off = need.set(inst);
      const noWindow = !off && isBare(inst);
      showIn(bare, noWindow);
      setText(bareText, is17 ? T.card.bare : T.keymap.bareOld);
      setText(bareDo, is17 ? T.act.win : T.act.stop);
      attr(bareDo, 'class', is17 ? 'btn btn-primary' : 'btn btn-secondary');
      showIn(edit, !off && !noWindow);

      none.set({ name: T.keymap.none, on: !use });
      const why = lockedWhy();
      keyed(list, rows, doc.profiles, (p) => p.id, makeRow, (r, p) => {
        const locked = k.locked(p) && use?.id !== p.id;
        const keys = T.keymap.keys(p.bindings.length);
        r.pick.set({ name: p.name, note: locked ? keys + i18n.comma() + why : keys, on: use?.id === p.id, off: locked, why: locked && why });
        attr(r.more, 'aria-expanded', String(opened === p.id));
        attr(r.more, 'aria-label', i18n.quote(p.name) + i18n.comma() + T.act.more);
        if (opened === p.id && tools.parentNode !== r.slot) r.slot.append(tools);
      });
      stops();
      if (opened && !scheme()) opened = doing = '';
      showIn(tools, !!opened);
      if (opened) {
        const p = scheme();
        const omitted = p.vendorOrigin?.omitted?.length || 0;
        facts[0].set(omitted ? T.keymap.omitted(omitted) : '');
        facts[1].set(is17 && usesBack(p) ? T.keymap.back : '');
        facts[2].set(misfit(p, inst.config) && p.id !== use?.id ? T.keymap.fit : '');
        facts[3].set(usesCursorSwipe(p) ? T.keymap.cursorHint : '');
        acts.set(toolsOf(p));
        showIn(naming, doing === 'rename');
        if (doing !== 'rename') nameBad.set('');
        if (doing === 'frame' && p.bindings.length) doing = '';
        showIn(framing, doing === 'frame');
        if (doing !== 'frame') frameBad.set('');
        ask.set(doing === 'delete' ? { text: (use?.id === p.id ? T.keymap.delAskUse : T.keymap.delAsk)(p.name), yes: T.act.del, bad: true } : null);
      }
      showIn(clearBox, cleared());

      const full = doc.profiles.length >= MOST;
      const more = { disabled: full, title: full ? T.keymap.full : '' };
      making.set([
        { key: 'blank', icon: 'plus', label: T.keymap.blank, run: () => void blank(), ...more },
        { key: 'file', icon: 'file', label: T.keymap.file, run: () => { target = null; file.click(); } },
        { key: 'vendor', icon: 'import', label: T.page.vendor, page: 'keymap.vendor', ...more },
      ]);
      const from = is17 && sources().length > 0;
      showIn(others.el, from);
      others.set({ name: T.keymap.copyFrom });
      if (from) other.show();

      if (checking?.over && !same(byId(doc.profiles, checking.over.id), checking.over)) checking = null; // it was changed elsewhere
      if (checking) {
        const no = blockedBy(checking);
        checkOff.set(no);
        setText(checkYes, checking.over ? T.keymap.over : checking.upgrade ? T.keymap.upgradeYes : T.keymap.take);
        attr(checkYes, 'class', 'btn ' + (checking.over ? 'btn-danger' : 'btn-primary'));
        attr(checkYes, 'aria-disabled', no || importing ? 'true' : null);
        attr(checkYes, 'aria-busy', importing ? 'true' : null);
        attr(checkYes, 'title', no || null);
      }
      showIn(check, !!checking);

      const older = Number.isSafeInteger(doc.v1BackupRevision);
      if (!older) restoring = '';
      showIn(restoreBox, older);
      restore.hidden = !!restoring;
      restoreAsk.set(!restoring ? null : restoring === 'off' ? { text: T.keymap.v1Off, yes: T.keymap.v1OffYes } : { text: T.keymap.v1Ask, yes: T.keymap.v1Yes });
    }

    return {
      body: [load, top, schemes, news, macroBox, restoreBox],
      update,
      escape() {
        if (checking && !check.hidden) { drop(); return true; }
        if (restoring) { endRestore(); return true; }
        if (doing) { doing = ''; draw(); focusMore(); return true; }
        if (opened) { const back = rows.get(opened)?.more; opened = ''; draw(); back?.focus({ preventScroll: true }); return true; }
        if (others.isOpen()) { others.open(false); others.head.focus({ preventScroll: true }); return true; }
        return false;
      },
    };
  },
};
