// The phone page as a whole for tests (test_phone_ui.mjs, test_phone_full.mjs,
// test_phone_iphone.mjs): as much of a page as its modules need, a
// computer that answers as each test says, and a clock moved by hand. start() loads the real modules on it.

// ---- the page: no layout at all but the size of the root. sheet: what is in sight, and the height without the keyboard
export const sheet = { width: 390, height: 844, page: 844, canFocus: () => true };
class Target {
  #handlers = [];
  addEventListener(type, fn) { this.#handlers.push([type, fn]); }
  removeEventListener(type, fn) { this.#handlers = this.#handlers.filter((x) => x[0] !== type || x[1] !== fn); }
  hear(ev) { for (const [type, fn] of [...this.#handlers]) if (type === ev.type) fn(ev); }
}
class Text { constructor(data) { this.textContent = data; } remove() {} }
class Element extends Target {
  // private, so that a failing assertion does not write out the whole page
  #kids = [];
  #parent = null;
  #attrs = new Map();
  constructor(tag) {
    super();
    this.tagName = tag.toUpperCase();
    this.value = '';
    this.scrollTop = this.scrollLeft = 0;
    this.style = { setProperty() {}, removeProperty() {} };
    this.dataset = new Proxy({}, {
      get: (_, k) => this.getAttribute('data-' + k) ?? undefined,
      set: (_, k, v) => { this.setAttribute('data-' + k, v); return true; },
      deleteProperty: (_, k) => { this.removeAttribute('data-' + k); return true; },
    });
    const list = () => (this.getAttribute('class') || '').split(' ').filter(Boolean);
    this.classList = {
      contains: (c) => list().includes(c), add: (c) => this.classList.toggle(c, true), remove: (...l) => l.forEach((c) => this.classList.toggle(c, false)),
      toggle: (c, on = !list().includes(c)) => this.setAttribute('class', [...list().filter((x) => x !== c), ...(on ? [c] : [])].join(' ')),
    };
  }
  get className() { return this.getAttribute('class') || ''; }
  set className(v) { this.setAttribute('class', v); }
  get hidden() { return this.hasAttribute('hidden'); }
  set hidden(on) { if (on) this.setAttribute('hidden', ''); else this.removeAttribute('hidden'); }
  get disabled() { return this.hasAttribute('disabled'); }
  set disabled(on) { if (on) this.setAttribute('disabled', ''); else this.removeAttribute('disabled'); }
  hasAttribute(k) { return this.#attrs.has(k); }
  getAttribute(k) { return this.#attrs.get(k) ?? null; }
  setAttribute(k, v) { this.#attrs.set(k, String(v)); }
  removeAttribute(k) { this.#attrs.delete(k); }
  get parentNode() { return this.#parent; }
  get childNodes() { return this.#kids; }
  get children() { return this.#kids.filter((n) => n instanceof Element); }
  get firstChild() { return this.#kids[0] || null; }
  get lastChild() { return this.#kids.at(-1) || null; }
  get textContent() { return this.#kids.map((n) => n.textContent).join(''); }
  set textContent(t) { this.#kids = t === '' ? [] : [new Text(String(t))]; }
  set innerHTML(t) { this.#kids = [...t.matchAll(/<(\w+)[^>]*class="(\w+)"/g)].map(([, tag, name]) => { const el = new Element(tag); el.className = name; return el; }); }
  append(...l) { for (const n of l) { const x = typeof n === 'string' ? new Text(n) : n; x.remove(); this.#kids.push(x); if (x instanceof Element) x.#parent = this; } }
  replaceChildren(...l) { this.#kids = []; this.append(...l); }
  remove() { if (this.#parent) this.#parent.#kids = this.#parent.#kids.filter((n) => n !== this); this.#parent = null; }
  matches(q) {
    return q.split(',').some((part) => part.trim().split(/\s+/).reverse().reduce((at, one, i) => {
      for (let n = at; n; n = n.#parent) { if (n.#is(one)) return n.#parent || n; if (!i) return null; }
      return null;
    }, this));
  }
  #is(one) {
    const [, tag, rest] = /^([a-z]*)(.*)$/.exec(one);
    return (!tag || this.tagName === tag.toUpperCase()) && [...rest.matchAll(/\.([\w-]+)|\[([\w-]+)(?:(\^?=)"([^"]*)")?\]/g)].every(([, name, attr, how, v]) => (name
      ? this.classList.contains(name) : how ? (how === '=' ? this.getAttribute(attr) === v : !!this.getAttribute(attr)?.startsWith(v)) : this.hasAttribute(attr)));
  }
  closest(q) { for (let n = this; n; n = n.#parent) if (n.matches(q)) return n; return null; }
  querySelectorAll(q) { return this.children.flatMap((c) => [...(c.matches(q) ? [c] : []), ...c.querySelectorAll(q)]); }
  querySelector(q) { return this.querySelectorAll(q)[0] || null; }
  // an event goes to the element and up
  fire(type, more = {}) { const ev = { type, target: this, preventDefault() {}, ...more }; for (let n = this; n; n = n.#parent) n.hear(ev); return ev; }
  focus() { if (document.activeElement === this || this.disabled || !sheet.canFocus(this)) return; const was = document.activeElement; document.activeElement = this; was?.fire('blur'); this.fire('focus'); }
  blur() { if (document.activeElement === this) { document.activeElement = null; this.fire('blur'); } }
  setPointerCapture() {}
  getBoundingClientRect() { return { x: 0, y: 0, left: 0, top: 0, width: sheet.width, height: sheet.height }; }
  get clientWidth() { return sheet.width; }
  get clientHeight() { return this.tagName === 'HTML' ? sheet.page : sheet.height; }
  get offsetWidth() { return 100; }
  get offsetHeight() { return 100; }
  getContext() { return new Proxy({}, { get: (_, k) => (k === 'measureText' ? () => ({ width: 50 }) : k === 'createLinearGradient' ? () => ({ addColorStop() {} }) : () => {}), set: () => true }); }
  animate() { return { finished: Promise.resolve(), cancel() {} }; }
}

// ---- the clock
let now = 1000;
let due = [];
let ids = 0;
const later = (f, ms = 0) => { due.push({ id: ++ids, at: now + ms, f }); return ids; };
export const settled = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };
export async function pass(ms) {
  await settled();
  for (const end = now + ms; ;) {
    const next = due.filter((d) => d.at <= end).sort((a, b) => a.at - b.at)[0];
    if (!next) { now = end; break; }
    due = due.filter((d) => d !== next);
    now = Math.max(now, next.at);
    next.f();
    await settled();
  }
}

// ---- the computer: pc.answer by path; a function or [status, body]
export const LIST = { device: { name: 'Pixel', control: true }, instances: [{ index: 0, title: 'one', state: 'on' }, { index: 1, title: 'two', state: 'off' }] };
export const no = (status, code, more) => [status, { error: { code, ...more } }];
export const pc = {
  reset() { this.asked = []; this.inputs = []; this.events = []; this.streams = []; this.paired = true; this.control = true; this.answer = {}; this.hold = null; },
  count(path) { return this.asked.filter((x) => x.split('?')[0] === path).length; },
};
const json = (status, body) => new Response(JSON.stringify(body), { status });
const message = (kind, body) => { const b = new TextEncoder().encode(body); const out = new Uint8Array(5 + b.length); new DataView(out.buffer).setUint32(0, b.length); out[4] = kind; out.set(b, 5); return out; };
async function fetch(path, { signal, body: payload } = {}) {
  pc.asked.push(path);
  const bare = path.split('?')[0];
  if (bare.endsWith('/input')) {
    pc.inputs.push(JSON.parse(payload));
    if (pc.hold) await pc.hold(bare); // the answer is slow, or fails
  }
  const own = pc.answer[bare.split('/').pop()];
  if (own) return json(...(typeof own === 'function' ? own(path) : own));
  if (bare === '/r/hello') return json(200, { wait_s: 120 });
  if (!pc.paired) return json(...no(401, 'unpaired'));
  if (bare === '/r/state') return json(200, { ...LIST, device: { name: 'Pixel', control: pc.control } });
  if (bare.endsWith('/screen')) {
    let out;
    const body = new ReadableStream({ start(c) { out = c; } });
    signal.addEventListener('abort', () => { try { out.error(signal.reason); } catch { /* closed */ } });
    const screen = {
      size(layout) { out.enqueue(message(1, JSON.stringify({ w: 1280, h: 720, layout }))); },
      frame() { out.enqueue(message(2, 'picture')); },
      end(why) { out.enqueue(message(3, JSON.stringify({ why }))); },
    };
    screen.size('test-screen');
    screen.frame();
    pc.streams.push(screen);
    return new Response(body);
  }
  if (bare.endsWith('/thumb')) return json(...no(409, 'off'));
  return json(200, { ok: true });
}
class EventSource extends Target {
  constructor() { super(); pc.events.push(this); queueMicrotask(() => this.hear({ type: 'open' })); }
  close() { pc.events = pc.events.filter((e) => e !== this); }
}
export const say = (type, data) => { for (const es of [...pc.events]) es.hear({ type, data: JSON.stringify(data) }); };

export const win = new Target();
const doc = Object.assign(new Target(), {
  documentElement: new Element('html'), body: new Element('body'), activeElement: null, hidden: false,
  createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag), createTextNode: (t) => new Text(t),
});
export const root = new Element('div');
doc.body.append(root);
doc.getElementById = () => root;
const kept = new Map();
const globals = {
  window: win, document: doc, fetch, EventSource, location: { hash: '', pathname: '/', hostname: '192.168.1.20' },
  history: { state: null, replaceState(s) { this.state = s; }, pushState(s) { this.state = s; }, back() { this.state = null; } },
  localStorage: { getItem: (k) => kept.get(k) ?? null, setItem: (k, v) => kept.set(k, v), removeItem: (k) => kept.delete(k) },
  navigator: { userAgent: 'Mozilla/5.0 (Linux; Android 15)', languages: ['zh-CN'] },
  matchMedia: (q) => ({ matches: q === '(pointer: coarse)' }), getComputedStyle: () => ({ fontFamily: 'x', getPropertyValue: () => '' }), ResizeObserver: class { observe() {} },
  addEventListener: win.addEventListener.bind(win), scrollTo() {}, scrollY: 0, devicePixelRatio: 1, screen: { width: 390, height: 844, orientation: Object.assign(new Target(), { type: 'portrait-primary', angle: 90 }) }, performance: { now: () => now },
  setTimeout: later, clearTimeout: (id) => { due = due.filter((d) => d.id !== id); }, setInterval: (f, ms) => { const again = () => { f(); later(again, ms); }; return later(again, ms); },
  requestAnimationFrame: (f) => later(f, 16), cancelAnimationFrame() {},
};
for (const [k, value] of Object.entries(globals)) Object.defineProperty(globalThis, k, { value, writable: true, configurable: true });
globalThis.createImageBitmap = async () => ({ width: 1280, height: 720 });
win.localStorage = globals.localStorage;
win.visualViewport = Object.assign(new Target(), { scale: 1, offsetTop: 0 });
Object.defineProperty(win.visualViewport, 'height', { get: () => sheet.height });

// resize: the browser says that something else is in sight now
let seen = () => {};
globalThis.ResizeObserver = class { constructor(f) { seen = f; } observe() {} };
export function resize(change) { Object.assign(sheet, change); win.visualViewport.hear({ type: 'resize' }); seen(); }

// full: the browser's full screen. It takes a request only inside a tap, or while it says that the phone was turned.
export const full = { may: false, asked: 0, el: null };
async function changed(el) { await null; full.el = el; doc.hear({ type: 'fullscreenchange' }); }
Object.defineProperty(doc, 'fullscreenElement', { get: () => full.el });
doc.exitFullscreen = () => changed(null);
doc.documentElement.requestFullscreen = async () => { full.asked++; if (!full.may) throw new TypeError('not allowed'); await changed(doc.documentElement); };
export function inside(f) { full.may = true; try { f(); } finally { full.may = false; } }
// turn: the phone is laid on its side, or stood up again; the browser says so first and has the new size later
export async function turn(lying) {
  screen.orientation.type = lying ? 'landscape-primary' : 'portrait-primary';
  inside(() => screen.orientation.hear({ type: 'change' }));
  resize(lying ? { width: 844, height: 340, page: 340 } : { width: 390, height: 760, page: 760 });
  await pass(200);
}

// start loads the page; navigator: what is different on this phone. The answer is its texts.
export async function start(navigator = {}) {
  Object.assign(globalThis.navigator, navigator);
  pc.reset();
  const { T } = await import('../internal/ui/phone/web/js/copy.js');
  await import('../internal/ui/phone/web/js/app.js');
  await pass(100);
  return T;
}

export const $ = (q) => root.querySelector(q);
export const view = () => root.dataset.view;
export const kind = () => $('.m-stage').dataset.kind || '';
export const words = () => $('.m-state').childNodes.map((n) => n.textContent);
export function press(q) {
  const el = $(q);
  if (!el || el.disabled) throw new Error('no such button: ' + q);
  el.fire('click');
}

// home: the list of a paired phone, with nothing left of the test before
export async function home() {
  screen.orientation.type = 'portrait-primary';
  screen.orientation.hear({ type: 'change' });
  Object.assign(sheet, { width: 390, height: 844, page: 844 });
  if (view() === 'control') { pc.reset(); press('[data-a="exit"]'); }
  pc.reset();
  if (view() === 'pair') win.hear({ type: 'online' });
  await pass(60000);
  win.hear({ type: 'online' });
  await pass(100);
  if (view() !== 'home') throw new Error('not on the list');
  pc.asked = [];
  full.asked = 0;
}
export async function open() {
  press('[data-a="show"]');
  await pass(100);
  if (view() !== 'control' || kind()) throw new Error('not open');
}
