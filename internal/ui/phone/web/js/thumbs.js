// The still pictures of the cards: fetched one after the other, only for the ones in sight, and not at all while the page
// is behind another app.

import { request } from './net.js';

const AT_ONCE = 2; // a browser keeps about six connections to one computer, and two of them are always open

export async function decode(blob) {
  if (globalThis.createImageBitmap) return createImageBitmap(blob);
  const url = URL.createObjectURL(blob);
  try {
    const img = new Image();
    img.src = url;
    await img.decode();
    return img;
  } finally { URL.revokeObjectURL(url); }
}

export function drawInto(canvas, picture) {
  if (canvas.width !== picture.width || canvas.height !== picture.height) {
    canvas.width = picture.width;
    canvas.height = picture.height;
  }
  canvas.getContext('2d').drawImage(picture, 0, 0);
}

const get = async (index, edge) => decode(await (await request('GET', `/r/instances/${index}/thumb?edge=${edge}`)).blob());

// makeThumbs: wanted() lists {index, edge, every (ms), draw(picture)} of what is in sight now ([] while the page is hidden
// or not connected); tick() starts what is due, called by one timer of the page. failed(e): a picture did not come.
export function makeThumbs({ wanted, fetchOne = get, now = () => performance.now(), failed = () => {} }) {
  const last = new Map(); // index -> when it was asked for
  const busy = new Set();
  return {
    // again: the next tick asks for them all
    again() { last.clear(); },
    tick() {
      const due = wanted().filter((w) => !busy.has(w.index) && now() - (last.get(w.index) ?? -Infinity) >= w.every)
        .sort((a, b) => (last.get(a.index) ?? -Infinity) - (last.get(b.index) ?? -Infinity));
      for (const w of due.slice(0, Math.max(0, AT_ONCE - busy.size))) {
        busy.add(w.index);
        last.set(w.index, now());
        fetchOne(w.index, w.edge).then((picture) => { w.draw(picture); picture.close?.(); }, failed).finally(() => busy.delete(w.index));
      }
    },
  };
}
