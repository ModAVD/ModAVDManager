// The page of one instance: its picture with a finger on it, and the buttons in the room the picture leaves.

import { T } from './copy.js';
import { h, icon, button, fill, attr, setText, px } from './dom.js';
import { landscape } from './land.js';
import { progressOf, showProgress } from './steps.js';
import { arrange, toPage, toPicture } from './geometry.js';
import { makeFinger } from './gesture.js';
import { makeOutbox, CANCELED } from './outbox.js';
import { makeTyping } from './typing.js';
import { makeFingers } from './fingers.js';
import { makeLink } from './link.js';
import { RUNNING } from './layout.js';
import { LEVELS, CHOICES, makeAuto } from './quality.js';
import { openScreen } from './screen.js';
import { makeThumbs, drawInto } from './thumbs.js';
import { makeTrails } from './touch.js';
import { call } from './net.js';

const EASE = 'cubic-bezier(.22, .8, .24, 1)';
const PHONE = /iPhone|iPod/.test(navigator.userAgent);
const standalone = navigator.standalone === true || matchMedia('(display-mode: standalone)').matches;
const canFull = !!document.fullscreenEnabled; // not on an iPhone, nor in some apps' own browsers
const clamp = (v, a, b) => Math.max(a, Math.min(b, v));

// makeControl(app): app has S, cards(), ordered(), act(index, verb), closed(), check(), doubt(e), relink(), link,
// insets(), size(), boxOf(index), canvasOf(index)
export function makeControl(app) {
  const nav = (k) => button('m-n', 'key:' + k, k, '', T.act[k]);
  const key = (cls, act, name, label) => button(cls, act, name, label);
  const full = (cls) => (canFull || (PHONE && !standalone) ? key(cls, 'full', 'full', T.act.full) : null);
  const viewOnly = () => h('p', { class: 'm-ro' }, h('b', { text: T.control.viewOnly }), h('span'));

  const land = h('div', { class: 'm-land' });
  const live = h('canvas', { class: 'm-live' });
  const layer = h('div', { class: 'm-layer' }, land, live);
  const view = h('div', { class: 'm-view' }, layer);
  const effects = h('canvas', { class: 'm-fx' });
  const state = h('div', { class: 'm-state' });
  const chip = h('div', { class: 'm-chip', role: 'status' });
  const stage = h('div', { class: 'm-stage' }, view, effects, state, chip);
  const title = h('b');
  const head = h('header', { class: 'm-head' }, button('', 'exit', 'leave', '', T.act.exit), title, button('', 'more', 'more', '', T.act.more));
  const hand = h('button', { class: 'm-hand', type: 'button', 'data-a': 'fly', 'aria-label': T.aria.tools }, h('i'));
  const fly = h('div', { class: 'm-fly' }, ['back', 'home', 'recents'].map(nav), key('m-k', 'keyboard', 'keyboard', T.act.keyboard), key('m-k', 'more', 'more', T.act.more), key('m-k', 'exit', 'leave', T.act.exit));
  const strip = h('div', { class: 'm-ths' });
  const strip2 = h('div', { class: 'm-ths' });
  const input = h('input', { enterkeyhint: 'enter', autocomplete: 'off', autocapitalize: 'off', autocorrect: 'off', spellcheck: 'false', 'aria-label': T.control.input, placeholder: T.control.input });
  const type = h('form', { class: 'm-type' }, button('m-dn', 'hide', 'down', '', T.aria.keyboardOff), input, button('m-send', 'send', 'enter', '', T.aria.enter));
  const net = h('p', { class: 'm-net' });
  const pull = h('i', { class: 'm-pull' });
  const drawer = h('aside', { class: 'm-draw', 'aria-label': T.act.more }, pull, strip2,
    h('div', { class: 'm-seg', role: 'radiogroup', 'aria-label': T.quality.title }, CHOICES.map((q) => h('button', { type: 'button', role: 'radio', 'data-a': 'q:' + q, text: T.quality[q] }))),
    h('div', { class: 'm-acts' }, key('m-t', 'keyboard', 'keyboard', T.act.keyboard), key('m-t', 'turn', 'rotate', T.act.turn), key('m-t', 'shot', 'camera', T.act.shot), full('m-t') || '', key('m-t', 'stop', 'power', T.act.stop)),
    viewOnly(), net);
  const rotor = h('div', { class: 'm-rotor' }, stage, head,
    h('nav', { class: 'm-lb' }, key('m-k', 'exit', 'leave', T.act.exit), key('m-k', 'keyboard', 'keyboard', T.act.keyboard)),
    h('nav', { class: 'm-rb' }, key('m-k', 'more', 'more', T.act.more), h('span', { class: 'm-trio' }, ['recents', 'home', 'back'].map(nav))),
    hand, fly,
    h('div', { class: 'm-con' }, strip,
      h('div', { class: 'm-tools' }, key('m-t', 'turn', 'rotate', T.act.turn), key('m-t', 'shot', 'camera', T.act.shot), full('m-t') || ''),
      viewOnly(), h('div', { class: 'm-keys' }, ['back', 'home', 'recents'].map((k) => key('', 'key:' + k, k, T.act[k])))),
    type, h('div', { class: 'm-shade', 'data-a': 'more' }), drawer);
  const el = h('section', { class: 'm-ctl', 'aria-label': T.aria.control, tabindex: '-1' }, h('i', { class: 'm-black' }), rotor);
  const guide = h('div', { class: 'm-guide', role: 'dialog', 'aria-modal': 'true', 'aria-label': T.guide.title }, h('div', { class: 'm-card' }, h('h2', { text: T.guide.title }),
    h('ol', null, [['share', T.guide.share], ['addbox', T.guide.add], ['', T.guide.open]].map(([name, text]) => h('li', null, h('span', null, name ? icon(name) : h('img', { src: '/p/img/icon.png', alt: '' })), text))),
    button('m-main', 'got', '', T.act.got)));
  guide.hidden = true;

  const trails = makeTrails(effects);
  const rows = new Map(); // of the two strips: strip -> [{el, land, canvas}]
  let mountain = null;

  let index = -1;
  let lying = false; // the phone is held sideways
  let turned = false; // the page is shown turned by 90 degrees
  let fullOn = false;
  let byItself = false; // full screen came with the phone being laid on its side, and goes with it
  let declined = false; // the user has left it since: not again before the phone has stood upright
  let typing = false;
  let drawn = false; // the drawer is out
  let flying = false; // the grip's buttons
  let grip = { side: 'r', y: 0.42 };
  let barred = ''; // taken | full: nothing is opened until the user asks
  let take = false;
  let blind = false; // the computer answers, and says it has no picture
  let quality = 'auto';
  let auto = makeAuto();
  let size = null; // of the picture the computer sends
  let layout = ''; // only the picture currently drawn can receive touches
  let bytes = null; // the JPEG on the canvas
  let borrowed = false; // the card's picture stands on it instead
  let frames = []; // when the last pictures came
  let shown = 0; // how many pictures there were
  let delay = 0;
  let mine = -1; // the instance this phone is shutting down
  let G = null;
  let chipT = 0;
  let dimT = 0;
  let wanted = '';

  const cur = () => app.cards().find((c) => c.index === index);

  // ---- the picture stream
  function invalidate() {
    layout = '';
    finger.reset();
    fingers.cancel();
    trails.clear();
  }
  const level = () => (quality === 'auto' ? auto.level : quality);
  const link = makeLink({ open: ({ up, down }) => openScreen({
    index, level: LEVELS[level()], take, canvas: live,
    on: {
      up() { take = false; up(); },
      pending: invalidate,
      size(s) {
        const changed = !size || s.w / s.h !== size.w / size.h;
        size = s;
        layout = s.layout;
        if (changed) render();
      },
      picture(jpeg) { blind = false; const first = !bytes; bytes = jpeg; shown++; frames.push(performance.now()); if (frames.length > 200) frames.splice(0, 100); if (first) render(); },
      chunk(waiting) { if (quality === 'auto' && auto.chunk(performance.now(), waiting)) sync(); },
      end(why) {
        invalidate();
        if (why === 'view_only') why = 'taken'; // it may look only while nobody else does
        if (why === 'taken' || why === 'full') { barred = why; sync(); render(); return; }
        if (why === 'unpaired' || why === 'removed') app.check();
        blind = why === 'internal';
        down();
        if (why === 'lost' && quality === 'auto' && auto.broke(performance.now())) sync();
      },
    },
  }), changed: () => render() });

  // sync opens, closes or changes the stream to what is to be seen now
  function sync() {
    const c = app.S.view === 'control' && !document.hidden && !barred ? cur() : null;
    const next = c && (c.state === 'on' || c.state === 'grace') ? `${index}/${level()}` : '';
    if (next === wanted) return;
    wanted = next;
    invalidate();
    link.stop();
    if (next) link.start();
  }
  const forget = () => { bytes = null; size = null; frames = []; };

  // ---- input
  const box = makeOutbox();
  const post = (to, body) => call('POST', `/r/instances/${to}/input`, { body });
  // An instance that takes them (touch) gets the fingers as they move; for the others makeFinger waits for the whole gesture.
  const fingers = makeFingers({ box, send: (on, tag) => post(tag.to, { type: 'touch', layout: tag.layout, fingers: on }), failed: (e) => failed(e) });
  let tag = { to: -1, layout: '' };
  // send: nothing overtakes what was done before it; what would pile up is dropped
  function send(body) {
    if (box.count('do') > 6) return Promise.reject(new Error('busy'));
    const to = index;
    return box.add({ kind: 'do', leads: true, run: () => (body.layout && (to !== index || body.layout !== layout) ? CANCELED : post(to, body)) });
  }
  const WHY = { view_only: 'viewOnly', no_field: 'noField', ime_window: 'window', ime_unavailable: 'ime' };
  // noText: why the running instance takes no text, as a text of T.control; the computer knows it beforehand
  const noText = () => WHY[cur()?.no_text] || '';
  const failed = (e, otherwise) => {
    if (e.code === 'stale_screen') { say(T.control.staleScreen); return; }
    if (e.code === 'taken') { barred = 'taken'; sync(); render(); } else if (WHY[e.code] || otherwise) say(T.control[WHY[e.code] || otherwise]);
    app.doubt(e);
  };
  const keyboard = makeTyping({
    value: () => input.value,
    put(text) { if (input.value !== text) input.value = text; },
    commit() { input.blur(); input.focus({ preventScroll: true }); },
    box,
    sender() {
      const to = index;
      return {
        to,
        send: (ops) => post(to, { type: 'typing', ops }),
        over: () => post(to, { type: 'typing_end' }), // a window on the computer can have the instance's IME again
      };
    },
    failed: (e) => failed(e, 'unsent'),
    lost: () => say(T.control.unsent),
  });
  input.addEventListener('compositionstart', keyboard.start);
  input.addEventListener('compositionend', keyboard.end);
  input.addEventListener('input', keyboard.input);
  const KEYS = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down', Home: 'line_start', End: 'line_end', Delete: 'delete' };
  input.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape') act('hide');
    if (ev.key === 'Enter') ev.preventDefault();
    if (!keyboard.mine(ev) || ev.ctrlKey || ev.altKey || ev.metaKey) return;
    if (ev.key === 'Enter') keyboard.submit();
    if (!KEYS[ev.key]) return;
    ev.preventDefault();
    keyboard.key(KEYS[ev.key]);
  });
  type.addEventListener('submit', (ev) => { ev.preventDefault(); keyboard.submit(); });
  let leaving = 0;
  let begun = false; // the field stands ready: commit() takes the focus away and gives it back, which is no new beginning
  const rested = () => { typing = begun = false; keyboard.done(); stood(); render(); };
  input.addEventListener('focus', () => {
    clearTimeout(leaving);
    if (!begun) { begun = true; keyboard.begin(); }
    if (!typing) { typing = true; render(); }
  });
  // a moment later: finishing a word takes the focus away and gives it back
  input.addEventListener('blur', () => { leaving = setTimeout(rested, 60); });
  // putAway: also when the browser gave the field no focus, for then there is none to lose
  const putAway = () => { if (document.activeElement === input) input.blur(); else if (typing) rested(); };
  // a button takes no focus from the field, so the keyboard stays
  el.addEventListener('mousedown', (ev) => { if (typing && ev.target.closest('button')) ev.preventDefault(); });

  // ---- a finger on the picture
  const onPage = (ev) => { const r = el.getBoundingClientRect(); return toPage({ x: ev.clientX - r.left, y: ev.clientY - r.top }, G.turned, r.width); };
  const frame = () => {
    const g = G;
    const r = el.getBoundingClientRect();
    return (ev) => toPicture(toPage({ x: ev.clientX - r.left, y: ev.clientY - r.top }, g.turned, r.width), g);
  };
  const finger = makeFinger(frame);
  const at = (v) => Math.round(v * 1e4) / 1e4;
  let places = new Map(); // pointer -> how its place on the picture is found: a page that is laid out anew under a finger does not move it
  stage.addEventListener('pointerdown', (ev) => {
    if (ev.button || ev.target.closest('button') || kindOf(cur())) return;
    ev.preventDefault();
    if (!app.S.control) { say(T.control.viewOnly); return; }
    if (!layout) { say(layout === null ? T.control.oldScreen : T.control.waitingRotation); return; }
    if (cur().touch) {
      const place = frame();
      const p = place(ev);
      if (tag.to !== index || tag.layout !== layout) tag = { to: index, layout };
      if (!p.inside || !fingers.down(ev.pointerId, at(p.x), at(p.y), tag)) return;
      places.set(ev.pointerId, place);
    } else if (!finger.down(ev)) return;
    try { stage.setPointerCapture(ev.pointerId); } catch { /* it is gone already */ }
    if (flying) { flying = false; render(); }
    trails.down(ev.pointerId, frame()(ev));
  });
  stage.addEventListener('pointermove', (ev) => {
    if (!ev.buttons || !G) return;
    trails.move(ev.pointerId, frame()(ev));
    if (fingers.has(ev.pointerId)) {
      const p = places.get(ev.pointerId)(ev);
      fingers.move(ev.pointerId, at(p.x), at(p.y));
    } else finger.move(ev);
  });
  // the keyboard goes when the finger is lifted: the picture grows then, and must not do so under the finger
  const lifted = (ev) => { trails.up(ev.pointerId); if (typing) putAway(); };
  stage.addEventListener('pointerup', (ev) => {
    const gesture = finger.up(ev);
    fingers.up(ev.pointerId);
    places.delete(ev.pointerId);
    const seen = layout;
    lifted(ev);
    if (canFull) laid();
    if (gesture && seen) send({ ...gesture, layout: seen }).catch((e) => failed(e));
  });
  // the system took the finger over (its own back gesture): nothing has been sent, and nothing is
  stage.addEventListener('pointercancel', (ev) => { finger.cancel(ev); fingers.up(ev.pointerId); places.delete(ev.pointerId); lifted(ev); });
  // no zoom and no scrolling of the page while an instance is controlled
  el.addEventListener('touchmove', (ev) => { if (ev.cancelable && !ev.target.closest('.m-ths, .m-draw')) ev.preventDefault(); }, { passive: false });
  el.addEventListener('gesturestart', (ev) => ev.preventDefault());
  el.addEventListener('dblclick', (ev) => ev.preventDefault());

  // ---- what stands over the picture; '' is nothing
  function kindOf(c) {
    if (!c) return 'off';
    if (app.link.state === 'retry' || app.link.state === 'lost') return app.link.state;
    if (c.state === 'grace' || c.state === 'stop') return 'bye';
    if (c.state === 'boot' || c.state === 'create') return 'boot';
    if (c.state !== 'on') return 'off';
    if (barred) return barred;
    // the events come, so the computer is there: what fails is the picture
    if (link.state === 'lost' || (link.state === 'retry' && blind)) return 'blind';
    return link.state === 'retry' ? 'retry' : '';
  }
  function showState(kind, c) {
    const slow = app.link.slow || link.slow;
    const again = () => button('m-main', 'relink', '', T.act.relink);
    const progress = () => h('div', { class: 'm-prog' });
    const note = T.note[c.state];
    fill(state, [kind, c.state, slow, app.S.control].join(), () => ({
      retry: () => [h('b', { text: T.link.again }), h('div', { class: 'm-bar' }, h('i', null, h('u', { class: 'roam' }))), slow && again()],
      lost: () => [h('b', { text: T.link.lost }), h('p', { text: T.link.lostNote }), again()],
      blind: () => [h('b', { text: T.link.blind }), h('p', { text: T.link.blindNote }), again()],
      // a phone that can only view takes nobody's place: it asks whether the other one has gone
      taken: () => [h('b', { text: T.link.taken }), button('m-main', 'take', '', app.S.control ? T.act.take : T.act.relink)],
      full: () => [h('b', { text: T.link.full }), h('p', { text: T.link.fullNote }), button('m-main', 'take', '', T.act.relink)],
      bye: () => [progress(), c.state === 'grace' && app.S.control && button('m-main', 'cancel', 'x', T.act.cancel)],
      boot: () => [h('span', { class: 'm-sun' }), progress()],
      off: () => (note ? [h('b', { text: T.st[c.state] }), h('p', { text: note })] : [
        h('button', { class: 'm-sun', type: 'button', 'data-a': 'start', 'aria-label': T.act.boot, disabled: !app.S.control }, h('span', null, icon(c.state === 'fail' ? 'alert' : 'power'))),
        h('b', { text: T.st[c.state] }), c.state === 'fail' && app.S.control && button('m-main', 'start', 'power', T.act.reboot)]),
    })[kind]?.());
    const bar = state.querySelector('.m-prog');
    if (bar) showProgress(bar, progressOf(c), true);
  }

  function showStrip(box) {
    const cards = app.ordered();
    fill(box, cards.map((c) => c.index + c.title).join('|'), () => {
      const made = cards.map((c) => {
        const canvas = h('canvas');
        const m = landscape(c.index);
        return { index: c.index, canvas, land: m, el: h('button', { class: 'm-th', type: 'button', 'data-a': 'go:' + c.index }, h('span', null, m.el, canvas), h('b', { text: c.title })) };
      });
      rows.set(box, made);
      thumbs.again();
      return made.map((r) => r.el);
    });
    const list = rows.get(box) || [];
    list.forEach((r, i) => {
      const c = cards[i];
      if (c.state !== 'on') r.pictured = false;
      attr(r.el, 'data-pictured', !!r.pictured);
      r.el.setAttribute('aria-current', String(c.index === index));
      r.land.light(c.state === 'boot' ? c.progress?.share || 0.02 : 0);
    });
    // the present one comes into sight when it changes
    if (box.clientWidth && box.dataset.at !== String(index)) {
      box.dataset.at = index;
      const r = list.find((q) => q.index === index)?.el;
      if (r) box.scrollLeft = r.offsetLeft - (box.clientWidth - r.offsetWidth) / 2;
    }
  }

  function render() {
    const c = cur();
    if (!c || (app.S.view !== 'control' && !el.classList.contains('leave'))) return;
    const { W, H, whole } = app.size();
    // how the phone is held: by its height without the keyboard, which leaves less than the width and goes some time after
    // the field has lost the focus
    const now = W > whole;
    if (now !== lying && G) turned = false; // the phone was turned: the picture need not be any more
    lying = now;
    const ratio = size ? size.w / size.h : c.portrait ? 9 / 16 : 16 / 9;
    const previous = G;
    G = arrange({ W, H, lying, insets: app.insets(), turned: turned && !typing, typing, ratio, notch: notch() });
    if (previous && ['turned', 'x', 'y', 'w', 'h'].some((k) => previous[k] !== G[k])) {
      finger.reset();
      trails.clear();
    }
    attr(el, 'data-theme', G.land ? 'dark' : null);
    attr(el, 'data-land', G.land);
    attr(el, 'data-ro', !app.S.control);
    for (const why of rotor.querySelectorAll('.m-ro span')) setText(why, app.S.away ? T.control.viewOnlyFar : T.control.viewOnlyNote);
    attr(el, 'data-draw', drawn);
    rotor.dataset.mode = G.mode;
    for (const [k, v] of Object.entries({ land: G.land, flip: G.flip, tall: G.tall, typing })) attr(rotor, 'data-' + k, v);
    attr(type, 'data-has', typing);
    const vars = {
      '--sat': G.ins.t, '--sar': G.ins.r, '--sab': typing ? 0 : G.ins.b, '--sal': G.ins.l, '--sx': G.x, '--sy': G.y, '--sw': G.w, '--sh': G.h, '--sb': G.y + G.h,
      '--kg': clamp((G.H - 250) / 5, 8, 28), '--th': G.land ? clamp(G.H - 262, 56, 104) : clamp(G.H - G.y - G.h - 400, 62, G.W > 600 ? 150 : 122),
    };
    for (const [k, v] of Object.entries(vars)) rotor.style.setProperty(k, px(v));
    rotor.style.width = px(G.W);
    rotor.style.height = px(G.H);
    rotor.style.transform = G.turned ? `translateX(${W}px) rotate(90deg)` : '';
    attr(stage, 'data-sm', G.h < 170);
    setText(title, c.title);

    fill(land, String(index), () => { mountain = landscape(index); return mountain.el; });
    mountain.light(c.state === 'boot' ? c.progress?.share || 0.02 : 0);
    const kind = kindOf(c);
    const up = !kind;
    attr(stage, 'data-kind', kind);
    attr(stage, 'data-bad', c.state === 'fail');
    attr(stage, 'data-pictured', !!bytes || borrowed);
    attr(stage, 'data-join', up && (!bytes || link.state === 'join'));
    showState(kind, c);

    for (const b of rotor.querySelectorAll('[data-a^="key:"], [data-a="keyboard"], [data-a="stop"]')) if (b !== type) b.disabled = !up || !app.S.control;
    const mute = !!noText();
    for (const b of [...rotor.querySelectorAll('button[data-a="keyboard"]'), type]) attr(b, 'aria-disabled', mute ? 'true' : null);
    attr(type, 'data-a', mute ? 'keyboard' : null);
    if (!typing) input.disabled = mute; // the keyboard goes first (changed)
    for (const b of rotor.querySelectorAll('[data-a="shot"]')) b.disabled = !bytes || !up;
    const wide = fullOn || (PHONE && turned);
    for (const b of rotor.querySelectorAll('[data-a="full"]')) fill(b, String(wide), () => [icon(wide ? 'shrink' : 'full'), h('span', { text: wide ? T.act.fullOff : T.act.full })]);
    hand.dataset.side = fly.dataset.side = grip.side;
    hand.style.top = px(clamp(grip.y * G.H, 60, G.H - 60));
    const six = clamp((G.H - 46) / 6, 40, 54); // all six buttons fit, however low the page is
    fly.style.setProperty('--fb', px(six));
    fly.style.top = px(clamp(grip.y * G.H, six * 3 + 20, Math.max(six * 3 + 20, G.H - six * 3 - 20)));
    attr(fly, 'data-on', flying && G.mode === 'grip');
    if (G.mode === 'port') showStrip(strip);
    if (drawn) showStrip(strip2);
    drawer.inert = !drawn;
    for (const b of drawer.querySelectorAll('[role="radio"]')) b.setAttribute('aria-checked', String(b.dataset.a === 'q:' + quality));
    showNet(up);
  }

  // the line at the foot of the drawer: what is really coming
  function showNet(up) {
    if (!drawn) return;
    const now = performance.now();
    frames = frames.filter((at) => now - at < 2000);
    const parts = up && size ? [delay && T.control.delay(delay), T.control.fps(Math.round(frames.length / 2)), Math.min(size.w, size.h) + 'p'].filter(Boolean) : [];
    fill(net, parts.join('|'), () => parts.flatMap((p, i) => [i > 0 && h('i'), h('span', { text: p })]));
  }

  // which side the camera is on: an iPhone that lies keeps the same room free on both, so only its angle tells
  function notch() {
    if (!PHONE || !lying) return null;
    return (window.orientation ?? screen.orientation?.angle) === 90 ? 'l' : 'r';
  }

  function say(text, name) {
    fill(chip, text, () => [name && icon(name), document.createTextNode(text)]);
    attr(chip, 'data-on', true);
    clearTimeout(chipT);
    chipT = setTimeout(() => attr(chip, 'data-on', false), text.length > 30 ? 4500 : text.length > 14 ? 2600 : 1500);
  }
  // the grip fades when it is not used
  function wake() {
    hand.removeAttribute('data-dim');
    clearTimeout(dimT);
    dimT = setTimeout(() => { if (!flying) hand.setAttribute('data-dim', ''); }, 3000);
  }

  // ---- buttons
  async function toggleFull() {
    drawn = false;
    if (fullOn || (PHONE && turned)) {
      declined = lies();
      fullOn = byItself = turned = false;
      if (document.fullscreenElement) await document.exitFullscreen().catch(() => {});
      render();
      return;
    }
    if (!canFull) { // an iPhone: how to get there, and after that the picture as large as the page
      if (guided() && !lying && !G.tall) turned = true;
      else showGuide(true);
      render();
      return;
    }
    if (!await goFull()) return;
    // needs full screen, and not every browser has it: then the page turns itself
    try { await screen.orientation.lock(G.tall ? 'portrait' : 'landscape'); } catch { if (app.size().W < app.size().H && !G.tall) turned = true; }
    render();
  }
  // goFull asks before it waits for anything: the browser takes it only while it deals with a tap, or with the phone being
  // turned
  async function goFull() {
    try { await document.documentElement.requestFullscreen({ navigationUI: 'hide' }); } catch { return false; }
    fullOn = app.S.view === 'control';
    if (!fullOn) document.exitFullscreen().catch(() => {}); // the page was left meanwhile
    return fullOn;
  }
  const lies = () => (screen.orientation?.type ? screen.orientation.type.startsWith('landscape') : Math.abs(window.orientation || 0) === 90);
  // a tablet and a computer lie all the time, that says nothing
  const handheld = () => PHONE || (matchMedia('(pointer: coarse)').matches && Math.min(screen.width, screen.height) < 600);
  // laid: the phone lies on its side, so the address bar goes. It is not locked that way: turned back, it is as before.
  async function laid() {
    if (!lies() || app.S.view !== 'control' || typing || standalone || !handheld()) return;
    if (!canFull) { if (PHONE && !guided()) showGuide(true); return; } // it cannot: say once how it can
    if (declined || document.fullscreenElement) return;
    byItself = await goFull();
    if (!byItself) return;
    stood();
    render();
  }
  function stood() {
    if (lies()) return;
    declined = false;
    if (!byItself || typing) return;
    fullOn = byItself = false;
    document.exitFullscreen().catch(() => {});
    render();
  }
  const tilted = () => { if (lies()) laid(); else stood(); };
  if (screen.orientation?.addEventListener) screen.orientation.addEventListener('change', tilted);
  else addEventListener('orientationchange', tilted);
  const guided = () => { try { return localStorage.getItem('modavd.phone.guide') === '1'; } catch { return false; } };
  function showGuide(on) {
    guide.hidden = !on;
    if (!on) return;
    guide.querySelector('button').focus();
    try { localStorage.setItem('modavd.phone.guide', '1'); } catch { /* it is shown again */ }
  }
  document.addEventListener('fullscreenchange', () => { if (!document.fullscreenElement && fullOn) { declined = lies(); fullOn = byItself = turned = false; render(); } });

  // the picture as it came, into the phone's downloads
  function shot() {
    drawn = false;
    render();
    if (!bytes) return;
    const url = URL.createObjectURL(new Blob([bytes], { type: 'image/jpeg' }));
    const d = new Date();
    const two = (n) => String(n).padStart(2, '0');
    const name = cur().title.replace(/[\\/:*?"<>|\s]+/g, '-');
    const a = h('a', { href: url, download: `ModAVD-${name}-${d.getFullYear()}${two(d.getMonth() + 1)}${two(d.getDate())}-${two(d.getHours())}${two(d.getMinutes())}${two(d.getSeconds())}.jpg`, hidden: true });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 60000);
    stage.classList.remove('flash');
    void stage.offsetWidth;
    stage.classList.add('flash');
    say(T.control.shot, 'check');
  }

  function act(name, arg) {
    wake();
    switch (name) {
      case 'exit': leave(); return;
      case 'go': go(Number(arg)); return;
      case 'more': drawn = !drawn; flying = false; if (drawn) { thumbs.again(); ping(); } break;
      case 'fly': flying = !flying; break;
      case 'key': navigator.vibrate?.(8); if (begun) keyboard.reset(); send({ type: 'key', key: arg }).catch((e) => failed(e)); return;
      case 'q': quality = arg; auto = makeAuto(); sync(); break;
      // iOS brings the keyboard only when a field that is shown gets the focus inside the tap itself: render shows it, and
      // nothing here may wait
      case 'keyboard':
        drawn = flying = false;
        if (noText()) { render(); say(T.control[noText()]); return; }
        typing = true;
        render();
        input.focus({ preventScroll: true });
        return;
      case 'hide': putAway(); return;
      case 'send': keyboard.submit(); return;
      case 'turn': turned = !turned; drawn = false; break;
      case 'shot': shot(); return;
      case 'full': toggleFull(); return;
      case 'stop': drawn = false; mine = index; app.act(index, 'stop'); break;
      case 'cancel': mine = -1; app.act(index, 'cancel'); break;
      case 'start': app.act(index, 'start'); break;
      case 'relink': blind = false; app.relink(); link.now(true); break;
      case 'take': take = barred === 'taken' && app.S.control; barred = ''; sync(); break;
      default: return;
    }
    render();
  }
  let eat = false;
  rotor.addEventListener('click', (ev) => {
    if (eat) { eat = false; return; }
    const target = ev.target.closest('[data-a]');
    if (!target || target.disabled) return;
    const [name, arg] = target.dataset.a.split(':');
    act(name, arg);
  });
  guide.addEventListener('click', (ev) => {
    if (!ev.target.closest('[data-a="got"]')) return;
    showGuide(false);
    if (!lying && !G.tall) turned = true;
    render();
  });
  el.addEventListener('keydown', (ev) => { if (ev.key === 'Escape' && ev.target !== input) { if (drawn) act('more'); else leave(); } });

  // the drawer is pulled down by its handle, the grip is moved along the edges
  pull.addEventListener('pointerdown', (ev) => {
    const from = onPage(ev).y;
    let d = 0;
    pull.setPointerCapture(ev.pointerId);
    pull.onpointermove = (e) => { d = Math.max(0, onPage(e).y - from); drawer.style.setProperty('--d', d + 'px'); };
    pull.onpointerup = pull.onpointercancel = () => {
      pull.onpointermove = pull.onpointerup = pull.onpointercancel = null;
      drawer.style.removeProperty('--d');
      if (d > 60 || d < 4) act('more');
    };
  });
  hand.addEventListener('pointerdown', (ev) => {
    const from = onPage(ev);
    let moved = false;
    hand.setPointerCapture(ev.pointerId);
    wake();
    hand.onpointermove = (e) => {
      const p = onPage(e);
      if (!moved && Math.hypot(p.x - from.x, p.y - from.y) < 8) return;
      moved = true;
      flying = false;
      grip = { side: p.x > G.W / 2 ? 'r' : 'l', y: p.y / G.H };
      render();
    };
    hand.onpointerup = hand.onpointercancel = () => { hand.onpointermove = null; if (moved) { eat = true; setTimeout(() => { eat = false; }, 0); } };
  });

  // ---- in, out, and to another instance
  // what the card showed stands in until the first picture comes
  function preview() {
    const from = app.canvasOf(index) || rows.get(strip)?.find((r) => r.index === index && r.pictured)?.canvas;
    borrowed = !!from && cur()?.state === 'on';
    if (borrowed) drawInto(live, from);
  }
  function between(a, b, back) {
    const steps = [{ transform: `translate(${a.x - b.x}px, ${a.y - b.y}px) scale(${a.width / b.w}, ${a.height / b.h})`, borderRadius: '16px' }, { transform: 'none', borderRadius: '0px' }];
    return stage.animate(back ? steps.reverse() : steps, { duration: back ? 300 : 380, easing: EASE, fill: back ? 'forwards' : 'none' });
  }
  function begin(to) {
    if (begun) keyboard.done(); // what was typed belongs to the one before
    fingers.cancel();
    tag = { to: -1, layout: '' };
    index = to;
    if (begun) keyboard.begin();
    barred = '';
    take = blind = false;
    wanted = '';
    link.stop();
    forget();
    auto = makeAuto();
    trails.clear();
    preview();
  }
  function enter(to) {
    const from = app.boxOf(to);
    drawn = flying = typing = turned = false;
    G = null;
    mine = -1;
    begin(to);
    if (from) { el.classList.add('come'); document.documentElement.dataset.flight = ''; }
    sync();
    render();
    if (from) between(from, G).finished.catch(() => {}).then(() => { el.classList.remove('come'); delete document.documentElement.dataset.flight; });
    if (G.land) say(app.S.control ? cur().title : T.control.viewOnly);
    wake();
    laid();
  }
  // leave: back to the cards; the picture shrinks into its card
  function leave() {
    if (app.S.view !== 'control') return;
    input.blur();
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
    const was = G;
    const fly2 = cur() && was && !was.turned && !fullOn;
    drawn = flying = typing = turned = fullOn = byItself = false;
    guide.hidden = true;
    trails.clear();
    attr(chip, 'data-on', false);
    if (fly2) el.classList.add('leave');
    app.closed();
    sync();
    if (!fly2) return;
    render();
    const to = app.boxOf(index) || { x: was.x, y: was.y + 60, width: was.w, height: was.h };
    const run = between(to, was, true);
    run.finished.catch(() => {}).then(() => { el.classList.remove('leave'); run.cancel(); });
  }
  function go(to) {
    drawn = false;
    const list = app.ordered().map((c) => c.index);
    if (to === index || !list.includes(to)) { render(); return; }
    const way = list.indexOf(to) > list.indexOf(index) ? 1 : -1;
    const ghost = h('div', { class: 'm-layer ghost' });
    if (bytes) { const copy = h('canvas', { class: 'm-live' }); drawInto(copy, live); ghost.append(copy); } else ghost.append(h('div', { class: 'm-land' }, landscape(index).el));
    begin(to);
    if (typing && noText()) putAway();
    sync();
    render();
    view.append(ghost);
    const how = { duration: 340, easing: EASE };
    layer.animate([{ transform: `translateX(${way * 100}%)` }, { transform: 'none' }], how);
    ghost.animate([{ transform: 'none' }, { transform: `translateX(${-way * 100}%)` }], how).finished.catch(() => {}).then(() => ghost.remove());
    if (G.land) say(cur().title);
  }

  // ---- the strip's pictures, and the delay while it is looked at
  const thumbs = makeThumbs({
    wanted() {
      const box = drawn ? strip2 : strip;
      if (app.S.view !== 'control' || document.hidden || !app.linked() || !box.clientWidth) return [];
      const running = new Set(app.cards().filter((c) => c.state === 'on').map((c) => c.index));
      return (rows.get(box) || []).filter((r) => {
        const x = r.el.offsetLeft - box.scrollLeft;
        return running.has(r.index) && r.index !== index && x < box.clientWidth && x + r.el.offsetWidth > 0;
      }).map((r) => ({ index: r.index, edge: 320, every: 5000, draw(picture) { drawInto(r.canvas, picture); r.pictured = true; attr(r.el, 'data-pictured', true); } }));
    },
    failed: app.doubt,
  });
  let pinged = 0;
  let copied = -1;
  async function ping() {
    pinged = performance.now();
    const from = pinged;
    if (await app.check()) { delay = Math.max(1, Math.round(performance.now() - from)); render(); }
  }

  return {
    el, guide, render, enter, leave, sync, say,
    get index() { return index; },
    // the events said something new
    changed() {
      const c = cur();
      if (app.S.view !== 'control') return;
      if (!c) { leave(); return; } // it was deleted on the computer
      if (c.state === 'stop' && mine === index) { mine = -1; leave(); return; } // shut down from here: the picture is of no more use
      if (typing && noText()) { putAway(); say(T.control[noText()]); } // a window was opened on the computer
      if (!RUNNING.has(c.state)) { forget(); borrowed = false; }
      sync();
      render();
    },
    // awake: the page is in front again, or the computer answers again
    awake() { sync(); if (link.state === 'retry' || link.state === 'lost') link.now(); },
    // the keyboard went away without the field losing the focus (Android's back)
    keyboardGone() { if (typing) putAway(); },
    back() { if (!guide.hidden) { showGuide(false); return true; } if (drawn) { act('more'); return true; } return false; },
    tick() {
      thumbs.tick();
      if (app.S.view !== 'control' || document.hidden) return;
      // the present instance's own small picture comes from the large one
      const row = bytes && !link.slow && shown !== copied && rows.get(drawn ? strip2 : strip)?.find((r) => r.index === index);
      if (row) { copied = shown; drawInto(row.canvas, live); row.pictured = true; attr(row.el, 'data-pictured', true); }
      if (!drawn) return;
      if (performance.now() - pinged > 3000 && app.linked()) ping();
      showNet(!kindOf(cur()));
    },
  };
}
