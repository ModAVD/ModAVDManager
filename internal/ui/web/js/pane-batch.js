// 批量设置 (the panel on the right, while 多选 is on): the settings several instances share, changed for all that are picked.
// What is not touched stays as each of them has it. The changes are in batch.js; 卡片大小 is done at once, as on the page of one.

import { T } from './copy.js';
import { h, btn, ibtn, attr, setText } from './dom.js';
import { S } from './store.js';
import { desk, sizeOf } from './desk.js';
import { SIZES } from './grid.js';
import { resizeCards } from './arrange.js';
import { section, line, toggle, radios, choice, tip } from './pane-parts.js';
import { groupsOf, densities, screens, screenOf, screenParts } from './levels.js';
import { picks, pickedNow, settable, fits, common, changedKeys, lostKeys, isTouched, setAll, undo, forgetAll, plan, saveAll, isSavingAll } from './batch.js';

// the list of the sizes says the direction too
const keysOf = (key) => (key === 'resolution' ? ['resolution', 'orientation'] : [key]);

export const batch = {
  title: T.page.batch,
  there: () => picks.on,
  open() {
    const count = h('small');
    const head = h('h2', null, h('span', { text: T.page.batch }), count);
    const empty = h('p', { class: 'tip none', role: 'status' });

    const size = radios(T.size.title, SIZES.map((x) => [x, T.size[x]]), (x) => resizeCards(pickedNow().map((q) => q.index), x, picks.numbers.size === S.list.instances.length));
    const sizes = section(T.size.title, size.el);
    const sizeMixed = h('em', { class: 'mixed', text: T.batch.mixed });
    sizes.firstChild.append(sizeMixed);

    // behind the name: 多个值 where nothing else says that they differ, and the arrow back once it is changed
    const rows = [];
    const marks = (key, name, inList) => {
      const mixed = h('em', { class: 'mixed', text: T.batch.mixed, hidden: true });
      const back = ibtn('undo', T.batch.undo(name), () => { for (const k of keysOf(key)) undo(k); row.focus(); }, 'icon-btn sm undo');
      const row = { key, name, inList, mixed, back };
      rows.push(row);
      return row;
    };
    const setting = (key, name, part, set, { even = true, note = '' } = {}) => {
      const row = marks(key, name, even && !!part.el.matches?.('select'));
      row.line = line(name, part.el, { even, note });
      row.el = row.line.el;
      row.el.firstChild.firstChild.append(row.mixed, row.back);
      row.focus = () => (part.el.querySelector('[tabindex="0"]') || part.el).focus({ preventScroll: true });
      row.set = set;
      return row.el;
    };
    const list = (key, name) => { const part = choice(name, (v) => setAll(key, Number(v))); return setting(key, name, part, (insts, v, none) => part.set(groupsOf(insts, key, v), v, none)); };
    const flag = (key, name, more) => { const part = toggle(name, (on) => setAll(key, on)); return setting(key, name, part, (_, v) => part.set(v === undefined ? 'mixed' : v), { even: false, ...more }); };

    const dpi = choice(T.set.dpi, (v) => setAll('dpi', Number(v)));
    const screen = choice(T.set.res, (v) => {
      const s = screenParts(v);
      setAll('orientation', s.orientation);
      // only another resolution brings its usual density
      if (s.resolution !== common(settable(), 'resolution')) setAll('resolution', s.resolution);
    });
    const showScreen = (insts, v, none) => {
      const turn = common(insts, 'orientation');
      const mixed = v === undefined || (v !== 0 && turn === undefined);
      screen.set(screens(false), mixed || v === 0 ? null : screenOf(v, turn), mixed ? none : T.set.custom);
    };
    const smart = flag('smart_memory_optimization', T.set.smart, { note: T.set.smartNote });
    const smartNote = smart.querySelector('small');
    const resTip = tip();
    const sound = radios(T.set.snd, [['always', T.set.sndOn], ['window', T.set.sndWin], ['off', T.set.sndOff]], (v) => setAll('sound', v));
    const soundRow = marks('sound', T.set.snd, false);
    const snd = section(T.set.snd, sound.el);
    snd.firstChild.append(soundRow.mixed, soundRow.back);
    Object.assign(soundRow, { el: snd, set: (_, v) => sound.set(v ?? ''), focus: () => sound.el.querySelector('[tabindex="0"]').focus({ preventScroll: true }) });
    const keep = flag('app_keepalive', T.set.keep);
    const run = section(T.set.run, keep);
    const form = h('div', { class: 'new-form' },
      section(T.set.perf, list('memory_mb', T.set.mem), list('cpu', T.set.cpu), list('fps', T.set.fps), smart),
      section(T.set.disp, setting('resolution', T.set.res, screen, showScreen), setting('dpi', T.set.dpi, dpi, (_, v, none) => dpi.set(densities(v), v, none)), resTip.el),
      snd, run);

    const said = h('b');
    const later = h('small');
    const wait = () => isSavingAll();
    const no = btn('btn btn-secondary', T.act.discard, () => { if (!wait()) { forgetAll(); foot.closest('.pane')?.focus({ preventScroll: true }); } });
    const yes = btn('btn btn-primary', T.act.save, () => { if (!wait() && !lostKeys().length) void saveAll(); });
    const foot = h('footer', { class: 'pane-foot is-tall', hidden: true }, h('span', { role: 'status' }, said, later), no, yes);

    return {
      head,
      body: [empty, sizes, form],
      foot,
      update() {
        const all = pickedNow();
        const insts = settable();
        setText(count, T.multi.picked(all.length));
        setText(empty, all.length ? T.batch.cant : T.batch.empty);
        empty.hidden = insts.length > 0;
        sizes.hidden = !all.length || desk.mode === 'list';
        const one = all.length && all.every((x) => sizeOf(x.index) === sizeOf(all[0].index)) ? sizeOf(all[0].index) : '';
        size.set(one);
        sizeMixed.hidden = !!one;
        form.hidden = !insts.length;
        form.inert = wait();

        const changed = changedKeys(insts);
        const lost = lostKeys(insts);
        if (insts.length) {
          for (const row of rows) {
            const some = insts.filter((x) => fits(x, row.key));
            row.el.hidden = !some.length;
            if (!some.length) continue;
            const again = lost.includes(row.key);
            const v = again ? undefined : common(insts, row.key);
            row.set(some, v, again ? T.batch.lost : T.batch.mixed);
            row.el.classList.toggle('is-lost', again);
            const mine = keysOf(row.key).some((k) => changed.includes(k));
            row.mixed.hidden = v !== undefined || row.inList;
            row.back.hidden = !(mine && keysOf(row.key).some(isTouched));
            row.el.classList.toggle('is-changed', mine);
          }
          run.hidden = keep.hidden;
          setText(smartNote, insts.some((x) => x.engine !== 'next') ? T.batch.notOld : T.set.smartNote);
          resTip.set(keysOf('resolution').some((k) => changed.includes(k)) ? T.set.resTip : '');
        }

        const had = !changed.length && foot.contains(document.activeElement);
        const now = plan(insts);
        foot.hidden = !changed.length;
        if (changed.length) {
          setText(said, lost.length ? T.batch.lostWhy(...rows.filter((row) => lost.includes(row.key)).map((row) => row.name)) : now.text);
          said.classList.toggle('is-bad', lost.length > 0);
          setText(later, now.later);
          later.hidden = !now.later || lost.length > 0;
        }
        attr(no, 'aria-disabled', wait() ? 'true' : null);
        attr(yes, 'aria-disabled', wait() || lost.length ? 'true' : null);
        attr(yes, 'aria-busy', wait() ? 'true' : null);
        if (had) foot.closest('.pane')?.focus({ preventScroll: true });
      },
      // a setting by its name in the request
      show(field) {
        const row = rows.find((x) => x.key === field);
        if (!row || row.el.hidden) return;
        row.el.scrollIntoView({ block: 'center' });
        row.focus();
      },
    };
  },
};
