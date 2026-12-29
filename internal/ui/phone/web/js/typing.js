// What is typed goes to the instance at once: finished text, and backspace, Enter and a few more keys. internal/ui/web/js
// and internal/ui/phone/web/js have the same file (scripts/test_typing.mjs).
//
// The field holds what was typed last, for the keyboard to correct: it is compared with what the instance has got, and the
// difference is sent as "so many backspaces, then this". In front of it stand characters nobody sees. A keyboard on a phone
// tells a page nothing about a backspace in an empty field, but there one of these goes. They are put back at once.

const PAD = '\u200b'.repeat(8);
const LONG = 300; // characters: more is not kept for corrections
const KEEP = 100;
const PIECE = 1000; // characters of text in one step; the server takes 2000 in one request
const STEPS = 64; // in one request
const TIMES = 200; // presses in one step
const PAUSE = 60; // ms between two requests: a phone may send 20 a second, and a key that is held comes more often

const segmenter = typeof Intl === 'object' && Intl.Segmenter ? new Intl.Segmenter() : null;
const split = (text) => (segmenter ? Array.from(segmenter.segment(text), (s) => s.segment) : [...text]);
const EMOJI = /\p{Extended_Pictographic}|\p{Regional_Indicator}|\u20e3/u;
// how many backspaces take these away: Android removes an emoji as a whole, and of anything else one character at a time
const presses = (parts) => parts.reduce((n, s) => n + (EMOJI.test(s) ? 1 : [...s].length), 0);

// makeTyping: value() and put(text) read and write the field, put with the cursor at the end. send(ops) sends steps
// ({text}, {back: UTF-16 units before the cursor} or {key, times}) and returns a promise; what fails is not sent again, for a part of it may have arrived, and
// failed(error) says so. commit() makes the keyboard finish the word it is at; wait runs a function a moment later, for
// keyboards that never say the word is finished; rest the same between two requests. over(): the typing has ended and everything has been sent.
export function makeTyping({ value, put, send, failed, commit = () => {}, over = () => {}, wait = (f) => setTimeout(f, 250), rest = (f) => setTimeout(f, PAUSE) }) {
  let typed = ''; // of what the instance has got, or will: what is still in the field
  let open = false; // between begin() and done()
  let composing = false;
  let enters = false; // an Enter waits for the word
  let ending = false;
  let used = false; // something was sent since the last over()
  let busy = false;
  let queue = [];

  const add = (step) => {
    const last = queue.at(-1);
    if (step.key && last?.key === step.key && last.times + step.times <= TIMES) last.times += step.times;
    else if (step.text && last?.text && last.text.length + step.text.length <= PIECE) last.text += step.text;
    else queue.push(step);
  };
  const press = (key, times = 1) => { for (let n = times; n > 0; n -= TIMES) add({ key, times: Math.min(n, TIMES) }); };
  const write = (text) => { const all = [...text]; for (let i = 0; i < all.length; i += PIECE) add({ text: all.slice(i, i + PIECE).join('') }); };
  const back = (units) => { for (let n = units; n > 0; n -= 2 * PIECE) add({ back: Math.min(n, 2 * PIECE) }); };
  const reset = () => { typed = ''; if (!composing) put(PAD); };

  // one request after the other: what is typed meanwhile goes together in the next one
  function pump() {
    if (busy) return;
    if (!queue.length) {
      if (ending && used) { used = false; over(); }
      return;
    }
    const ops = [];
    let characters = 0;
    while (queue.length && ops.length < STEPS) {
      characters += queue[0].text ? [...queue[0].text].length : 0;
      if (characters > 2 * PIECE) break;
      ops.push(queue.shift());
    }
    busy = used = true;
    send(ops).then(() => rest(() => { busy = false; pump(); }), (e) => {
      busy = false;
      queue = [];
      reset();
      failed(e);
      pump();
    });
  }

  function look() {
    if (!open) return; // an empty field would look like a backspace
    const raw = value();
    const now = raw.replaceAll('\u200b', '');
    if (composing && (now === typed || !typed.startsWith(now))) return; // a word that is begun; only what it takes away is certain
    const was = split(typed);
    const is = split(now);
    let same = 0;
    while (same < was.length && was[same] === is[same]) same++;
    const gone = presses(was.slice(same));
    const text = is.slice(same).join('').replace(/\r\n?/g, '\n').replace(/[\0-\x08\x0b-\x1f\x7f]/g, '');
    const pads = raw.length - now.length;
    // A correction takes back exactly what was typed. A backspace of the user's is a key, for it can mean more than that:
    // it takes away a selection, or what the app has filled in by itself.
    if (was.length > same && text) back(was.slice(same).join('').length);
    else if (gone) press('backspace', gone);
    else if (!text && pads < PAD.length) press('backspace');
    if (text === '\n') press('enter');
    else if (text) write(text);
    typed = now;
    if (!composing) {
      if (text.includes('\n')) reset();
      else if (pads !== PAD.length || typed.length > LONG) {
        if (typed.length > LONG) typed = split(typed).slice(-KEEP).join('');
        put(PAD + typed);
      }
    }
    pump();
  }

  // a key that is no text: the cursor may be somewhere else after it, so there is nothing left to correct
  function key(name) {
    if (composing) return;
    look();
    press(name);
    reset();
    pump();
  }
  const enter = () => { enters = false; key('enter'); };

  return {
    // the field has got the focus
    begin() { open = true; ending = composing = enters = false; reset(); },
    // it has lost it: the last word goes, then over()
    done() {
      composing = enters = false;
      look();
      open = false;
      typed = '';
      ending = true;
      put('');
      pump();
    },
    // the cursor in Android may be somewhere else now
    reset,
    start() { composing = true; },
    end() { composing = false; look(); if (enters) enter(); },
    input: look,
    key,
    // mine: a key event is the page's; while a word is composed it is the keyboard's own
    mine: (event) => !composing && !event.isComposing && event.keyCode !== 229,
    submit() {
      if (!composing) { enter(); return; }
      enters = true;
      commit();
      wait(() => { if (enters) { composing = false; enter(); } });
    },
  };
}
