// Mock computer for work on the phone page: node internal/ui/phone/dev/serve.mjs, then http://127.0.0.1:4187/?…
// It replaces fetch('/r/…') and EventSource with an in-memory fake that follows the phone section of internal/ui/API.md.
// It lies outside web/, which is all that is built into the program, so it can be neither shipped nor asked for.
//
//   n=6         how many instances (0–9)           view=1      this phone can only view
//   paired=0    not paired: the code is 482716     left=5      tries left; pair=closed|refused|over|full|slow answers that
//   states=…    comma-separated states of the instances, in their order (on, off, boot, grace, stop, create, fail, half, blocked)
//   portrait=1  the first one is upright           field=0     typing finds no field (409 no_field); field=ime_window answers that
//   full=1      too many phones are viewing        slow=1      pictures arrive as over a slow line
//   blind=1     the pictures cannot be read       text=ime_window|ime_unavailable   the running ones take no text
// window.__phone changes it while it runs: cut() / mend(), bye(why) / restore(), take(), set(index, state), control(on), text(code), sent (the inputs), refuse = true.

const q = new URLSearchParams(location.search);
const NAMES = ['明日方舟 · 主号', '明日方舟 · 小号', '星穹铁道', '重返未来 1999', '蔚蓝档案', '碧蓝航线', '日常备用', '公主连结', 'Arknights Daily Main Account'];
const FIRST = ['on', 'on', 'boot', 'off', 'on', 'off', 'on', 'fail', 'off'];
const states = (q.get('states') || '').split(',').filter(Boolean);
const INDEX = [0, 1, 2, 3, 4, 6, 7, 8, 9];
const list = NAMES.slice(0, Number(q.get('n') ?? 6)).map((title, i) => ({
  index: INDEX[i], title, state: states[i] || FIRST[i], portrait: i === 0 && q.get('portrait') === '1', share: 0.42, mode: 'game', note: '',
}));
let paired = q.get('paired') !== '0' && !location.hash.startsWith('#p=');
let control = q.get('view') !== '1';
let text = q.get('text') || '';
let left = Number(q.get('left') || 5);
let cut = false;
let taken = q.get('taken') === '1';
const streams = new Set();
const events = new Set();
const real = window.fetch.bind(window);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// ---- what the computer says
const SECONDS = { boot: 24, create: 150 };
const STEPS = { boot: [['boot1', 0.1], ['boot2', 0.61], ['boot3', 1]], create: [['new1', 0.04], ['new2', 0.76], ['new3', 0.88], ['new4', 1]] };
const shown = (c) => ({
  index: c.index, title: c.title, state: c.state, portrait: c.portrait, note: '', ...(c.state === 'on' && text ? { no_text: text } : {}),
  ...(STEPS[c.state] ? { progress: { step: STEPS[c.state].find(([, at]) => c.share < at)?.[0] || STEPS[c.state].at(-1)[0], share: c.share, left_s: Math.round((1 - c.share) * SECONDS[c.state]) } } : {}),
  ...(c.state === 'grace' || c.state === 'stop' ? { progress: c.state === 'grace' ? { left_s: 3 } : {} } : {}),
});
const all = () => ({ device: { name: 'Pixel', control }, instances: list.map(shown) });
const tell = () => { for (const es of events) es.say('state', all()); };
const find = (index) => list.find((c) => c.index === Number(index));
function set(index, state) {
  const c = find(index);
  c.state = state;
  c.turn = (c.turn || 0) + 1;
  const mine = c.turn;
  const later = (ms, next) => setTimeout(() => { if (c.turn === mine) set(index, next); }, ms);
  if (state === 'boot' || state === 'create') c.share = 0.03;
  if (state === 'grace') later(3000, 'stop');
  if (state === 'stop') later(2500, 'off');
  if (state === 'off') for (const s of streams) if (s.index === c.index) s.end('off');
  tell();
}
if (q.get('hold') !== '1') {
  setInterval(() => {
    const going = list.filter((c) => STEPS[c.state]);
    for (const c of going) { c.share += 0.5 / SECONDS[c.state]; if (c.share >= 1) set(c.index, 'on'); }
    if (going.length) tell();
  }, 500);
}

// ---- pictures: abstract shapes only
const HUES = [[18, 338], [205, 250], [150, 190], [35, 12], [265, 300], [190, 220], [95, 150], [330, 285], [45, 25]];
function paint(c, edge) {
  const [w, h] = c.portrait ? [Math.round((edge * 9) / 16), edge] : [edge, Math.round((edge * 9) / 16)];
  const canvas = document.createElement('canvas');
  canvas.width = w;
  canvas.height = h;
  const g = canvas.getContext('2d');
  const t = performance.now() / 1000 + c.index * 3;
  const [a, b] = HUES[INDEX.indexOf(c.index)];
  const u = Math.min(w, h) / 100;
  const sky = g.createLinearGradient(0, 0, w, h);
  sky.addColorStop(0, `hsl(${a} 45% ${c.mode === 'home' ? 30 : 22}%)`);
  sky.addColorStop(1, `hsl(${b} 50% 42%)`);
  g.fillStyle = sky;
  g.fillRect(0, 0, w, h);
  if (c.mode === 'home') {
    for (let i = 0; i < 12; i++) { g.fillStyle = `hsl(${a + i * 27} 60% 62%)`; g.beginPath(); g.roundRect(w * 0.12 + (i % 6) * w * 0.135, h * 0.25 + Math.floor(i / 6) * h * 0.3, 13 * u, 13 * u, 3.5 * u); g.fill(); }
  } else {
    for (let i = 0; i < 5; i++) { g.fillStyle = `hsl(${b} 45% ${20 + i * 5}% / .8)`; g.beginPath(); g.moveTo(-10, h); for (let x = 0; x <= 10; x++) g.lineTo((x * w) / 10, h * (0.42 + i * 0.1) + Math.sin(x * 1.3 + i * 2 + t * 0.35 * (i + 1)) * 6 * u); g.lineTo(w, h); g.fill(); }
    g.fillStyle = '#fff6ea';
    g.beginPath(); g.arc(w * (0.5 + 0.34 * Math.sin(t * 0.6)), h * 0.55 + Math.sin(t * 2) * 5 * u, 5 * u, 0, 7); g.fill();
    for (let i = 0; i < 6; i++) { g.fillStyle = `hsl(${a + i * 14} 65% 60%)`; g.fillRect(w - (i + 1) * 13 * u, h - 17 * u, 11.5 * u, 15 * u); }
    g.fillStyle = 'rgba(0,0,0,.35)'; g.fillRect(3 * u, 3 * u, 34 * u, 7 * u);
  }
  if (c.tap && performance.now() - c.tap.at < 900) { g.strokeStyle = '#fff'; g.lineWidth = u; g.beginPath(); g.arc(c.tap.x * w, c.tap.y * h, 6 * u, 0, 7); g.stroke(); }
  // not toBlob: a headless browser puts it off for as long as it likes
  return new Blob([Uint8Array.from(atob(canvas.toDataURL('image/jpeg', 0.75).split(',')[1]), (x) => x.charCodeAt(0))], { type: 'image/jpeg' });
}

const message = (kind, body) => {
  const out = new Uint8Array(5 + body.length);
  new DataView(out.buffer).setUint32(0, body.length);
  out[4] = kind;
  out.set(body, 5);
  return out;
};
const words = (o) => new TextEncoder().encode(JSON.stringify(o));

function screen(c, edge, fps, signal) {
  let end;
  const body = new ReadableStream({
    async start(out) {
      const me = { index: c.index, end(why) { if (!streams.delete(me)) return; try { if (why) { out.enqueue(message(3, words({ why }))); out.close(); } else out.error(new TypeError('network')); } catch { /* closed */ } } };
      end = me.end;
      streams.add(me);
      signal?.addEventListener('abort', () => { streams.delete(me); try { out.error(signal.reason); } catch { /* closed */ } });
      await sleep(150);
      let size = '';
      while (streams.has(me)) {
        const jpeg = new Uint8Array(await (await paint(c, edge)).arrayBuffer());
        if (!streams.has(me)) return;
        const now = JSON.stringify(c.portrait ? { w: (edge * 9) / 16, h: edge } : { w: edge, h: (edge * 9) / 16 });
        if (now !== size) { size = now; out.enqueue(message(1, new TextEncoder().encode(now))); }
        const whole = message(2, jpeg);
        if (q.get('slow') === '1') { // in pieces, with the line always busy
          for (let i = 0; i < 10 && streams.has(me); i++) { out.enqueue(whole.slice((whole.length * i) / 10, (whole.length * (i + 1)) / 10)); await sleep(edge > 960 ? 60 : 6); }
        } else out.enqueue(whole);
        await sleep(1000 / fps);
      }
    },
    cancel() { end?.(); },
  });
  return new Response(body, { headers: { 'Content-Type': 'application/octet-stream' } });
}

// ---- requests
const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const no = (status, code, more = {}) => json({ error: { code, ...more } }, status);
const sent = [];
const asked = {}; // path -> how often

async function answer(method, url, init) {
  const { pathname: path, searchParams: arg } = url;
  asked[path] = (asked[path] || 0) + 1;
  const body = init.body ? JSON.parse(init.body) : {};
  await sleep(30);
  if (path === '/r/hello') return { closed: no(403, 'closed'), slow: no(429, 'slow_down') }[q.get('pair')] || json({ wait_s: 120 });
  if (path === '/r/pair') {
    if (q.get('pair') === 'far') return json({ confirm: { number: '47', ticket: 't', wait_s: 120 } }, 202);
    const how = { closed: no(403, 'pair_closed'), refused: no(403, 'refused'), over: no(403, 'pair_over'), full: no(403, 'pair_full'), slow: no(429, 'slow_down') }[q.get('pair')];
    if (how) return how;
    if (body.secret ? body.secret === 'stale-stale-stale' : body.code !== '482716') { left--; return left > 0 ? no(403, 'pair_wrong', { left }) : no(403, 'pair_over'); }
    paired = true;
    return json({ device: { name: 'Pixel', control } });
  }
  if (!paired) return no(401, 'unpaired');
  if (path === '/r/state') return json(all());
  const [, index, verb] = /^\/r\/instances\/(\d+)\/(\w+)$/.exec(path) || [];
  const c = find(index);
  if (!c) return no(404, 'not_found');
  if (verb === 'thumb') return new Response(await paint(c, Number(arg.get('edge'))), { headers: { 'Content-Type': 'image/jpeg' } });
  if (verb === 'screen') {
    if (new Headers(init.headers).get('X-ModAVD') !== '1') return no(403, 'forbidden');
    if (q.get('full') === '1') return no(429, 'too_many');
    if (q.get('blind') === '1') return no(500, 'internal');
    if (taken && arg.get('take') !== '1') return no(409, 'taken');
    taken = false;
    if (c.state !== 'on' && c.state !== 'grace') return no(409, 'off');
    return screen(c, Number(arg.get('edge')), Number(arg.get('fps')), init.signal);
  }
  if (method !== 'POST') return no(405, 'method');
  if (!control) return no(403, 'view_only');
  if (window.__phone.refuse) return no(409, 'busy');
  if (verb === 'start') set(c.index, 'boot');
  else if (verb === 'stop') set(c.index, 'grace');
  else if (verb === 'cancel') set(c.index, c.state === 'grace' ? 'on' : 'off');
  else if (verb === 'input') {
    sent.push({ index: c.index, ...body });
    if (body.type === 'text' && q.get('field')) return no(409, q.get('field') === '0' ? 'no_field' : q.get('field'));
    if (body.type === 'tap') c.tap = { x: body.x, y: body.y, at: performance.now() };
    if (body.key === 'home') c.mode = 'home';
    if (body.key === 'back') c.mode = 'game';
    return json({ ok: true });
  } else return no(404, 'not_found');
  return json({}, 202);
}
window.fetch = async (path, init = {}) => {
  const url = new URL(path, location.href);
  if (!url.pathname.startsWith('/r/')) return real(path, init);
  if (cut) { await sleep(80); throw new TypeError('Failed to fetch'); }
  const res = await answer(init.method || 'GET', url, init);
  if (init.signal?.aborted) throw init.signal.reason;
  return res;
};

window.EventSource = class extends EventTarget {
  constructor() {
    super();
    setTimeout(() => {
      if (cut) { this.dispatchEvent(new Event('error')); return; }
      events.add(this);
      this.dispatchEvent(new Event('open'));
      this.say('state', all());
    }, 60);
  }
  say(type, data) { this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) })); }
  close() { events.delete(this); }
};

window.__phone = {
  sent, asked, list, set, streams,
  cut() { cut = true; for (const s of [...streams]) s.end(); for (const es of [...events]) { events.delete(es); es.dispatchEvent(new Event('error')); } },
  mend() { cut = false; },
  bye(why) { if (why !== 'off') paired = false; else cut = true; for (const es of [...events]) { es.say('bye', { why }); events.delete(es); } for (const s of [...streams]) s.end(why === 'off' ? 'lost' : 'removed'); },
  restore() { paired = true; },
  take() { taken = true; for (const s of [...streams]) s.end('taken'); },
  control(on) { control = on; tell(); },
  text(code) { text = code; tell(); },
  drop(index) { list.splice(list.findIndex((c) => c.index === index), 1); tell(); },
};
