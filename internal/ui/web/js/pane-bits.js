// Parts that only the pages of the manager itself use (组件, 问题反馈, 设置). The ones for every page: pane-parts.js.

import { T } from './copy.js';
import { h, icon, attr, setText, keyed } from './dom.js';
import { comma } from './i18n.js';
import { fmtBytes } from './format.js';
import { canCancelRoot, progressOf } from './steps.js';
import { unfold } from './pane-lists.js';
import * as A from './actions.js';

// foldRow(name, ...body): unfold (pane-lists.js) with what these pages have under a row. shown(on): there at all
export function foldRow(name, ...body) {
  const row = unfold(name, h('div', { class: 'under' }, body));
  return { ...row, shown(on) { row.el.hidden = !on; } };
}

// rows(): plain rows. set([{key, name, note, value, title, href, ok, tag, tone}]): ok, a tick at the end; tag, a word there instead
export function rows() {
  const el = h('div', { class: 'plain' });
  const list = new Map();
  const make = (x) => {
    const r = { name: x.href ? h('a', { href: x.href, target: '_blank', rel: 'noopener noreferrer' }) : h('span'), note: h('small'), value: h('span', { class: 'line-value' }), end: h('span', { class: 'fact-end' }) };
    r.el = h('div', { class: 'line' }, h('span', { class: 'line-name' }, r.name, r.note), r.value, r.end);
    return r;
  };
  const fill = (r, x) => {
    setText(r.name, x.name);
    setText(r.note, x.note);
    r.note.hidden = !x.note;
    setText(r.value, x.value);
    r.value.hidden = !x.value;
    attr(r.el, 'title', x.title || null);
    const end = x.tag ? x.tag + (x.tone || '') : x.ok ? 'ok' : '';
    r.end.hidden = !end;
    if (r.now === end) return;
    r.now = end;
    r.end.replaceChildren(x.tag ? h('span', { class: 'tag' + (x.tone ? ' is-' + x.tone : ''), text: x.tag }) : x.ok ? icon('check') : '');
  };
  return { el, set(items) { keyed(el, list, items, (x) => x.key + (x.href || ''), make, fill); el.hidden = !items.length; } };
}

// a link that opens in the browser
export const link = (text, href, cls = 'pane-link') => h('a', { class: cls, href, target: '_blank', rel: 'noopener noreferrer', text });

// a bar that only says that something goes on
export const roaming = (text = '') => ({ ...progressOf(''), text });

const units = (done, total) => {
  const [size, name] = total >= 2 ** 30 ? [2 ** 30, 'GB'] : [2 ** 20, 'MB'];
  const n = (x) => (name === 'GB' ? (x / size).toFixed(1) : Math.round(x / size));
  if (done > 0 && Number(n(done)) === 0) return fmtBytes(done) + ' / ' + fmtBytes(total);
  return `${n(done)} / ${n(total)} ${name}`;
};

// rootTask: a task of the manager itself for taskRow (pane-parts.js): the same step and share as in the status line (notices.js),
// with the size while something is downloaded. What is not known is left out.
export function rootTask(job, title = T.job[job.kind]) {
  const p = job.progress;
  const progress = progressOf(job.kind, { share: p && p.done > 0 && p.total ? p.done / p.total : null, name: p?.step || '', left: p?.remaining || null });
  if (job.kind === 'collect-info') progress.text ||= T.feed.collect;
  const size = p?.step === 'downloading' && p.total >= 2 ** 20 ? units(p.done || 0, p.total) : '';
  return { title, progress: { ...progress, left: [size, progress.left].filter(Boolean).join(comma()) }, cancel: canCancelRoot(job) ? () => A.cancelJob(job.id) : null };
}
