// QR codes, written for this page from the standard (ISO/IEC 18004), with no code of others: text as bytes, error correction
// level M, versions 1 to 6. That is up to 106 bytes; the address of a phone page with its secret has about 65.
//
//   qr(text) -> {size, dark(x, y)}; the light border of four modules around it is the caller's

// by version: blocks, data bytes and correction bytes of each block
const BLOCKS = [[1, 16, 10], [1, 28, 16], [1, 44, 26], [2, 32, 18], [2, 43, 24], [4, 27, 16]];
const MASKS = [
  (x, y) => (x + y) % 2 === 0, (x, y) => y % 2 === 0, (x) => x % 3 === 0, (x, y) => (x + y) % 3 === 0,
  (x, y) => ((y >> 1) + Math.floor(x / 3)) % 2 === 0, (x, y) => (x * y) % 2 + (x * y) % 3 === 0,
  (x, y) => ((x * y) % 2 + (x * y) % 3) % 2 === 0, (x, y) => ((x + y) % 2 + (x * y) % 3) % 2 === 0];

// a product in GF(2^8) with the polynomial x^8 + x^4 + x^3 + x^2 + 1
function times(a, b) {
  let out = 0;
  for (; b; b >>= 1) {
    if (b & 1) out ^= a;
    a = (a << 1) ^ (a & 128 ? 0x11d : 0);
  }
  return out;
}

// the Reed-Solomon correction bytes of a block: what is left of it divided by (x - 1)(x - 2)(x - 4)…
function correction(block, count) {
  let divisor = [1]; // the highest power first
  for (let i = 0, root = 1; i < count; i++, root = times(root, 2)) divisor = [...divisor, 0].map((c, k) => c ^ (k ? times(divisor[k - 1], root) : 0));
  const rest = new Array(count).fill(0);
  for (const byte of block) {
    const lead = byte ^ rest.shift();
    rest.push(0);
    for (let k = 0; k < count; k++) rest[k] ^= times(divisor[k + 1], lead);
  }
  return rest;
}

// the bytes that are drawn: mode, length and text, filled up, cut into blocks and dealt out in turns
function encode(text) {
  const bytes = [...new TextEncoder().encode(text)];
  const version = 1 + BLOCKS.findIndex(([blocks, data]) => bytes.length + 2 <= blocks * data);
  if (!version) throw new RangeError('too long for a QR code: ' + bytes.length);
  const [blocks, data, extra] = BLOCKS[version - 1];
  const nibbles = [4, bytes.length >> 4, bytes.length & 15, ...bytes.flatMap((b) => [b >> 4, b & 15]), 0]; // 4: bytes; 0: the end
  const all = [];
  for (let i = 0; i < nibbles.length; i += 2) all.push(nibbles[i] << 4 | nibbles[i + 1]);
  for (let fill = 0xec; all.length < blocks * data; fill ^= 0xec ^ 0x11) all.push(fill);
  const parts = Array.from({ length: blocks }, (_, k) => all.slice(k * data, (k + 1) * data));
  const checks = parts.map((part) => correction(part, extra));
  const deal = (rows, length) => Array.from({ length }, (_, i) => rows.map((row) => row[i])).flat();
  return { version, words: [...deal(parts, data), ...deal(checks, extra)] };
}

// level M (00) and the mask with their ten correction bits
function formatBits(mask) {
  let rest = mask << 10;
  for (let i = 12; i >= 10; i--) if (rest >> i & 1) rest ^= 0x537 << (i - 10);
  return (mask << 10 | rest) ^ 0x5412;
}

// how hard a pattern is to read: runs of one colour, blocks, what looks like a finder, too much of one colour
function penalty(m, size) {
  let score = 0;
  let dark = 0;
  for (let a = 0; a < size; a++) {
    for (const line of [m[a].join(''), m.map((row) => row[a]).join('')]) {
      for (const run of line.match(/0{5,}|1{5,}/g) || []) score += run.length - 2;
      score += 40 * ((line.match(/(?=10111010000)/g) || []).length + (line.match(/(?=00001011101)/g) || []).length);
    }
    for (let b = 0; b < size; b++) {
      dark += m[a][b];
      if (a && b && m[a][b] === m[a - 1][b] && m[a][b] === m[a][b - 1] && m[a][b] === m[a - 1][b - 1]) score += 3;
    }
  }
  return score + 10 * Math.floor(Math.abs(20 * dark - 10 * size * size) / (size * size));
}

export function qr(text) {
  const { version, words } = encode(text);
  const size = 17 + 4 * version;
  const m = Array.from({ length: size }, () => new Array(size).fill(0)); // m[y][x]
  const fixed = m.map((row) => [...row]);
  const put = (x, y, on) => { if (m[y]?.[x] !== undefined) { m[y][x] = Number(on); fixed[y][x] = 1; } };
  // rings around a middle: a finder is 9 wide with its light border, the alignment pattern 5
  const rings = (cx, cy, reach, light) => {
    for (let y = -reach; y <= reach; y++) for (let x = -reach; x <= reach; x++) put(cx + x, cy + y, !light.includes(Math.max(Math.abs(x), Math.abs(y))));
  };
  for (let i = 0; i < size; i++) for (const [x, y] of [[i, 6], [6, i]]) put(x, y, i % 2 === 0);
  for (const [x, y] of [[3, 3], [size - 4, 3], [3, size - 4]]) rings(x, y, 4, [2, 4]);
  if (version > 1) rings(size - 7, size - 7, 2, [1]);
  const format = (mask) => {
    const bits = formatBits(mask);
    for (let i = 0; i < 15; i++) {
      const on = bits >> i & 1;
      put(8, i < 6 ? i : i < 8 ? i + 1 : size - 15 + i, on); // down column 8
      put(i < 8 ? size - 1 - i : i === 8 ? 7 : 14 - i, 8, on); // along row 8
    }
    put(8, size - 8, 1);
  };
  format(0);
  // the bits go up and down in columns two wide, from the right
  let k = 0;
  for (let right = size - 1, up = true; right > 0; right -= right === 8 ? 3 : 2, up = !up) {
    for (let i = 0; i < size; i++) for (const x of [right, right - 1]) {
      const y = up ? size - 1 - i : i;
      if (!fixed[y][x]) m[y][x] = words[k >> 3] >> (7 - (k++ & 7)) & 1; // past the end: 0
    }
  }
  const flip = (mask) => { for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) if (!fixed[y][x] && MASKS[mask](x, y)) m[y][x] ^= 1; };
  const scores = MASKS.map((_, mask) => {
    flip(mask);
    format(mask);
    const score = penalty(m, size);
    flip(mask);
    return score;
  });
  const best = scores.indexOf(Math.min(...scores));
  flip(best);
  format(best);
  return { size, dark: (x, y) => m[y]?.[x] === 1 };
}

// The dark modules as the d of one SVG path, a rectangle for every run in a row.
export function qrPath({ size, dark }) {
  let d = '';
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (!dark(x, y)) continue;
      const from = x;
      while (dark(x + 1, y)) x++;
      d += `M${from} ${y}h${x + 1 - from}v1H${from}z`;
    }
  }
  return d;
}
