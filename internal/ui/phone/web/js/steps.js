// How far starting, creating or shutting down is: a line of words and a bar with one segment per step, as on the desktop
// page (internal/ui/web/js/steps.js).

import { T } from './copy.js';
import { h, fill } from './dom.js';

// at: where the step ends, of 1; grow: how wide its segment is drawn
const PLANS = {
  boot: [{ step: 'boot1', at: 0.1, grow: 10 }, { step: 'boot2', at: 0.61, grow: 51 }, { step: 'boot3', at: 1, grow: 39 }],
  create: [{ step: 'new1', at: 0.04, grow: 12 }, { step: 'new2', at: 0.76, grow: 50 }, { step: 'new3', at: 0.88, grow: 22 }, { step: 'new4', at: 1, grow: 16 }],
};

const clamp = (v) => Math.max(0, Math.min(1, v));
export const leftText = (s) => (s > 90 ? T.time.min(Math.ceil(s / 60)) : T.time.sec(Math.max(1, Math.ceil(s))));

// progressOf: an item of /r/state. {text, percent, left, fills (0–1 per segment), grows, moving}, moving being a bar
// without an amount: roam, or drain for the three seconds before a shutdown (gone: how many of them are over). null:
// nothing is going on.
export function progressOf({ state, progress = {} }) {
  if (state === 'grace' || state === 'stop') {
    return { text: T.st[state], percent: '', left: '', fills: [], grows: [], moving: state === 'grace' ? 'drain' : 'roam', gone: progress?.left_s < 3 ? 3 - progress.left_s : 0 };
  }
  const plan = PLANS[state];
  if (!plan) return null;
  const share = Number.isFinite(progress?.share) ? clamp(progress.share) : null;
  let at = plan.findIndex((s) => s.step === progress?.step);
  if (at < 0) at = share == null ? 0 : Math.max(0, plan.findIndex((s) => share < s.at));
  const start = at ? plan[at - 1].at : 0;
  const inside = share == null ? 0 : clamp((share - start) / (plan[at].at - start));
  return {
    text: T.step[plan[at].step],
    percent: share == null ? '' : Math.floor(share * 100 + 1e-9) + '%',
    left: progress?.left_s > 0 ? leftText(progress.left_s) : '',
    fills: plan.map((_, i) => (i < at ? 1 : i > at ? 0 : inside)),
    grows: plan.map((s) => s.grow),
    moving: share == null ? 'roam' : '',
  };
}

export const roam = () => h('div', { class: 'm-bar' }, h('i', null, h('u', { class: 'roam' })));

// showProgress draws it into el (.m-prog); wide: there is room for the time that is left
export function showProgress(el, p, wide) {
  if (!p) { fill(el, '', () => []); return; }
  fill(el, p.moving + p.fills.length, () => [
    h('div', { class: 'm-pr' }, h('b'), h('span'), h('em')),
    p.moving ? h('div', { class: 'm-bar' }, h('i', null, h('u', { class: p.moving }))) : h('div', { class: 'm-bar' }, p.fills.map(() => h('i', null, h('u')))),
  ]);
  if (p.moving === 'drain' && !el.lastChild.dataset.from) { el.lastChild.dataset.from = p.gone; el.querySelector('u').style.animationDelay = -p.gone + 's'; }
  const [b, span, em] = el.firstChild.children;
  b.textContent = p.text;
  span.textContent = wide ? p.left : '';
  em.textContent = p.percent;
  if (!p.moving) [...el.lastChild.children].forEach((i, n) => { i.style.flexGrow = p.grows[n]; i.firstChild.style.width = (p.fills[n] * 100).toFixed(1) + '%'; });
}
