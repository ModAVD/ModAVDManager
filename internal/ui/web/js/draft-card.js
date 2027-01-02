// The card of the instance that is being filled in (draft.js), among the others on the desk: the name, the memory and the
// processor, and 新建. Everything else is behind 全部选项, in the panel (pane-create.js); while that is open the card only shows
// what it will be. It is no card of cards.js: it is not picked, dragged or resized, and nothing about it is saved.

import { T } from './copy.js';
import { h, icon, btn, attr, setText } from './dom.js';
import { S, update } from './store.js';
import { put, setGuest, reveal } from './cards.js';
import { choice } from './pane-parts.js';
import { openPane, paneAt } from './pane.js';
import { DRAFT } from './desk.js';
import { groupsOf } from './levels.js';
import { landscape } from './land.js';
import { zoomOut } from './zoom.js';
import { toast } from './ui.js';
import { draft, startDraft, dropDraft, canDrop, setDraft, room, countOf, autoName, badSize, badDisplay, summary, obstacle, likeInstance, make, tendDraft } from './draft.js';

let does = {}; // {fetch, help}: the download of the components, and 组件
let home = () => null; // where the focus goes when the card is gone
let card = null;
let come = false; // 新建实例 was clicked: the card comes into view and the name can be typed

export function initDraft(ways, back) {
  does = ways;
  home = back;
  setGuest({ there: () => !!draft(), put: show });
}

const inPane = () => paneAt()?.kind === 'new';
const openAll = (field = 'name') => openPane({ kind: 'new', field });
// where the focus goes back to when the panel closes: the card is a form again
export function allOptions() {
  if (card) turn(card, false);
  return card?.all;
}
function turn(c, peek) {
  c.form.hidden = c.acts.hidden = peek;
  c.look.hidden = !peek;
}

// after every change (draft.js): what was asked for did not work, so the reason is shown
export function tend() {
  if (tendDraft()) openAll('why');
}

// 新建实例: the card is there, and the name can be typed
export function openDraft() {
  if (!S.list) return;
  if (!room().length) return void toast({ tone: 'warn', title: T.top.fullWhy });
  zoomOut({ focus: false });
  come = true;
  startDraft();
  update();
}

// ---- the two buttons, here and at the lower end of the panel: {text, off, busy, run}
export function mainButton() {
  const no = obstacle();
  const d = draft();
  if (d.busy) return { text: T.st.create, off: true, busy: true };
  if (no?.kind === 'fetch') return { text: T.act.getComp, run: () => does.fetch() };
  if (no?.kind === 'help') return { text: T.act.how, run: () => does.help() };
  const n = countOf();
  return { text: n > 1 ? T.draft.makeN(n) : T.draft.make, off: !!no, run: submit };
}
// what is in the way is written in the panel: there is room for it
async function submit() {
  if (badDisplay()) return void openAll();
  if (badSize()) return void openAll('gb');
  if (!(await make()) && draft()) openAll('why');
}
export function showMain(b, x) {
  b.x = x;
  const face = x.text + (x.busy ? '\n' : '');
  if (b.face !== face) {
    b.face = face;
    b.replaceChildren(...[x.busy && h('span', { class: 'spin' }), h('span', { text: x.text })].filter(Boolean));
  }
  attr(b, 'aria-disabled', x.off ? 'true' : null);
  attr(b, 'aria-busy', x.busy ? 'true' : null);
}
export const pressMain = (b) => { if (b.getAttribute('aria-disabled') !== 'true') void b.x.run(); };

function build() {
  const c = {};
  const id = 'draft-t';
  c.all = btn('link-btn', T.draft.all, () => openAll());
  c.name = h('input', { class: 'input', maxlength: '40', autocomplete: 'off', spellcheck: 'false', 'aria-label': T.set.name, placeholder: T.draft.name, oninput: () => setDraft('name', c.name.value) });
  c.name.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); if (!e.repeat) pressMain(c.main); } });
  const pick = (key, text) => { const part = choice(text, (value) => setDraft(key, Number(value))); part.key = key; part.label = h('label', null, h('span', { text }), part.el); return part; };
  c.picks = [pick('cpu', T.set.cpu), pick('memory_mb', T.set.mem)];
  c.two = h('div', { class: 'draft-two' }, c.picks.map((x) => x.label));
  c.sum = h('span');
  c.more = btn('draft-sum', [c.sum, icon('right')], () => openAll());
  c.form = h('div', { class: 'draft-form' }, h('div', { class: 'draft-head' }, h('h2', { id, text: T.draft.title }), c.all), c.name, c.two, c.more);
  c.cancel = btn('', T.act.cancel, () => { if (canDrop()) dropDraft(); });
  c.main = btn('is-go', null, () => pressMain(c.main));
  c.acts = h('div', { class: 'card-acts' }, c.cancel, c.main);
  c.title = h('h2', { class: 'card-title' });
  c.cfg = h('div', { class: 'card-cfg' });
  c.look = h('div', { class: 'draft-look' }, h('div', { class: 'screen' }, landscape(1).el), h('div', { class: 'card-meta' }, c.title, c.cfg));
  c.el = h('article', { class: 'card is-draft', 'aria-labelledby': id }, c.form, c.acts, c.look);
  c.el.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape' || e.defaultPrevented || e.isComposing || !canDrop()) return;
    try { if (c.el.querySelector('select:open')) return; } catch { /* as in pane.js */ }
    e.preventDefault();
    dropDraft();
  });
  return c;
}

function show(grid, tile) {
  const d = draft();
  if (!d || !tile) {
    if (!card) return;
    const had = card.el.contains(document.activeElement);
    card.el.remove();
    card = null;
    if (had) home()?.focus({ preventScroll: true });
    return;
  }
  card ||= build();
  const c = card;
  put(c.el, tile);
  if (c.el.parentElement !== grid || grid.lastElementChild !== c.el) grid.append(c.el);
  const text = summary();
  const peek = inPane();
  const main = mainButton();
  turn(c, peek);
  c.form.inert = !!d.busy;
  if (c.name.value !== d.name) c.name.value = d.name;
  c.two.hidden = !text.plain;
  c.more.hidden = text.plain;
  for (const x of c.picks) x.set(groupsOf([likeInstance()], x.key, d[x.key]), d[x.key]);
  setText(c.sum, text.text);
  attr(c.cancel, 'aria-disabled', canDrop() ? null : 'true');
  showMain(c.main, main);
  setText(c.title, d.name.trim() || T.draft.auto(autoName()));
  c.title.classList.toggle('is-blank', !d.name.trim());
  setText(c.cfg, text.text);
  attr(c.cfg, 'title', text.text);

  // it is seen when it comes, and wherever it goes while the panel is about it
  const at = [tile.x, tile.y, tile.w, tile.h, peek].join();
  if (c.at !== at && (come || peek)) reveal(DRAFT);
  c.at = at;
  if (!come) return;
  come = false;
  if (peek) requestAnimationFrame(() => openAll());
  else c.name.focus({ preventScroll: true });
}
