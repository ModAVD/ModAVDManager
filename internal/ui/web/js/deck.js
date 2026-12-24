// The row of apps at the bottom of a large card: a click opens one in the instance, the last place is 添加, whose menu says
// which ones are here. grid.js gives the row its height (tile.deck). A high one has the names under the icons, a low one
// beside them; what does not fit is left out.

import { T } from './copy.js';
import { h, icon, btn, keyed, setText, attr, hide } from './dom.js';
import { viewState } from './cardlook.js';
import { appIcon, appsOf, cardApps, needApps, readApps, toggleApp } from './apps.js';
import * as A from './actions.js';
import { apkItem } from './inst-rows.js';
import * as ui from './ui.js';

const HIGH = 88; // from here on the names are under the icons
const PLACE = { high: 88, low: 116 }; // the width of one place

export function makeDeck(c) {
  const menu = () => openApps(c);
  c.apps = new Map(); // package -> its button
  c.add = btn('deck-app deck-add', [h('span', { class: 'app-ic', 'aria-hidden': 'true' }, icon('plus')), h('span', { text: T.act.add })], menu, {
    'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-describedby': `card-t-${c.i}`,
    onkeydown: (e) => { if (e.key === 'ArrowDown') { e.preventDefault(); menu(); } } });
  return h('div', { class: 'deck', hidden: true }, c.add);
}

// updateDeck: can is appsLook's answer; without one the picture has the room and the card keeps its height
export function updateDeck(c, can) {
  const height = c.tile?.deck || 0;
  hide(c.deck, !height || !can);
  if (c.deck.hidden) return;
  needApps(c.inst);
  const look = height >= HIGH ? 'high' : 'low';
  c.deck.dataset.look = look;
  c.deck.style.height = height.toFixed(1) + 'px';
  c.places = Math.max(1, Math.floor((c.tile.w - 18) / PLACE[look]) - 1);
  keyed(c.deck, c.apps, cardApps(c.i).slice(0, c.places), (app) => app.package, (app) => makeApp(c, app.package), (x, app) => {
    const face = [app.name, app.icon].join('\n');
    if (x.face !== face) {
      x.face = face;
      const old = x.icon;
      old.replaceWith(x.icon = appIcon(app));
      setText(x.name, app.name);
    }
    attr(x.el, 'title', [app.name, can.why].filter(Boolean).join('\n'));
    attr(x.el, 'aria-disabled', can.act ? null : 'true');
    attr(x.el, 'aria-busy', A.isOpening(c.i, app.package) ? 'true' : null);
  });
  if (c.add.getAttribute('aria-expanded') === 'true' && c.menuFace !== menuFace(c)) ui.refreshMenu(c.add, menuItems(c));
}

function makeApp(c, pkg) {
  const x = { icon: h('span'), name: h('span') };
  x.el = btn('deck-app', [x.icon, x.name], () => { if (x.el.getAttribute('aria-disabled') !== 'true') void A.openApp(c.i, pkg); }, { 'aria-describedby': `card-t-${c.i}` });
  return x;
}

// the menu of 添加. It shows what is known and has the guest asked again; it follows when there is news.
function openApps(c) {
  c.leads = new Map(); // the pictures in it: they stay when it is filled again
  ui.openMenu(c.add, menuItems(c));
  if (c.add.getAttribute('aria-expanded') === 'true') readApps(c.i); // not when the click closed it
}

// the ones that are ticked and have no place in the row
const leftOut = (c) => cardApps(c.i).slice(c.places);
// what the menu is made from, except for the ticks: they change by themselves
const menuFace = (c) => JSON.stringify([appsOf(c.i), leftOut(c).map((x) => x.package), !!apkItem(c.inst, viewState(c.inst)).disabled]);

// the user's own apps first
function menuItems(c) {
  const { i, inst } = c;
  const on = cardApps(i);
  const apps = appsOf(i);
  const left = leftOut(c);
  c.menuFace = menuFace(c);
  const entry = (app) => {
    const face = [app.package, app.name, app.icon].join('\n');
    if (!c.leads.has(face)) c.leads.set(face, appIcon(app));
    const out = left.includes(app);
    return { key: app.package, label: app.name, title: out ? app.name + '\n' + T.card.appFull : app.name, hint: out && T.card.appOut, lead: c.leads.get(face),
      checked: on.includes(app), toggle: () => toggleApp(i, app.package) };
  };
  const own = apps.filter((x) => !x.system).map(entry);
  const system = apps.filter((x) => x.system).map(entry);
  if (system.length) system[0].apart = true;
  return [apps.length > 0 && { label: T.card.apps, note: left.length > 0 && T.card.appMax(c.places), list: [...own, ...system] }, { sep: true }, apkItem(inst, viewState(inst))];
}
