// An APK that is dropped on the card of an instance is installed there. While files are held over the page the card under them
// says what letting go does; anywhere else nothing happens, above all the browser does not open the file in place of the page.
// Dragging a card to another place (arrange.js) goes by pointer events and never carries files, so the two do not meet.

import { T } from './copy.js';
import { attr } from './dom.js';
import { noApk } from './inst-rows.js';
import { install } from './actions.js';
import { toast } from './ui.js';

// The native window on Windows does not hand dropped files on to the page (Wails v3.1.0 with WebView2CompositionHosting,
// wailsapp/wails#6566): there the page does not offer it. A browser window does.
export const canDrop = () => !document.documentElement.classList.contains('wails-window');

export function initDrop(grid) {
  let over = null; // the card that says something now
  const say = (card, why) => {
    if (over && over !== card) over.el.removeAttribute('data-drop');
    over = card;
    if (!card) return;
    attr(card.el, 'data-drop', why || T.card.drop);
    card.el.classList.toggle('is-nodrop', !!why);
  };
  // the files are not known before they are let go, only that there are some and, at times, their type
  const files = (e) => [...(e.dataTransfer?.types || [])].includes('Files');
  const other = (e) => [...e.dataTransfer.items].some((x) => /^(image|video|audio|text)\//.test(x.type));
  const mine = (e) => files(e) && !e.defaultPrevented && !e.target.closest?.('input[type="file"]'); // a page's own field takes them itself
  const cardAt = (e) => (grid.contains(e.target) && !document.querySelector('dialog[open]') ? e.target.closest('.card')?.card : null) || null;

  const hold = (e) => {
    if (!mine(e)) return say(null);
    e.preventDefault();
    const card = cardAt(e);
    const why = card && (other(e) ? T.app.notApk : noApk(card.inst));
    e.dataTransfer.dropEffect = card && !why ? 'copy' : 'none';
    return say(card, why);
  };
  document.addEventListener('dragenter', hold);
  document.addEventListener('dragover', hold);
  document.addEventListener('dragleave', (e) => { if (!e.relatedTarget) say(null); }); // out of the window, or Escape
  document.addEventListener('drop', (e) => {
    say(null);
    if (!mine(e)) return;
    e.preventDefault();
    const card = cardAt(e);
    const list = [...e.dataTransfer.files];
    if (!card || !list.length) return;
    const why = noApk(card.inst) || (list.length > 1 ? T.app.oneApk : /\.apk$/i.test(list[0].name) ? '' : T.app.notApk);
    if (why) toast({ tone: 'warn', title: why });
    else void install(card.i, list[0]);
  });
}
