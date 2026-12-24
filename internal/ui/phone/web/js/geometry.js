// Where the picture and the buttons go on the page of one instance, and which place of the picture a finger is on.

const SIDE = 60; // a black bar has to be this wide to hold the buttons

const clamp = (v, a, b) => Math.max(a, Math.min(b, v));

// arrange: W, H, the page in px; lying, the phone is held sideways (the page's shape does not say it while the keyboard
// takes half of it); insets {t, r, b, l}, the safe area; turned, the page is shown turned by 90 degrees (clockwise);
// typing, the keyboard is up; ratio, width by height of the picture; notch 'l' | 'r' | null, the side the camera is on
// when the phone lies.
//
// The answer, in the coordinates of the turned page: {land, turned, W, H, ins, x, y, w, h (the picture), tall, flip (the
// buttons change sides), mode}. mode: port, the picture above and the buttons below; side, the buttons in the black bars;
// under, in the free room below the picture; grip, no room anywhere, so a grip at the edge opens them; keys, lying with
// the keyboard up.
export function arrange({ W, H, lying = W > H, insets, turned = false, typing = false, ratio = 16 / 9, notch = null }) {
  const w = turned ? H : W;
  const h = turned ? W : H;
  const ins = turned ? { l: insets.t, r: insets.b, t: insets.r, b: insets.l } : insets;
  const land = turned ? !lying : lying;
  const fit = (a, b) => { const x = Math.max(0, Math.min(a, b * ratio)); return { w: x, h: x / ratio }; };
  let mode;
  let s;
  let x;
  let y;
  if (land && typing) {
    mode = 'keys';
    const room = h - 62 - ins.t;
    s = fit(w - ins.l - ins.r, room);
    x = (w - s.w) / 2;
    y = ins.t + (room - s.h) / 2;
  } else if (land) {
    mode = 'side';
    s = fit(w, h);
    x = (w - s.w) / 2;
    y = (h - s.h) / 2;
    if (x < SIDE) {
      const less = fit(w - SIDE * 2, h);
      const spare = h - s.h;
      if (less.w / s.w > 0.93) { // a slightly smaller picture makes the room
        s = less;
        x = (w - s.w) / 2;
        y = (h - s.h) / 2;
      } else if (spare >= 64) {
        mode = 'under';
        y = Math.max(ins.t, (spare - 92) / 2);
      } else mode = 'grip';
    }
  } else {
    mode = 'port';
    y = ins.t + 52;
    s = ratio > 1 ? fit(w, h - y - (typing ? 62 : 200)) : fit(w, h - y - (typing ? 140 : 108) - ins.b);
    x = (w - s.w) / 2;
  }
  // the buttons stay at the phone's lower end, like the system's own, so away from the camera
  const eye = turned ? 'l' : notch || (Math.abs(ins.l - ins.r) > 8 ? (ins.l > ins.r ? 'l' : 'r') : null);
  return { land, turned, mode, W: w, H: h, ins, x, y, w: s.w, h: s.h, tall: ratio < 1, flip: land && eye === 'r' };
}

// toPage: a place on the glass (px from the page's corner) in the coordinates of the page, which may be turned.
export const toPage = (p, turned, W) => (turned ? { x: p.y, y: W - p.x } : { x: p.x, y: p.y });

// toPicture: that place on the picture, 0–1. The black bars are not the picture: inside is false there.
export function toPicture(p, box) {
  const x = (p.x - box.x) / box.w;
  const y = (p.y - box.y) / box.h;
  return { x: clamp(x, 0, 1), y: clamp(y, 0, 1), inside: x >= 0 && x <= 1 && y >= 0 && y <= 1 };
}
