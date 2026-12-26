// What a refused pairing means for the page.

// secretOf: the one-time string of the QR code, from the address's #p=…; '' when there is none
export const secretOf = (hash) => /^#p=([\w.~-]{8,200})$/.exec(hash || '')?.[1] || '';

// digitsOf: what was typed or pasted (482 716, full-width digits), as digits
export const digitsOf = (text) => text.normalize('NFKC').replace(/\D/g, '');

// typedOver: what the field holds after a key. before: the digits it held; bad: they were a wrong code, so the next digit
// begins a new one, and deleting clears them all.
export function typedOver(before, text, bad) {
  const digits = digitsOf(text);
  if (!bad) return digits.slice(0, 6);
  if (digits.length < before.length) return '';
  return (digits.startsWith(before) ? digits.slice(before.length) : digits).slice(0, 6);
}

// away: what POST /r/pair and /r/hello say to a phone that is not in the computer's network, where only the QR code counts and
// somebody at the computer has to allow it. ticket: the QR code was good, and the computer was asked. A text of T.pair, or ''
// when this phone is in the network, or the answer says neither.
export function away(e, ticket = false) {
  if (e.code === 'scan') return 'scan';
  if (!ticket) return '';
  return { refused: 'denied', pair_over: 'late', pair_full: 'full' }[e.code] || '';
}

// verdict: e, the Refused of POST /r/pair; scanned, it was the QR code's string; left, how many tries there were before
// this one (0: not known); asked, the computer had shown a code for this phone. {say: a text of T.pair, n, top (it stands above the title), again (the computer has to show a
// new code, so ask it to)}, or {offline: true}.
export function verdict(e, { scanned = false, left = 0, asked = false } = {}) {
  if (e.code === 'offline') return { offline: true };
  if (e.code === 'refused') return { say: 'refused', top: true };
  if (e.code === 'slow_down' || e.status === 429) return { say: 'often' };
  if (e.code === 'pair_full') return { say: 'full' };
  if (scanned) return { say: 'stale', top: true, again: true };
  if (e.code === 'pair_wrong' && e.data.left > 0) return { say: 'wrong', n: e.data.left };
  if (e.code === 'pair_wrong') return { say: 'over', again: true };
  // used up or out of time; which of the two is known only when this was the last try
  if (e.code === 'pair_over') return { say: left === 1 ? 'over' : 'expired', again: true };
  // the computer forgets a code that is out of time, and then says that it waits for none
  return { say: asked ? 'expired' : 'closed', again: true };
}
