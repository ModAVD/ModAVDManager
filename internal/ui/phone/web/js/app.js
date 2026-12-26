// The phone page: which of its three pages is shown (pair, home, control), what the computer says about its instances, and
// the phone's own part: its size, its keyboard, its back gesture.

import { T, language } from './copy.js';
import { h, attr } from './dom.js';
import { makeLink } from './link.js';
import { call, heard } from './net.js';
import { secretOf } from './pairing.js';
import { makePair } from './pair.js';
import { makeHome } from './home.js';
import { makeControl } from './control.js';
import { makeViewport } from './viewport.js';

const root = document.getElementById('app');
const PAIRED = 'modavd.phone.paired'; // this browser was paired once: says why it is asked for a code again
const remember = (on) => { try { if (on) localStorage.setItem(PAIRED, '1'); else localStorage.removeItem(PAIRED); } catch { /* it is only a hint */ } };
const remembered = () => { try { return localStorage.getItem(PAIRED) === '1'; } catch { return false; } };

// the QR code's string is used once and stays neither in the address bar nor in the history
const scanned = secretOf(location.hash);
if (location.hash) history.replaceState(history.state, '', location.pathname);

const S = { view: '', known: false, control: false, away: false, instances: [] };
const hoped = new Map(); // index -> {from, state}: what a button was pressed for, shown until the computer says more

const app = {
  S,
  cards: () => S.instances.map((c) => (hoped.has(c.index) ? { ...c, state: hoped.get(c.index).state, progress: null } : c)),
  linked: () => S.known && (app.link.state === 'ok' || app.link.state === 'join'),
  // size: W and H of the page, and how high it is without the keyboard
  size() {
    look();
    const { clientWidth: W, clientHeight: H } = root;
    return { W, H, whole: Math.max(H, viewport.whole) };
  },
  insets() {
    const s = getComputedStyle(probe);
    const n = (k) => parseFloat(s[k]) || 0;
    return { t: n('paddingTop'), r: n('paddingRight'), b: n('paddingBottom'), l: n('paddingLeft') };
  },
  ordered: () => home.ordered(),
  boxOf: (index) => home.boxOf(index),
  canvasOf: (index) => home.canvasOf(index),

  open(index) {
    show('control');
    control.enter(index);
    try { if (history.state?.view !== 'control') history.pushState({ view: 'control' }, ''); } catch { /* no back gesture then */ }
  },
  // the control page was left by its own button
  closed() {
    show('home');
    try { if (history.state?.view === 'control') history.back(); } catch { /* it stays in the history */ }
  },
  // act: start | stop | cancel
  async act(index, verb) {
    const from = S.instances.find((c) => c.index === index)?.state;
    const state = { start: 'boot', stop: 'grace', cancel: from === 'grace' ? 'on' : 'off' }[verb];
    const hope = { from, state };
    hoped.set(index, hope);
    render();
    const forget = () => { if (hoped.get(index) === hope) { hoped.delete(index); render(); } };
    try {
      await call('POST', `/r/instances/${index}/${verb}`, { timeout: 15000 });
      setTimeout(forget, 5000);
    } catch (e) {
      forget();
      if (e.code === 'offline' || e.status === 401) app.doubt(e);
      else (S.view === 'control' ? control : home).say(e.code === 'view_only' ? T.control.viewOnly : T.home.failed);
    }
  },
  relink: () => app.link.now(true),
  // doubt: a request failed. When nobody answered, or this phone is not known any more, look at once
  doubt(e) { if (e?.code === 'offline' || e?.status === 401) app.check(); },
  // check asks for everything once: true when the computer answered
  check() {
    checking ||= call('GET', '/r/state', { timeout: 5000 }).then((v) => { got(v); return true; }, (e) => {
      if (e.status === 401) unpaired();
      else if (e.code === 'offline') app.link.fail();
      return false;
    }).finally(() => { checking = null; });
    return checking;
  },
};
let checking = null;

// got: the content of /r/state and of every state event
function got(v) {
  if (!v || S.view === 'pair') return;
  S.known = true;
  S.control = !!v.device?.control;
  S.away = !!v.device?.via; // not from the computer's own network
  S.instances = (v.instances || []).filter((c) => Number.isInteger(c?.index)).map((c) => ({ ...c, title: String(c.title || c.index) }));
  for (const c of S.instances) if (hoped.has(c.index) && hoped.get(c.index).from !== c.state) hoped.delete(c.index);
  render();
  if (S.view === 'control') control.changed();
}

// unpaired: ask, the user has just opened the page. A phone that was removed while its page was open does not ask the
// computer to connect again before the user touches the field.
function unpaired(why = 'gone', ask = false) {
  app.link.stop();
  S.known = false;
  S.instances = [];
  hoped.clear();
  if (S.view === 'control') control.leave();
  remember(false);
  show('pair');
  pair.open({ why, ask: ask || S.away }); // from outside no window comes up on the computer
  if (!ask) for (const s of UNDO) setTimeout(known, s * 1000);
}
// known: the pairing page is open, and this phone is paired after all. The computer can undo a removal for ten seconds.
const UNDO = [4, 8, 12];
async function known() {
  if (S.view !== 'pair' || pair.busy) return false;
  try { await call('GET', '/r/state'); } catch { return false; }
  if (S.view === 'pair' && !pair.busy) enter();
  return true;
}
function enter() {
  remember(true);
  show('home');
  app.link.start();
}

// the events: first everything once, which also tells a phone that is not paired from a computer that is not there (an
// EventSource says neither), then every change
app.link = makeLink({
  open({ up, down }) {
    let events = null;
    const stop = new AbortController();
    call('GET', '/r/state', { signal: stop.signal }).then((v) => {
      if (stop.signal.aborted) return;
      got(v);
      events = new EventSource('/r/events');
      events.addEventListener('open', up);
      events.addEventListener('state', (ev) => { heard.at = performance.now(); up(); try { got(JSON.parse(ev.data)); } catch { /* the next one */ } });
      events.addEventListener('bye', (ev) => {
        let why = '';
        try { why = JSON.parse(ev.data).why; } catch { /* then it is a break like any other */ }
        if (why === 'removed' || why === 'expired') unpaired();
        else down(why === 'off');
      });
      events.addEventListener('ping', () => { heard.at = performance.now(); });
      events.addEventListener('error', () => down());
    }, (e) => {
      if (stop.signal.aborted) return;
      if (e.status === 401) unpaired(remembered() ? 'gone' : '', !S.view);
      else { if (!S.view) show('home'); down(); }
    });
    return () => { stop.abort(); events?.close(); };
  },
  changed() {
    render();
    if (app.link.state === 'ok') control.awake();
  },
});

const probe = h('i', { class: 'm-probe' });
const home = makeHome(app);
const control = makeControl(app);
const pair = makePair({ done: enter, known });
root.append(probe, home.el, control.el, control.guide, pair.el);

function show(view) {
  if (S.view === view) return;
  S.view = view;
  root.dataset.view = view;
  if (view === 'home') home.open();
  home.el.inert = view === 'control';
  ({ home, control, pair })[view].el.focus({ preventScroll: true }); // a screen reader says which page this is
}

function render() {
  if (!S.view && S.known) show('home');
  if (S.view === 'home' || S.view === 'control') home.render();
  if (S.view === 'control') control.render();
}

// ---- the phone
document.documentElement.lang = language === 'zh' ? 'zh-CN' : 'en';

// The keyboard covers the page's lower half and the browser moves the page to show the field. The page is instead made
// as high as what is left and put where that is, so the picture stays in sight.
const visual = window.visualViewport;
const viewport = makeViewport({ gone: 'standalone' in navigator ? null : () => control.keyboardGone() }); // only iOS has standalone
const zoomed = () => visual.scale > 1.01; // then leave it alone
function look() {
  if (visual && !zoomed()) viewport.see({ width: root.clientWidth, height: visual.height, page: document.documentElement.clientHeight });
}
function fit() {
  if (!visual || zoomed()) return;
  root.style.height = visual.height + 'px';
  root.style.top = visual.offsetTop + 'px';
  if (scrollY) scrollTo(0, 0);
  look();
}
visual?.addEventListener('resize', fit);
visual?.addEventListener('scroll', fit);
fit();
new ResizeObserver(() => {
  attr(root, 'data-lying', root.clientWidth > root.clientHeight);
  if (S.view === 'home') home.resized();
  else render();
}).observe(root);
addEventListener('orientationchange', () => setTimeout(render, 80));

addEventListener('popstate', () => {
  if (S.view !== 'control') return;
  if (control.back()) { try { history.pushState({ view: 'control' }, ''); } catch { /* the next one leaves */ } return; }
  control.leave();
});
addEventListener('contextmenu', (ev) => { if (!ev.target.matches?.('input')) ev.preventDefault(); });
root.addEventListener('touchstart', () => {}, { passive: true }); // iOS shows a pressed button only with this

// behind another app nothing is fetched; in front again everything is opened anew at once, for the phone may have cut it
document.addEventListener('visibilitychange', () => {
  control.sync();
  if (document.hidden || !S.view) return;
  home.refresh();
  wake();
});
const wake = () => { if (S.view === 'pair') known(); else app.link.now(); };
// the QR code was scanned again and the browser took the tab that was open: only the part after # is new
addEventListener('hashchange', () => {
  const secret = secretOf(location.hash);
  if (location.hash) history.replaceState(history.state, '', location.pathname);
  if (secret && S.view === 'pair') pair.open({ scanned: secret });
});
addEventListener('online', wake);
addEventListener('pageshow', (ev) => { if (ev.persisted) wake(); });

setInterval(() => {
  home.tick();
  control.tick();
  // nothing heard for a while: a dead line does not say that it is dead
  if (!document.hidden && app.link.state === 'ok' && performance.now() - heard.at > 20000) app.check();
}, 250);

// a phone that is paired already does not need the QR code's string
if (scanned) {
  call('GET', '/r/state').then(() => app.link.start(), () => { show('pair'); pair.open({ scanned }); });
} else app.link.start();
