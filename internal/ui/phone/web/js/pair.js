// The pairing page: six digits from the computer's screen, or the string of its QR code. The mountain lights up with
// every digit.

import { T } from './copy.js';
import { h, attr, setText, button } from './dom.js';
import { landscape } from './land.js';
import { roam } from './steps.js';
import { call } from './net.js';
import { away, typedOver, verdict } from './pairing.js';

const ICON = '/p/img/icon.png';

// makePair: done(device) is called when this phone is paired; known() says whether it is after all (its removal was undone
// on the computer), and then leaves this page
export function makePair({ done, known }) {
  const land = landscape(0);
  const input = h('input', { inputmode: 'numeric', pattern: '[0-9]*', autocomplete: 'one-time-code', enterkeyhint: 'done', 'aria-label': T.aria.code });
  const cells = Array.from({ length: 6 }, () => h('i', { 'aria-hidden': 'true' }));
  const above = h('p', { class: 'm-gone', role: 'status' });
  const below = h('p', { role: 'status' });
  const code = h('div', { class: 'm-ask' }, above, h('h2', { text: T.pair.title }), h('label', { class: 'm-cells' }, input, cells), below);
  const wait = h('div', { class: 'm-ask m-wait' }, roam());
  // through the remote access module: the two digits to compare with the computer's, or that the QR code has to be scanned
  const number = h('h2', { class: 'm-number' });
  const checkTitle = h('h2', { role: 'status' });
  const checkNote = h('p');
  const check = h('div', { class: 'm-ask m-check' }, number, checkTitle, checkNote);
  const lost = h('div', { class: 'm-ask m-lost' }, h('h2', { text: T.link.lost }), h('p', { text: T.link.lostNote }), button('m-main', 'relink', '', T.act.relink));
  const el = h('section', { class: 'm-pair', 'aria-label': T.aria.pair, tabindex: '-1' },
    h('div', { class: 'm-hero' }, land.el, h('img', { src: ICON, alt: 'ModAVD' })), code, wait, check, lost);

  let mode = 'code'; // code | wait (the QR code's string is on its way) | check (see above) | lost
  let far = ''; // what check says: a text of T.pair
  let digits2 = ''; // the number, while the computer is asked
  let round = 0; // of asking with a ticket: a newer one ends the older
  let turn = 0; // of send, for the same reason
  let bad = null; // the verdict shown, until the next digit
  let note = ''; // what stands above the title: a text of T.pair
  let secret = '';
  let left = 0;
  let busy = false;
  let ok = false;
  let askedUntil = 0; // when the code of the last hello is out of time; 0: there is none
  let asked = false; // it was shown for this phone
  let before = ''; // the digits in the field

  function render() {
    for (const [name, part] of Object.entries({ code, wait, check, lost })) part.hidden = mode !== name;
    const digits = input.value;
    attr(el, 'data-bad', !!bad && !bad.top);
    attr(el, 'data-ok', ok);
    cells.forEach((cell, i) => {
      setText(cell, digits[i] || '');
      attr(cell, 'data-now', i === digits.length && (!bad || bad.top));
    });
    setText(above, note ? T.pair[note] : '');
    const words = bad && !bad.top ? T.pair[bad.say] : T.pair.where;
    setText(below, typeof words === 'function' ? words(bad.n) : words);
    setText(number, digits2);
    number.hidden = !digits2;
    setText(checkTitle, digits2 ? T.pair.check : far ? T.pair[far] : '');
    setText(checkNote, digits2 ? T.pair.checkNote : far === 'scan' ? T.pair.where : '');
    checkNote.hidden = !digits2 && far !== 'scan';
    land.light(bad ? 0 : ok || mode === 'wait' || digits2 ? 1 : digits.length / 6);
  }

  // hello: the computer shows that a phone wants to connect, and the code. When it does not take the request (nothing is
  // open there, or it came too often) the code can still be read from its page, as the line under the field says.
  async function hello() {
    askedUntil = 0;
    asked = false;
    try {
      const { wait_s: s } = (await call('POST', '/r/hello')) || {};
      askedUntil = performance.now() + (s > 0 ? s : 120) * 1000;
      asked = true;
      if (mode === 'lost') { mode = 'code'; render(); }
    } catch (e) {
      if (e.code === 'offline') mode = 'lost';
      else if (away(e)) outside(note === 'stale' ? 'old' : away(e));
      else if (mode === 'lost') mode = 'code';
      if (bad?.say === 'expired') bad = { ...bad, say: 'closed' }; // there is no new code to be read
      render();
    }
  }

  // outside: this phone is not in the computer's network; what: a text of T.pair
  function outside(what) {
    mode = 'check';
    far = what;
    digits2 = secret = '';
  }

  // allowed: the answer once somebody at the computer has decided, about the number both show
  async function allowed({ number: n, ticket, wait_s: s }) {
    const mine = ++round;
    const until = performance.now() + (s || 120) * 1000;
    mode = 'check';
    digits2 = String(n);
    render();
    for (let miss = 0; ;) {
      await new Promise((r) => { setTimeout(r, 1500); });
      if (mine !== round) return null;
      try {
        const answer = await call('POST', '/r/pair', { body: { ticket } });
        if (mine !== round) return null;
        if (!answer?.confirm) return answer;
        miss = 0;
      } catch (e) {
        if (mine !== round) return null;
        if (away(e, true) || performance.now() > until || (e.code === 'offline' && ++miss > 5)) throw Object.assign(e, { ticket: true });
      }
    }
  }

  async function send(body) {
    if (busy) return;
    busy = true;
    const mine = ++turn;
    try {
      let answer = await call('POST', '/r/pair', { body });
      if (answer?.confirm) {
        answer = await allowed(answer.confirm);
        if (!answer) return; // a new QR code was scanned
        digits2 = '';
      }
      ok = true;
      bad = null;
      note = '';
      render();
      navigator.vibrate?.(12);
      setTimeout(() => { ok = false; input.value = ''; input.blur(); done(answer?.device); }, body.secret ? 0 : 620);
    } catch (e) {
      const v = verdict(e, { scanned: !!body.secret, left, asked });
      if (e.ticket || away(e)) outside(away(e, !!e.ticket) || 'late');
      else if (v.offline) mode = 'lost'; // the string and the digits are kept for the next try
      else {
        mode = 'code';
        secret = '';
        bad = v;
        left = v.n || 0;
        note = v.top ? v.say : '';
        if (v.top) input.value = before = '';
        if (v.again) hello();
      }
      render();
    } finally { if (mine === turn) busy = false; }
  }

  input.addEventListener('input', () => {
    if (!ok && !busy) {
      before = typedOver(before, input.value, bad && !bad.top);
      bad = null;
    }
    input.value = before;
    render();
    if (before.length === 6 && !ok && !busy) send({ code: before });
  });
  input.addEventListener('focus', async () => {
    if (mode !== 'code' || ok || busy || !askedUntil || performance.now() <= askedUntil) return;
    askedUntil = 0;
    if (!(await known()) && !ok && !busy) hello();
  });
  el.addEventListener('click', (ev) => {
    if (!ev.target.closest('[data-a="relink"]')) return;
    if (secret) { mode = 'wait'; render(); send({ secret }); } else hello().then(() => { if (mode === 'code' && input.value.length === 6) send({ code: input.value }); });
  });

  return {
    el,
    get busy() { return busy || ok; },
    // open: scanned, the QR code's string; why, a text above the title (gone); ask: the computer is asked for a code now,
    // otherwise when the field is touched
    open({ scanned = '', why = '', ask = true } = {}) {
      round++;
      far = digits2 = '';
      secret = scanned;
      note = why;
      bad = null;
      left = 0;
      ok = busy = false;
      askedUntil = 1; // out of time from the start: the field asks for one
      asked = false;
      input.value = before = '';
      mode = scanned ? 'wait' : 'code';
      render();
      if (scanned) send({ secret: scanned });
      else if (ask) hello();
    },
  };
}
