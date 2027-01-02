// 新建实例, all that can be chosen (the panel on the right). The card on the desk shows meanwhile what it will be
// (draft-card.js); what is chosen is kept in draft.js, so the panel can be closed and opened again.

import { T } from './copy.js';
import { h, btn, ibtn, attr, setText } from './dom.js';
import { S } from './store.js';
import { section, storageField, displayDimensions, line, toggle, radios, choice, tip, notice, meter, showIn } from './pane-parts.js';
import { groupsOf, densities, screens, screenOf, screenParts } from './levels.js';
import { progressOf } from './steps.js';
import { draft, dropDraft, canDrop, setDraft, room, countOf, badDisplay, badSize, obstacle, likeInstance, fixedDisk, canChooseStorage, canEncrypt, GB_MIN } from './draft.js';
import { mainButton, showMain, pressMain } from './draft-card.js';

// the download of the components, while it runs
function fetching() {
  const job = [...S.jobs.values()].find((j) => j.kind === 'components' && j.state === 'running');
  const p = job?.progress;
  return job && progressOf('components', { share: p?.done > 0 && p.total ? p.done / p.total : null, name: p?.step || '', left: p?.remaining || null });
}

export const create = {
  title: T.page.create,
  there: () => !!draft(),
  open() {
    // what is in the way, on top; the button for it is there too
    const why = notice();
    const bar = meter();
    const top = h('div', { class: 'sec', hidden: true }, why.el, bar.el);

    const name = h('input', { class: 'input', maxlength: '40', autocomplete: 'off', spellcheck: 'false', 'aria-label': T.set.name, placeholder: T.draft.name, oninput: () => setDraft('name', name.value) });
    name.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); if (!e.repeat) pressMain(main); } });
    const storage = storageField((value) => setDraft('storage', value));
    const count = h('output');
    const step = (b, by) => { if (b.getAttribute('aria-disabled') !== 'true') setDraft('count', countOf() + by); };
    const less = ibtn('minus', T.create.less, () => step(less, -1), 'icon-btn');
    const plus = ibtn('plus', T.create.plus, () => step(plus, 1), 'icon-btn');
    const number = line(T.create.count, h('div', { class: 'stepper', role: 'group', 'aria-label': T.create.count }, less, count, plus), { note: T.create.several });
    const several = number.el.querySelector('small');

    const lists = [['cpu', T.set.cpu], ['memory_mb', T.set.mem], ['fps', T.set.fps]].map(([key, text]) => {
      const part = choice(text, (value) => setDraft(key, Number(value)));
      return { key, part, el: line(text, part.el, { even: true }).el };
    });
    const [cpu, mem, fps] = lists;
    const res = choice(T.set.res, (value) => { const s = screenParts(value); setDraft('orientation', s.orientation); if (s.resolution !== draft().resolution) setDraft('resolution', s.resolution); }); // only another resolution brings its usual density
    const dimensions = displayDimensions(setDraft);
    const dpi = choice(T.set.dpi, (value) => setDraft('dpi', Number(value)));

    const mode = radios(T.disk.size, [['auto', T.disk.auto], ['manual', T.disk.fix]], (value) => setDraft('disk', value));
    const autoTip = tip();
    const gb = h('input', { class: 'input', inputmode: 'numeric', maxlength: '3', autocomplete: 'off', 'aria-label': T.disk.maxAria, oninput: () => setDraft('gb', gb.value) });
    const limit = line(T.create.max, h('span', { class: 'with-suffix' }, gb, h('span', { class: 'suffix', text: 'GB' })), { note: T.create.grow });
    const limitNote = limit.el.querySelector('small');
    attr(gb, 'aria-describedby', limitNote.id);
    const enc = toggle(T.create.enc, (on) => setDraft('encrypt', on));
    const encRow = line(T.create.enc, enc.el, { note: T.create.encNote });

    const form = h('div', { class: 'new-form' }, section('', name, number.el), storage.el, section(T.set.perf, cpu.el, mem.el),
      section(T.set.disp, line(T.set.res, res.el, { even: true }).el, ...dimensions.el, line(T.set.dpi, dpi.el, { even: true }).el, fps.el),
      section(T.disk.size, mode.el, autoTip.el, limit.el, encRow.el), h('p', { class: 'tip', text: T.create.tip }));

    const cancel = btn('btn btn-secondary', T.act.cancel, () => { if (canDrop()) dropDraft(); });
    const main = btn('btn btn-primary', null, () => pressMain(main));
    const foot = h('footer', { class: 'pane-foot' }, h('span'), cancel, main);

    return {
      body: [top, form],
      foot,
      update() {
        const d = draft();
        if (!d) return; // the panel closes
        const button = mainButton();
        const no = obstacle();
        const load = no?.kind === 'fetch' ? fetching() : null;
        const said = no || d.wrong;
        why.set(said && { tone: no ? 'warn' : 'err', title: said.title, text: said.text, acts: no && no.kind !== 'full' && !load ? [{ text: button.text, run: () => button.run() }] : [] });
        showIn(bar.el, !!load);
        if (load) bar.set(load);
        showIn(top, !!said);

        form.inert = !!d.busy;
        if (name.value !== d.name) name.value = d.name;
        storage.el.hidden = !canChooseStorage();
        if (storage.input.value !== (d.storage ?? '')) storage.input.value = d.storage ?? '';
        const n = countOf();
        setText(count, n);
        attr(less, 'aria-disabled', n <= 1 ? 'true' : null);
        attr(plus, 'aria-disabled', n >= room().length ? 'true' : null);
        several.hidden = n < 2;

        for (const x of lists) x.part.set(groupsOf([likeInstance()], x.key, d[x.key]), d[x.key]);
        res.set(screens(true), screenOf(d.resolution, d.orientation));
        dimensions.set(d.resolution, d.width, d.height, badDisplay());
        dpi.set(densities(d.dpi), d.dpi);

        const fixed = fixedDisk();
        const auto = !fixed && d.disk === 'auto';
        mode.el.hidden = fixed;
        mode.set(d.disk);
        autoTip.set(auto ? T.disk.autoTip : '');
        limit.el.hidden = auto;
        if (gb.value !== d.gb) gb.value = d.gb;
        const bad = badSize();
        setText(limitNote, bad ? T.disk.bad(GB_MIN) : fixed ? T.create.fixed : T.create.grow);
        limitNote.classList.toggle('is-bad', bad);
        attr(gb, 'aria-invalid', bad ? 'true' : null);
        encRow.el.hidden = !canEncrypt();
        enc.set(d.encrypt);

        attr(cancel, 'aria-disabled', canDrop() ? null : 'true');
        showMain(main, (bad || badDisplay()) && !button.busy && !no ? { ...button, off: true } : button);
      },
      // name, gb: the field; why: what is in the way
      show(field) {
        if (field === 'why') return top.scrollIntoView({ block: 'nearest' });
        const el = field === 'gb' ? gb : name;
        el.scrollIntoView({ block: 'nearest' });
        return el.focus({ preventScroll: true });
      },
    };
  },
};
