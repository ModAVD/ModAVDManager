// 宏: several taps in a row on one key, on Android 17 only. The list with its steps and the key in the scheme that is in use;
// where a step lies on the screen, the timeline and the preview need more room and are in the macro editor (keymap-macros.js).
// The server takes a change only while the window of the instance says that it can run macros.

import { T } from './copy.js';
import * as i18n from './i18n.js';
import { h, icon, btn, ibtn, attr, setText, keyed } from './dom.js';
import * as A from './actions.js';
import { section, tip, entries, question, gate, showIn } from './pane-parts.js';
import { toast, toastError } from './ui.js';
import { newStep } from './keymap-macro-steps.js';
import { compatible, chooseMacros, openMacroLibrary } from './keymap-macros.js';
import { isExtendedKey, isWheel, keyEar, keyLabel, macroTrigger, takenBy } from './keymap-bindings.js';
import { state, minis, fold, told, toldFile, attempt, undoing } from './keymap-parts.js';
import { keymapOf, inUse, byId, same, usersOf, reference, freeName, swap, trade, without, download, fileName, confirmChange, MOST } from './keymap.js';
import { filePicker, readNative, NATIVE, isBare, macroInfo } from './pane-keymap.js';

const PHASES = ['onPress', 'onRelease'];
const MOST_STEPS = 256;
const stepsOf = (m) => PHASES.flatMap((phase) => m[phase] || []);
const percent = (point) => point.map((v) => Math.round(v * 1000) / 10 + '%').join(', ');
const place = (s) => (s.point ? percent(s.point) : s.from ? `${percent(s.from)} → ${percent(s.to)}` : '');
const keysIn = (profile, macro) => (profile ? profile.bindings.filter((b) => b.action.macroId === macro.id) : []);

export const keymapMacro = {
  title: T.page.macro,
  open(ctx) {
    const { id: i, signal } = ctx;
    const k = keymapOf(i);
    let was = '';
    let upgrading = null; // what waits for the answer that the file may become one with macros
    let recording = null; // the row whose key is being set
    const draw = () => { if (ctx.inst()) update(ctx.inst()); };

    // ---- what is needed first
    const need = gate(ctx, 'on', T.macro.needWin);
    const bare = h('div', { class: 'gate', hidden: true }, h('div', { class: 'gate-box' }, h('p', { text: T.card.bare }), btn('btn btn-primary', T.act.win, () => A.showWindow(i))));
    const old = state();
    const first = section('', need.el, bare, old.el);

    // ---- the list
    const list = h('div');
    const rows = new Map();
    const none = tip();
    const bad = tip('is-bad');
    const macros = section('', list, none.el, bad.el);

    // write: a change of the macros. The first macro of an instance makes its file one that older versions cannot read
    async function write(change) {
      if (k.doc.schemaVersion !== 2) {
        const go = await new Promise((answer) => { upgrading = answer; draw(); });
        upgrading = null;
        draw();
        if (!go) return null;
      }
      return k.write((doc) => change(doc.schemaVersion === 2 ? doc : { ...doc, schemaVersion: 2, macros: [] }), { upgrade: k.doc.schemaVersion !== 2 });
    }
    // alter: one macro becomes another, and back
    const alter = (from, to, icon, title) => attempt(async () => {
      told(icon, title, undoing(await trade(k, 'macros', from, to)));
    });

    function makeRow({ id }) {
      const macro = () => byId(k.doc.macros, id);
      const also = tip();
      const phases = PHASES.map((phase) => {
        const title = h('h4', { text: T.macro[phase] });
        const steps = h('ol', { class: 'km-steps' });
        const made = new Map();
        const make = (x) => {
          const r = { n: h('span', { class: 'km-n' }), name: h('span'), note: h('small'), ms: h('span', { class: 'line-value' }) };
          r.drop = ibtn('x', T.macro.drop, () => {
            if (r.drop.getAttribute('aria-disabled') === 'true') return;
            const m = macro();
            void alter(m, { ...m, [phase]: m[phase].toSpliced(x.at, 1) }, 'undo', T.macro.dropped(x.at + 1));
          });
          r.el = h('li', { class: 'line' }, r.n, h('span', { class: 'line-name' }, r.name, r.note), r.ms, r.drop);
          return r;
        };
        return { el: h('div', null, title, steps), set(m, off, why) {
          const all = m[phase] || [];
          this.el.hidden = !all.length;
          title.hidden = !m.onRelease;
          const fingers = stepsOf(m).some((s) => s.slot > 0);
          keyed(steps, made, all.map((s, at) => ({ s, at })), (x) => x.at, make, (r, { s, at }) => {
            setText(r.n, at + 1);
            setText(r.name, T.macro.kind[s.op === 'systemKey' ? s.key : s.op] || s.op);
            const note = [fingers && 'slot' in s && T.macro.finger(s.slot), place(s)].filter(Boolean).join(i18n.comma());
            setText(r.note, note);
            r.note.hidden = !note;
            setText(r.ms, s.durationMs ? T.macro.ms(s.durationMs) : '');
            attr(r.drop, 'aria-disabled', off || all.length === 1 ? 'true' : null);
            attr(r.drop, 'title', off ? why : T.macro.drop);
          });
        } };
      });
      const acts = minis();
      const f = fold(null, also.el, phases.map((x) => x.el), acts.el);
      const text = h('span');
      const key = btn('km-key', text, () => { if (key.getAttribute('aria-disabled') !== 'true') ear.toggle(); }, { 'aria-pressed': 'false' });
      const r = { f, key, text, listening: false, el: h('div', { class: 'km-item' }, h('div', { class: 'km-two' }, f.head, key), f.box) };
      const ear = keyEar(key, {
        on(yes) { r.listening = yes; recording = yes ? r : recording === r ? null : recording; if (yes) bad.set(''); draw(); },
        hold(held) { bad.set(''); setText(text, keyLabel(held)); },
        wrong(reserved, code) { bad.set(code === 'F11' ? T.keymap.f11 : reserved ? T.macro.reserved : T.macro.badKey); },
        done(got) { void bind(macro(), got); },
      });
      r.stop = ear.cancel;
      r.set = (m) => {
        const use = inUse(k.doc);
        const { off, why } = hold();
        const all = stepsOf(m);
        f.set({ name: m.name, note: macroInfo(m) });
        const others = usersOf(k.doc, m).filter((p) => p.id !== use?.id);
        also.set(others.length ? T.macro.also(others.map((p) => p.name).join(i18n.enumComma())) : '');
        for (const x of phases) x.set(m, off, why);
        const bound = keysIn(use, m).map((b) => keyLabel(b.trigger)).join(i18n.enumComma());
        const noKey = off ? why : !use ? T.macro.noScheme : !compatible(use.viewport, m.viewport) ? T.macro.otherView(use.name) : '';
        if (!r.listening) setText(text, bound || T.macro.bind);
        else if (text.textContent === (bound || T.macro.bind)) setText(text, T.macro.rec);
        key.classList.toggle('is-none', !bound && !r.listening);
        attr(key, 'aria-pressed', String(r.listening));
        attr(key, 'aria-label', r.listening ? T.macro.rec : T.macro.keyOf(m.name, bound || T.val.noKey));
        attr(key, 'aria-disabled', noKey ? 'true' : null);
        attr(key, 'title', noKey || null);
        const full = k.doc.macros.length >= MOST;
        acts.set([
          { key: 'add', text: T.macro.addStep, off: off || all.length >= MOST_STEPS, why, run: () => { const x = macro(); const phase = x.onRelease ? 'onRelease' : 'onPress'; void attempt(() => k.write(swap('macros', x, { ...x, [phase]: [...x[phase], newStep()] }))); } },
          { key: 'edit', text: T.macro.editIn, run: () => void editor(m.id) },
          !!bound && { key: 'free', text: T.macro.unbind, off, why, run: () => void unbind(macro()) },
          { key: 'copy', text: T.act.copy, off: off || full, why: off ? why : T.macro.full, run: () => { const x = macro(); void add([x], (l) => T.done.clone(l[0].name)); } },
          { key: 'exp', text: T.keymap.exp, run: () => void attempt(async () => { await download(await k.exported({ macro: id }), fileName(m.name, 'macro')); toldFile(m.name); }) },
          { key: 'del', text: T.act.del, bad: true, off, why, run: () => void remove(macro()) },
        ]);
      };
      return r;
    }

    // ---- the key, in the scheme that is in use
    async function bind(m, { code, modifiers }) {
      const use = inUse(k.doc);
      const trigger = macroTrigger(m, code, modifiers);
      if ((isWheel(code) && !k.canWheelAim()) || (isExtendedKey(code) && !k.canExtendedKeys())) return bad.set(T.keymap.oldWin);
      if (!trigger) return bad.set(isWheel(code) ? T.macroEditor.wheelHold : T.macro.badKey);
      if (trigger.type === 'modifier' && !k.canControls()) return bad.set(T.keymap.oldWin);
      const name = keyLabel(trigger);
      const mine = keysIn(use, m);
      const bindings = use.bindings.filter((b) => !mine.includes(b));
      const other = takenBy({ bindings }, trigger);
      if (other) return bad.set(other.action.type === 'macroRef' ? T.macro.used(name) : T.macro.usedKey(name));
      if (mine.length === 1 && mine[0].trigger.type === trigger.type &&
          mine[0].trigger.mode === trigger.mode && takenBy({ bindings: mine }, trigger)) return;
      if (bindings.length >= MOST_STEPS) return bad.set(T.macro.fullKeys);
      const to = { ...use, bindings: [...bindings, { id: crypto.randomUUID(), trigger, action: { type: 'macroRef', macroId: m.id } }] };
      return rekey(use, to, T.macro.bound(m.name, name));
    }
    const unbind = (m) => { const use = inUse(k.doc); const mine = keysIn(use, m); return rekey(use, { ...use, bindings: use.bindings.filter((b) => !mine.includes(b)) }, T.macro.unbound(m.name)); };
    const rekey = (from, to, title) => attempt(async () => {
      told('keymap', title, undoing(await trade(k, 'profiles', from, to)));
    });

    // ---- new ones, and one less
    async function add(wanted, said) {
      return attempt(async () => {
        const ids = [];
        const done = await write((doc) => {
          ids.length = 0;
          const all = [...doc.macros];
          for (const m of wanted) {
            const id = crypto.randomUUID();
            ids.push(id);
            all.push({ ...structuredClone(m), id, name: freeName(m.name, all) });
          }
          return all.length > MOST ? null : { ...doc, macros: all };
        });
        if (!done) return;
        draw();
        const made = ids.map((id) => byId(done.after.macros, id));
        told('bolt', said(made), undoing(() => k.write(without({ profiles: [], macros: made }))));
        const row = rows.get(ids[0]);
        row?.f.open(true);
        row?.el.scrollIntoView({ block: 'nearest' });
      });
    }
    const blank = () => {
      const viewport = inUse(k.doc)?.viewport || { displayId: 0, ...reference(ctx.inst().config) };
      return add([{ name: T.macro.newName((k.doc.macros?.length || 0) + 1), viewport, mode: 'once', reentry: 'ignore', onPress: [newStep()] }], (l) => T.macro.made(l[0].name));
    };
    async function remove(m) {
      return attempt(async () => {
        const at = k.doc.macros.findIndex((x) => x.id === m.id);
        const had = usersOf(k.doc, m); // the keys go with it, and come back with it
        const rest = had.map((p) => ({ ...p, bindings: p.bindings.filter((b) => b.action.macroId !== m.id) }));
        const change = (list, from, to) => (from.every((p) => same(byId(list, p.id), p)) ? list.map((p) => byId(to, p.id) || p) : null);
        const { after } = await k.write((doc) => {
          const profiles = same(byId(doc.macros, m.id), m) && usersOf(doc, m).length === had.length && change(doc.profiles, had, rest);
          return profiles ? { ...doc, profiles, macros: doc.macros.filter((x) => x.id !== m.id) } : null;
        });
        told('trash', T.done.deleted(m.name), undoing(() => k.write((doc) => {
          const profiles = !byId(doc.macros, m.id) && !doc.macros.some((x) => x.name === m.name) && change(doc.profiles, had.map((p) => byId(after.profiles, p.id)), had);
          return profiles ? { ...doc, profiles, macros: doc.macros.toSpliced(at, 0, m) } : null;
        })));
        const near = list.children[Math.min(at, list.children.length - 1)]?.querySelector('button');
        (near || making.el.children[0])?.focus({ preventScroll: true });
      });
    }

    const file = filePicker(NATIVE, (source) => void attempt(async () => {
      bad.set('');
      const wanted = await chooseMacros(await readNative(source, signal), MOST - (k.doc.macros?.length || 0));
      if (wanted.length) await add(wanted, () => T.macro.added);
    }, (e) => { if (e?.status) toastError(e); else bad.set(e.message); }));
    const making = entries('entries km-do', ctx.go);
    const upgradeAsk = question(() => { upgrading?.(false); requestAnimationFrame(() => making.el.children[0]?.focus({ preventScroll: true })); }, () => upgrading?.(true));
    const news = section(T.macro.add, making.el, upgradeAsk.el, file);

    // ---- the editor: a draft of everything, saved or left
    async function editor(start) {
      await k.look(signal);
      const saved = k.doc;
      openMacroLibrary({ start, saved, viewport: inUse(saved)?.viewport || { displayId: 0, ...reference(ctx.inst().config) }, copyName: freeName, download, confirmChange,
        path: k.path, writable: k.canMacro(false, false), releaseWritable: k.canMacro(true, false), controlsWritable: k.canControls(),
        wheelWritable: k.canWheelAim(), extendedWritable: k.canExtendedKeys(),
        async save(doc) {
          const upgrade = saved.schemaVersion !== 2;
          if (upgrade && !await confirmChange(T.keymap.upgrade, T.keymap.upgradeYes)) return false;
          await k.save(doc, upgrade);
          toast({ title: T.save.ok });
          return true;
        } });
    }
    const more = btn('line is-entry', [h('span', { class: 'entry-ic' }, icon('pen')), h('span', { class: 'line-name' }, h('span', { text: T.macro.editor }), h('small', { text: T.macro.editorNote })), icon('right')], () => void editor(), { 'aria-haspopup': 'dialog' });
    const about = tip();
    const end = section('', more, about.el);

    // hold: whether the macros can be changed now, and why not
    let holds = { off: true, why: '' };
    const hold = () => holds;

    void k.read(signal);
    addEventListener('focus', () => void k.read(signal), { signal });

    function update(inst) {
      const { doc } = k;
      const how = [inst.status, inst.window, inst.pid].join();
      if (was && was !== how) void k.read(signal);
      was = how;
      for (const x of [macros, news, end]) x.hidden = !doc;
      const off = need.set(inst);
      const noWindow = !off && isBare(inst);
      showIn(bare, noWindow);
      const can = !!doc && k.canMacro();
      const known = !!doc && !!k.caps;
      old.set(!off && !noWindow && known && !can ? { tone: 'warn', title: T.macro.oldWin } : null);
      first.hidden = [...first.children].every((x) => x.hidden);
      if (!doc) return;
      holds = can && !off && !noWindow ? { off: false, why: '' } : { off: true, why: off || noWindow ? T.macro.needWin : T.macro.oldWin };
      if (holds.off && recording) recording.stop();

      const all = doc.macros || [];
      keyed(list, rows, all, (m) => m.id, makeRow, (r, m) => r.set(m));
      none.set(all.length ? '' : T.macro.none);
      const full = all.length >= MOST;
      const stop = { disabled: holds.off || full, title: holds.off ? holds.why : full ? T.macro.full : '' };
      making.set([{ key: 'blank', icon: 'plus', label: T.macro.blank, run: () => void blank(), ...stop }, { key: 'file', icon: 'file', label: T.keymap.file, run: () => file.click(), ...stop }]);
      upgradeAsk.set(upgrading ? { text: T.keymap.upgrade, yes: T.keymap.upgradeYes, disabled: holds.off } : null);
      const use = inUse(doc);
      about.set(use ? T.macro.tipOf(use.name) : T.macro.tip);
    }

    return {
      body: [first, macros, news, end],
      update,
      escape() {
        if (!upgrading) return false;
        upgrading(false);
        making.el.children[0]?.focus({ preventScroll: true });
        return true;
      },
      close() { upgrading?.(false); },
    };
  },
};
