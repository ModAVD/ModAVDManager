// Instance cards: keyed by index, built once and patched in place (an update never loses the picture).
// The same elements make every size of a card and the row of the list (data-size on the card: S, M, L, X or R, F for the one
// that is watched large and T for the others then; the rest is CSS). Where each one lies and how large it is comes from desk.js, what it looks like (the words, the progress, the two
// buttons) from cardlook.js.

import { lang } from './i18n.js';
import { T } from './copy.js';
import { h, icon, btn, keyed, setText, attr, hide } from './dom.js';
import { S, previewEngines, update } from './store.js';
import { can } from './enginecaps.js';
import { label, ownTitle, cfgText, fmtMem, softwareSetting } from './format.js';
import { viewState, failureOf, look, appsLook, spaceNote, hasSettings } from './cardlook.js';
import { landscape } from './land.js';
import { stepsBar } from './steps.js';
import * as A from './actions.js';
import * as ui from './ui.js';
import { bootGate, bootGateFetch, bootGateHint, openBootGate } from './bootgate.js';
import * as deletion from './delete.js';
import { markOf } from './proxy.js';
import { zoomed, zoomIn, zoomOut, initZoom, dress, undress, dropStill, refresh, ratioOf } from './zoom.js';
import * as panels from './panels.js';
import { desk, arrange, sorted, DRAFT } from './desk.js';
import { autoLayout, focusLayout, GAP } from './grid.js';
import { startOrRestore, initApkInput } from './inst-rows.js';
import { openPane, paneAt, togglePane } from './pane.js';
import { keepApps } from './apps.js';
import { makeDeck, updateDeck } from './deck.js';

const cards = new Map();
let grid;
let io;
let skeleton = null;
let laid = { tiles: [] }; // what grid.js answered last
let held = false;
// a card that is no instance (draft-card.js): {there(), put(grid, tile)}; tile is null while it is not to be seen
let guest = null;
export const setGuest = (card) => { guest = card; };

// A desktop host can supply actions, a menu and session-bound screenshots
// while the regular page keeps using its HTTP handlers.
let desktop;
export function initGrid(el, adapter = null) {
  // Mixing a partial native bridge with HTTP actions can target a different instance.
  if (adapter !== null) {
    for (const action of ['start', 'stop', 'resumeCreate', 'copy', 'openViewer', 'activity', 'menu', 'frame']) {
      if (typeof adapter[action] !== 'function') throw new TypeError('Missing desktop action: ' + action);
    }
  }
  desktop = adapter;
  grid = el;
  io = new IntersectionObserver((es) => {
    for (const e of es) if (e.target.card) e.target.card.visible = e.isIntersecting;
    tick();
  }, { rootMargin: '120px' });
  setInterval(tick, 250);
  addEventListener('focus', tick);
  document.addEventListener('visibilitychange', tick);
  if (!desktop) {
    initApkInput();
    initZoom({ grid, card: (i) => cards.get(i), cards: allCards, render: () => renderGrid(),
      changed(c) {
        if (c.live.state.fails > 1) dropShot(c); // a picture of before is no picture of now
        if (Math.abs(ratioOf(c.inst, c) - laid.ratio) > 0.02) renderGrid(); // the screen was turned
        else updateCard(c, c.inst);
      } });
  }
  if (typeof ResizeObserver === 'undefined' || !grid.parentElement) return;
  // The window is being resized: the cards follow at once. When only the page changes (the panel on the right) they move to
  // their new places.
  let size = '';
  new ResizeObserver(() => {
    const { offsetWidth, clientHeight } = grid.parentElement;
    const was = size;
    size = [offsetWidth, clientHeight, innerWidth, innerHeight].join();
    if (size === was) return;
    const still = !was || was.split(',').slice(2).join() !== [innerWidth, innerHeight].join();
    grid.classList.toggle('is-still', still);
    const sizes = () => laid.tiles.map((x) => x.id + x.size).join();
    const before = sizes();
    renderGrid();
    if (sizes() !== before) update(); // the panel says how large the card is
    if (!still && paneAt()?.kind === 'inst') reveal(paneAt().id); // the one whose settings were opened has gone somewhere else
    if (still) void grid.offsetWidth; // the new places are taken before they can be moved to
    grid.classList.remove('is-still');
  }).observe(grid.parentElement);
}

// for a host without the 布局 menu: 'card' or 'list'
export function setView(v) {
  desk.mode = v === 'list' ? 'list' : 'auto';
  renderGrid();
  tick();
}

// The room for the cards: what the desk has inside its padding. The scroll bar takes its place from the padding, so the
// cards do not change when it comes. The bar of 多选 takes its place from the margin: that is still counted here, so the
// cards stay where they are while they are being picked and the desk scrolls.
function room() {
  const box = grid.parentElement;
  if (!box?.offsetWidth) return null;
  const pad = getComputedStyle(box);
  return [box.offsetWidth - parseFloat(pad.paddingLeft) - parseFloat(pad.paddingRight), box.clientHeight + parseFloat(pad.marginBottom) - parseFloat(pad.paddingTop) - parseFloat(pad.paddingBottom)];
}

let waiting = false;
// renderGrid(ready): ready is false while it is not known yet how the user has his cards
export function renderGrid(ready = !waiting) {
  waiting = !ready;
  const space = room();
  if (!S.list || waiting) {
    if (!skeleton) {
      skeleton = [0, 1, 2, 3].map(() => h('div', { class: 'card skel', 'aria-hidden': 'true' }));
      grid.replaceChildren(...skeleton);
      grid.setAttribute('aria-busy', 'true');
    }
    if (space) autoLayout([0, 1, 2, 3], ...space, { deck: !desktop }).tiles.forEach((tile, i) => put(skeleton[i], tile));
    return;
  }
  if (skeleton) {
    for (const s of skeleton) s.remove();
    skeleton = null;
    grid.removeAttribute('aria-busy');
  }
  const rows = new Map(S.list.instances.map((x) => [x.index, x]));
    keepApps([...rows.keys()]);
  const large = zoomed();
  if (large != null && !rows.has(large)) return void zoomOut({ focus: false }); // it was deleted; this comes back here
  let order = sorted([...rows.keys()]);
  if (space) {
    laid = arrange([...rows.keys()], ...space, { apps: !desktop, draft: large == null && !!guest?.there() });
    if (large != null) {
      const ratio = ratioOf(rows.get(large), cards.get(large));
      laid = { ...focusLayout(order, large, ...space, ratio), ratio };
    }
    grid.style.height = laid.total.toFixed(1) + 'px';
  }
  grid.classList.toggle('is-list', desk.mode === 'list' && large == null);
  grid.classList.toggle('is-zoomed', large != null);
  // moving to their places the cards may lie below the desk for a moment: no scroll bar for that
  grid.parentElement?.classList.toggle('is-fixed', large != null && !laid.scroll);
  const tiles = new Map(laid.tiles.map((x) => [x.id, x]));
  // The elements are in the order they are seen in, row by row, for the Tab key (a small card may lie before a larger one
  // that comes earlier). Not while one is being dragged: an element that is moved in the page loses the pointer.
  if (space) order = laid.tiles.filter((x) => rows.has(x.id)).sort((a, b) => Math.round(a.y - b.y) || a.x - b.x).map((x) => x.id);
  if (held) {
    const at = (i) => { const k = [...grid.children].indexOf(cards.get(i)?.el); return k < 0 ? Infinity : k; };
    order = order.map((i) => [i, at(i)]).sort((a, b) => a[1] - b[1] || 0).map(([i]) => i);
  }
  const focused = grid.contains?.(document.activeElement) && document.activeElement;
  keyed(grid, cards, order.map((i) => rows.get(i)), (x) => x.index, (x) => makeCard(x.index), (c, inst) => {
    place(c, tiles.get(inst.index));
    updateCard(c, inst);
  });
  guest?.put(grid, tiles.get(DRAFT) || null);
  // an element that was moved has lost it
  if (focused && !grid.contains(document.activeElement) && grid.contains(focused)) focused.focus({ preventScroll: true });
}

// hold: a card is being dragged
export const hold = (on) => { held = on; };
// the answer of grid.js that is on the page now
export const layoutNow = () => laid;

// reveal: the card may lie somewhere else now, out of sight
export function reveal(i) {
  const tile = laid.tiles.find((x) => x.id === i);
  const box = grid.parentElement;
  if (!tile) return;
  const top = tile.y + tile.h > box.scrollTop + box.clientHeight ? Math.min(tile.y, tile.y + tile.h - box.clientHeight + 2 * GAP) : tile.y < box.scrollTop ? tile.y : null;
  if (top != null) box.scrollTo({ top, behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
}
export const allCards = () => [...cards.values()];
// Where the focus goes back to when the panel closes: ⋯ of the card, or what can have it while that cannot: the card itself in
// 多选, the picture of a small one beside the large one
export const moreOf = (i) => {
  const c = cards.get(i);
  return c && (c.foot.inert ? c.el : sizeOf(c) === 'T' ? c.screen : c.more);
};

export function put(el, tile, moves = true) {
  const at = [tile.x, tile.y, tile.w, tile.h, moves].join();
  if (el.at === at) return;
  el.at = at;
  if (moves) {
    el.style.left = tile.x.toFixed(1) + 'px';
    el.style.top = tile.y.toFixed(1) + 'px';
  }
  el.style.width = tile.w.toFixed(1) + 'px';
  el.style.height = tile.h.toFixed(1) + 'px';
}

const NARROW = 236; // the time left does not fit any more, and the icons of the buttons do not
const TIGHT = lang() === 'en' ? 264 : NARROW; // longer words
function place(c, tile) {
  if (!tile) return;
  c.tile = tile;
  put(c.el, tile, !c.floating);
  if (c.el.dataset.size !== tile.size) c.el.dataset.size = tile.size;
  c.el.classList.toggle('is-wide', tile.bar);
  c.el.classList.toggle('is-narrow', tile.w < NARROW);
  c.el.classList.toggle('is-tight', tile.w < TIGHT);
  c.el.classList.toggle('is-short', tile.size === 'F' && tile.w < 580); // a panel beside the desk: the words of the buttons go
  c.foot.style.height = ['S', 'R'].includes(tile.size) ? '' : tile.foot.toFixed(1) + 'px';
}

// the size of the card, also before it has a place
const sizeOf = (c) => {
  if (zoomed() != null) return c.i === zoomed() ? 'F' : 'T';
  return desk.mode === 'list' ? 'R' : c.tile && !['R', 'F', 'T'].includes(c.tile.size) ? c.tile.size : 'M';
};
// a small card and a row of the list have no picture: the state is written there, and no screenshot is taken for them
const pictured = (c) => !['S', 'R'].includes(sizeOf(c));

// What the buttons, the picture and the state label do. A desktop host has only its own actions: the others stay off
// there (allowed), they would go to another instance.
const HOST_ACTS = new Set(['', 'start', 'stop', 'stop-soon', 'resume', 'view', 'retry', 'failure']);
const allowed = (act) => !desktop || HOST_ACTS.has(act);

function run(c, act) {
  const { i, inst } = c;
  const actions = desktop || A;
  switch (act) {
    case 'start': return desktop ? desktop.start(i) : startOrRestore(inst);
    case 'stop': return actions.stop(i);
    case 'stop-soon': return desktop ? desktop.stop(i) : A.stopSoon(i);
    case 'resume': return actions.resumeCreate(i);
    // our own creation is a task that is canceled; one of another process (the command line, AUTO-MAS) is ended by a
    // normal shutdown that says so. Either way it shuts down normally and can be continued.
    case 'cancel-create': return c.job && c.job.kind === 'create' ? A.cancelJob(c.job.id) : A.cancelCreate(i);
    case 'cancel-job': return A.cancelJob(c.job.id);
    // the root cannot start it: 组件 at what is missing, instead of a job that fails
    case 'gate': return openBootGate(inst);
    case 'folder': return A.openFolder('instance', i);
    case 'delete': return deletion.openDelete(i);
    case 'resume-delete':
    case 'forget-storage': return deletion.openStorageAction(i, act);
    case 'log': return A.exportLogs(i);
    case 'view': return desktop ? desktop.openViewer(i) : zoomIn(i);
    case 'swap': return zoomIn(i);
    case 'fold': return zoomOut();
    case 'retry':
      if (c.live) return c.live.retry();
      c.fail = 0;
      c.next = 0;
      c.hold = null;
      updateCard(c, inst);
      return tick();
    // 开机失败 and 新建未完成: to the task in 问题反馈, at its row
    case 'failure': {
      const f = c.failure;
      if (!f) return undefined;
      return desktop ? desktop.activity(f.job, f.inst) : panels.openActivity(f.job, f.inst);
    }
    default: return undefined;
  }
}

// act does it for an instance by its number: the status line's buttons.
export function act(i, name) {
  const c = cards.get(i);
  if (c) run(c, name);
}

// Marks after the name: one rule for all of them (the styles are in app.css, with the same text).
//  - A mark is one glyph in an 18px box with a 1px frame and no ground: a letter, the number 14, or an icon. No words;
//    what it means is its title and aria-label. The ones that are buttons darken their frame on hover; they are short
//    cuts for the mouse, the keyboard has the same on the settings page. A mark takes a colour only when something is wrong.
//  - Today: cat head = 应用代理 (a button, opens it), 14 = Android 14 (the version the new instances have is not marked),
//    question mark = a version this manager does not know, K = KernelSU, monitor with a slash = running without a
//    window, A = copy the ADB address (a button).
//  - Order: what is always there first, what comes and goes with the run state after it, A last.
//  - A new state is another glyph or a hover text, not a word and not a line: every card keeps the same height.
const mark = (glyph, tip) => h('span', { class: 'mk', role: 'img', title: tip, 'aria-label': tip, hidden: true }, glyph);
const markButton = (glyph, onclick) => btn('mk', glyph, onclick, { hidden: true, tabindex: '-1' });

// A button changes what it does with the state, in place. For this long after that it takes no click: the second click of a
// double click on 开机 would shut the instance down again.
const SETTLE_MS = 450;

function makeCard(i) {
  const c = { i, url: null, next: 0, last: 0, fail: 0, visible: false, acts: {} };
  const does = (name) => () => { if (allowed(c.acts[name])) run(c, c.acts[name]); };
  const onKeys = (fn) => (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); fn(); } };

  c.img = h('img', { class: 'shot', alt: '', draggable: 'false' });
  c.land = landscape(i);
  c.sun = h('span', { class: 'sun', 'aria-hidden': 'true' });
  c.progText = h('b');
  c.progLeft = h('span');
  c.progPercent = h('em');
  c.progMore = h('em');
  c.steps = stepsBar();
  // no live region here: a boot reports every 2.5 s; what follows it says how it went
  c.prog = h('div', { class: 'prog', id: `card-p-${i}`, hidden: true }, h('div', { class: 'prog-row' }, c.progText, c.progLeft, c.progPercent, c.progMore), c.steps.el);
  // the picture is one button; what lies on it is decoration (a nested button would act twice)
  c.peek = h('span', { class: 'peek', 'aria-hidden': 'true' }, icon('expand'));
  const onScreen = (e) => {
    if (e && c.previewPress) { c.previewPress = false; return; }
    if (c.acts.screen !== 'tap') does('screen')(); // a key taps nowhere
  };
  c.screen = h('div', { class: 'screen', role: 'button', onpointerdown: () => { c.previewPress = false; }, onclick: onScreen, onkeydown: onKeys(onScreen) }, c.land.el, c.img, c.sun, c.prog, c.peek);

  c.title = h('h2', { class: 'card-title', id: `card-t-${i}` });
  c.pmark = markButton(icon('cat'), () => openPane({ id: i, page: 'proxy' }));
  c.nmark = mark('14', T.card.a14);
  c.umark = mark(icon('unknown'), T.card.engine);
  c.kmark = mark('K', T.card.ksu);
  c.hmark = mark(icon('monitorOff'), T.card.bare);
  c.adbTag = markButton('A', () => (desktop || A).copy(c.inst.adb_address));
  c.cfg = h('div', { class: 'card-cfg' });
  c.addr = h('span', { class: 'card-addr' });

  // the state in words: seen where there is no picture; there 开机失败 / 新建未完成 leads to its task, as the picture does
  c.word = h('span');
  c.diag = h('span', { class: 'sr-only', text: T.card.diag, hidden: true });
  const onState = () => { if (!pictured(c) && c.failure) run(c, 'failure'); };
  c.state = h('span', { class: 'card-state', onclick: onState, onkeydown: onKeys(onState) }, c.word, c.diag);

  // the settings of the instance, in the panel on the right; a desktop host has its own menu there
  const menu = () => ui.openMenu(c.more, desktop.menu(c.inst));
  const more = (e) => {
    if (desktop) menu();
    else if (c.more.getAttribute('aria-disabled') !== 'true') togglePane({ kind: 'inst', id: i }, e.detail === 0);
  };
  const button = (name, cls) => btn(cls, null, () => {
    if (c[name].getAttribute('aria-disabled') !== 'true' && performance.now() - c[name].since >= SETTLE_MS) does(name)();
  }, { 'aria-describedby': `card-t-${i}`, onkeydown: (e) => { if (e.repeat && (e.key === 'Enter' || e.key === ' ')) e.preventDefault(); } });
  c.power = button('power', 'act-power');
  c.show = button('show', 'act-show');
  c.more = btn('act-more', icon('more'), more, { 'aria-expanded': 'false', title: T.act.more, ...(desktop ? { 'aria-haspopup': 'menu',
    onkeydown: (e) => { if (e.key === 'ArrowDown') { e.preventDefault(); menu(); } } } : { 'aria-controls': 'pane' }) });

  c.bar = stepsBar('card-bar'); // without a picture: the same bar under the state
  c.foot = h('div', { class: 'card-foot' },
    h('div', { class: 'card-meta' }, h('div', { class: 'card-who' }, c.title, h('span', { class: 'marks' }, c.pmark, c.nmark, c.umark, c.kmark, c.hmark, c.adbTag)), c.cfg),
    c.addr,
    h('div', { class: 'card-acts' }, c.power, c.show, c.more));
  c.deck = makeDeck(c);
  c.el = h('article', { class: 'card', 'aria-labelledby': `card-t-${i}` }, c.screen, c.state, c.foot, c.deck, c.bar.el,
    h('span', { class: 'card-pick', 'aria-hidden': 'true' }, icon('check')), // 多选
    // a finger is taken for the nearest thing that can be clicked, so the corner has to be one
    h('span', { class: 'card-grip', 'aria-hidden': 'true', title: T.layout.grip, onclick: () => {} }));
  c.el.card = c;
  c.gone = () => {
    if (c.live) undress();
    io.unobserve(c.el);
    cancelDesktopFrame(c);
    dropShot(c);
  };
  io.observe(c.el);
  return c;
}

// One of the two buttons. The icon and the word are built only when they change: a click must not lose its target.
function renderButton(c, name, b) {
  const el = c[name];
  const off = b.off || !allowed(b.act);
  const act = off ? '' : b.act;
  if (c.acts[name] !== act) {
    el.since = c.acts[name] === undefined ? -Infinity : performance.now();
    c.acts[name] = act;
  }
  const face = (b.icon || '') + '\n' + b.text;
  if (el.face !== face) {
    el.face = face;
    el.replaceChildren(...[b.icon && icon(b.icon), h('span', { text: b.text })].filter(Boolean));
  }
  attr(el, 'class', `act-${name}${b.go && !off ? ' is-go' : ''}`);
  attr(el, 'aria-disabled', off ? 'true' : null);
  attr(el, 'title', b.why || null);
}

function renderProgress(c, s) {
  const p = s.progress;
  const words = p || s.note;
  hide(c.prog, !words);
  attr(c.prog, 'class', p ? 'prog' : 'prog is-note');
  hide(c.steps.el, !p);
  setText(c.progText, words ? words.text : '');
  setText(c.progLeft, p ? p.left : '');
  setText(c.progPercent, p ? p.percent : '');
  hide(c.progPercent, !p);
  const more = p || !s.note ? '' : s.note.more;
  hide(c.progMore, !more);
  if (c.moreText !== more) {
    c.moreText = more;
    c.progMore.replaceChildren(...(more ? [more, icon('right')] : []));
  }
  if (p) {
    c.steps.show(p);
    c.bar.show(p);
  }
  // the mountains are lit as far as the job is; a little at once, so it shows that something started
  c.land.light(s.st === 'busy' ? Math.max(0.03, p?.share || 0) : 0);
}

// a picture of the instance as it is now: its thumbnail, or the live one of the large card (zoom.js), whose last one stays
// until there is a thumbnail again
const hasPicture = (c) => !!(c.url || c.live?.state.drawn || c.still);

export const describe = (c, inst = c.inst, now = Date.now()) => {
  const v = viewState(inst);
  const live = v.key === 'online' && pictured(c) && !hasPicture(c);
  const gate = desktop ? null : bootGate(inst);
  c.job = v.job;
  const s = look(inst, v, { now, gate: gate && { fetch: bootGateFetch(gate), why: bootGateHint(gate) },
    shot: live ? ((c.live ? c.live.state.fails : c.fail) > 1 ? 'bad' : 'ing') : '' });
  return { v, s };
};

function updateCard(c, inst) {
  c.inst = inst;
  dress(c);
  const { v, s } = describe(c);
  const size = sizeOf(c);
  // A list row or small card has no picture to replace the full-size still.
  if (!pictured(c)) dropStill(c);
  const live = inst.status === 'online';
  const name = label(inst);
  c.failure = s.st === 'bad' ? failureOf(inst, v) : null;
  if (c.el.dataset.st !== s.st) c.el.dataset.st = s.st;
  c.el.classList.toggle('is-busy', !!s.progress && (s.st !== 'on' || !!s.sub));

  // The hover text of the name carries what has no other place on the card: diagnostics mode, software rendering, a data
  // disk that is nearly full or a drive that is low. A setting that chose
  // software itself (gpu_mode) is no driver problem; a record made with another setting (renderer_stale) says nothing
  // about the driver either (ModAVD/ModAVD#612).
  setText(c.title, name);
  const space = inst.data_space;
  const growth = inst.data_growth;
  const said = (x) => x && (x.title || x.message) && [x.title || x.message, x.text || x.advice].filter(Boolean).join('\n');
  const stale = inst.engine === 'next' && inst.renderer_stale;
  attr(c.title, 'title', [ownTitle(inst) && name, inst.diagnostics && T.card.diag, inst.software_renderer && !stale && (softwareSetting(inst) ? T.card.softSet : T.card.soft),
    said(spaceNote(inst)), said(growth)].filter(Boolean).join('\n') || null);

  // the marks. The version is marked only where a root offers more than the old engine: without it every card has the same
  const engines = previewEngines();
  hide(c.nmark, !engines || !!inst.engine);
  hide(c.umark, !engines || !inst.engine || inst.engine === 'next');
  hide(c.kmark, !inst.kernelsu);
  hide(c.hmark, !(inst.running && inst.window === false && v.key !== 'creating'));
  const bare = v.key === 'starting' ? T.card.bareBoot : T.card.bare;
  attr(c.hmark, 'title', bare);
  attr(c.hmark, 'aria-label', bare);
  const proxy = can(inst, 'appProxy') ? markOf(inst) : null;
  hide(c.pmark, !proxy);
  if (proxy) {
    const wrong = proxy.tone === 'warn' || proxy.tone === 'err';
    attr(c.pmark, 'class', 'mk' + (wrong ? ' tone-' + proxy.tone : ''));
    const tip = proxy.tone === 'ok' ? T.card.proxy : T.card.proxyOf(proxy.text);
    attr(c.pmark, 'title', tip);
    attr(c.pmark, 'aria-label', tip);
  }
  const address = inst.adb_address || '';
  hide(c.adbTag, !address);
  setText(c.addr, address);
  if (address) {
    attr(c.adbTag, 'title', T.card.adb(address));
    attr(c.adbTag, 'aria-label', T.card.adb(address));
  }

  // The list has room for what a card only says on hover; a wide card has its buttons beside the line. A small one has the
  // settings behind its state.
  const brief = c.tile?.bar && c.tile.w < (size === 'F' ? 800 : 540);
  setText(c.cfg, size !== 'R' ? cfgText(inst.config, brief ? null : space) : s.sub || [inst.diagnostics && T.card.diag, cfgText(inst.config, space)].filter(Boolean).join(' · '));
  attr(c.cfg, 'title', cfgText(inst.config, space, true));

  setText(c.word, wordOf(c, s));
  hide(c.diag, !inst.diagnostics);
  const linked = !!c.failure && !pictured(c);
  attr(c.state, 'class', 'card-state' + (linked ? ' is-link' : ''));
  attr(c.state, 'role', linked ? 'button' : null);
  attr(c.state, 'tabindex', linked ? '0' : null);
  const reason = c.failure ? [c.failure.text, c.failure.advice].filter(Boolean).join('\n') : '';
  attr(c.state, 'title', (linked && reason) || null);

  // Android may leave its last picture up for a while after the shutdown was asked for: once the card says 正在关机 the
  // mountains take its place, so an old picture is never shown as the current one.
  const restarted = desktop && c.session !== inst.session;
  if (restarted) {
    c.session = inst.session;
    c.last = 0;
  }
  const showing = live && v.key !== 'stopping';
  if (restarted || !showing) {
    cancelDesktopFrame(c);
    dropShot(c);
    c.fail = 0;
    c.next = 0;
    c.hold = null;
  }
  c.screen.classList.toggle('has-shot', showing && hasPicture(c));
  c.creating = v.key === 'creating';

  if (c.sunIcon !== s.sun) {
    c.sunIcon = s.sun;
    c.sun.replaceChildren(icon(s.sun));
  }
  renderProgress(c, s);
  renderButton(c, 'power', s.power);
  renderButton(c, 'show', size === 'F' ? { act: 'fold', text: T.act.fold, icon: 'shrink' } : s.show);
  attr(c.more, 'aria-label', T.card.moreOf(name));
  if (!desktop) {
    updateDeck(c, appsLook(inst, v, s));
    const at = paneAt();
    const open = at?.kind === 'inst' && at.id === c.i;
    c.el.classList.toggle('is-open', open);
    attr(c.more, 'aria-expanded', String(open));
    const none = !hasSettings(inst);
    attr(c.more, 'aria-disabled', none ? 'true' : null);
    attr(c.more, 'title', none ? T.card.moreOff : T.act.more);
  }

  // The large picture that is there takes taps for Android: it is no button then, but the focus comes to it. A small one
  // beside it is a button in every state.
  const act = size === 'T' ? 'swap' : size === 'F' && s.screen === 'view' ? 'tap' : s.screen && allowed(s.screen) ? s.screen : '';
  c.acts.screen = act;
  attr(c.screen, 'role', act === 'tap' ? 'group' : 'button');
  attr(c.screen, 'tabindex', act && act !== 'tap' ? '0' : size === 'F' ? '-1' : null);
  attr(c.screen, 'aria-disabled', act ? null : 'true');
  attr(c.screen, 'aria-label', act === 'tap' ? T.stage.picture(name) : act === 'swap' ? T.card.swap(name, s.note?.text || s.word) : act === 'view' ? T.card.viewOf(name) : act === 'start' && s.st === 'off' ? T.card.bootOf(name)
    : T.card.named(name, s.word, s.note?.text !== s.word && s.note?.text, act === 'gate' ? s.power.text : act ? s.note?.more : s.st === 'off' && s.screenWhy));
  attr(c.screen, 'aria-describedby', s.progress ? c.prog.id : null); // the step and the time left are written on the picture
  const failed = c.live?.state.fails > 1 && [c.live.state.error.message, c.live.state.error.advice].filter(Boolean).join('\n');
  attr(c.screen, 'title', reason || failed || (act === 'swap' ? [name, s.note?.text].filter(Boolean).join('\n') : s.screenWhy) || null);
  if (c.live) refresh(inst, showing);
  else if (showing && !c.url) tick();
}

// what is being done with its percentage, or the state; on a small card the settings after it
function wordOf(c, s) {
  if (sizeOf(c) !== 'S') return s.word;
  const { cpu, memory_mb: memory } = c.inst.config || {};
  return T.card.line(s.sub ? [s.sub, s.progress?.percent].filter(Boolean).join(' ') : s.word, cpu || '—', fmtMem(memory, ''));
}

// ---- thumbnails: only for a card that has a picture and is in view, and while no dialog covers the grid (the first frame too). Visible cards refresh about every second with focus and every 2.5 s without it.
// Each interval counts from when the last frame arrived. A
// failing card backs off up to 30 s and a 409 (not booted after all) waits for the next instances event.
const SHOT_EVERY = 1000;
const SHOT_EVERY_UNFOCUSED = 2500;
// A shutting-down card is still 'online' but shows no frame: the backend keeps answering until the guest is gone.
const shotAllowed = (c) => !!c.inst && c.inst.status === 'online' && viewState(c.inst).key !== 'stopping';

function tick() {
  const now = Date.now();
  for (const c of cards.values()) {
    if (!c.creating) continue; // the time left counts down between two reports
    const { s } = describe(c, c.inst, now);
    renderProgress(c, s);
    setText(c.word, wordOf(c, s));
  }
  if (document.visibilityState !== 'visible' || document.querySelector('dialog[open]')) return;
  const focused = document.hasFocus();
  const live = S.info?.live_screenshots !== false;
  if (!live && !focused) return;
  for (const c of cards.values()) {
    if (c.live || !pictured(c) || !shotAllowed(c) || c.inflight || !c.visible) continue;
    if (c.hold && (c.hold === true || c.hold === S.list)) continue;
    let due = c.next;
    if (!focused && !c.fail) due = Math.max(c.next, c.last + SHOT_EVERY_UNFOCUSED);
    if (now >= due) shoot(c);
  }
}

function cancelDesktopFrame(c) {
  if (!desktop || !c.inflight) return;
  const request = c.inflight;
  c.inflight = false;
  request.abort();
}

// The host can release the capture immediately on abort. Bound the wait
// even for adapters which cannot cancel a native call already in progress.
async function desktopFrame(row, request) {
  const { signal } = request;
  const timeout = setTimeout(() => request.abort(), 8000);
  let onAbort;
  const canceled = new Promise((_, reject) => {
    onAbort = () => reject(signal.reason);
    signal.addEventListener('abort', onAbort, { once: true });
  });
  try {
    return await Promise.race([desktop.frame(row, signal), canceled]);
  } finally {
    clearTimeout(timeout);
    signal.removeEventListener('abort', onAbort);
  }
}

async function shoot(c) {
  const request = desktop ? new AbortController() : true;
  c.inflight = request;
  c.hold = null;
  let url = null;
  let ok = false;
  try {
    let path = `/api/instances/${c.i}/screenshot`;
    if (S.info?.live_screenshots !== false) {
      const portrait = c.img.naturalHeight > c.img.naturalWidth;
      const cssEdge = (portrait ? c.screen.clientHeight : c.screen.clientWidth) || 384;
      const edge = Math.min(1024, Math.ceil(cssEdge * (globalThis.devicePixelRatio || 1)));
      path += `?format=thumbnail&edge=${edge}&after=${encodeURIComponent(c.frameID || '')}`;
    }
    const res = desktop ? await desktopFrame(c.inst, request)
      : await fetch(path, { credentials: 'same-origin', cache: 'no-store', signal: AbortSignal.timeout(8000) });
    if (c.inflight !== request) return;
    if (res.status === 409) {
      // Polling hosts replace S.list even for unchanged rows. A desktop session
      // must change on restart. An offline event also clears the hold in updateCard.
      c.hold = desktop && c.session != null ? true : S.list;
      dropShot(c);
      ok = true;
      return;
    }
    if (res.status === 204) {
      ok = true;
      dropStill(c); // the thumbnail is still the picture of now
      return;
    }
    if (!res.ok) return;
    const blob = await res.blob();
    if (!shotAllowed(c) || !c.el.isConnected || c.inflight !== request) return;
    url = URL.createObjectURL(blob);
    // decode off screen first: the swap never shows a blank frame, and a broken image counts as a failure
    const im = new Image();
    im.src = url;
    await im.decode();
    ok = true;
    if (!shotAllowed(c) || !c.el.isConnected || c.inflight !== request) return;
    const old = c.url;
    c.img.classList.toggle('portrait', im.naturalHeight > im.naturalWidth);
    c.img.src = c.url = url;
    c.frameID = res.headers?.get('X-Shot-Frame');
    url = null;
    if (old) URL.revokeObjectURL(old);
    if (!c.live) dropStill(c);
    c.screen.classList.add('has-shot');
    if (!old) updateCard(c, c.inst); // the first picture: 正在加载画面 goes
  } catch {
    // timeout, network or decode error: back off below
  } finally {
    if (url) URL.revokeObjectURL(url);
    // A late reply or rejection belongs to the old session's refresh schedule.
    if (c.inflight === request) {
      c.inflight = false;
      if (ok) {
        c.fail = 0;
        c.last = Date.now();
        c.next = c.last + (desktop?.frameInterval ?? (S.info?.live_screenshots === false ? 5000 : SHOT_EVERY));
      } else {
        dropShot(c);
        c.fail++;
        c.next = Date.now() + Math.min(30000, 2000 * 2 ** c.fail);
        if (c.fail === 2) updateCard(c, c.inst); // twice in a row: say so on the card, a click tries again
      }
    }
  }
}

function dropShot(c) {
  c.frameID = null;
  dropStill(c);
  if (!c.url) return;
  URL.revokeObjectURL(c.url);
  c.url = null;
  c.img.removeAttribute('src');
  c.img.classList.remove('portrait');
  c.screen.classList.remove('has-shot');
}
