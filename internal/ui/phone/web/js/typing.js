// Text goes to the instance only when it is finished: while a word is being composed (拼音, and most Android keyboards for
// English too) the field holds something the user did not choose yet.

// makeTyping: value() and put(text) read and write the field; send(text) sends one text and returns a promise; commit()
// makes the keyboard finish the word it is at, which ends the composing. wait runs a function a moment later, for
// keyboards that never say the word is finished.
//
// The text stays in the field until the instance has it. The field is not locked meanwhile (that would put the keyboard
// away), so only what was sent is taken out of it, and not before a word that has been begun since is finished.
export function makeTyping({ send, value, put, commit, wait = (f) => setTimeout(f, 250) }) {
  let composing = false;
  let wanted = false;
  let busy = false;
  let sent = '';
  const clear = () => {
    if (sent && value().startsWith(sent)) put(value().slice(sent.length));
    sent = '';
  };
  const go = () => {
    wanted = false;
    clear();
    const text = value();
    if (!text) return;
    if (busy) { wanted = true; return; } // what was added since goes when this one has arrived
    busy = true;
    send(text).then(() => {
      busy = false;
      sent = text;
      if (composing) return; // end takes it from here
      clear();
      if (wanted) go();
    }, () => { busy = wanted = false; });
  };
  return {
    start() { composing = true; },
    end() {
      composing = false;
      clear();
      if (wanted) go();
    },
    // the keyboard's own Enter while composing picks the word and sends nothing
    enter(event) { return !composing && !event.isComposing && event.keyCode !== 229; },
    // the send button
    submit() {
      if (!composing) { go(); return; }
      wanted = true;
      commit();
      wait(() => { if (wanted) { composing = false; go(); } });
    },
  };
}
