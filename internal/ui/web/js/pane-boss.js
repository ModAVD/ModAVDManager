// 老板键 of an instance (ModAVD/ModAVD#101): the key combination that hides its window and brings it back. A click on the
// large field, then the combination: it counts at once. One that another program holds is kept too, and works when that
// program is gone.

import { comma } from './i18n.js';
import { T } from './copy.js';
import { h, btn, attr } from './dom.js';
import { api } from './api.js';
import { S } from './store.js';
import { patch } from './edits.js';
import { label } from './format.js';
import { section, tip, showIn } from './pane-parts.js';
import { toast, toastError } from './ui.js';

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
// held, { error } for one a boss key cannot be, or null for keys the field lets through (Tab moves on, Enter and Escape end it).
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

export const boss = {
  title: T.page.boss,
  open(ctx) {
    const { id: i, signal } = ctx;
    let waiting = false; // for the keys
    let held = ''; // the modifiers that are down
    let wrong = ''; // why what was pressed cannot be one
    let taken = ''; // the key that another program has
    let sending = false;
    const now = () => { if (!signal.aborted) page.update(ctx.inst()); };

    const field = btn('boss-key', null, () => listen(!waiting));
    const say = tip();
    const clear = btn('btn btn-secondary is-wide', T.act.clear, () => void save('', true));

    function listen(on) {
      waiting = on;
      held = '';
      wrong = '';
      now();
    }
    field.addEventListener('keydown', (e) => {
      if (!waiting) return;
      const k = bossKeyOf(e);
      if (!k) return;
      e.preventDefault();
      e.stopPropagation();
      held = k.partial || '';
      if (k.partial === undefined) wrong = k.error || '';
      if (k.key) {
        waiting = false;
        void save(k.key);
      }
      now();
    });
    // letting go of the modifiers without a key
    field.addEventListener('keyup', (e) => { if (waiting && !e.ctrlKey && !e.altKey && !e.shiftKey && held) { held = ''; now(); } });
    field.addEventListener('blur', () => { if (waiting) listen(false); });

    async function save(key, undo = false) {
      const was = ctx.inst().boss_key || '';
      if (sending || key === was) return;
      sending = true;
      try {
        const r = await patch(i, { boss_key: key });
        taken = r.boss_key_taken ? key : '';
        if (undo) toast({ title: T.boss.cleared, acts: [{ text: T.act.undo, run: () => { patch(i, { boss_key: was }).catch(toastError); } }] });
        else toast({ title: T.save.ok });
      } catch (e) {
        wrong = [e.message, e.advice].filter(Boolean).join('\n');
      } finally {
        sending = false;
        now();
      }
    }

    // the one it has is tried once: another program may have taken it since
    const has = ctx.inst().boss_key;
    if (has) api.post('/api/boss-keys/check', { key: has }, { signal }).then((r) => { if (r.taken) taken = has; now(); }).catch(() => { /* it is only a hint */ });

    const page = {
      body: section('', field, say.el, clear),
      update(inst) {
        const key = inst.boss_key || '';
        const shown = waiting ? held : key;
        attr(field, 'aria-pressed', String(waiting));
        attr(field, 'aria-label', waiting ? T.boss.now : T.page.boss + comma() + (key || T.val.noKey));
        const sign = shown || (waiting ? T.boss.now : T.boss.press);
        if (field.dataset.now !== sign) {
          field.dataset.now = sign;
          field.replaceChildren(...(shown ? shown.split('+').map((x) => h('kbd', { text: x })) : [h('span', { text: sign })]));
        }
        const same = key ? (S.list?.instances || []).filter((x) => x.index !== i && x.boss_key === key).map(label) : [];
        const bad = wrong || (taken && taken === key && T.boss.used);
        say.el.classList.toggle('is-bad', !!bad);
        say.set(bad || (same.length ? T.boss.same(same) : inst.status === 'online' && inst.window === false ? T.boss.bare : T.boss.note));
        showIn(clear, !!key && !waiting);
      },
      escape() {
        if (!waiting) return false;
        listen(false);
        return true;
      },
    };
    return page;
  },
};