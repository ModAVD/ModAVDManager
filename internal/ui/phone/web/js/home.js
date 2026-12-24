// The first page: one card per instance. A long press (or 布局 at the end) lets the cards be moved and resized.

import { T } from './copy.js';
import { h, icon, button, fill, attr, setText, px } from './dom.js';
import { landscape } from './land.js';
import { progressOf, showProgress, roam } from './steps.js';
import { RUNNING, SIZES, DEFAULT, place, orderOf, autoSizes, arranged, readLayout, writeLayout } from './layout.js';
import { makeThumbs, drawInto } from './thumbs.js';

const EDGE = 14;
const BUSY = { boot: T.st.boot, stop: T.st.stop, create: T.st.create };
const store = (() => { try { return window.localStorage; } catch { return null; } })();

// makeHome(app): app has S (cards(), control, linked, state), open(index), act(index, verb), relink()
export function makeHome(app) {
  const top = h('header', { class: 'm-top' });
  const field = h('div', { class: 'm-field' });
  const list = h('div', { class: 'm-list' }, field, button('m-arr', 'edit', 'layout', T.act.layout));
  const dock = h('div', { class: 'm-dock' });
  const none = h('div', { class: 'm-none', hidden: true }, landscape(0).el, h('p'));
  const say = h('div', { class: 'm-chip m-say', role: 'status' });
  const el = h('section', { class: 'm-home', 'aria-label': T.aria.home, tabindex: '-1' }, top, list, none, dock, say);
  const pen = document.createElement('canvas').getContext('2d');

  const tiles = new Map(); // index -> its parts
  let layout = store ? readLayout(store) : { ...DEFAULT };
  let edit = false;
  let picked = null;
  let rank = null; // the automatic order; it stays while the page is looked at, so no card runs from under a finger
  let sized = { key: '', sizes: null };
  let still = true;
  let drag = null;
  let stopDrag = null;
  let eat = false;
  let sayT = 0;

  const card = (index) => app.cards().find((c) => c.index === index);
  const width = () => field.clientWidth || el.clientWidth - EDGE * 2;
  const lines = (c, w) => {
    pen.font = `600 15px ${getComputedStyle(el).fontFamily}`;
    return pen.measureText(c.title).width > w ? 2 : 1;
  };
  const putting = (cards, sizes) => place(cards, sizes, width(), lines);
  const save = () => { if (store) writeLayout(store, layout); };

  function ordered() {
    const cards = app.cards();
    if (layout.mode === 'free') return arranged(cards, layout.order);
    if (!rank || rank.length !== cards.length || rank.some((i) => !card(i))) rank = orderOf(cards);
    return arranged(cards, rank);
  }
  function sizesNow() {
    const cards = ordered();
    if (layout.mode === 'free') return Object.fromEntries(cards.map((c) => [c.index, layout.sizes[c.index] || 'M']));
    const room = layout.mode === 'fit' ? list.clientHeight - 14 : 0;
    const key = [layout.mode, width(), room, ...cards.map((c) => c.index)].join();
    // starting or stopping one does not change the sizes at once either; they are chosen anew when the page is opened
    if (sized.key !== key) sized = { key, sizes: autoSizes(cards, width(), lines, room) };
    return sized.sizes;
  }
  const settle = () => { rank = null; sized = { key: '', sizes: null }; };
  const free = () => {
    if (layout.mode === 'free') return;
    layout = { mode: 'free', order: ordered().map((c) => c.index), sizes: { ...sizesNow() } };
  };

  function build(c) {
    const land = landscape(c.index);
    const canvas = h('canvas');
    const t = {
      land, canvas,
      sun: h('span'), title: h('h3'), state: h('p'), progress: h('div', { class: 'm-prog' }),
      power: button('', 'power'), show: button('', 'show', '', T.act.view), pictured: false,
    };
    t.screen = h('div', { class: 'm-scr', 'data-a': 'open', role: 'button', tabindex: '0' }, land.el, canvas, h('span', { class: 'm-sun' }, t.sun));
    t.el = h('article', { class: 'm-tile', 'data-index': c.index }, t.screen,
      h('div', { class: 'm-foot' }, h('div', { class: 'm-meta', 'data-a': 'open' }, t.title, t.state), h('div', { class: 'm-strip' }, t.power, t.show)),
      t.progress, h('i', { class: 'm-grip' }));
    return t;
  }

  function patch(t, c, g) {
    const { el: tile } = t;
    if (drag?.el !== tile || drag.kind !== 'move') { tile.style.left = px(g.x); tile.style.top = px(g.y); }
    tile.style.width = px(g.w);
    tile.style.height = px(g.h);
    t.size = g.size;
    attr(tile, 'data-size', g.size);
    attr(tile, 'data-state', c.state);
    tile.classList.toggle('sel', edit && picked === c.index);
    if (!RUNNING.has(c.state)) t.pictured = false;
    attr(tile, 'data-pictured', t.pictured);

    const idle = c.state === 'off' || c.state === 'fail';
    const note = T.note[c.state] || '';
    const word = T.st[c.state] || '';
    setText(t.title, c.title);
    setText(t.state, word);
    t.land.light(c.state === 'boot' ? c.progress?.share || 0.02 : 0);
    fill(t.sun, idle ? c.state : '', () => (idle ? icon(c.state === 'fail' ? 'alert' : 'power') : []));
    showProgress(t.progress, progressOf(c), g.w > 236);

    t.show.hidden = !!note;
    t.show.disabled = !app.linked() || c.state !== 'on';
    t.power.hidden = !app.S.control && !note;
    t.power.disabled = !app.linked() || !!note || c.state in BUSY;
    t.power.className = note ? 'note' : idle || c.state === 'grace' ? 'go' : '';
    const label = note || (c.state === 'grace' ? T.act.cancel : BUSY[c.state] || (c.state === 'fail' ? T.act.reboot : c.state === 'off' ? T.act.boot : T.act.stop));
    fill(t.power, label, () => [!note && !(c.state in BUSY) && icon(c.state === 'grace' ? 'x' : 'power'), h('span', { text: label })]);
    attr(t.screen, 'aria-label', c.state === 'on' ? T.aria.view(c.title) : idle && app.S.control ? T.aria.boot(c.title) : T.aria.of(c.title, word, note));
  }

  function render() {
    const cut = app.link.state === 'retry' || app.link.state === 'lost';
    const asks = app.link.state === 'lost' || (cut && app.link.slow);
    fill(top, [app.link.state, app.link.slow, app.S.control].join(), () => [
      h('img', { src: '/p/img/icon.png', alt: '' }), h('b', { text: 'ModAVD' }),
      asks ? button('m-re', 'relink', '', T.act.relink)
        : h('span', { class: 'm-link', role: 'status', 'data-k': cut ? 'wait' : 'ok' }, h('i'), cut ? T.link.again : app.S.control ? T.link.ok : T.link.view),
      cut && app.link.state !== 'lost' && roam(),
    ]);
    attr(el, 'data-edit', edit);
    attr(el, 'data-cut', cut);

    const cards = ordered();
    const g = putting(cards, sizesNow());
    const at = new Map(g.tiles.map((t) => [t.index, t]));
    field.classList.toggle('still', still);
    for (const [index, t] of tiles) if (!at.has(index)) { t.el.remove(); tiles.delete(index); }
    for (const c of cards) {
      if (!tiles.has(c.index)) { const t = build(c); tiles.set(c.index, t); field.append(t.el); }
      patch(tiles.get(c.index), c, at.get(c.index));
    }
    field.style.height = px(g.total);
    none.hidden = cards.length > 0 || (!app.S.known && app.link.state !== 'lost');
    list.hidden = !cards.length;
    fill(none.lastChild, String(app.S.known), () => (app.S.known ? document.createTextNode(T.home.none) : [h('b', { text: T.link.lost }), h('span', { text: T.link.lostNote })]));

    fill(dock, String(edit), () => (edit ? [
      h('div', { class: 'm-seg', role: 'radiogroup', 'aria-label': T.size.title }, SIZES.map((s) => h('button', { type: 'button', role: 'radio', 'data-a': 'size:' + s, text: T.size[s] }))),
      button('', 'fit', 'layout', T.act.auto), button('fill', 'done', '', T.act.done),
    ] : []));
    for (const b of dock.querySelectorAll('[role="radio"]')) b.setAttribute('aria-checked', String(b.dataset.a === 'size:' + at.get(picked)?.size));
    dock.querySelector('[data-a="fit"]')?.setAttribute('aria-pressed', String(layout.mode === 'fit'));
    if (still) { void field.offsetWidth; still = false; requestAnimationFrame(() => field.classList.remove('still')); }
  }

  const done = () => { edit = false; picked = null; };
  function act(name, arg, target) {
    const index = Number(target.closest('.m-tile')?.dataset.index);
    const c = card(index);
    switch (name) {
      case 'open':
        if (!c || !app.linked()) return;
        if (c.state === 'on') { app.open(index); return; }
        if (!app.S.control || (tiles.get(index).size === 'S' && target.matches('.m-meta')) || (c.state !== 'off' && c.state !== 'fail')) return;
        app.act(index, 'start');
        return;
      case 'show': app.open(index); return;
      case 'power': app.act(index, c.state === 'grace' ? 'cancel' : c.state === 'on' ? 'stop' : 'start'); return;
      case 'relink': app.relink(); return;
      case 'edit': edit = true; picked = ordered()[0]?.index ?? null; break;
      case 'done': done(); break;
      case 'size': if (picked == null) return; free(); layout.sizes[picked] = arg; save(); break;
      case 'fit': layout = { mode: layout.mode === 'fit' ? 'auto' : 'fit', order: null, sizes: {} }; settle(); save(); list.scrollTop = 0; break;
      default: return;
    }
    render();
  }
  el.addEventListener('click', (ev) => {
    if (eat) { eat = false; return; }
    const tile = edit && ev.target.closest('.m-tile');
    if (tile) { picked = Number(tile.dataset.index); render(); return; }
    const target = ev.target.closest('[data-a]');
    if (!target || target.disabled) return;
    const [name, arg] = target.dataset.a.split(':');
    act(name, arg, target);
  });
  el.addEventListener('keydown', (ev) => {
    if ((ev.key === 'Enter' || ev.key === ' ') && ev.target.classList.contains('m-scr')) { ev.preventDefault(); act('open', '', ev.target); }
    if (ev.key === 'Escape' && edit) { done(); render(); }
  });
  list.addEventListener('scroll', () => attr(el, 'data-scrolled', list.scrollTop > 4), { passive: true });

  // ---- a long press picks a card up; the picked one is moved by itself and resized by its corner
  field.addEventListener('pointerdown', (ev) => {
    const tile = ev.target.closest('.m-tile');
    if (!tile || ev.button || drag || stopDrag) return;
    const index = Number(tile.dataset.index);
    const grip = !!ev.target.closest('.m-grip');
    const box = { x: tile.offsetLeft, y: tile.offsetTop, w: tile.offsetWidth, h: tile.offsetHeight };
    const scrolled = list.scrollTop;
    let armed = edit && (picked === index || ev.pointerType === 'mouse');
    let on = false;
    let held = false;
    let tag = null;
    let over = null;
    let e = ev;
    let timer = 0;
    let tick = 0;
    if (!edit) {
      timer = setTimeout(() => { edit = armed = held = true; picked = index; navigator.vibrate?.(8); drag = { el: tile, kind: 'wait' }; render(); }, 420);
    } else if (armed) drag = { el: tile, kind: 'wait' };

    const start = () => {
      on = true;
      picked = index;
      free();
      drag = { el: tile, kind: grip ? 'size' : 'move' };
      tile.classList.add(grip ? 'sizing' : 'drag');
      if (grip) { tag = h('b', { class: 'm-tag' }); tile.append(tag); }
      render();
      tick = requestAnimationFrame(edge);
    };
    const step = () => {
      const dx = e.clientX - ev.clientX;
      const dy = e.clientY - ev.clientY + list.scrollTop - scrolled;
      if (grip) { // the size whose corner is nearest, the present one a little nearer than it is
        const was = layout.sizes[index] || 'M';
        let best = was;
        let near = Infinity;
        for (const s of SIZES) {
          const g = putting(ordered(), { ...layout.sizes, [index]: s }).tiles.find((q) => q.index === index);
          const d = Math.hypot(g.w - box.w - dx, g.h - box.h - dy) + (s === was ? 0 : 14);
          if (d < near) { near = d; best = s; }
        }
        tag.textContent = T.size[best];
        if (best !== was) { layout.sizes[index] = best; render(); }
        return;
      }
      tile.style.left = px(box.x + dx);
      tile.style.top = px(box.y + dy);
      const f = field.getBoundingClientRect();
      const x = e.clientX - f.left;
      const y = e.clientY - f.top;
      const hit = putting(ordered(), layout.sizes).tiles.find((q) => q.index !== index && x > q.x && x < q.x + q.w && y > q.y && y < q.y + q.h);
      if (!hit) over = null;
      else if (hit.index !== over) {
        over = hit.index;
        const order = ordered().map((c) => c.index);
        const to = order.indexOf(hit.index);
        const rest = order.filter((i) => i !== index);
        rest.splice(to, 0, index);
        layout.order = rest;
        render();
      }
    };
    // near the top or the bottom the list scrolls by itself
    const edge = () => {
      if (!on) return;
      const r = list.getBoundingClientRect();
      const a = e.clientY - r.top;
      const b = r.bottom - e.clientY;
      const v = a < 60 ? -(60 - a) / 6 : b < 90 ? (90 - b) / 6 : 0;
      if (v) { list.scrollTop += v; step(); }
      tick = requestAnimationFrame(edge);
    };
    const move = (m) => {
      if (m.pointerId !== ev.pointerId) return;
      const far = Math.hypot(m.clientX - ev.clientX, m.clientY - ev.clientY);
      if (!armed) { if (far > 8) end(m); return; }
      if (!on && far < 6) return;
      e = m;
      if (!on) start();
      step();
    };
    const end = (m) => {
      if (m && m.pointerId !== ev.pointerId) return;
      clearTimeout(timer);
      cancelAnimationFrame(tick);
      stopDrag = null;
      for (const name of ['pointerup', 'pointercancel']) removeEventListener(name, end);
      removeEventListener('pointermove', move);
      if (on) { tile.classList.remove('sizing', 'drag'); tag?.remove(); save(); }
      if (on || held) { eat = true; setTimeout(() => { eat = false; }, 50); }
      on = false;
      drag = null;
      if (edit) render();
    };
    stopDrag = end;
    addEventListener('pointermove', move);
    for (const name of ['pointerup', 'pointercancel']) addEventListener(name, end);
  });
  // the page does not scroll along while a card is held
  el.addEventListener('touchmove', (ev) => { if (drag && ev.cancelable) ev.preventDefault(); }, { passive: false });

  // ---- pictures
  const inSight = (tile) => { const y = tile.offsetTop - list.scrollTop; return y < list.clientHeight + 40 && y + tile.offsetHeight > -40; };
  const thumbs = makeThumbs({
    wanted: () => (app.S.view !== 'home' || document.hidden || !app.linked() ? [] : app.cards()
      .filter((c) => c.state === 'on' && tiles.get(c.index)?.size !== 'S' && tiles.get(c.index) && inSight(tiles.get(c.index).el))
      .map((c) => ({
        index: c.index, edge: tiles.get(c.index).size === 'L' ? 720 : 480, every: 2000,
        draw(picture) {
          const t = tiles.get(c.index);
          if (!t) return;
          drawInto(t.canvas, picture);
          if (!t.pictured) { t.pictured = true; render(); }
        },
      }))),
    failed: app.doubt,
  });

  return {
    el, render, ordered,
    tick: thumbs.tick,
    refresh: thumbs.again,
    // open: the page is shown (again): it is put in order anew
    open() { settle(); still = true; render(); },
    resized() { still = true; render(); },
    // from where the picture grows, and where it goes back to; a small card has no picture, so it is the whole card
    boxOf(index) {
      const t = tiles.get(index);
      if (!t) return null;
      const from = t.screen.offsetWidth ? t.screen : t.el;
      if (!inSight(t.el)) list.scrollTop = t.el.offsetTop - (list.clientHeight - t.el.offsetHeight) / 2;
      return from.getBoundingClientRect();
    },
    canvasOf: (index) => { const t = tiles.get(index); return t?.pictured ? t.canvas : null; },
    say(text) {
      setText(say, text);
      attr(say, 'data-on', true);
      clearTimeout(sayT);
      sayT = setTimeout(() => attr(say, 'data-on', false), 3500);
    },
  };
}
