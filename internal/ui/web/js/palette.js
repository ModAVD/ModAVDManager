// The interface colour (设置 → 颜色): one picked colour and the whole page follows it.
//  - The light and dark values in tokens.css are the base. A picked colour only changes hue and chroma, never the
//    lightness steps, so every colour gives the same page in another hue.
//  - Text on the main button and coloured text on tinted ground are darkened (lightened in the dark theme) until they
//    reach a contrast of 4.5.
//  - The colours of an error, a warning and a success stay as they are, whatever is picked.
//  - The neutrals (ground, text, lines, the mountains of a stopped instance) take a little of the picked hue.
// Everything is computed in OKLCH: the same L looks equally light in every hue. No imports: scripts/test_palette.mjs
// loads this file as it is.

const lin = (v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
const gam = (v) => (v <= 0.0031308 ? v * 12.92 : 1.055 * v ** (1 / 2.4) - 0.055);

export function toLch([r, g, b]) {
  const [R, G, B] = [r, g, b].map(lin);
  const l = Math.cbrt(0.4122214708 * R + 0.5363325363 * G + 0.0514459929 * B);
  const m = Math.cbrt(0.2119034982 * R + 0.6806995451 * G + 0.1073969566 * B);
  const s = Math.cbrt(0.0883024619 * R + 0.2817188376 * G + 0.6299787005 * B);
  const x = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s;
  const y = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s;
  return [0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s, Math.hypot(x, y), ((Math.atan2(y, x) * 180) / Math.PI + 360) % 360];
}

const raw = (L, C, H) => {
  const a = C * Math.cos((H * Math.PI) / 180);
  const b = C * Math.sin((H * Math.PI) / 180);
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s, -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s];
};

// What a screen cannot show loses chroma, never lightness or hue.
export function fromLch(L, C, H) {
  let c = C;
  let v = raw(L, c, H);
  for (let i = 0; i < 40 && v.some((x) => x < -0.0005 || x > 1.0005); i++) {
    c *= 0.95;
    v = raw(L, c, H);
  }
  return v.map((x) => Math.min(1, Math.max(0, gam(Math.min(1, Math.max(0, x))))));
}

// parse reads #RGB, #RRGGBB and rgb() / rgba(): {rgb: three numbers 0–1, a}, or null.
export function parse(text) {
  const s = String(text ?? '').trim();
  const h = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(s);
  if (h) {
    const x = h[1].length === 3 ? [...h[1]].map((q) => q + q).join('') : h[1];
    return { rgb: [0, 2, 4].map((i) => parseInt(x.slice(i, i + 2), 16) / 255), a: 1 };
  }
  const n = /^rgba?\(([^)]+)\)$/.exec(s)?.[1].split(/[\s,/]+/).filter(Boolean).map(Number);
  return n && n.length >= 3 && n.every(Number.isFinite) ? { rgb: n.slice(0, 3).map((x) => x / 255), a: n[3] ?? 1 } : null;
}

export const hex = (rgb) => '#' + rgb.map((x) => Math.round(x * 255).toString(16).padStart(2, '0')).join('').toUpperCase();
const css = (rgb, a) => (a === 1 ? hex(rgb) : `rgba(${rgb.map((x) => Math.round(x * 255)).join(', ')}, ${a})`);
const lum = (rgb) => {
  const [r, g, b] = rgb.map(lin);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
export const contrast = (a, b) => {
  const x = lum(a);
  const y = lum(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
};
// a half transparent tint as it looks on the ground under it
export const over = (top, a, under) => top.map((x, i) => x * a + under[i] * (1 - a));

// The ready-made colours: h hue, c chroma; l is the main colour's own lightness (graphite only). The default has
// neither: it is tokens.css as written.
export const DEFAULT = 'coral';
export const PRESETS = [
  { id: DEFAULT },
  { id: 'amber', h: 64, c: 0.135 },
  { id: 'pine', h: 158, c: 0.115 },
  { id: 'lake', h: 208, c: 0.105 },
  { id: 'sea', h: 257, c: 0.17 },
  { id: 'wist', h: 298, c: 0.165 },
  { id: 'sakura', h: 357, c: 0.16 },
  { id: 'graphite', h: 50, c: 0.012, l: 0.36 },
];

// 更多颜色: 12 hues in three strengths (vivid, soft, plain).
export const GRID = [0.18, 0.1, 0.05].flatMap((c) => Array.from({ length: 12 }, (_, i) => {
  const h = (i * 30 + 28) % 360;
  return { id: `${h}-${Math.round(c * 1000)}`, h, c };
}));

// ofHex is the colour for a code the user typed or picked from the screen. A grey one is graphite of that lightness.
export function ofHex(text) {
  const m = /^#?([0-9a-f]{6})$/i.exec(String(text ?? '').trim());
  if (!m) return null;
  const id = '#' + m[1].toUpperCase();
  const [L, C, H] = toLch(parse(id).rgb);
  return C < 0.025 ? { id, h: 50, c: 0.012, l: Math.min(0.45, L) } : { id, h: Math.round(H), c: Math.min(0.2, Math.max(0.04, C)) };
}

// byId is the colour of a saved id: a preset's name, hue-chroma as in GRID, or #RRGGBB. Anything else is the default,
// so a file written by a later version shows the default colours instead of failing.
export function byId(id) {
  const p = PRESETS.find((x) => x.id === id);
  if (p) return p;
  const m = /^(\d{1,3})-(\d{1,3})$/.exec(String(id ?? ''));
  if (m && Number(m[1]) < 360 && Number(m[2]) <= 200) return { id: m[0], h: Number(m[1]), c: Number(m[2]) / 1000 };
  return ofHex(id) || PRESETS[0];
}

const NEUTRAL = ['--desk', '--tile', '--panel', '--well', '--well-2', '--hover', '--press', '--line', '--line-2', '--field-line',
  '--ink', '--ink-2', '--ink-3', '--cocoa', '--dock', '--dock-on', '--seg-on', '--sky-1', '--sky-2', '--ridge-1', '--ridge-2',
  '--peak', '--peak-2', '--sun', '--sun-ink', '--screen', '--scrim'];
const SHADOW = ['--shadow-1', '--shadow-2', '--shadow-3'];
const ACCENT = ['--coral', '--coral-hover', '--on-coral', '--coral-tint', '--coral-tint-2', '--coral-ink', '--glow', '--lit-1', '--lit-2', '--lit-sky'];
export const NAMES = [...NEUTRAL, ...SHADOW, ...ACCENT];

// derive: base is one theme's values (name -> text) as tokens.css has them, p a colour, dark which theme it is. The
// answer is what to set on top of tokens.css; empty for the default colour.
export function derive(base, p, dark) {
  if (!p || p.h == null) return {};
  const out = {};
  const grey = p.c < 0.03;
  const H = p.h;
  const at = (k) => parse(base[k]);
  const [L0base, C0] = toLch(at('--coral').rgb);
  const k = p.c / C0;
  const tone = grey ? 0.45 : 1;
  const neutral = (rgb) => {
    const [L, C] = toLch(rgb);
    return fromLch(L, Math.min(C, 0.03) * tone, H);
  };
  for (const n of NEUTRAL) {
    const v = at(n);
    out[n] = css(neutral(v.rgb), v.a);
  }
  for (const n of SHADOW) {
    out[n] = base[n].replace(/rgba\((\d+), (\d+), (\d+), ([\d.]+)\)/g, (_, r, g, b, a) => css(neutral([r, g, b].map((x) => x / 255)), Number(a)));
  }
  const tile = parse(out['--tile']).rgb;
  const desk = parse(out['--desk']).rgb;
  // from the base lightness, a step at a time darker (lighter in the dark theme) until the contrast is enough
  const until = (L, c, ok, dir) => {
    let x = L;
    for (let i = 0; i < 60 && !ok(fromLch(x, c, H)); i++) x += dir * 0.008;
    return Math.min(0.97, Math.max(0.12, x));
  };
  const dir = dark ? 1 : -1;
  const on = dark ? fromLch(0.2, Math.min(0.05, p.c * 0.35), H) : [1, 1, 1];
  const L1 = until(p.l != null ? (dark ? 0.88 : p.l) : L0base, p.c, (v) => contrast(v, on) >= (dark ? 6 : 4.55) && contrast(v, tile) >= 3.2, dir);
  const solid = fromLch(L1, p.c, H);
  out['--coral'] = css(solid, 1);
  out['--on-coral'] = css(on, 1);
  out['--coral-hover'] = css(fromLch(L1 + (dark ? 0.05 : -0.055), p.c, H), 1);
  for (const n of ['--coral-tint', '--coral-tint-2']) {
    const v = at(n);
    if (v.a < 1) out[n] = css(solid, v.a);
    else {
      const [L, C] = toLch(v.rgb);
      out[n] = css(fromLch(L, C * Math.min(1.1, Math.max(0.35, k)), H), 1);
    }
  }
  const t2 = parse(out['--coral-tint-2']);
  const tint = over(t2.rgb, t2.a, tile);
  const [LI, CI] = toLch(at('--coral-ink').rgb);
  out['--coral-ink'] = css(fromLch(until(p.l != null ? L1 : LI, CI * k, (v) => contrast(v, tint) >= 4.6 && contrast(v, desk) >= 4.6, dir), CI * k, H), 1);
  for (const n of ['--glow', '--lit-1', '--lit-2', '--lit-sky']) {
    const [L, C] = toLch(at(n).rgb);
    out[n] = css(fromLch(grey ? L * (dark ? 1 : 0.86) : L, C * Math.min(1.1, k), H), 1);
  }
  return out;
}

// chipOf is what a swatch shows: the main colour and the colour of the tick on it.
export function chipOf(base, p, dark) {
  const v = derive(base, p, dark);
  return { fill: v['--coral'] || base['--coral'], tick: v['--on-coral'] || base['--on-coral'] };
}
