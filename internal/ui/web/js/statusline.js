// The status line in the title row: everything that is going on in one place (notices.js says what and in which order).
//
// It writes one thing, the most urgent, with its main button right there; the rest is 另有 n 项, in red when something
// among it is wrong. Under the pointer it opens downwards: the line stays where it is, the reason, the steps and the other
// things go on below it. A click keeps it open. It never opens by itself.

import { T } from './copy.js';
import { h, icon, morph } from './dom.js';
import { S, instance } from './store.js';
import { label } from './format.js';
import { viewState, look } from './cardlook.js';
import { stepsBar } from './steps.js';
import { LEVEL, collect, holdReceipts } from './notices.js';

const WIDTH = 420;
const PAD = 7; // the opened panel is that much larger than the line all around
const HEIGHT = 32;
const SETTLED = 5000; // ms after the page was opened: what is wrong by then was wrong before, it is not news
const SETTLE_MS = 420; // a button that has just become another one, or has just moved under the pointer, takes no click
const TINT = { bad: 'bad', ask: 'warn', busy: 'warn', done: 'ok', info: '' };

const bar = (p) => { const b = stepsBar(); b.show(p); return b.el; };
// one plain bar where there is no room for the steps
const plain = (p) => bar({ ...p, fills: [p.share || 0], grows: [1] });
const running = () => (S.list?.instances || []).filter((x) => x.status === 'online').length;
// how many run; with none, what is being done to some of them: they are not all off then
function summary(list) {
  const n = running();
  const each = list.flatMap((q) => q.members || [q]);
  const { verb } = each.find((q) => q.verb) || {};
  return n ? T.strip.running(n) : verb ? T.strip.group[verb](each.filter((q) => q.verb === verb).length) : T.strip.allOff;
}
const memory = () => {
  const m = S.list?.host_memory;
  return m?.total_bytes ? T.strip.ram(Math.round((m.total_bytes - m.available_bytes) / 2 ** 30), Math.round(m.total_bytes / 2 ** 30)) : '';
};

// which one the line writes: a countdown, else a receipt, else the first
const lead = (list) => list.find((x) => x.level === LEVEL.now) || list.find((x) => x.level === LEVEL.done) || list[0] || null;
// several instances doing the same are one thing: 3 台正在开机
const groupOf = (x, list) => {
  const same = x?.verb ? list.filter((q) => q.verb === x.verb) : [];
  return same.length > 1 ? same : null;
};

// mountStatusLine(host, {does, bounds, before}): host is the title row, before what it stands in front of there (the order
// of the Tab key), does what the buttons call (notices.js), bounds() where the line may be: {left, right}. Returns {update}.
export function mountStatusLine(host, { does, bounds, before = null }) {
  const say = h('span', { class: 'sr-only', role: 'status' });
  const row = h('div', { class: 'stat-row' });
  const line = h('div', { class: 'stat-line' }, row);
  const body = h('div', { class: 'stat-body' });
  const el = h('div', { class: 'stat' }, say, line, body);
  host.insertBefore(el, before);

  let open = false;
  let pinned = false;
  let order = []; // while it is open the order stays; what is new goes to the end
  let table = false;
  let timer = 0;
  const drains = new Map(); // key -> the delay its countdown started with
  const known = new Set();
  let acts = new Map();

  const set = (value, ms = 0) => {
    clearTimeout(timer);
    timer = setTimeout(() => {
      open = value;
      if (!value) pinned = false;
      update();
    }, ms);
  };
  el.addEventListener('pointerenter', (e) => { if (e.pointerType !== 'touch') set(true, 110); });
  el.addEventListener('pointerleave', (e) => {
    if (e.pointerType === 'touch') return;
    if (pinned) clearTimeout(timer);
    else set(false, 260);
  });
  // wherever the focus is: opened by the pointer it has none
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape' || !open || e.defaultPrevented || document.querySelector('dialog[open]')) return;
    e.preventDefault();
    if (el.contains(document.activeElement)) line.querySelector('button')?.focus();
    set(false);
  });
  // the Tab key left it; a dialog opened from it gives the focus back
  el.addEventListener('focusout', (e) => { const to = e.relatedTarget; if (open && to && !el.contains(to) && !to.closest('dialog')) set(false); });
  document.addEventListener('pointerdown', (e) => { if (open && !el.contains(e.target)) set(false); });
  line.addEventListener('animationend', () => line.classList.remove('is-new'));
  // a key that is held down is one press
  el.addEventListener('keydown', (e) => { if (e.repeat && (e.key === 'Enter' || e.key === ' ')) e.preventDefault(); });
  el.addEventListener('click', (e) => {
    const b = e.target.closest('button');
    if (!b || performance.now() - (b.since ?? -Infinity) < SETTLE_MS) return;
    if (b.dataset.act !== 'toggle') return void acts.get(b.dataset.act)?.();
    if (e.detail > 1) return; // the second click of a double click
    if (open && !pinned) pinned = true;
    else {
      pinned = !open;
      open = !open;
    }
    update();
  });

  const button = (act, cls = '', text = act.text) => {
    acts.set(act.id, act.run);
    return h('button', { class: cls, type: 'button', 'data-act': act.id, title: act.title, 'aria-disabled': act.off ? 'true' : null, text });
  };
  // whether its first button is on the line itself: what goes on needs none, but a batch can be ended there
  const onLine = (x) => x.level <= LEVEL.done || !!x.members;
  const toggle = (cls, ...kids) => h('button', { class: cls, type: 'button', 'data-act': 'toggle', 'aria-expanded': String(open) }, kids);
  const part = (key, el) => { el.dataset.key = key; return el; }; // of a row: a neighbour that comes or goes leaves it the same element
  const dot = (tint) => h('i', { class: 'dot' + (tint ? ' is-' + tint : '') });
  // The countdown starts where it is, not at the full three seconds, and goes on from there by itself: the delay is the
  // same as long as it is on the line.
  const draining = (key, since) => {
    if (!drains.has(key)) drains.set(key, Math.min(0, since - Date.now()));
    const fill = h('u');
    fill.style.animationDelay = drains.get(key) + 'ms';
    return h('div', { class: 'steps drain', 'data-key': key }, h('i', null, fill));
  };

  // the line itself
  function face(x, list) {
    if (!x) return [toggle('stat-main', dot(running() ? 'ok' : ''), h('b', { text: summary(list) }), h('span', { text: memory() })), rest(list.filter((q) => q.k === 'bad'))];
    const group = groupOf(x, list);
    const out = [];
    if (group) {
      const share = group.reduce((sum, q) => sum + (q.progress.share || 0), 0) / group.length;
      const roam = group.every((q) => q.progress.roam); // a shutdown does not say how far it is
      out.push(toggle('stat-main', h('b', { text: T.strip.group[x.verb](group.length) }), plain({ share, roam }), !roam && h('em', { text: Math.floor(share * 100) + '%' })));
    } else {
      const glyph = x.k === 'bad' ? 'alert' : x.k === 'busy' ? '' : x.icon;
      out.push(toggle('stat-main', glyph && icon(glyph), h('b', { text: x.title }), x.word && h('span', null, x.word, x.tail && h('i', { class: 'stat-tail', text: x.tail })),
        x.progress && bar(x.progress), x.progress?.percent && h('em', { text: x.progress.percent }), x.drain && draining(x.key, x.since)));
      if (onLine(x) && x.acts[0]) out.push(button(x.acts[0], 'stat-act'));
    }
    return [...out, rest(list.filter((q) => q !== x && !group?.includes(q)), x)];
  }

  // how many more there are; in red when something among them is wrong
  function rest(others, x) {
    const wrong = others.filter((q) => q.k === 'bad').length;
    if (!others.length) return null;
    const more = toggle('stat-more' + (wrong ? ' is-bad' : ''), wrong && x?.k !== 'bad' ? T.strip.restBad(wrong) : T.strip.rest(others.length));
    more.tabIndex = -1; // the line beside it does the same
    return more;
  }

  // what goes on below it: the reason or the steps, and the buttons that are not on the line; cut: what the line had no room
  // for
  function detail(x, cut) {
    const more = [...x.acts.slice(onLine(x) ? 1 : 0), x.got].filter(Boolean).map((a) => button(a));
    if (x.k === 'busy') {
      const p = x.progress;
      const steps = p?.steps?.length > 1 && h('div', { class: 'stat-steps' }, p.steps.map((text, i) => h('span', { class: i < p.at ? 'is-done' : i === p.at ? 'is-now' : '' }, i < p.at && icon('check'), text)));
      const words = [x.verb && T.strip.verb[x.verb], p?.left].filter(Boolean);
      if (!words.length && !more.length && !steps) return null;
      return h('section', { class: 'stat-detail', 'data-key': x.key }, h('div', { class: 'stat-top' }, h('p', { text: words.join(T.strip.comma) }), more), steps && bar(p), steps);
    }
    const text = [cut, x.text].filter(Boolean).join('\n');
    if (!text && !more.length) return null;
    return h('section', { class: 'stat-detail', 'data-key': x.key }, text && h('p', { text }), more.length > 0 && h('div', { class: 'stat-acts' }, more));
  }

  const item = (x) => h('li', { 'data-key': x.key, 'data-k': x.k }, dot(TINT[x.k]), h('b', { text: x.title }), h('span', { class: x.word ? null : 'is-more', title: x.word && x.text || null, text: x.brief || x.word || x.text }),
    x.progress && !x.progress.roam && [part('bar', plain(x.progress)), part('pct', h('em', { text: x.progress.percent }))],
    x.acts[0] ? part('act', button(x.acts[0], '', x.acts[0].short || x.acts[0].text)) : x.got && part('act', button(x.got)));

  // nothing special: every instance with the one thing to do with it
  function instanceItem(inst) {
    const v = viewState(inst);
    const s = look(inst, v, { gate: does.gate(inst) });
    const { power } = s;
    const name = label(inst);
    const off = power.off || !power.act; // still a button: it keeps the focus until there is something to do again
    const b = button({ id: `power${inst.index}.${off ? '' : power.act}`, text: off ? s.word : power.text, run: off ? () => {} : () => does.power(inst, power.act) }, off ? 'is-off' : power.go ? 'is-go' : '');
    if (off) b.setAttribute('aria-disabled', 'true');
    b.setAttribute('aria-label', T.card.named(name, s.progress?.drain && s.word, b.textContent));
    return h('li', { 'data-key': 'inst' + inst.index }, dot({ on: 'ok', off: '', bad: 'bad' }[s.st] ?? 'warn'), h('b', { text: name }),
      s.progress && (s.progress.drain ? draining('held' + inst.index, v.since) : !s.progress.roam && part('bar', plain(s.progress))), part('act', b));
  }

  function below(x, list, cut) {
    if (x?.key === 'link') return [detail(x)];
    if (!x) {
      // what goes on is in the table; a queued one of a batch is no instance yet
      const other = list.flatMap((q) => [q, ...(q.members || [])]).filter((q) => !instance(q.inst) || q.level <= LEVEL.ask);
      return [h('ul', { class: 'stat-table' }, (S.list?.instances || []).map(instanceItem)), other.length > 0 && h('ul', { class: 'stat-list' }, other.map(item))];
    }
    const group = groupOf(x, list);
    const rows = group ? [...group, ...list.filter((q) => !group.includes(q))] : list.filter((q) => q !== x);
    // one item that stands for several: which ones, below it, each to be canceled alone
    const others = [...(x.members || []), ...rows.flatMap((q) => [q, ...(q.members || [])])];
    return [!group && detail(x, cut), others.length > 0 && h('ul', { class: 'stat-list' }, others.map(item)), h('div', { class: 'stat-foot' }, h('b', { text: summary(list) }), h('span', { text: memory() }))];
  }

  function update() {
    if (open) holdReceipts();
    let list = collect(does);
    const seen = (x) => x.k + ':' + x.key;
    for (const x of list) {
      if (known.has(seen(x))) continue;
      known.add(seen(x));
      if (x.level === LEVEL.wrong && x.k === 'bad' && performance.now() > SETTLED) line.classList.add('is-new');
    }
    // without the server only that is listed: the others are not over
    if (!list.some((x) => x.key === 'link')) for (const key of [...known]) if (!list.some((x) => seen(x) === key)) known.delete(key);
    for (const key of [...drains.keys()]) if (!list.some((x) => x.key === key)) drains.delete(key);

    let x = lead(list);
    if (!open) {
      order = [];
      table = false;
    } else {
      if (!order.length && !table) {
        table = !x;
        order = x ? [x.key] : [];
      }
      const place = (q) => { const at = order.indexOf(q.key); return at < 0 ? order.length : at; };
      list = list.map((q, i) => [q, i]).sort(([a, i], [b, j]) => place(a) - place(b) || i - j).map(([q]) => q);
      order = list.map((q) => q.key);
      x = table ? null : list[0] || null;
      if (!x) table = true;
    }

    const count = S.list?.instances.length || 0;
    el.hidden = !list.length && !count;
    if (el.hidden) return;
    const wasOpen = el.classList.contains('is-open');
    const about = (b) => b.closest('li')?.dataset.key || b.dataset.act;
    const focused = el.contains(document.activeElement) ? about(document.activeElement) : null;
    acts = new Map();
    el.dataset.k = x ? x.k : 'idle';
    el.classList.toggle('is-open', open);
    const { left, right } = bounds();
    const room = Math.max(120, right - left - 14);
    // opened, it may lie over the buttons beside it
    row.style.maxWidth = (open ? Math.max(room, Math.min(WIDTH, innerWidth - left - 10) - PAD * 2) : room) + 'px';
    morph(row, face(x, list));
    const cut = [row.querySelector('b'), row.querySelector('span')].filter((n) => n && n.scrollWidth > n.clientWidth + 1).map((n) => n.textContent).join('\n');
    if (open) morph(body, below(x, list, cut));
    body.inert = !open; // closed, what is in it goes with the panel instead of before it
    const group = x && groupOf(x, list);
    const say1 = x || list.find((q) => q.k === 'bad'); // in the table: what went wrong meanwhile
    const spoken = group ? T.strip.group[x.verb](group.length) : say1 ? [say1.title, say1.word && say1.word + (say1.tail || '')].filter(Boolean).join(T.strip.comma) : '';
    if (say.textContent !== spoken) say.textContent = spoken;
    const now = performance.now();
    for (const b of el.querySelectorAll('[data-act]')) {
      const was = b.was;
      b.was = b.dataset.act + (body.contains(b) ? '@' + b.offsetTop : '');
      // what has just been opened was not there to be clicked; after that a row that goes takes its place away from under
      // the pointer
      if (was !== b.was && (open ? wasOpen : was !== undefined && !body.contains(b))) b.since = now;
    }

    // the button that had the focus is gone or about something else: the line has it now, not a button that would do
    // something to another instance
    if (focused && !(el.contains(document.activeElement) && about(document.activeElement) === focused)) line.querySelector('button')?.focus();

    const width = Math.ceil(row.getBoundingClientRect().width);
    const wide = Math.max(Math.min(WIDTH, innerWidth - left - 10), width + PAD * 2);
    el.style.left = left + 'px';
    line.style.width = (open ? wide - PAD * 2 : width) + 'px';
    body.style.width = wide - PAD * 2 + 'px';
    body.style.maxHeight = Math.max(120, innerHeight - el.getBoundingClientRect().top - HEIGHT - 30) + 'px';
    el.style.setProperty('--w', (open ? wide : width) + 'px');
    el.style.setProperty('--h', (open ? PAD * 2 + HEIGHT + body.offsetHeight : HEIGHT) + 'px');
  }

  return { update };
}
