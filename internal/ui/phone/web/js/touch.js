// The rings and trails of the fingers on the picture: the instance shows a tap only when its next picture comes, and a finger
// wants an answer at once.

const TRAIL = 420; // ms a point of the trail stays
const FADE = 340; // ms the ring takes to go

// makeTrails(canvas): down / move / up take an id and a place on the picture (0–1). It draws only while there is something.
export function makeTrails(canvas) {
  const fingers = new Map();
  let frame = 0;
  let glow = '255,107,85';
  const run = () => { if (!frame) frame = requestAnimationFrame(draw); };

  // from the tail to the finger ever wider and stronger
  function ribbon(g, points, r, colour, alpha) {
    if (points.length < 2) return;
    const last = points.length - 1;
    const left = [];
    const right = [];
    points.forEach(([x, y], i) => {
      const a = points[Math.max(0, i - 1)];
      const b = points[Math.min(last, i + 1)];
      const d = Math.hypot(b[0] - a[0], b[1] - a[1]) || 1;
      const k = (r * i) / last / d;
      left.push([x - (b[1] - a[1]) * k, y + (b[0] - a[0]) * k]);
      right.unshift([x + (b[1] - a[1]) * k, y - (b[0] - a[0]) * k]);
    });
    const fade = g.createLinearGradient(...points[0], ...points[last]);
    fade.addColorStop(0, `rgba(${colour},0)`);
    fade.addColorStop(1, `rgba(${colour},${alpha})`);
    g.fillStyle = fade;
    g.beginPath();
    [...left, ...right].forEach((p, i) => (i ? g.lineTo(...p) : g.moveTo(...p)));
    g.fill();
  }

  function draw() {
    frame = 0;
    const now = performance.now();
    const w = canvas.clientWidth;
    const h = canvas.clientHeight;
    const scale = Math.min(2, devicePixelRatio || 1);
    if (canvas.width !== Math.round(w * scale) || canvas.height !== Math.round(h * scale)) { canvas.width = Math.round(w * scale); canvas.height = Math.round(h * scale); }
    const g = canvas.getContext('2d');
    g.setTransform(scale, 0, 0, scale, 0, 0);
    g.clearRect(0, 0, w, h);
    for (const [id, f] of fingers) {
      f.points = f.points.filter((p) => now - p.t < TRAIL);
      const out = f.up ? (now - f.up) / FADE : 0;
      if (out >= 1) { fingers.delete(id); continue; }
      const line = f.points.map((p) => [p.x * w, p.y * h]);
      ribbon(g, line, 10, glow, 0.42);
      ribbon(g, line, 2.4, '255,240,230', 0.92);
      const r = f.up ? 22 + 20 * out : 16 + 6 * Math.min(1, (now - f.at) / 110);
      g.fillStyle = `rgba(${glow},${(0.36 * (1 - out)).toFixed(3)})`;
      g.strokeStyle = `rgba(255,244,236,${(0.95 * (1 - out)).toFixed(3)})`;
      g.lineWidth = 2;
      g.beginPath();
      g.arc(f.x * w, f.y * h, r, 0, 7);
      g.fill();
      g.stroke();
    }
    if (fingers.size) run();
  }

  return {
    down(id, p) {
      const c = /^#(..)(..)(..)$/.exec(getComputedStyle(canvas).getPropertyValue('--glow').trim());
      if (c) glow = c.slice(1).map((x) => parseInt(x, 16)).join();
      const now = performance.now();
      fingers.set(id, { ...p, at: now, up: 0, points: [{ ...p, t: now }] });
      run();
    },
    move(id, p) { const f = fingers.get(id); if (f && !f.up) { Object.assign(f, p); f.points.push({ ...p, t: performance.now() }); run(); } },
    up(id) { const f = fingers.get(id); if (f && !f.up) { f.up = performance.now(); run(); } },
    clear() { for (const id of fingers.keys()) this.up(id); },
  };
}
