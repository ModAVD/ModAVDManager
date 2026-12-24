// One instance's picture stream: opened, read, decoded and drawn. Only the newest picture is drawn; one that came while the
// last was being decoded replaces it.

import { makeReader, jsonOf, KIND } from './stream.js';
import { refusal, heard } from './net.js';
import { decode, drawInto } from './thumbs.js';

const FIRST = 10000; // ms until the first bytes
const SILENCE = 25000; // the computer says something every 10 s, so after this the line is dead

// openScreen starts the stream and returns a function that ends it. on: {pending(), size({w, h, layout}), up(), picture(bytes) (a
// picture is on the canvas; its JPEG), chunk(waiting) (for the quality), end(why) (nothing more comes: taken, off,
// removed, lost, or the code of a refusal)}. end is called once, and not after the function was.
export function openScreen({ index, level, take, canvas, on }) {
  const stop = new AbortController();
  let over = false;
  let dog = 0;
  let next = null;
  let incoming = null;
  let drawing = false;

  const end = (why) => {
    if (over) return;
    over = true;
    clearTimeout(dog);
    stop.abort();
    on.end(why);
  };
  const watch = (ms) => { clearTimeout(dog); dog = setTimeout(() => end('lost'), ms); };

  async function draw() {
    if (drawing) return;
    drawing = true;
    while (next && !over) {
      const { bytes, size } = next;
      next = null;
      try {
        const picture = await decode(new Blob([bytes], { type: 'image/jpeg' }));
        // A size packet can overtake a JPEG still decoding, even without a
        // change of aspect ratio. Commit the pixels and the mapping together.
        if (!over && size === incoming) {
          drawInto(canvas, picture);
          on.size(size);
          on.picture(bytes);
        }
        picture.close?.();
      } catch { /* a broken picture: the next one comes */ }
    }
    drawing = false;
  }

  const reader = makeReader((kind, body) => {
    if (over) return;
    if (kind === KIND.END) { end(jsonOf(body).why || 'lost'); return; }
    if (kind === KIND.SIZE) {
      const { w, h, layout } = jsonOf(body);
      if (!(w > 0 && h > 0)) { end('lost'); return; }
      incoming = { w, h, layout: typeof layout === 'string' ? layout : null };
      next = null;
      on.pending();
    } else if (kind === KIND.FRAME && incoming) { next = { bytes: body, size: incoming }; draw(); }
    on.up();
  });

  (async () => {
    watch(FIRST);
    const { edge, fps, q } = level;
    const res = await fetch(`/r/instances/${index}/screen?edge=${edge}&fps=${fps}&q=${q}&layout=1${take ? '&take=1' : ''}`, {
      signal: stop.signal, cache: 'no-store', credentials: 'same-origin', headers: { 'X-ModAVD': '1' }, // no page of another origin can send it
    });
    if (!res.ok) { const e = await refusal(res); end(e.status === 401 ? 'unpaired' : e.code === 'too_many' ? 'full' : e.code); return; }
    const from = res.body.getReader();
    for (;;) {
      const { done, value } = await from.read();
      if (over) return;
      if (done) break;
      watch(SILENCE);
      heard.at = performance.now();
      on.chunk(reader.partial);
      if (over) return;
      reader.push(value);
    }
    end('lost');
  })().catch(() => end('lost'));

  return () => { over = true; clearTimeout(dog); stop.abort(); };
}
