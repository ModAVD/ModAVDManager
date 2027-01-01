// The parts the pages of the panel are made of. Each is built once and answers {el, set(…)}: set writes what is different and
// nothing else, so an update never takes away the focus, what is typed or an open list.

import { T } from './copy.js';
import { colon, comma } from './i18n.js';
import { h, icon, btn, ibtn, attr, setText, keyed } from './dom.js';
import { radioRow, openMenu, toast, toastError } from './ui.js';
import { instance, jobsSorted } from './store.js';
import { isSharedDisk } from './enginecaps.js';
import { viewState, look, HOLDS } from './cardlook.js';
import { stepsBar } from './steps.js';
import { bootGate, bootGateFetch, bootGateHint } from './bootgate.js';
import { failedWord, inRoot, isFull, whyTask } from './receipts.js';
import { unseenProblems, markSeen } from './problems.js';
import { act } from './cards.js';
import { openPane } from './pane.js';
import { openActivity, openManagerSettings } from './panels.js';
import * as A from './actions.js';
import * as edits from './edits.js';

let seq = 0;
const newId = () => 'pp' + ++seq;

// a group of rows under a small title
export function section(title, ...rows) {
  const id = newId();
  return h('section', { class: 'sec', ...(title && { role: 'group', 'aria-labelledby': id }) }, title && h('h3', { id, text: title }), rows);
}

// A parent folder shared by the creation and copy forms. The server creates the per-instance subfolder.
export function storageField(onInput) {
  const id = newId();
  const note = h('p', { class: 'tip', id: newId(), text: T.storage.tip });
  const keys = h('p', { class: 'tip', id: newId(), text: T.storage.keys });
  const input = h('input', { class: 'input', id, autocomplete: 'off', spellcheck: 'false', 'aria-describedby': note.id + ' ' + keys.id,
    placeholder: T.storage.placeholder, oninput: () => onInput(input.value) });
  const el = section('', h('label', { class: 'field-name', for: id, text: T.storage.name }), input, note, keys);
  return { el, input };
}

// line(name, control, {note, even}): a row, the name on the left and what changes it on the right. even: the controls of the
// group are all as wide. later(text): the mark behind the name, that the change is not there at once. say(text, bad): another note.
export function line(name, control, { note = '', even = false } = {}) {
  const mark = h('em', { class: 'line-later', id: newId(), hidden: true });
  const more = note && h('small', { id: newId(), text: note });
  const el = h('div', { class: 'line' + (even ? ' is-even' : '') }, h('span', { class: 'line-name' }, h('span', { text: name }), mark, more), control);
  const later = (text) => {
    setText(mark, text);
    mark.hidden = !text;
    attr(control, 'aria-describedby', [text && mark.id, more && more.id].filter(Boolean).join(' ') || null);
  };
  later('');
  // the note says something else for a while: what is wrong with what was typed
  const say = (text, bad) => { setText(more, text); more.classList.toggle('is-bad', bad); };
  return { el, later, say };
}

// Keep the two inputs mounted so updates do not interrupt keyboard edits.
export function displayDimensions(change) {
  const input = (key) => {
    const field = h('input', { class: 'input', inputmode: 'numeric', autocomplete: 'off', 'aria-label': T.set[key],
      oninput: () => change(key, field.value) });
    return field;
  };
  const w = input('width'), hgt = input('height');
  const row = line(T.set.dimensions, h('div', { class: 'display-size' }, w, '×', hgt));
  const error = tip('is-bad');
  return { el: [row.el, error.el], set(res, width, height, bad) {
    row.el.hidden = res !== 0;
    if (w.value !== width) w.value = width;
    if (hgt.value !== height) hgt.value = height;
    for (const field of [w, hgt]) attr(field, 'aria-invalid', bad ? 'true' : null);
    error.set(bad ? T.set.badDimensions : '');
  } };
}

// a switch
export function toggle(name, flip) {
  const el = btn('switch', null, () => { if (el.getAttribute('aria-disabled') !== 'true') flip(el.getAttribute('aria-checked') !== 'true'); }, { role: 'switch', 'aria-label': name, 'aria-checked': 'false' });
  // on: true, false, or 'mixed', on for some of several instances: a click turns it on for all of them
  return { el, set(on, off = false) {
    attr(el, 'role', on === 'mixed' ? 'checkbox' : 'switch');
    attr(el, 'aria-checked', on === 'mixed' ? on : String(!!on));
    attr(el, 'aria-disabled', off ? 'true' : null);
  } };
}

// one of a few, all of them in sight. options: [value, text]
export function radios(name, options, pick) {
  const el = h('div', { class: 'radios', role: 'radiogroup', 'aria-label': name },
    options.map(([value, text]) => { const b = h('button', { type: 'button', role: 'radio', text }); b.dataset.v = value; return b; }));
  let now;
  let off = false;
  const show = radioRow(el, (value, byHand) => { if (byHand && off) return now; if (byHand && value !== now) pick(value); now = value; return value; });
  return { el, set(value, disabled = false) {
    off = disabled;
    show(value, false);
    for (const b of el.children) attr(b, 'aria-disabled', off ? 'true' : null);
    if (![...el.children].some((b) => b.dataset.v === value)) el.children[0].tabIndex = 0; // none of them: it can still be reached
  } };
}

// one of many, all in a column. set([{value, text, note, later}], the value)
export function picks(name, pick) {
  const el = h('div', { class: 'picks', role: 'radiogroup', 'aria-label': name });
  const rows = new Map();
  let now;
  const make = ({ value }) => {
    const r = { name: h('span'), later: h('em', { class: 'line-later' }), note: h('small') };
    r.el = btn('line pick', [h('span', { class: 'line-name' }, r.name, r.later, r.note), h('span', { class: 'pick-dot' }, icon('check'))], () => { if (value !== now) pick(value); }, { role: 'radio' });
    return r;
  };
  el.addEventListener('keydown', (e) => {
    const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    const all = [...el.children];
    if (!step || !all.includes(e.target)) return;
    e.preventDefault();
    const next = all[(all.indexOf(e.target) + step + all.length) % all.length];
    next.focus();
    next.click();
  });
  return { el, set(items, value) {
    now = value;
    keyed(el, rows, items, (x) => x.value, make, (r, x) => {
      setText(r.name, x.text);
      setText(r.later, x.later);
      r.later.hidden = !x.later;
      setText(r.note, x.note);
      r.note.hidden = !x.note;
      attr(r.el, 'aria-checked', String(x.value === value));
    });
    const on = items.some((x) => x.value === value) ? value : items[0]?.value; // none of them: it can still be reached
    for (const x of items) rows.get(x.value).el.tabIndex = x.value === on ? 0 : -1;
  } };
}

// one of many, in a list that opens. groups: [{label, options: [[value, text, note]]}]; none: what it says while nothing is
// chosen
const isOpen = (el) => { try { return el.matches(':open'); } catch { return false; } }; // unknown to an older engine
export function choice(name, pick) {
  // the button is what a list that takes styles shows closed; an engine without them leaves it out
  const el = h('select', { class: 'choice', 'aria-label': name, onchange: () => pick(el.value) }, h('button', { type: 'button' }, h('selectedcontent')));
  let now = '';
  const option = ([value, text, note]) => h('option', { value: String(value) }, h('span', { text }), note && h('small', { text: note }));
  return { el, set(groups, value, none = '') {
    const sign = JSON.stringify([groups, none]);
    if (sign !== now && !isOpen(el)) {
      now = sign;
      while (el.children.length > 1) el.lastElementChild.remove();
      el.append(h('option', { value: '', disabled: true, hidden: true }, none && h('span', { text: none })), // nothing chosen
        ...groups.flatMap((g) => (g.label ? h('optgroup', { label: g.label }, g.options.map(option)) : g.options.map(option))));
      el.value = '';
    }
    const want = value == null ? '' : String(value);
    if (el.value !== want) el.value = want;
  } };
}

// a sentence under a row, seen while there is something to say
export function tip(cls = '') {
  const el = h('p', { class: 'tip' + (cls && ' ' + cls), role: 'status', hidden: true });
  return { el, set(text) { setText(el, text); el.hidden = !text; } };
}

// Entries that lead somewhere (inst-rows.js): a list of rows, or of large buttons. go(page): to a page of the panel.
export function entries(cls, go) {
  const el = h('div', { class: cls });
  const rows = new Map();
  const make = () => {
    const r = { since: -Infinity, icon: h('span', { class: 'entry-ic' }), name: h('span', { text: '' }), note: h('small', { hidden: true }), value: h('span', { class: 'line-value' }) };
    r.el = btn(cls === 'quick' ? '' : 'line is-entry', cls === 'quick' ? [r.icon, r.name] : [r.icon, h('span', { class: 'line-name' }, r.name, r.note), r.value, icon('right')], () => {
      if (r.el.getAttribute('aria-disabled') === 'true' || performance.now() - r.since < SETTLE_MS) return;
      const { page, items, run } = r.x;
      if (page) go(page);
      else if (!items) run();
      else if (items.length > 1 || cls === 'quick') openMenu(r.el, items, { start: cls === 'quick' });
      else items[0].run();
    });
    return r;
  };
  const fill = (r, x) => {
    if (r.x?.icon !== x.icon) r.icon.replaceChildren(icon(x.icon));
    if (r.x && r.x.label !== x.label) r.since = performance.now(); // it does something else now
    r.x = x;
    const only = x.items?.length === 1 && cls !== 'quick' ? x.items[0] : null; // it stands for the row
    const off = x.disabled || !!only?.disabled;
    setText(r.name, x.label);
    setText(r.note, x.note);
    attr(r.note, 'hidden', x.note ? null : '');
    setText(r.value, x.value);
    attr(r.el, 'aria-disabled', off ? 'true' : null);
    attr(r.el, 'title', x.title || only?.title || (off && only?.hint) || null);
    attr(r.el, 'aria-haspopup', x.items && !only ? 'menu' : null);
    attr(r.el, 'data-page', x.page || null); // coming back from the page, the focus returns here
    attr(r.el, 'data-key', x.key);
    r.el.classList.toggle('is-dirty', !!x.dirty);
  };
  return { el, set(list) { keyed(el, rows, list, (x) => x.key, make, fill); showIn(el, !!list.length); } };
}

// A question in the place of what asked it: one sentence, 取消 and what is going to be done.
// set(null), or set({text, yes, bad, disabled}); onNo, onYes: the two answers
//
// A double click on what asked must not be the answer too: yes takes no click right after it has appeared or has become
// another word, and it does not lie where the button that asked was.
export const SETTLE_MS = 450; // a button that has turned into another one under the pointer: that click is not meant for it (cards.js)
export const ASK_MS = 700; // longer than a slow double click (500 by default)
export function question(onNo, onYes) {
  const id = newId();
  const text = h('p', { id });
  const no = btn('btn', T.act.cancel, onNo);
  const yes = btn('btn', '', () => { if (yes.getAttribute('aria-disabled') !== 'true' && performance.now() - since >= ASK_MS) onYes(); });
  const el = h('div', { class: 'ask', role: 'alertdialog', 'aria-labelledby': id, hidden: true }, text, h('div', null, no, yes));
  let since = 0;
  let asker = null; // what had the focus when the question came
  const over = (a, b) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;
  return { el, set(q) {
    const opens = el.hidden && !!q;
    if (!q) {
      const had = !el.hidden && el.contains(document.activeElement);
      el.hidden = true;
      if (had) queueMicrotask(back);
      return;
    }
    let was = null; // where the button was that asked
    if (opens) {
      const from = document.activeElement;
      asker = from && !from.contains(el) ? from : null;
      was = asker?.getBoundingClientRect();
    }
    el.hidden = false;
    el.classList.toggle('is-bad', !!q.bad);
    setText(text, q.text);
    if (opens || yes.textContent !== q.yes) since = performance.now();
    setText(yes, q.yes);
    attr(yes, 'class', 'btn ' + (q.bad ? 'btn-danger' : 'btn-primary'));
    attr(yes, 'aria-disabled', q.disabled ? 'true' : null);
    if (!opens) return;
    el.classList.remove('is-left');
    no.focus({ preventScroll: true });
    el.scrollIntoView({ block: 'nearest' });
    // when the rest of the page is as it will be
    if (was) queueMicrotask(() => { if (over(yes.getBoundingClientRect(), was)) el.classList.add('is-left'); });
  } };
  // The question has gone by itself, with the focus in it: that goes back to what asked, or stays in the panel. Not when
  // the page has taken care of it.
  function back() {
    const at = document.activeElement;
    if (at && at !== document.body && !el.contains(at)) return;
    if (asker?.isConnected) asker.focus({ preventScroll: true });
    if (document.activeElement !== asker) el.closest('.pane')?.focus({ preventScroll: true });
  }
}

// The bar at the lower end while changes of the instance are not saved. A page that can change something has it as its foot.
export function saveBar(i) {
  const text = h('span', { role: 'status' });
  const wait = (b) => b.getAttribute('aria-disabled') === 'true';
  const discard = btn('btn btn-secondary', T.act.discard, () => { if (!wait(discard)) edits.discard(i); });
  const save = btn('btn btn-primary', T.act.save, async () => {
    if (wait(save)) return;
    const toLimit = () => openPane({ id: i, page: 'disk', field: 'limit' }); // it says there what is wrong
    if (edits.displayBad(instance(i))) return void toast({ tone: 'warn', title: T.set.badDimensions });
    if (edits.limitBad(instance(i))) return void toLimit();
    const held = edits.limitWaits(instance(i)) && edits.changed(instance(i)).includes('data_limit');
    const why = held && (isSharedDisk(instance(i).data_space) ? T.disk.detach(i) : T.disk.size + colon() + T.disk.off);
    if (held && !Object.keys(edits.patchOf(instance(i))).length) {
      toLimit();
      return void toast({ tone: 'warn', title: why });
    }
    try {
      const r = await edits.save(instance(i));
      if (r) toast({ ...(held && { tone: 'warn' }), title: r.applies_next_boot ? T.save.next : T.save.ok, text: [...(r.warnings || []), why].filter(Boolean).join('\n') });
    } catch (e) { toastError(e); }
  });
  const el = h('footer', { class: 'pane-foot', hidden: true }, text, discard, save);
  return { el, set(inst) {
    const n = edits.changed(inst).length;
    const opens = el.hidden && !!n;
    const had = !n && el.contains(document.activeElement);
    el.hidden = !n;
    if (n) setText(text, T.save.changed(n));
    for (const b of [discard, save]) attr(b, 'aria-disabled', edits.isSaving(i) ? 'true' : null);
    attr(save, 'aria-busy', edits.isSaving(i) ? 'true' : null);
    if (had) el.closest('.pane')?.focus({ preventScroll: true }); // its buttons are gone: the focus stays in the panel
    // the page is shorter now: what was just changed is not left behind the bar
    if (opens) document.activeElement?.closest?.('.pane-body .line, .pane-body .sec')?.scrollIntoView({ block: 'nearest' });
  } };
}

// ---- what is being done to the instance, what went wrong, and what has to be done first
//
// A page that does something has, in the place of it: taskRow with taskOf while it runs (it is the same task the card and the
// status line show, so it is there again when the user comes back), notice with failedTask when it failed, and gate where the
// instance has to be on or off for it.

// showIn: shown or not; the focus that was in it stays in the panel
export function showIn(el, on) {
  if (el.hidden === !on) return;
  const had = !on && !el.hidden && el.contains(document.activeElement);
  el.hidden = !on;
  if (had) el.closest('.pane')?.focus({ preventScroll: true });
}

// how far it is: the bar in steps, under it the step, the time left and the percentage. set(progressOf's answer)
export function meter(labelId = null) {
  const bar = stepsBar();
  const step = h('span');
  const left = h('span', { class: 'task-left' });
  const percent = h('em');
  const el = h('div', { class: 'task-meter', role: 'progressbar', 'aria-labelledby': labelId }, bar.el, h('div', { class: 'task-line' }, step, left, percent));
  return { el, set(p) {
    bar.show(p);
    setText(step, p.text);
    setText(left, p.left);
    setText(percent, p.percent);
    attr(el, 'aria-valuenow', p.percent === '<1%' ? p.share * 100 : p.percent ? parseInt(p.percent, 10) : null);
    attr(el, 'aria-valuetext', [p.text, p.percent, p.left].filter(Boolean).join(comma()) || null);
  } };
}

// A task: its name, how far it is, and ✕ where it can be canceled. set(null), or set({title, progress, cancel})
export function taskRow() {
  const id = newId();
  const title = h('b', { id });
  const bar = meter(id);
  let now = null;
  const x = ibtn('x', T.part.cancel, () => now?.cancel?.());
  const el = h('div', { class: 'task', hidden: true }, h('div', { class: 'task-head' }, title, x), bar.el);
  return { el, set(task) {
    now = task;
    showIn(el, !!task);
    if (!task) return;
    setText(title, task.title);
    bar.set(task.progress);
    showIn(x, !!task.cancel);
  } };
}

// taskOf: the task on the instance now, for taskRow; null when there is none, or none of these kinds. Starting and shutting
// down are none.
const POWER = new Set(['start', 'stop', 'grace', 'create', 'resume']);
export function taskOf(inst, kinds = null) {
  const v = viewState(inst);
  const title = T.job[v.kind === 'bridge-restore' && inst.engine === 'next' ? 'bridgeOff' : v.kind];
  if (!title || POWER.has(v.kind) || (kinds && !kinds.includes(v.kind))) return null;
  const s = look(inst, v);
  if (!s.progress) return null;
  const stops = v.job && (s.power.act === 'cancel-job' || v.kind === 'import-game');
  return { title, progress: s.progress, cancel: stops ? () => A.cancelJob(v.job.id) : null };
}

// lastOf: the latest task of these kinds on the instance (one that was canceled is none), also when it is over. Not those of
// an instance that had the number before.
export function lastOf(i, kinds) {
  for (const j of jobsSorted()) {
    if (j.index === i && kinds.includes(j.kind) && j.state !== 'canceled') return j;
    if ((j.kind === 'create' && j.index === i) || ((j.kind === 'clone' || j.kind === 'import-instance') && j.result?.instance?.index === i)) return null;
  }
  return null;
}

// failedTask: what notice says while the latest task of these kinds has failed and nobody has seen to it. ✕ here and 知道了
// on the status line are the same.
export const showUsage = { text: T.strip.usage, run: () => openManagerSettings('usage') };
export function failedTask(i, kinds) {
  const job = lastOf(i, kinds);
  const p = job?.state === 'failed' && unseenProblems().find((x) => x.job === job.id);
  if (!p) return null;
  return { tone: 'err', title: failedWord(job.kind), text: whyTask(job, instance(i)).text,
    acts: [isFull(job) && inRoot(job) && showUsage, { text: T.act.detail, run: () => openActivity(job.id) }].filter(Boolean), close: () => markSeen([p]) };
}

// One thing to know, in the place it is about. set(null), or set({tone: ok | warn | err, title, text, acts: [{text, run}], close})
export function notice() {
  const title = h('b');
  const text = h('span');
  const raw = h('p');
  const more = h('details', { class: 'notice-more', hidden: true }, h('summary', { text: T.feed.more }), raw); // the raw error, folded
  const acts = h('div', { class: 'notice-acts' });
  let now = null;
  const x = ibtn('x', T.part.close, () => now?.close?.());
  const el = h('div', { class: 'notice', role: 'status', hidden: true }, h('div', { class: 'notice-text' }, title, text, more, acts), x);
  return { el, set(n) {
    now = n;
    showIn(el, !!n);
    if (!n) return;
    attr(el, 'class', 'notice is-' + n.tone);
    setText(title, n.title);
    setText(text, n.text);
    text.hidden = !n.text;
    setText(raw, n.more);
    more.hidden = !n.more;
    const words = (n.acts || []).map((a) => a.text);
    if ([...acts.children].map((b) => b.textContent).join('\n') !== words.join('\n')) {
      acts.replaceChildren(...words.map((word, k) => btn('btn btn-sm', word, () => now?.acts[k]?.run())));
    }
    acts.hidden = !words.length;
    showIn(x, !!n.close);
  } };
}

// gate(ctx, 'on' | 'off', text): what a page can do only while the instance is on, or off. text says that (开机后才能导入), and
// the button beside it does it; while the instance starts or shuts down, how far that is. A task that has the instance to
// itself comes first. set(inst) answers whether the gate is closed: the page hides what cannot be used meanwhile.
//
//   const need = gate(ctx, 'off', T.clone.off);         body: [need.el, form]
//   update(inst) { form.hidden = need.set(inst); … }
export function gate(ctx, need, text) {
  const task = taskRow();
  const say = h('p', { role: 'status' });
  const bar = meter();
  let now = null;
  let since = 0;
  const go = btn('btn', '', () => {
    if (!now?.act || go.getAttribute('aria-disabled') === 'true' || performance.now() - since < SETTLE_MS) return;
    act(ctx.id, now.act.act);
  });
  const box = h('div', { class: 'gate-box' }, say, bar.el, go);
  const el = h('div', { class: 'gate', hidden: true }, task.el, box);
  return { el, set(inst) {
    const was = now?.act?.act;
    now = gateOf(inst, need, text);
    showIn(el, !!now);
    if (!now) return false;
    task.set(now.task || null);
    showIn(box, !now.task);
    if (now.task) return true;
    setText(say, now.text);
    bar.el.hidden = !now.progress;
    if (now.progress) bar.set(now.progress);
    showIn(go, !!now.act);
    if (!now.act) return true;
    if (was && was !== now.act.act) since = performance.now(); // it is another button now
    setText(go, now.act.text);
    attr(go, 'class', 'btn ' + (now.act.go ? 'btn-primary' : 'btn-secondary'));
    attr(go, 'aria-disabled', now.act.off ? 'true' : null);
    attr(go, 'title', now.act.why || null);
    return true;
  } };
}

// gateOf: null when it is open, or {task} or {text, progress, act: a button of the card (cardlook.js look)}
function gateOf(inst, need, text) {
  const v = viewState(inst);
  const task = taskOf(inst);
  if (task && (need === 'off' || HOLDS.has(v.kind))) return { task };
  if (!v.held && (need === 'on' ? v.key === 'online' : v.key === 'offline' || v.key === 'error')) return null;
  const blocked = bootGate(inst);
  const s = look(inst, v, { gate: blocked && { fetch: bootGateFetch(blocked), why: bootGateHint(blocked) } });
  if (v.held) return { text: T.st.grace, act: s.power };
  if (v.key === 'stopping') return { text: T.st.stop, progress: { ...s.progress, text: T.part.saving } };
  if (v.key === 'starting') return need === 'on' ? { text: T.part.wait, progress: s.progress } : { text, act: s.power.act === 'stop' ? { ...s.power, text: T.act.cancelBoot } : s.power };
  return { text, act: s.power };
}
