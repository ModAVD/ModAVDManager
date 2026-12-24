// 日志 of an instance: the end of the newest log of the emulator, or of Android's own (logcat). While it runs along, new lines
// come in at the end every three seconds. Scrolling up to read stops that, and going back to the end starts it again; what
// is selected stays while lines are added.

import { T } from './copy.js';
import { h, icon, ibtn, attr } from './dom.js';
import { api } from './api.js';
import { radios, choice, toggle } from './pane-parts.js';
import * as A from './actions.js';

const KINDS = ['emulator', 'logcat'];
const EVERY_MS = 3000;
const NEAR = 24; // px from the end that are the end
let kind = 'emulator'; // both stay for the next instance
let lines = 300;

// The panel is narrow, so of a line of logcat the date, the fractions of the second and the process are left out, and of the
// emulator's INFO the word: {tone, time, text}. The file has it all (打开日志文件夹).
const LOGCAT = /^(?:\d+-)?\d+-\d+\s+(\d+:\d+:\d+)\S*\s+(?:\S+\s+)?\d+\s+\d+\s+([VDIWEF])\s+(.*?)\s*: ?(.*)$/;
const LEVELS = { E: 'bad', F: 'bad', W: 'warn', V: 'dim', D: 'dim' };
export function lineOf(from, line) {
  if (from === 'logcat') {
    const m = LOGCAT.exec(line);
    return m ? { tone: LEVELS[m[2]] || '', time: m[1], text: `${m[2]} ${m[3]}: ${m[4]}` } : { tone: '', time: '', text: line };
  }
  const m = /^(ERROR|FATAL|PANIC|WARNING|INFO|DEBUG|VERBOSE)\s*\|\s?(.*)$/.exec(line);
  if (!m) return { tone: /^(ERROR|FATAL|PANIC)\b/.test(line) ? 'bad' : /^WARNING\b/.test(line) ? 'warn' : '', time: '', text: line };
  return { tone: { WARNING: 'warn', INFO: '', DEBUG: 'dim', VERBOSE: 'dim' }[m[1]] ?? 'bad', time: '', text: m[1] === 'INFO' ? m[2] : `${m[1]} ${m[2].trim()}` };
}

// how many of the old lines have gone at the beginning, when the new ones go on from them; -1 when they do not
export function shifted(old, now) {
  for (let k = old.indexOf(now[0]); k >= 0; k = old.indexOf(now[0], k + 1)) {
    if (old.length - k <= now.length && old.every((x, n) => n < k || x === now[n - k])) return k;
  }
  return -1;
}

export const log = {
  title: T.page.log,
  open(ctx) {
    const { id: i, signal } = ctx;
    let shown = null; // the lines on the page; null while there are none
    let follow = true;
    let away = false; // the user has gone up from the end
    let seq = 0;

    const tabs = radios(T.log.kind, [[KINDS[0], T.log.emu], [KINDS[1], 'logcat']], (x) => turn(x));
    const view = h('div', { class: 'log-view', tabindex: '0', role: 'log', 'aria-live': 'off' });
    const state = h('div', { class: 'log-empty', role: 'status', hidden: true });
    const count = choice(T.log.len, (n) => { lines = Number(n); renew(); });
    const again = ibtn('refresh', T.log.again, () => void load(), 'icon-btn');
    const auto = toggle(T.log.follow, (on) => { setFollow(on); if (on) { toEnd(); void load(); } });
    const el = h('div', { class: 'log-page' }, tabs.el, h('div', { class: 'log-box' }, view, state),
      h('div', { class: 'log-foot' }, count.el, h('span', { class: 'spacer' }), again, ibtn('folder', T.log.dir, () => A.openFolder('logs'), 'icon-btn'), h('span', { 'aria-hidden': 'true', text: T.log.follow }), auto.el));

    const atEnd = () => view.scrollHeight - view.scrollTop - view.clientHeight <= NEAR;
    const toEnd = () => { away = false; view.scrollTop = view.scrollHeight; };
    const selecting = () => { const s = getSelection(); return !!s && !s.isCollapsed && view.contains(s.anchorNode); };
    function setFollow(on) {
      follow = on;
      auto.set(on);
      if (on && again.contains(document.activeElement)) auto.el.focus();
      again.hidden = on;
    }
    view.addEventListener('scroll', () => {
      if (!shown) return;
      if (!atEnd()) {
        away = true;
        if (follow) setFollow(false);
      } else if (away) {
        away = false;
        setFollow(true);
      }
    }, { passive: true });
    // the text wraps anew in another width
    const size = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(() => { if (follow && shown) toEnd(); });
    size?.observe(view);

    function turn(to) {
      kind = to;
      renew();
    }
    // another log, or more of it: from its end
    function renew() {
      shown = null;
      setFollow(true);
      attr(view, 'aria-label', kind === 'logcat' ? 'logcat' : T.log.emu);
      void load();
    }

    function say(name, title, text = '') {
      shown = null;
      view.replaceChildren();
      state.replaceChildren(icon(name), h('b', { text: title }), text && h('span', { text }));
      state.hidden = false;
    }

    async function load() {
      const my = ++seq;
      const from = kind;
      let body;
      try {
        body = await api.get(`/api/instances/${i}/log?kind=${from}&lines=${lines}`, { signal });
      } catch (e) {
        if (my !== seq || signal.aborted) return;
        if (e.status === 404) say('file', T.log.none, T.log.noneDo);
        else if (!shown) say('alert', e.message, e.advice); // what is there can still be read
        return;
      }
      if (my !== seq || signal.aborted) return;
      if (!String(body).trim()) return void say('file', T.log.none);
      put(from, body.replace(/\r?\n$/, '').split(/\r?\n/));
    }

    function put(from, now) {
      state.hidden = true;
      const gone = shown ? shifted(shown, now) : -1;
      const keep = gone < 0 ? 0 : shown.length - gone;
      if (gone < 0) view.replaceChildren();
      else {
        // the place the user reads stays where it is when lines above it go
        const next = view.children[gone];
        const up = gone && !follow && next ? next.offsetTop - view.children[0].offsetTop : 0;
        for (let k = 0; k < gone; k++) view.children[0].remove();
        if (up) view.scrollTop -= up;
      }
      view.append(...now.slice(keep).map((x) => {
        const { tone, time, text } = lineOf(from, x);
        return h('p', { class: tone && 'is-' + tone }, time && h('time', { text: time }), h('span', { text }));
      }));
      shown = now;
      if (follow) toEnd();
    }

    const timer = setInterval(() => { if (follow && document.visibilityState === 'visible' && !selecting()) void load(); }, EVERY_MS);
    count.set([{ options: [300, 1000, 3000].map((n) => [n, T.log.last(n)]) }], lines);
    tabs.set(kind);
    renew();

    return {
      body: el,
      update() { /* the log is read, not told */ },
      show(field) { // which log
        if (!KINDS.includes(field) || field === kind) return;
        tabs.set(field);
        turn(field);
      },
      close() {
        clearInterval(timer);
        size?.disconnect();
      },
    };
  },
};