// 手机访问: the page 'phone' of the panel. What it shows is S.phone (phone.js); the QR code and the digits are only valid while
// it is on the screen.

import { T } from './copy.js';
import * as i18n from './i18n.js';
import { h, icon, btn, ibtn, attr, setText, keyed } from './dom.js';
import { S, instance, update } from './store.js';
import { api } from './api.js';
import { label, parseTime } from './format.js';
import { section, line, toggle, radios, choice, notice, question, showIn, SETTLE_MS } from './pane-parts.js';
import { toast, toastError, copyText } from './ui.js';
import { unfold } from './pane-lists.js';
import { landscape } from './land.js';
import { qr, qrPath } from './qr.js';
import { holdCodes, loadPhone, setPhone, allowNetwork, setControl, removePhone, restorePhone, setModule, spaced, leftOf } from './phone.js';

const LIFE = 120000; // of a code: the whole length of its bar
const MIN_PORT = 1024;
const UNDO = 9000; // the server puts a phone back within ten seconds

const short = (url) => url.replace(/^https?:\/\//, '').replace(/\/$/, '');

// 13:22, 昨天 23:12, 12月20日 23:12
export function seenText(at, today = new Date()) {
  const ms = parseTime(at);
  if (ms == null) return '';
  const then = new Date(ms);
  const text = (more) => new Intl.DateTimeFormat(i18n.lang(), { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', ...more }).format(then);
  if (then.toDateString() === today.toDateString()) return text();
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  if (then.toDateString() === yesterday.toDateString()) return i18n.cap(new Intl.RelativeTimeFormat(i18n.lang(), { numeric: 'auto' }).format(-1, 'day')) + ' ' + text();
  return text({ month: 'short', day: 'numeric', ...(then.getFullYear() !== today.getFullYear() && { year: 'numeric' }) });
}

// the QR code: dark on white in every theme, or cameras do not take it
function code() {
  const NS = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(NS, 'svg');
  const path = document.createElementNS(NS, 'path');
  svg.setAttribute('role', 'img');
  svg.setAttribute('shape-rendering', 'crispEdges');
  svg.append(path);
  let shown = null;
  return { el: h('div', { class: 'qr-code' }, svg), set(text, name) {
    attr(svg, 'aria-label', name);
    if (text === shown) return;
    shown = text;
    const it = text ? qr(text) : null;
    if (it) svg.setAttribute('viewBox', `-2 -2 ${it.size + 4} ${it.size + 4}`); // the box around it has the rest of the light border
    path.setAttribute('d', it ? qrPath(it) : '');
  } };
}

let picked = ''; // the address that was chosen last

export const phone = {
  title: T.page.phone,
  open(ctx) {
    const codes = holdCodes();
    let busy = false;
    // one change at a time; when it fails the page says why and shows what is so
    const run = async (change) => {
      if (busy) return;
      busy = true;
      update();
      try { await change(); } catch (e) { toastError(e); }
      busy = false;
      update();
    };

    // A double click is meant for one thing: when a row has just gone, or a button has become another one, the second click
    // must not do something to what lies there now.
    let moved = -Infinity;
    const shift = () => { moved = performance.now(); };
    const still = (does) => () => { if (performance.now() - moved >= SETTLE_MS) does(); };

    // ---- the switch, and the picture of what it is for
    const sw = toggle(T.phone.sw, (enabled) => run(() => setPhone({ enabled })));
    const lit = () => { const land = landscape(0); land.light(1); return h('span', null, land.el); };
    const off = h('div', null, h('div', { class: 'phone-art', 'aria-hidden': 'true' }, h('div', { class: 'phone-pc' }, lit()), h('div', { class: 'phone-hand' }, lit())),
      h('p', { class: 'phone-what', text: T.phone.off }));

    // ---- it cannot be reached
    const wrong = notice();
    const port = h('input', { class: 'input', inputmode: 'numeric', maxlength: '5', autocomplete: 'off', 'aria-label': i18n.cap(T.phone.port) });
    const portBad = h('p', { class: 'tip', role: 'status', text: T.phone.portRange(MIN_PORT), hidden: true });
    const mark = (bad) => { portBad.hidden = !bad; attr(port, 'aria-invalid', bad ? 'true' : null); };
    const portForm = h('form', { class: 'phone-port', novalidate: true }, h('div', null, port, h('button', { type: 'submit', class: 'btn btn-primary', text: T.phone.usePort })), portBad);
    let offered = null; // the free port the server found last: it is in the field until the user types
    port.addEventListener('input', () => mark(false));
    portForm.addEventListener('submit', (e) => {
      e.preventDefault();
      const text = port.value.trim();
      const bad = !/^\d+$/.test(text) || Number(text) < MIN_PORT || Number(text) > 65535;
      mark(bad);
      if (bad) port.focus();
      else void run(() => setPhone({ port: Number(text) }));
    });

    // ---- the networks that are not used, or only because the user has allowed it: Windows has them as 公用, or does not say
    let asking = ''; // the network 允许此网络 was clicked for
    const places = new Map();
    const around = h('div');
    const keyOf = (n) => n.id || `${n.adapter}\n${n.name}`;
    const nameOf = (n) => n.name || n.adapter;
    const answer = (id) => { asking = id; update(); };
    // the computer may be in another network by now: what is so is read again
    const choose = (id, allow) => run(async () => {
      try { await allowNetwork(id, allow); } catch (e) { await loadPhone(); throw e; } finally { asking = ''; }
    });
    const makePlace = () => {
      const r = { box: notice(), n: null };
      r.ask = question(() => answer(''), () => void choose(r.n.id, true));
      r.el = h('div', null, r.box.el, r.ask.el);
      r.gone = () => { shift(); showIn(r.el, false); };
      return r;
    };
    const stop = async (n) => {
      await choose(n.id, false);
      if (S.phone.networks.some((x) => x.id === n.id && x.state === 'allowed')) return; // it did not work, which has been said
      toast({ title: T.phone.netStopped(nameOf(n)), slot: 'net' + n.id, acts: [{ text: T.act.undo, run: () => void choose(n.id, true) }] });
    };
    const fillPlace = (r, n) => {
      const asked = !!n.id && asking === n.id && n.state === 'public';
      if (r.n && (r.n.state !== n.state || r.asked !== asked)) shift();
      Object.assign(r, { n, asked });
      const tone = S.phone.addresses.length ? 'warn' : 'err';
      r.ask.set(asked ? { text: T.phone.netAsk, yes: T.phone.netAllow, disabled: busy } : null); // before the box goes: the focus goes from there
      r.box.set(asked ? null
        : n.state === 'allowed' ? { tone: 'idle', title: T.phone.netAllowed(nameOf(n)), text: T.phone.netIsPublic, acts: [{ text: T.phone.netStop, run: still(() => void stop(n)) }] }
          : { tone, title: T.phone.netShut(nameOf(n)), text: n.state === 'unknown' ? T.phone.netUnknown : n.id ? T.phone.netPublic : T.phone.netFixed,
            acts: n.state === 'public' && n.id ? [{ text: T.phone.netAllow, run: still(() => answer(n.id)) }] : [] });
    };

    // ---- how a phone gets in
    const nets = choice(T.phone.net, (value) => { picked = value; update(); });
    const net = line(T.phone.net, nets.el, { even: true }).el;
    const picture = code();
    const address = h('dd', { class: 'qr-address' });
    const digits = h('dd', { class: 'qr-digits' });
    const time = h('time');
    const rest = h('u');
    const box = h('div', { class: 'qr' }, picture.el, h('dl', null, h('dt', { text: T.phone.how }), address, h('dt', { text: T.phone.code }), digits, h('dd', { class: 'qr-left' }, time, h('i', null, rest))));
    const spent = notice();
    let url = '';
    const copy = btn('btn btn-secondary is-wide', [icon('copy'), T.phone.copy], async () => { if (await copyText(url)) toast({ title: T.phone.copied, icon: 'copy' }); });
    const firewall = btn('btn btn-secondary', T.act.open, () => run(async () => {
      await api.post('/api/open', { what: 'firewall' });
      toast({ title: T.phone.fwOpen, icon: 'window' });
    }));
    const help = unfold(T.phone.help, h('ol', { class: 'ways' }, h('li', null, h('span', { text: T.phone.help1 })), h('li', null, h('span', { text: T.phone.help2 }), firewall)));
    const connect = section('', net, spent.el, box, copy, help.el);
    const lanOnly = [...box.querySelectorAll('dt')]; // how to get in without the camera: only in the LAN

    // ---- the remote access module, when the user has imported one
    let opening = false; // 允许从公网连接 was clicked
    const awaySw = toggle(T.phone.awaySw, (enabled) => run(() => setModule({ enabled })));
    const openSw = toggle(T.phone.openSw, (on) => { if (on) { opening = true; update(); } else void run(() => setModule({ public: false })); });
    const openLine = line(T.phone.openSw, openSw.el, { note: T.phone.openNote });
    const openAsk = question(() => { if (!busy) { opening = false; update(); } }, () => void run(async () => { try { await setModule({ public: true }); } finally { opening = false; } }));
    const awayBad = notice();
    const awayTip = h('p', { class: 'tip', text: T.phone.awayTip });
    const away = section(T.phone.away, line(T.phone.awaySw, awaySw.el, { note: T.phone.awayNote }).el, awayBad.el, openLine.el, openAsk.el, awayTip);
    const showAway = (view) => {
      const now = view.remote;
      // without a module the page does not even have the words for it
      if (now && view.enabled) { if (!away.isConnected) abilities.before(away); } else if (away.isConnected) away.remove();
      if (!now || !now.enabled || now.public || !now.can_public) opening = false;
      if (!now) return;
      const gone = now.state === 'changed';
      awaySw.set(now.enabled, busy || gone);
      awayBad.set(gone ? { tone: 'warn', title: T.phone.awayChanged, text: T.phone.awayAgain }
        : now.state === 'starting' ? { tone: 'idle', title: T.phone.awayWait }
          : now.state === 'failed' ? { tone: 'err', title: T.phone.awayBad, text: T.phone.awayWhy[now.reason] || T.phone.awayWhy[''] }
            : now.reason ? { tone: 'warn', title: T.phone.awayWhy[now.reason] || T.phone.awayWhy[''] } : null);
      const can = now.enabled && (now.can_public || now.public || now.public_idle);
      showIn(openLine.el, can && !opening);
      openLine.say(now.public_idle ? T.phone.openIdle : T.phone.openNote, false);
      openSw.set(now.public, busy);
      openAsk.set(opening ? { text: T.phone.openAsk, yes: T.phone.openYes, bad: true, disabled: busy } : null);
      showIn(awayTip, now.enabled);
    };

    // ---- the phones that may come in
    const rows = new Map();
    const list = h('div');
    const devices = section(T.phone.devs, list);
    const make = ({ id }) => {
      const r = { name: h('b'), seen: h('small') };
      const mine = () => S.phone.devices.find((x) => x.id === id);
      r.access = radios('', [['ro', T.phone.ro], ['rw', T.phone.rw]], (value) => {
        setControl(id, value === 'rw').catch((e) => { toastError(e); if (mine()) fill(r, mine()); });
      });
      r.remove = ibtn('x', '', still(() => run(async () => {
        const { name } = mine();
        await removePhone(id);
        toast({ title: T.phone.removed(name), icon: 'trash', slot: 'phone' + id, last: UNDO, acts: [{ text: T.act.undo, run: () => restorePhone(id).catch(toastError) }] });
      })));
      r.el = h('div', { class: 'device' }, icon('phone'), h('div', null, r.name, r.seen), r.access.el, r.remove);
      r.gone = () => { shift(); showIn(r.el, false); }; // the focus stays in the panel
      return r;
    };
    const fill = (r, x) => {
      const on = x.using != null;
      setText(r.name, x.name);
      const seen = on ? T.phone.using(label(instance(x.using) || { index: x.using })) : seenText(x.last_seen);
      setText(r.seen, x.via ? T.phone.via[x.via] + ' · ' + seen : seen);
      r.seen.classList.toggle('is-live', on);
      showIn(r.access.el, !x.via); // it can only view
      attr(r.access.el, 'aria-label', T.phone.perm(x.name));
      r.access.set(x.control ? 'rw' : 'ro');
      attr(r.remove, 'title', T.phone.remove(x.name));
      attr(r.remove, 'aria-label', T.phone.remove(x.name));
    };

    // ---- the rest
    const can = (name, words, cls) => h('div', { class: 'phone-can' }, h('span', { text: name }), h('div', null, words.map((text) => h('i', { class: cls, text }))));
    const abilities = section(T.phone.canT, can(T.phone.can, T.phone.canDo, 'is-ok'), can(T.phone.cannot, T.phone.cantDo, null));
    const wifi = h('p', { class: 'tip', text: T.phone.wifi });

    // the time a code has left; with its last second the next one is asked for
    const count = () => {
      const left = leftOf(S.phone.pairing?.expires_at);
      const sec = Math.ceil(left / 1000);
      setText(time, T.phone.ttl(`${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`));
      rest.style.transform = `scaleX(${Math.min(1, left / LIFE).toFixed(3)})`;
    };
    // once a second, only while a code can be seen: not while phone access is off or cannot be reached, nor behind a hidden window
    let clock = 0;
    const tick = () => {
      codes.check();
      count();
      if (!leftOf(S.phone.pairing?.expires_at) && !box.hasAttribute('aria-busy')) update(); // run out, and no new one yet: it is not shown any longer
    };
    const beat = (on) => {
      if (on === !!clock) return;
      clearInterval(clock);
      clock = on ? setInterval(tick, 1000) : 0;
    };

    const reach = (view) => {
      const { addresses, pairing } = view;
      const at = addresses.find((x) => x.url === picked) || addresses[0];
      ({ url } = at);
      const far = !!at.via;
      showIn(net, addresses.length > 1); // several network cards: only the one the phone is in reaches it
      nets.set([{ options: addresses.map((x) => [x.url, x.via ? T.phone.via[x.via] : x.name, short(x.url)]) }], url);
      setText(lanOnly[0], far ? T.phone.awayHow : T.phone.how);
      lanOnly[1].hidden = digits.hidden = far; // the digits are for the LAN
      showIn(help.el, !far);
      const left = leftOf(pairing?.expires_at);
      const over = codes.spent();
      spent.set(over ? { tone: 'warn', title: T.phone.spent, text: T.phone.spentNote, acts: [{ text: T.phone.renew, run: () => void codes.renew() }] } : null);
      showIn(box, !over);
      attr(box, 'aria-busy', left ? null : 'true'); // the next one is on its way
      picture.set(left ? `${url}/#p=${pairing.secret}` : '', T.phone.qr(short(url)));
      setText(address, short(url));
      setText(digits, left ? spaced(pairing.code) : '\u00a0');
      count();
      return far;
    };

    const show = () => {
      const view = S.phone;
      if (!view) return;
      sw.set(view.enabled, busy);
      showIn(off, !view.enabled);

      const taken = view.enabled && view.error === 'port_in_use';
      wrong.set(!view.enabled ? null
        : taken ? { tone: 'err', title: view.listening ? T.phone.portPart : T.phone.portBad, text: T.phone.portNote(view.port) }
          : view.error === 'offline' ? { tone: 'err', title: T.phone.lanBad, text: T.phone.lanNote }
            : view.error === 'virtual_adapter' ? { tone: 'err', title: T.phone.virtBad, text: T.phone.virtNote }
              : !view.error && !view.listening ? { tone: 'idle', title: T.phone.starting } : null); // the other reasons are about a network, each said below
      showIn(portForm, taken);
      const free = taken ? view.suggest_port : null;
      if (free !== offered) {
        if (offered == null || port.value === '' || port.value === String(offered)) {
          port.value = free ? String(free) : '';
          mark(false);
        }
        offered = free;
      }

      const known = view.enabled ? view.networks : [];
      if (!known.some((n) => n.id === asking && n.state === 'public')) asking = '';
      keyed(around, places, known, keyOf, makePlace, fillPlace);

      const open = view.enabled && view.addresses.length > 0;
      if (open || !view.enabled) codes.check();
      const far = open && reach(view);
      beat(open && document.visibilityState === 'visible');
      keyed(list, rows, view.devices, (x) => x.id, make, fill);
      showIn(connect, open);
      showIn(devices, open && view.devices.length > 0);
      showIn(abilities, open);
      showIn(wifi, open && !far);
      showAway(view);
    };

    document.addEventListener('visibilitychange', show, { signal: ctx.signal });
    addEventListener('pagehide', codes.leave, { signal: ctx.signal });
    return {
      body: [section('', line(T.phone.sw, sw.el).el, wrong.el, portForm, around), off, connect, devices, abilities, wifi],
      update: show,
      escape() {
        if (!asking && !opening) return false;
        if (!busy) {
          opening = false;
          answer('');
        }
        return true;
      },
      close() {
        beat(false);
        codes.close();
      },
    };
  },
};
