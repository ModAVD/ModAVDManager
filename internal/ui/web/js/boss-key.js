// 老板键 of an instance (ModAVD/ModAVD#101): the key combination that hides its window and brings it back. A small dialog, until
// it is a page of the panel.

import { T } from './copy.js';
import { h, icon, btn } from './dom.js';
import { api } from './api.js';
import { instance } from './store.js';
import { patch } from './edits.js';
import { openDialog } from './ui.js';
import { label } from './format.js';
import { errorBox, hint, submit } from './forms.js';

// The key a KeyboardEvent.code stands for, as the manager writes it ("1", "A", "F5", "Num0", "PageUp"); '' when a boss
// key cannot use it. The code is the key's place, not its character: Ctrl+Alt+Shift+1 stays "1" on any layout.
const NAMED_KEYS = { Space: 'Space', PageUp: 'PageUp', PageDown: 'PageDown', End: 'End', Home: 'Home', Insert: 'Insert',
  Delete: 'Delete', ArrowLeft: 'Left', ArrowUp: 'Up', ArrowRight: 'Right', ArrowDown: 'Down' };
export function bossKeyName(code) {
  let m;
  if ((m = /^Digit([0-9])$/.exec(code))) return m[1];
  if ((m = /^Key([A-Z])$/.exec(code))) return m[1];
  if ((m = /^F([1-9]|1[0-9]|2[0-4])$/.exec(code))) return 'F' + m[1];
  if ((m = /^Numpad([0-9])$/.exec(code))) return 'Num' + m[1];
  return NAMED_KEYS[code] || '';
}

// bossKeyOf is the key combination of a keydown: { key } ("Ctrl+Alt+Shift+1"), { partial } while only modifiers are
// held, { error } for one a boss key cannot be, or null for keys the field lets through (Tab moves on, Enter saves, Escape closes).
export function bossKeyOf(e) {
  const mods = [e.ctrlKey && 'Ctrl', e.altKey && 'Alt', e.shiftKey && 'Shift'].filter(Boolean);
  if (e.metaKey || e.key === 'Meta' || e.key === 'OS') return { error: T.boss.win };
  if (['Control', 'Alt', 'Shift', 'AltGraph'].includes(e.key)) return { partial: mods.join('+') };
  if (e.key === 'Tab' && !e.ctrlKey && !e.altKey || ['Escape', 'Enter'].includes(e.key) && !mods.length) return null;
  const name = bossKeyName(e.code);
  if (!name) return { error: T.boss.key };
  if (!mods.length) return { error: T.boss.bad };
  return { key: [...mods, name].join('+') };
}

// Click the field and press the combination. It is tried at once (POST /api/boss-keys/check): when another program has it the
// dialog says so; it can still be saved.
export function openBossKey(i) {
  const inst = instance(i);
  if (!inst) return;
  const saved = inst.boss_key || '';
  let value = saved;
  const input = h('input', { class: 'input', id: 'bk-key', readonly: true, autocomplete: 'off', value, placeholder: T.boss.press, 'aria-label': T.page.boss, 'aria-describedby': 'bk-note' });
  const wrong = h('p', { class: 'f-err', role: 'alert', hidden: true });
  const say = (text) => {
    wrong.replaceChildren(...(text ? [icon('alert'), h('span', { text })] : []));
    wrong.hidden = !text;
  };
  const clear = btn('btn btn-secondary left', T.act.clear, () => set(''));
  const ok = h('button', { class: 'btn btn-primary', type: 'submit', 'aria-disabled': 'true' }, h('span', { text: T.act.save }));
  const box = errorBox();
  let seq = 0;
  async function check(key) {
    const n = ++seq;
    if (!key) return;
    try {
      const r = await api.post('/api/boss-keys/check', { key });
      if (n === seq && r.taken) say(T.boss.used);
    } catch { /* it is only a hint */ }
  }
  function set(key) {
    value = key;
    input.value = key;
    say('');
    if (value === saved) ok.setAttribute('aria-disabled', 'true');
    else ok.removeAttribute('aria-disabled');
    void check(key);
  }
  input.addEventListener('keydown', (e) => {
    const k = bossKeyOf(e);
    if (!k) return;
    e.preventDefault();
    e.stopPropagation();
    if (k.partial !== undefined) { input.value = k.partial ? k.partial + '+…' : value; return; }
    if (k.error) {
      input.value = value;
      say(k.error);
      return;
    }
    set(k.key);
  });
  // letting go of the modifiers without a key puts the value back
  input.addEventListener('keyup', (e) => { if (!e.ctrlKey && !e.altKey && !e.shiftKey) input.value = value; });
  input.addEventListener('blur', () => { input.value = value; });
  const ctl = openDialog({
    title: T.page.boss, sub: label(inst), cls: 'dlg-store dlg-key', form: true, focus: '#bk-key',
    body: h('div', { class: 'dlg-body' }, input, wrong, hint(T.boss.note, 'bk-note'), box),
    actions: { left: clear, ok },
    onSubmit: () => submit(ctl, ok, T.act.save, box, async () => {
      const r = await patch(i, { boss_key: value });
      return r.boss_key_taken ? { tone: 'warn', title: T.save.ok, text: T.boss.used } : { title: T.save.ok };
    }),
  });
  void check(saved);
}
