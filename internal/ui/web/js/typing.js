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
const PAUSE = 60; // ms from one request to the next: a phone may send 20 a second, and a key that is held comes more often

const segmenter = typeof Intl === 'object' && Intl.Segmenter ? new Intl.Segmenter() : null;
const split = (text) => (segmenter ? Array.from(segmenter.segment(text), (s) => s.segment) : [...text]);
const EMOJI = /\p{Extended_Pictographic}|\p{Regional_Indicator}|\u20e3/u;
// how many backspaces take these away: Android removes an emoji as a whole, and of anything else one character at a time
const presses = (parts) => parts.reduce((n, s) => n + (EMOJI.test(s) ? 1 : [...s].length), 0);

// makeTyping: value() and put(text) read and write the field, put with the cursor at the end. What is typed goes into box
// (outbox.js), in its order with everything else; sender() answers how to send it now, for typing belongs to the instance
// it was meant for: {to, send(ops), over()}. ops are steps, {text}, {back: UTF-16 units before the cursor} or {key, times}.
// What fails is not sent again, for a part of it may have arrived, and failed(error) says so. over: the typing has ended.
// lost(): it was not sent, because the tap before it was not.
// commit() makes the keyboard finish the word it is at; wait runs a function a moment later, for keyboards that never say
// the word is finished.
export function makeTyping({ value, put, box, sender, failed, lost, commit = () => {}, wait = (f) => setTimeout(f, 250) }) {
  let typed = ''; // of what the instance has got, or will: what is still in the field
  let open = false; // between begin() and done()
  let composing = false;
  let enters = false; // an Enter waits for the word
  let used = null; // the sender something was given to since the last over()

  const length = (ops) => ops.reduce((n, o) => n + (o.text ? [...o.text].length : 0), 0);
  // join: what is typed while a request is on its way goes together in the next one
  function join(next) {
    if (this.to !== next.to || this.ops.length + next.ops.length > STEPS || length(this.ops) + length(next.ops) > 2 * PIECE) return false;
    for (const step of next.ops) {
      const last = this.ops.at(-1);
      if (step.key && last.key === step.key && last.times + step.times <= TIMES) last.times += step.times;
      else if (step.text && last.text) last.text += step.text;
      else this.ops.push(step);
    }
    return true;
  }
  let steps = []; // of the change that is looked at: a correction goes in one piece
  const add = (step) => { steps.push(step); };
  function hand() {
    if (!steps.length) return;
    used = used || sender();
    const { to, send } = used;
    for (let ops = []; steps.length; ops = []) {
      do ops.push(steps.shift()); while (steps.length && ops.length < STEPS && length(ops) + length([steps[0]]) <= 2 * PIECE);
      box.add({ kind: 'typing', to, ops, pause: PAUSE, needs: true, gone, join, run() { return send(this.ops).catch(stop); } });
    }
  }
  // what waits right behind it was meant for the same field
  function stop(e) {
    box.drop((q) => q.kind === 'typing', true);
    reset();
    failed(e);
  }
  const gone = () => { reset(); lost(); };
  const press = (key, times = 1) => { for (let n = times; n > 0; n -= TIMES) add({ key, times: Math.min(n, TIMES) }); };
  const write = (text) => { const all = [...text]; for (let i = 0; i < all.length; i += PIECE) add({ text: all.slice(i, i + PIECE).join('') }); };
  const back = (units) => { for (let n = units; n > 0; n -= 2 * PIECE) add({ back: Math.min(n, 2 * PIECE) }); };
  const reset = () => { typed = ''; if (open && !composing) put(PAD); };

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
    hand();
    typed = now;
    if (!composing) {
      if (text.includes('\n')) reset();
      else if (pads !== PAD.length || typed.length > LONG) {
        if (typed.length > LONG) typed = split(typed).slice(-KEEP).join('');
        put(PAD + typed);
      }
    }
  }

  // a key that is no text: the cursor may be somewhere else after it, so there is nothing left to correct
  function key(name) {
    if (composing) return;
    look();
    press(name);
    hand();
    reset();
  }
  const enter = () => { enters = false; key('enter'); };

  return {
    // the field has got the focus
    begin() { open = true; composing = enters = false; reset(); },
    // it has lost it, or belongs to another instance now: the last word goes, then over()
    done() {
      composing = enters = false;
      look();
      open = false;
      typed = '';
      put('');
      if (used) box.add({ kind: 'over', run: used.over });
      used = null;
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
