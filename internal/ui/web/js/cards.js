// Instance cards: keyed by index, built once and patched in place (an update never loses the picture).
// The same elements make both views: cards in a grid, or one row per instance (.grid.is-list, CSS only). What an instance
// looks like (the words, the progress, the two buttons) comes from cardlook.js.

import { T } from './copy.js';
import { h, icon, btn, keyed, setText, attr } from './dom.js';
import { S, previewEngines } from './store.js';
import { can } from './enginecaps.js';
import { label, ownTitle, cfgText, softwareSetting } from './format.js';
import { viewState, failureOf, look } from './cardlook.js';
import { landscape } from './land.js';
import { stepsBar } from './steps.js';
import * as A from './actions.js';
import * as ui from './ui.js';
import { bootGate, bootGateFetch, bootGateHint, openBootGate } from './bootgate.js';
import { openDelete } from './forms.js';
import { openProxy, markOf } from './proxy.js';
import { openViewer } from './viewer.js';
import * as panels from './panels.js';
import { menuItems, startOrRestore, initApkInput } from './card-menu.js';

const cards = new Map();
let grid;
let io;
let skeleton = null;
let view = 'card';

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
  if (!desktop) initApkInput();
}

export function setView(v) {
  v = v === 'list' ? 'list' : 'card';
  if (v === view && grid.classList.contains('is-list') === (v === 'list')) return;
  view = v;
  grid.classList.toggle('is-list', v === 'list');
  renderGrid();
  tick();
}

// The counts in the title line. An instance that failed to start is off, one that is not created yet counts as such.
export function summaryParts(list) {
  const count = { online: 0, starting: 0, stopping: 0, offline: 0, creating: 0, createfail: 0 };
  for (const inst of list.instances) count[viewState(inst).key.replace('error', 'offline')]++;
  return [['ok', count.online, T.st.on], ['warn', count.starting, T.st.boot], ['warn', count.creating, T.st.create], ['warn', count.stopping, T.st.stop],
    ['err', count.createfail, T.st.createN], ['idle', count.offline, T.st.off]].filter((part) => part[1]);
}

export function renderGrid() {
  if (!S.list) {
    if (!skeleton) {
      skeleton = [0, 1, 2, 3].map(() => h('div', { class: 'card skel', 'aria-hidden': 'true' }));
      grid.replaceChildren(...skeleton);
      grid.setAttribute('aria-busy', 'true');
    }
    return;
  }
  if (skeleton) {
    for (const s of skeleton) s.remove();
    skeleton = null;
    grid.removeAttribute('aria-busy');
  }
  keyed(grid, cards, [...S.list.instances].sort((a, b) => a.index - b.index), (x) => x.index, (x) => makeCard(x.index), updateCard);
}

// What the buttons, the picture and the state label do. A desktop host has only its own actions: the others stay off
// there (allowed), they would go to another instance.
const HOST_ACTS = new Set(['', 'start', 'stop', 'resume', 'view', 'retry', 'failure']);
const allowed = (act) => !desktop || HOST_ACTS.has(act);

function run(c, act) {
  const { i, inst } = c;
  const actions = desktop || A;
  switch (act) {
    case 'start': return desktop ? desktop.start(i) : startOrRestore(inst);
    case 'stop': return actions.stop(i);
    case 'resume': return actions.resumeCreate(i);
    // our own creation is a task that is canceled; one of another process (the command line, AUTO-MAS) is ended by a
    // normal shutdown that says so. Either way it shuts down normally and can be continued.
    case 'cancel-create': return c.job && c.job.kind === 'create' ? A.cancelJob(c.job.id) : A.cancelCreate(i);
    case 'cancel-job': return A.cancelJob(c.job.id);
    // the root cannot start it: 组件 at what is missing, instead of a job that fails
    case 'gate': return openBootGate(inst);
    case 'folder': return A.openFolder('instance', i);
    case 'delete': return openDelete(i);
    case 'log': return A.exportLogs(i);
    case 'view': return desktop ? desktop.openViewer(i) : openViewer(i);
    case 'retry':
      c.fail = 0;
      c.next = 0;
      c.hold = null;
      updateCard(c, inst);
      return tick();
    // 开机失败 and 新建未完成: to the task in 问题反馈, landed on the way a click on the glowing 问题反馈 lands on a failure
    case 'failure': {
      const f = c.failure;
      if (!f) return undefined;
      return desktop ? desktop.activity(f.job, f.inst) : panels.openActivity(f.job, f.inst);
    }
    default: return undefined;
  }
}

// Marks after the name: one rule for all of them (the styles are in app.css, with the same text).
//  - A mark is one glyph in an 18px box with a 1px frame and no ground: a letter, the number 14, or an icon. No words;
//    what it means is its title and aria-label. The ones that are buttons darken their frame on hover; they are short
//    cuts for the mouse, the keyboard has the same in 更多操作. A mark takes a colour only when something is wrong.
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
  const onScreen = does('screen');
  c.screen = h('div', { class: 'screen', role: 'button', onclick: onScreen, onkeydown: onKeys(onScreen) }, c.land.el, c.img, c.sun, c.prog, c.peek);

  c.title = h('h2', { class: 'card-title', id: `card-t-${i}` });
  c.pmark = markButton(icon('cat'), () => openProxy(i));
  c.nmark = mark('14', T.card.a14);
  c.umark = mark(icon('unknown'), T.card.engine);
  c.kmark = mark('K', T.card.ksu);
  c.hmark = mark(icon('monitorOff'), T.card.bare);
  c.adbTag = markButton('A', () => (desktop || A).copy(c.inst.adb_address));
  c.cfg = h('div', { class: 'card-cfg' });
  c.addr = h('span', { class: 'card-addr' });

  // the state in words: seen in the list; there 开机失败 / 新建未完成 leads to its task, as the picture does on a card
  c.word = h('span');
  c.diag = h('span', { class: 'sr-only', text: T.card.diag, hidden: true });
  const onState = () => { if (view === 'list' && c.failure) run(c, 'failure'); };
  c.state = h('span', { class: 'card-state', onclick: onState, onkeydown: onKeys(onState) }, c.word, c.diag);

  const menu = () => ui.openMenu(c.more, desktop ? desktop.menu(c.inst) : menuItems(c));
  const button = (name, cls) => btn(cls, null, () => {
    if (c[name].getAttribute('aria-disabled') !== 'true' && performance.now() - c[name].since >= SETTLE_MS) does(name)();
  }, { 'aria-describedby': `card-t-${i}`, onkeydown: (e) => { if (e.repeat && (e.key === 'Enter' || e.key === ' ')) e.preventDefault(); } });
  c.power = button('power', 'act-power');
  c.show = button('show', 'act-show');
  c.more = btn('act-more', icon('more'), menu, { 'aria-haspopup': 'menu', 'aria-expanded': 'false', title: T.act.more,
    onkeydown: (e) => { if (e.key === 'ArrowDown') { e.preventDefault(); menu(); } } });

  c.bar = stepsBar('card-bar'); // the list has no picture: the same bar under the state
  c.el = h('article', { class: 'card', 'aria-labelledby': `card-t-${i}` }, c.screen, c.state,
    h('div', { class: 'card-foot' },
      h('div', { class: 'card-meta' }, h('div', { class: 'card-who' }, c.title, h('span', { class: 'marks' }, c.pmark, c.nmark, c.umark, c.kmark, c.hmark, c.adbTag)), c.cfg),
      c.addr,
      h('div', { class: 'card-acts' }, c.power, c.show, c.more)),
    c.bar.el);
  c.el.card = c;
  c.gone = () => { io.unobserve(c.el); cancelDesktopFrame(c); dropShot(c); };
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
  c.prog.hidden = !words;
  attr(c.prog, 'class', p ? 'prog' : 'prog is-note');
  c.steps.el.hidden = !p;
  setText(c.progText, words ? words.text : '');
  setText(c.progLeft, p ? p.left : '');
  setText(c.progPercent, p ? p.percent : '');
  c.progPercent.hidden = !p;
  const more = p || !s.note ? '' : s.note.more;
  c.progMore.hidden = !more;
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

const describe = (c, inst, now) => {
  const v = viewState(inst);
  const live = v.key === 'online' && view === 'card' && !c.url;
  const gate = desktop ? null : bootGate(inst);
  c.job = v.job;
  const s = look(inst, v, { now, gate: gate && { fetch: bootGateFetch(gate), why: bootGateHint(gate) },
    shot: live ? (c.fail > 1 ? 'bad' : 'ing') : '' });
  return { v, s };
};

function updateCard(c, inst) {
  c.inst = inst;
  const { v, s } = describe(c, inst, Date.now());
  const live = inst.status === 'online';
  const name = label(inst);
  c.failure = s.st === 'bad' ? failureOf(inst, v) : null;
  c.el.dataset.st = s.st;
  c.el.classList.toggle('is-busy', !!s.progress && (s.st !== 'on' || !!s.sub));

  // The hover text of the name carries what has no other place on the card: diagnostics mode, software rendering, a data
  // disk that is nearly full or a drive that is low (InstanceInfo.data_space, with its advice). A setting that chose
  // software itself (gpu_mode) is no driver problem; a record made with another setting (renderer_stale) says nothing
  // about the driver either (ModAVD/ModAVD#612).
  setText(c.title, name);
  const space = inst.data_space;
  const growth = inst.data_growth;
  const said = (x) => x && x.message && [x.message, x.advice].filter(Boolean).join('\n');
  const stale = inst.engine === 'next' && inst.renderer_stale;
  attr(c.title, 'title', [ownTitle(inst) && name, inst.diagnostics && T.card.diag, inst.software_renderer && !stale && (softwareSetting(inst) ? T.card.softSet : T.card.soft),
    said(space), said(growth)].filter(Boolean).join('\n') || null);

  // the marks. The version is marked only where a root offers more than the old engine: without it every card has the same
  const engines = previewEngines();
  c.nmark.hidden = !engines || !!inst.engine;
  c.umark.hidden = !engines || !inst.engine || inst.engine === 'next';
  c.kmark.hidden = !inst.kernelsu;
  c.hmark.hidden = !(inst.running && inst.window === false && v.key !== 'creating');
  const proxy = can(inst, 'appProxy') ? markOf(inst) : null;
  c.pmark.hidden = !proxy;
  if (proxy) {
    const wrong = proxy.tone === 'warn' || proxy.tone === 'err';
    attr(c.pmark, 'class', 'mk' + (wrong ? ' tone-' + proxy.tone : ''));
    const tip = proxy.tone === 'ok' ? T.card.proxy : T.card.proxyOf(proxy.text);
    attr(c.pmark, 'title', tip);
    attr(c.pmark, 'aria-label', tip);
  }
  const address = inst.adb_address || '';
  c.adbTag.hidden = !address;
  setText(c.addr, address);
  if (address) {
    attr(c.adbTag, 'title', T.card.adb(address));
    attr(c.adbTag, 'aria-label', T.card.adb(address));
  }

  // the list has room for what a card only says on hover
  setText(c.cfg, view !== 'list' ? cfgText(inst.config, space) : s.sub || [inst.diagnostics && T.card.diag, cfgText(inst.config, space)].filter(Boolean).join(' · '));
  attr(c.cfg, 'title', cfgText(inst.config, space, true));

  setText(c.word, s.word);
  c.diag.hidden = !inst.diagnostics;
  const linked = !!c.failure && view === 'list';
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
  if (restarted || !live || v.key === 'stopping') {
    cancelDesktopFrame(c);
    dropShot(c);
    c.fail = 0;
    c.next = 0;
    c.hold = null;
  }
  c.screen.classList.toggle('has-shot', live && v.key !== 'stopping' && !!c.url);
  c.creating = v.key === 'creating';

  if (c.sunIcon !== s.sun) {
    c.sunIcon = s.sun;
    c.sun.replaceChildren(icon(s.sun));
  }
  renderProgress(c, s);
  renderButton(c, 'power', s.power);
  renderButton(c, 'show', s.show);
  attr(c.more, 'aria-label', T.card.moreOf(name));

  const act = s.screen && allowed(s.screen) ? s.screen : '';
  c.acts.screen = act;
  attr(c.screen, 'tabindex', act ? '0' : null);
  attr(c.screen, 'aria-disabled', act ? null : 'true');
  attr(c.screen, 'aria-label', act === 'view' ? T.card.viewOf(name) : act === 'start' && s.st === 'off' ? T.card.bootOf(name)
    : T.card.named(name, s.word, s.note?.text !== s.word && s.note?.text, act === 'gate' ? s.power.text : act ? s.note?.more : s.st === 'off' && s.screenWhy));
  attr(c.screen, 'aria-describedby', s.progress ? c.prog.id : null); // the step and the time left are written on the picture
  attr(c.screen, 'title', reason || s.screenWhy || null);
  if (live && v.key !== 'stopping' && !c.url) tick();
}

// ---- thumbnails: only while the card view is on screen, the card is in view and no dialog covers the grid (the first
// frame too). Visible cards refresh about every second with focus and every 2.5 s without it.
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
    setText(c.word, s.word);
  }
  if (view !== 'card') return;
  if (document.visibilityState !== 'visible' || document.querySelector('dialog[open]')) return;
  const focused = document.hasFocus();
  const live = S.info?.live_screenshots !== false;
  if (!live && !focused) return;
  for (const c of cards.values()) {
    if (!shotAllowed(c) || c.inflight || !c.visible) continue;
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
  if (!c.url) return;
  URL.revokeObjectURL(c.url);
  c.url = null;
  c.img.removeAttribute('src');
  c.img.classList.remove('portrait');
  c.screen.classList.remove('has-shot');
}
