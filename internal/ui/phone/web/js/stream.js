// The picture stream of GET /r/instances/{i}/screen, cut into its messages: 4 bytes of length (big-endian, of what
// comes after the kind), 1 byte of kind, then that many bytes. The network cuts it anywhere.

export const KIND = { ALIVE: 0, SIZE: 1, FRAME: 2, END: 3 };
// a JPEG with a side of 1600 is far below this: a longer message means the stream is not what it should be
export const LIMIT = 4 << 20;

// makeReader(got): push(bytes) calls got(kind, body) for every message that is complete; body is a copy of its own.
// It throws on a message over LIMIT. partial says whether a message has begun and not ended.
export function makeReader(got) {
  const head = new Uint8Array(5);
  let inHead = 0;
  let body = null;
  let inBody = 0;
  return {
    get partial() { return inHead > 0; },
    push(bytes) {
      let at = 0;
      while (at < bytes.length) {
        if (!body) {
          while (inHead < 5 && at < bytes.length) head[inHead++] = bytes[at++];
          if (inHead < 5) return;
          const size = new DataView(head.buffer).getUint32(0);
          if (size > LIMIT) throw new Error('message too long: ' + size);
          body = new Uint8Array(size);
          inBody = 0;
        }
        const part = bytes.subarray(at, at + body.length - inBody);
        body.set(part, inBody);
        inBody += part.length;
        at += part.length;
        if (inBody < body.length) return;
        const whole = body;
        body = null;
        inHead = 0;
        got(head[4], whole);
      }
    },
  };
}

// jsonOf reads the body of a SIZE or END message; anything that is not an object is {}.
export function jsonOf(body) {
  try {
    const v = JSON.parse(new TextDecoder().decode(body));
    return v && typeof v === 'object' ? v : {};
  } catch { return {}; }
}
