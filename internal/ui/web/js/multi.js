// 多选: a click on a card picks it, and the bar at the bottom does the same thing to all that are picked. 批量设置 opens in the
// panel (pane-batch.js); what is changed there and not saved is asked about before 多选 ends or the instances start or stop.

import { T } from './copy.js';
import { h, btn, icon, attr, setText } from './dom.js';
import { S, instance, update } from './store.js';
import { label } from './format.js';
import { bootGate, bootGateFetch } from './bootgate.js';
import { allCards, describe } from './cards.js';
import * as A from './actions.js';
import { shutTogether } from './notices.js';
import { zoomed, zoomOut } from './zoom.js';
import { toast } from './ui.js';
import { paneAt, openPane, togglePane } from './pane.js';
import { picks, changedKeys, lostKeys, forgetAll, saveAll, isSavingAll } from './batch.js';
import { hideDraft } from './draft.js';

const GRACE = 3300; // ms: a shutdown can be taken back for three seconds, and until then it is not one

const ASK_MS = 700; // so long the answer takes no click: it may be the second one of a double click

const picked = picks.numbers;
let on = false;
let ask = null; // the question before deleting: the numbers it is about. They get fewer, never more, while it is open
let asked = 0; // when a question came up: before deleting, or about what is not saved
let deleting = false;
let then = null; // what was clicked while changes are not saved: done once that is answered
let toggle; // the button in the title row
let app;
let bar;
const el = {};

export const isPicking = () => on;
// where the focus goes when 批量设置 closes
export const batchButton = () => (on ? el.batch : toggle);

// initMulti(button, host, grid): host is where the bar stands in
export function initMulti(button, host, grid) {
  toggle = button;
  app = host;
  toggle.onclick = () => (on ? settle(stopPicking) : start());
  const act = (name, ic, text, run, cls = '') => {
    el[name] = btn(cls, [icon(ic), h('span', { text })], (e) => { if (el[name].getAttribute('aria-disabled') !== 'true') run(e); }, { title: text });
    return el[name];
  };
  el.count = h('b', { role: 'status' });
  el.all = btn('', null, () => { const all = numbers(); const none = all.every((i) => picked.has(i)); picked.clear(); if (!none) all.forEach((i) => picked.add(i)); updateMulti(); update(); });
  el.bar = h('div', { class: 'dock-row', role: 'toolbar', 'aria-label': T.top.pick }, el.count, el.all, h('hr'),
    act('boot', 'power', T.act.boot, () => settle(() => boot(false))), act('bare', 'monitorOff', T.act.bare, () => settle(() => boot(true))), act('stop', 'stop', T.act.stop, () => settle(shutDown)),
    act('batch', 'gear', T.page.batch, (e) => togglePane({ kind: 'batch', id: null, page: '' }, e.detail === 0)),
    act('del', 'trash', T.act.del, () => { ask = deletable(); asked = performance.now(); updateMulti(); el.no.focus(); }, 'is-bad'),
    el.done = btn('is-main', T.act.done, () => settle(stopPicking)));
  el.title = h('b', { id: 'dock-t' });
  el.note = h('span', { id: 'dock-n' });
  el.no = btn('', T.act.cancel, () => unask());
  el.yes = btn('is-main is-danger', T.act.del, () => { if (!deleting && performance.now() - asked > ASK_MS) void remove(); });
  el.ask = h('div', { class: 'dock-row', role: 'alertdialog', 'aria-labelledby': 'dock-t', 'aria-describedby': 'dock-n', hidden: true }, el.title, el.note, el.no, el.yes);
  // the question has the focus: it comes before the panel on the right
  el.ask.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); unask(); } });
  el.changes = h('b');
  el.keep = btn('is-main', T.act.save, async () => {
    if (isSavingAll() || performance.now() - asked <= ASK_MS) return; // it lies where 开机 and 关机 were
    const [lost] = lostKeys();
    if (lost) { // that has to be chosen again first
      takeBack();
      return void openPane({ kind: 'batch', field: lost });
    }
    const go = then;
    const all = await saveAll();
    if (then !== go) return; // taken back meanwhile
    then = null;
    updateMulti();
    if (all) go?.();
    else el.done.focus(); // what is left and why is said
  });
  el.drop = btn('', T.act.discard, () => {
    if (isSavingAll() || performance.now() - asked <= ASK_MS) return;
    const go = then;
    then = null;
    forgetAll();
    updateMulti();
    go?.();
  });
  el.unsaved = h('div', { class: 'dock-row is-plain', role: 'alertdialog', 'aria-label': T.multi.unsaved, hidden: true }, el.changes, el.drop, el.keep);
  el.unsaved.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); takeBack(); } });
  host.append(bar = h('div', { class: 'dock', hidden: true }, el.bar, el.ask, el.unsaved));

  // what is on a card is inert meanwhile (updateMulti), so the card itself has the click and the key
  const pick = (e) => {
    const card = on && !deleting && e.target.closest?.('.card')?.card;
    if (!card) return;
    e.preventDefault();
    if (isSavingAll()) return;
    if (!picked.delete(card.i)) picked.add(card.i);
    ask = then = null;
    updateMulti();
    update(); // the panel
  };
  grid.addEventListener('click', pick);
  grid.addEventListener('keydown', (e) => { if ((e.key === 'Enter' || e.key === ' ') && !e.repeat) pick(e); });
  document.addEventListener('keydown', (e) => {
    if (!on || e.key !== 'Escape' || e.defaultPrevented || document.querySelector('dialog[open]')) return;
    e.preventDefault();
    if (ask) unask();
    else if (then) takeBack();
    else settle(stopPicking);
  });
}

const numbers = () => (S.list?.instances || []).map((x) => x.index);

function start() {
  zoomOut({ focus: false });
  on = picks.on = true;
  hideDraft(true);
  updateMulti();
  update();
}

// settle(go): go, once there are no changes left that are not saved
function settle(go) {
  if (deleting || isSavingAll()) return;
  if (!changedKeys().length) return void go();
  then = go;
  asked = performance.now();
  updateMulti();
  el.keep.focus();
}

function takeBack() {
  if (isSavingAll()) return;
  then = null;
  updateMulti();
  el.done.focus();
}

// leavePicking(go): end 多选 for something else, and then do that
export function leavePicking(go) {
  if (on) settle(() => { stopPicking(); go(); });
  else go();
}

// end 多选 at once, and what is not saved with it (nothing happens while the instances are being deleted)
export function stopPicking() {
  if (!on || deleting) return;
  const back = bar.contains(document.activeElement) || !!document.activeElement?.card; // a card does not have it any more either
  on = picks.on = false;
  ask = then = null;
  hideDraft(false);
  forgetAll();
  picked.clear();
  updateMulti();
  if (back) toggle.focus({ preventScroll: true });
}

function unask() {
  if (deleting) return;
  ask = null;
  updateMulti();
  el.del.focus();
}

// updateMulti: after every change of the instances. One that was deleted elsewhere is not picked any more, and when that was
// the last one there is nothing left to do.
export function updateMulti() {
  const all = numbers();
  const gone = [...picked].filter((i) => !all.includes(i));
  gone.forEach((i) => picked.delete(i));
  if (on && !deleting && ((gone.length && !picked.size) || !all.length || zoomed() != null)) return void stopPicking();
  attr(toggle, 'aria-pressed', on ? 'true' : 'false');
  app.classList.toggle('is-picking', on);
  bar.hidden = !on;
  for (const c of allCards()) {
    for (const part of [c.screen, c.state, c.foot, c.deck]) part.inert = on;
    c.el.classList.toggle('is-picked', picked.has(c.i));
    attr(c.el, 'role', on ? 'checkbox' : null);
    attr(c.el, 'aria-checked', on ? String(picked.has(c.i)) : null);
    attr(c.el, 'tabindex', on ? '0' : null);
  }
  if (!on) return;

  setText(el.count, T.multi.picked(picked.size));
  setText(el.all, all.length && all.every((i) => picked.has(i)) ? T.multi.none : T.multi.all);
  for (const name of ['boot', 'bare', 'stop']) attr(el[name], 'aria-disabled', picked.size ? null : 'true');
  const can = deletable();
  if (ask && !deleting) {
    ask = ask.filter((i) => can.includes(i));
    if (!ask.length) ask = null;
  }
  attr(el.del, 'aria-disabled', can.length ? null : 'true');
  const open = paneAt()?.kind === 'batch';
  const changes = changedKeys().length;
  attr(el.batch, 'aria-disabled', picked.size || open ? null : 'true');
  attr(el.batch, 'aria-expanded', String(open));
  attr(el.batch, 'aria-controls', 'pane');
  el.batch.classList.toggle('is-dotted', changes > 0 && !open);
  if (!changes && !isSavingAll()) then = null; // they were saved in the panel
  const skipped = !picked.size || can.length ? null : kinds(can);
  el.del.title = !skipped ? T.act.del : skipped.unavailable || (skipped.live ? T.multi.delOn : T.multi.delBusy);
  el.bar.hidden = !!(ask || then);
  el.unsaved.hidden = !then || !!ask;
  if (then) {
    if (changes) setText(el.changes, T.save.changed(changes));
    for (const b of [el.drop, el.keep]) attr(b, 'aria-disabled', isSavingAll() ? 'true' : null);
    attr(el.keep, 'aria-busy', isSavingAll() ? 'true' : null);
  }
  el.ask.hidden = !ask;
  if (!ask || deleting) return;
  const { live, busy, unavailable } = kinds(ask);
  // long names are cut, not the sentence: how many there are has to be seen
  const room = ask.length === 2 ? 8 : 14;
  setText(el.title, T.multi.askOf(ask.map(nameOf).map((x) => ([...x].length > room ? [...x].slice(0, room - 1).join('') + '…' : x))));
  el.title.title = ask.map(nameOf).join('\n');
  setText(el.note, unavailable || (live && busy) ? T.multi.askBoth(live + busy) : live ? T.multi.askLive(live) : busy ? T.multi.askBusy(busy) : T.multi.ask);
}

const nameOf = (i) => label(instance(i) || { index: i });

// ---- what can be done to each. The answer is that of its card (cardlook.js), so the bar never does what the card would not
// offer.
const looks = () => allCards().filter((c) => picked.has(c.i) && c.inst).map((c) => ({ i: c.i, c, inst: c.inst, ...describe(c) }));
const rests = ({ s }) => ['off', 'warn', 'bad'].includes(s.st);
const free = (x) => rests(x) && !x.inst.running && !x.inst.storage_unavailable;
const deletable = () => looks().filter(free).map((x) => x.i);

// An unavailable folder has its own action. Others may be running or busy. Keep skipping anyone we said we would skip.
function kinds(chosen) {
  const others = looks().filter((x) => !chosen.includes(x.i));
  const live = others.filter((x) => free(x) || (x.v.key !== 'creating' && (x.inst.running || ['starting', 'stopping'].includes(x.v.key)))).length;
  return { live, busy: others.length - live, unavailable: others.find((x) => x.inst.storage_unavailable)?.s.word };
}

// Every start is its own request, all at once: the server has a job and locks for each instance and none for all of them.
// What goes wrong with one is said by the status line.
function boot(bare) {
  const list = looks();
  // the bridge that has to be put back asks a question first; that is not for several at once
  const go = list.filter(({ s, inst }) => s.power.act === 'start' && !s.power.off && !(inst.bridge_recovery && !inst.bridge_retry));
  for (const { i } of go) void A.start(i, bare ? { headless: true } : {});
  const rest = list.filter((x) => !go.includes(x));
  const same = rest.every(({ v }) => v.key === 'online' && !v.held);
  if (go.length) return leave(go.length, rest.length, same ? T.multi.onSame : T.multi.onSkip, bare ? 'monitorOff' : 'power');
  const missing = rest.some(({ s, inst }) => s.power.act === 'gate' && bootGateFetch(bootGate(inst)));
  return toast({ tone: 'warn', title: same ? T.multi.allOn : missing ? T.gate.get : T.multi.cantOn });
}

function shutDown() {
  const list = looks();
  const go = list.filter(({ s }) => s.power.act === 'stop-soon' && !s.power.off);
  const jobs = go.map(({ i }) => A.stopSoon(i));
  shutTogether(go.map(({ i }) => i));
  const rest = list.filter((x) => !go.includes(x));
  const same = rest.every(rests);
  if (go.length) {
    stopPicking();
    return void (rest.length && Promise.all(jobs).then((list) => setTimeout(() => {
      const n = list.filter((job) => job && S.jobs.get(job.id)?.state !== 'canceled').length;
      if (n) toast({ tone: 'info', icon: 'stop', title: (same ? T.multi.offSame : T.multi.offSkip)(n, rest.length) });
    }, GRACE)));
  }
  return toast({ tone: 'warn', title: same ? T.multi.allOff : T.multi.cantOff });
}

// done: that all of them do it is seen on the cards and in the status line, only the others need a word
function leave(n, rest, text, ic) {
  stopPicking();
  if (rest) toast({ tone: 'info', icon: ic, title: text(n, rest) });
}

// one after the other; one that cannot be deleted does not keep the next from it
async function remove() {
  const can = deletable();
  const list = (ask || []).filter((i) => can.includes(i));
  if (!list.length) return;
  deleting = true;
  setText(el.title, T.multi.deleting);
  setText(el.note, '');
  for (const b of [el.no, el.yes]) attr(b, 'aria-disabled', 'true');
  const failed = [];
  for (const i of list) {
    const name = nameOf(i);
    try {
      await A.remove(i);
    } catch (e) { failed.push([name, e.message || String(e)]); }
  }
  for (const b of [el.no, el.yes]) attr(b, 'aria-disabled', null);
  deleting = false;
  stopPicking();
  const done = list.length - failed.length;
  if (!failed.length) return toast({ icon: 'trash', title: T.multi.deleted(done) });
  return toast({ tone: 'err', title: T.multi.failed(failed.map(([name]) => name)),
    text: [...(failed.length > 1 ? failed.map(([name, why]) => T.multi.why(name, why)) : [failed[0][1]]), done && T.multi.deleted(done)].filter(Boolean).join('\n') });
}
