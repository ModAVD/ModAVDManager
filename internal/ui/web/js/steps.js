// A job's progress in steps: which step it is in, how far, how long still, and the bar with one segment per step.
//
// A boot goes by the server's share (done of total): its step names can come out of order (vulkan_fix), the share never
// goes back. Creating and freeing space go by the step's name, because their shares move with the times of earlier runs;
// there the step never goes back either (a classic instance boots several times while it is created).

import { T } from './copy.js';
import { S } from './store.js';
import { h } from './dom.js';

// at: where the step ends, of 1; grow: how wide its segment is drawn (the share when left out)
const PLANS = {
  start: { steps: [{ text: T.step.boot1, at: 0.1 }, { text: T.step.boot2, at: 0.61 }, { text: T.step.boot3, at: 1 }] },
  create: {
    steps: [{ text: T.step.new1, at: 0.04, grow: 12 }, { text: T.step.new2, at: 0.76, grow: 50 }, { text: T.step.new3, at: 0.88, grow: 22 }, { text: T.step.new4, at: 1, grow: 16 }],
    names: { queued: 0, create: 0, launch: 1, boot: 1, create_stop: 3, done: 3 }, other: 2, texts: { queued: T.step.wait },
  },
  // the file goes to the server first; the task begins when it is there
  install: { steps: [{ text: T.step.send, at: 0.5 }, { text: T.step.setup, at: 1 }], names: { install: 1, done: 1 }, other: 1 },
  // several games are copied and installed in turn, so there is one segment and only its words change
  'import-game': { steps: [{ text: '', at: 1 }], texts: { precheck: T.step.prep, start: T.step.prep, estimate: T.step.prep, copy: T.step.copy, install: T.step.install } },
  'import-instance': { steps: [{ text: '', at: 1 }], texts: { archive: T.step.data, archive_rebuild: T.step.rebuild } },
  components: { steps: [{ text: T.step.get, at: 0.9 }, { text: T.step.verify, at: 0.97 }, { text: T.step.unzip, at: 1 }], names: { downloading: 0, verifying: 1, extracting: 2, done: 2 }, other: 0 },
  update: { steps: [{ text: T.step.get, at: 0.8 }, { text: T.step.unzip, at: 0.92 }, { text: T.step.replace, at: 1 }], names: { downloading: 0, extracting: 1, installing: 2, stopping: 2, handoff: 2, done: 2 }, other: 0 },
  'disk-reclaim': {
    steps: [{ text: T.step.trim, at: 0.35 }, { text: T.step.pack, at: 0.9 }, { text: T.step.last, at: 1 }],
    names: { reclaim: 0, reclaim_boot: 0, reclaim_trim: 0, reclaim_wait: 0, reclaim_stop: 1, reclaim_compact: 1, reclaim_restart: 2, done: 2 }, other: 0,
  },
  clone: {
    steps: [{ text: T.step.data, at: 0.99, grow: 92 }, { text: T.step.last, at: 1, grow: 8 }],
    texts: { hash: T.step.hash, store: T.step.shared, layer: T.step.layer, compare: T.step.compare },
  },
};
const PLAIN = { steps: [{ text: '', at: 1 }] };

const clamp = (x) => Math.max(0, Math.min(1, x));
export const needText = (seconds) => (seconds > 90 ? T.time.needMin(Math.ceil(seconds / 60)) : T.time.needSec(Math.max(1, Math.ceil(seconds))));
export const leftText = (seconds) => (seconds > 90 ? T.time.min(Math.ceil(seconds / 60)) : T.time.sec(Math.max(1, Math.ceil(seconds))));

// Settings, History and the status line offer the same action for a manager job.
export function rootProgress(job) {
  const p = job.progress;
  if (job.kind === 'update' && (p?.step === 'canceling' || (p?.step === 'downloading' && S.cancelingUpdate === job.id))) {
    return { progress: { ...progressOf(''), text: T.step.canceling }, canCancel: false };
  }
  const progress = progressOf(job.kind, { share: p && p.done > 0 && p.total ? p.done / p.total : null, name: p?.step || '', left: p?.remaining || null });
  return { progress, canCancel: job.kind !== 'update' || p?.step === 'downloading' };
}

// progressOf: kind, a job's kind; share 0–1, or null when nothing says how far it is; name, the server's step; left,
// seconds still; from, the step this job had reached before.
// The answer: {at (the step), share, text, percent, left, steps (their names),
// fills (one 0–1 per segment), grows, roam}.
export function progressOf(kind, { share = null, name = '', left = null, from = 0 } = {}) {
  const plan = PLANS[kind] || PLAIN;
  const { steps, names } = plan;
  const download = kind === 'update' && name === 'downloading';
  let at = share == null ? 0 : steps.findIndex((s) => share < s.at);
  if (at < 0) at = steps.length - 1;
  if (names && name) {
    at = Math.max(from, name in names ? names[name] : plan.other);
    // the share is a guess from earlier runs and the step is not: 95% while the first of four steps is on helps nobody
    if (share != null && !download) share = Math.min(share, steps[at].at);
  }
  const start = at ? steps[at - 1].at : 0;
  const inside = share == null ? 0 : download ? clamp(share) : clamp((share - start) / (steps[at].at - start));
  return {
    at,
    share,
    text: plan.texts?.[name] || steps[at].text,
    percent: share == null ? '' : download && share > 0 && share < 0.01 ? '<1%' : Math.floor(clamp(share) * 100 + 1e-9) + '%',
    left: left > 0 ? leftText(left) : '',
    steps: steps.map((s) => s.text),
    fills: steps.map((_, i) => (i < at ? 1 : i > at ? 0 : inside)),
    grows: steps.map((s, i) => s.grow || Math.round((s.at - (i ? steps[i - 1].at : 0)) * 100)),
    roam: share == null,
  };
}

// stepsBar: {el, show(progress)}. The segments are kept while their number stays, so a fill moves instead of jumping.
export function stepsBar(cls = '') {
  const el = h('div', { class: ('steps ' + cls).trim(), 'aria-hidden': 'true' });
  let fills = [];
  return {
    el,
    show(p) {
      const count = p.roam ? 1 : p.fills.length;
      if (fills.length !== count) {
        fills = Array.from({ length: count }, () => h('u'));
        el.replaceChildren(...fills.map((fill) => h('i', null, fill)));
      }
      el.classList.toggle('roam', p.roam);
      el.classList.toggle('drain', !!p.drain);
      fills.forEach((fill, i) => {
        fill.style.width = p.roam ? '' : (p.fills[i] * 100).toFixed(1) + '%';
        fill.parentNode.style.flexGrow = p.roam ? '1' : String(p.grows[i]);
      });
    },
  };
}
