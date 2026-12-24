// The picture of an instance that is not running: the mountains of the app icon. They are grey while it is off; while it
// starts, the coral rises from the foot to the top, and the top is reached when it is up. Only shapes and the colour
// variables of tokens.css (as attributes, not styles), so it follows the theme and the interface colour by itself.

const SVGNS = 'http://www.w3.org/2000/svg';
let ids = 0;

// a far and a near ridge; three pairs and five places of the peak, so neighbours do not look alike
const RIDGES = [
  ['M0 124 L26 112 L44 118 L74 92 L96 104 L118 96 L150 122 L320 150 V180 H0Z', 'M0 146 L34 132 L58 138 L92 116 L120 134 L158 128 L196 152 L320 140 V180 H0Z'],
  ['M0 138 L40 120 L70 128 L112 104 L150 130 L210 112 L252 92 L284 108 L320 98 V180 H0Z', 'M0 156 L52 142 L98 150 L150 138 L214 140 L262 122 L296 132 L320 126 V180 H0Z'],
  ['M0 108 L22 100 L48 116 L86 108 L128 130 L190 122 L236 134 L282 118 L320 126 V180 H0Z', 'M0 132 L30 124 L64 140 L110 132 L160 150 L230 142 L276 148 L320 140 V180 H0Z'],
];
const SHIFTS = [0, -46, 18, -20, 34];
const PEAK = 'M88 180 L136 136 L152 130 L182 92 L194 82 L204 80 L214 88 L224 106 L242 120 L254 140 L292 160 L316 180Z';
const SHADE = 'M204 80 L214 88 L224 106 L242 120 L254 140 L292 160 L316 180 H232 L220 152 L206 134 L212 112Z';
const SNOW = 'M182 92 L194 82 L204 80 L214 88 L219 97 L209 103 L203 97 L195 106 L188 99 L176 104Z';
const peak = (face, shade) => `<path d="${PEAK}" fill="${face}"/><path d="${SHADE}" fill="${shade}"/>`;

// landscape: {el, light(p)}; seed (an instance's number) picks the ridges, light(p) with p 0–1 is how far it is lit.
export function landscape(seed = 0) {
  const id = 'land' + ++ids;
  const [far, near] = RIDGES[seed % RIDGES.length];
  const el = document.createElementNS(SVGNS, 'svg');
  el.setAttribute('class', 'land');
  el.setAttribute('viewBox', '0 0 320 180');
  el.setAttribute('preserveAspectRatio', 'xMidYMax slice');
  el.setAttribute('aria-hidden', 'true');
  el.innerHTML = `<defs>
    <linearGradient id="${id}s" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="var(--sky-1)"/><stop offset="1" stop-color="var(--sky-2)"/></linearGradient>
    <linearGradient id="${id}d" x1="0" y1="1" x2="0" y2="0"><stop offset="0" stop-color="var(--lit-sky)"/><stop offset="1" stop-color="var(--lit-sky)" stop-opacity="0"/></linearGradient>
    <clipPath id="${id}b"><rect width="318.5" height="180"/></clipPath>
    <clipPath id="${id}c"><rect class="rise" x="0" y="180" width="320" height="0"/></clipPath></defs>
    <rect width="320" height="180" fill="url(#${id}s)"/><rect class="dawn" width="320" height="180" fill="url(#${id}d)" opacity="0"/>
    <path d="${far}" fill="var(--ridge-1)"/>
    <g clip-path="url(#${id}b)"><g transform="translate(${SHIFTS[seed % SHIFTS.length]} 0)">${peak('var(--peak)', 'var(--peak-2)')}<g clip-path="url(#${id}c)">${peak('var(--lit-1)', 'var(--lit-2)')}</g>
    <path d="${SNOW}" fill="var(--sky-1)" opacity=".5"/></g></g>
    <path d="${near}" fill="var(--ridge-2)"/>`;
  const rise = el.querySelector('.rise');
  const dawn = el.querySelector('.dawn');
  let shown = 0;
  return {
    el,
    light(p) {
      if (p === shown) return;
      shown = p;
      const height = 102 * p; // the peak's top is at 78 of 180
      rise.setAttribute('y', (180 - height).toFixed(1));
      rise.setAttribute('height', height.toFixed(1));
      dawn.setAttribute('opacity', (p > 0 ? 0.35 + p * 0.65 : 0).toFixed(2));
    },
  };
}
