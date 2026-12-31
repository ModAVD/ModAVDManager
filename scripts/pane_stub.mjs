// A page for the tests of the panel's pages: enough of a document for the real modules, the panel with its pages in it,
// instances to put on it, and what a user does. import * as p, then beforeEach(p.reset).
// ---- the page
class Target {
  constructor() { this.handlers = []; }
  addEventListener(type, fn, options = {}) {
    if (options.signal?.aborted) return;
    const x = { type, fn };
    this.handlers.push(x);
    options.signal?.addEventListener('abort', () => { this.handlers = this.handlers.filter((q) => q !== x); });
  }
}
class Text { constructor(data) { this.data = data; } get textContent() { return this.data; } }
export class Element extends Target {
  constructor(tag) {
    super();
    Object.assign(this, { tagName: tag.toUpperCase(), childNodes: [], parentNode: null, attrs: new Map(), dataset: {}, style: {}, inert: false, scrollTop: 0, offsetWidth: 800, offsetHeight: 200, clientHeight: 600, scrollHeight: 600, v: '' });
    // out of node's sight: an assertion that fails writes out all it can reach, the whole page again and again until there is
    // no memory left. made keeps two elements different all the same
    this.made = Element.made = (Element.made || 0) + 1;
    for (const k of ['childNodes', 'parentNode', 'card', 'handlers']) Object.defineProperty(this, k, { value: this[k], writable: true });
    this.classList = {
      contains: (c) => this.className.split(' ').includes(c), add: (...l) => l.forEach((c) => this.classList.toggle(c, true)), remove: (...l) => l.forEach((c) => this.classList.toggle(c, false)),
      toggle: (c, on = !this.classList.contains(c)) => { const l = this.className.split(' ').filter((x) => x && x !== c); this.className = (on ? [...l, c] : l).join(' '); },
    };
  }
  scrollTo({ top }) { this.scrollTop = top; }
  get className() { return this.attrs.get('class') || ''; }
  set className(v) { this.attrs.set('class', v); }
  get id() { return this.attrs.get('id') || ''; }
  get title() { return this.attrs.get('title') || ''; }
  set title(v) { this.attrs.set('title', v); }
  get hidden() { return this.attrs.has('hidden'); }
  set hidden(v) { if (v) { this.attrs.set('hidden', ''); if (this.contains(document.activeElement)) document.activeElement = document.body; } else this.attrs.delete('hidden'); }
  get disabled() { return this.attrs.has('disabled'); }
  set disabled(v) { if (v) this.attrs.set('disabled', ''); else this.attrs.delete('disabled'); }
  get tabIndex() { return Number(this.attrs.get('tabindex') ?? (/^(BUTTON|INPUT|SELECT)$/.test(this.tagName) ? 0 : -1)); }
  set tabIndex(v) { this.attrs.set('tabindex', String(v)); }
  get children() { return this.childNodes.filter((n) => n instanceof Element); }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastChild() { return this.childNodes.at(-1) || null; }
  get lastElementChild() { return this.children.at(-1) || null; }
  get nextSibling() { const l = this.parentNode?.childNodes || []; return l[l.indexOf(this) + 1] || null; }
  get parentElement() { return this.parentNode; }
  get isConnected() { return document.body.contains(this); }
  get textContent() { return this.childNodes.map((n) => n.textContent).join(''); }
  set textContent(t) { this.childNodes = t === '' ? [] : [new Text(String(t))]; }
  get value() { return this.v; }
  set value(v) { this.v = String(v); }
  set innerHTML(t) { for (const [, c] of t.matchAll(/class="(\w+)"/g)) { const x = new Element('g'); x.className = c; this.append(x); } }
  hasAttribute(k) { return this.attrs.has(k); }
  getAttribute(k) { return this.attrs.get(k) ?? null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); if (k.startsWith('data-')) this.dataset[k.slice(5)] = String(v); }
  removeAttribute(k) { this.attrs.delete(k); }
  insertBefore(n, ref) {
    if (n.contains?.(document.activeElement) && n.parentNode) document.activeElement = document.body;
    n.remove?.();
    n.parentNode = this;
    this.childNodes.splice(ref ? this.childNodes.indexOf(ref) : this.childNodes.length, 0, n);
  }
  append(...l) { for (const n of l) this.insertBefore(typeof n === 'string' ? new Text(n) : n, null); }
  prepend(n) { this.insertBefore(n, this.firstChild); }
  before(n) { this.parentNode.insertBefore(n, this); }
  replaceChildren(...l) { for (const n of [...this.childNodes]) n.remove ? n.remove() : 0; this.childNodes = []; this.append(...l); }
  remove() { if (this.contains(document.activeElement)) document.activeElement = document.body; const p = this.parentNode; if (p) p.childNodes.splice(p.childNodes.indexOf(this), 1); this.parentNode = null; }
  contains(n) { for (; n; n = n.parentNode) if (n === this) return true; return false; }
  matches(q) {
    if (q.includes(':open')) return this === opened;
    return q.split(',').some((part) => {
      const steps = part.trim().replace(/\s*>\s*/g, ' >').split(/\s+/);
      const at = (el, k) => {
        const m = /^(>?)([a-z0-9]*)(#[\w-]+)?((?:\.[\w-]+)*)(?:\[([\w-]+)(?:="([^"]*)")?\])?$/.exec(steps[k]);
        if (!m || !(el instanceof Element)) return false;
        const [, child, tag, id, cls, attr, value] = m;
        if ((tag && el.tagName !== tag.toUpperCase()) || (id && el.id !== id.slice(1)) || !cls.split('.').filter(Boolean).every((c) => el.classList.contains(c))
          || (attr && !(value === undefined ? el.hasAttribute(attr) : el.getAttribute(attr) === value))) return false;
        if (!k) return true;
        if (child) return at(el.parentNode, k - 1);
        for (let n = el.parentNode; n; n = n.parentNode) if (at(n, k - 1)) return true;
        return false;
      };
      return at(this, steps.length - 1);
    });
  }
  closest(q) { for (let n = this; n instanceof Element; n = n.parentNode) if (n.matches(q)) return n; return null; }
  querySelectorAll(q) { return this.children.flatMap((c) => [...(c.matches(q) ? [c] : []), ...c.querySelectorAll(q)]); }
  querySelector(q) { return this.querySelectorAll(q)[0] || null; }
  focus() {
    const was = document.activeElement;
    if (was === this || this.inHidden()) return;
    document.activeElement = this;
    if (was instanceof Element) fire(was, 'focusout', { relatedTarget: this });
  }
  inHidden() { for (let n = this; n; n = n.parentNode) if (n.hidden) return true; return false; }
  select() { this.selected = true; }
  click() { fire(this, 'click'); }
  scrollIntoView() { this.seen = (this.seen || 0) + 1; }
  showModal() { this.open = true; }
  close() { this.open = false; }
  getClientRects() { return [1]; }
  getBoundingClientRect() { return { left: 700, top: 50, right: 780, bottom: 82, width: 80, height: 32 }; }
}
let opened = null; // a list that is open
const win = new Target();
const doc = new Target();
export const server = { sent: [], answer: {}, refuse: {} };
let timers = [];
let frames = [];
export const every = []; // what runs again and again: {fn, ms}, null when it was stopped
const byId = {};
let clock = 0;
const realNow = performance.now.bind(performance);
performance.now = () => clock || realNow();
Object.assign(globalThis, {
  window: globalThis, innerWidth: 1180, innerHeight: 760, addEventListener: win.addEventListener.bind(win), matchMedia: () => ({ matches: false }),
  getComputedStyle: () => ({ paddingLeft: '18px', paddingRight: '18px', paddingTop: '4px', paddingBottom: '18px', marginBottom: '0px' }),
  requestAnimationFrame: (fn) => frames.push(fn), setInterval: (fn, ms) => every.push({ fn, ms }), clearInterval: (n) => { if (n) every[n - 1] = null; }, IntersectionObserver: class { observe() {} unobserve() {} },
  document: Object.assign(doc, { createElement: (t) => new Element(t), createElementNS: (_, t) => new Element(t), createTextNode: (t) => new Text(t), activeElement: null, visibilityState: 'hidden',
    getElementById: (id) => (byId[id] ||= new Element('input')), querySelector: (q) => document.body.querySelector(q) }),
  fetch: async (path, init) => {
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : init.body; // files are sent as they are
    server.sent.push([init.method, path, body]);
    const key = init.method + ' ' + path;
    const no = server.refuse[key]; // a message, or {status, message, advice, …}
    if (no) return { ok: false, status: no.status || 409, headers: { get: () => 'application/json' }, json: async () => ({ error: typeof no === 'string' ? { code: 'busy', message: no } : no }) };
    let answer = server.answer[key];
    if (typeof answer === 'function') answer = await answer(body);
    if (answer === undefined) {
      const i = Number(/instances\/(\d+)/.exec(path)?.[1] ?? -1);
      const now = S.list?.instances.find((x) => x.index === i);
      if (init.method === 'PATCH') answer = { instance: patched(now, body), applies_next_boot: now.running };
      else if (init.method === 'POST') answer = { id: 'j' + server.sent.length, index: i, kind: path.split('/').at(-1), state: 'running', created_at: '2026-01-01T00:00:00Z', progress: body?.grace ? { step: 'grace' } : null };
      else answer = {};
    }
    return typeof answer === 'string' ? { ok: true, status: 200, headers: { get: () => 'text/plain' }, text: async () => answer }
      : { ok: true, status: 200, headers: { get: () => 'application/json' }, json: async () => answer };
  },
});
// what the server makes of a change: name and diagnostics are the instance's own, the density is kept as chosen
function patched(inst, { title, diagnostics, boss_key: key, dpi, data_disk_auto: auto, ...rest }) {
  return { ...inst, ...(title !== undefined && { title: title || inst.name }), ...(diagnostics !== undefined && { diagnostics }), ...(key !== undefined && { boss_key: key }),
    config: { ...inst.config, ...rest, ...(dpi && { dpi_setting: dpi }), ...(auto && { data_disk_mode: 'auto' }) } };
}
globalThis.setTimeout = (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; };
globalThis.clearTimeout = (t) => { timers = timers.filter((x) => x !== t); };
// everything that is waiting: answers of the server, frames, short timers
export async function settle() {
  for (let k = 0; k < 6; k++) {
    for (let n = 0; n < 4; n++) await new Promise((r) => { setImmediate(r); });
    const due = timers.filter((t) => !(t.ms > 500));
    timers = timers.filter((t) => t.ms > 500);
    for (const t of due) t.fn();
    for (const fn of frames.splice(0)) fn();
  }
}

const app = document.body = new Element('body');
const box = new Element('main');
const grid = new Element('div');
export const host = new Element('aside');
app.append(box, host);
box.append(grid);
host.setAttribute('id', 'pane');
host.className = 'pane';
host.hidden = true;

export function fire(target, type, more = {}) {
  const e = { type, target, detail: 1, button: 0, defaultPrevented: false, stopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; }, ...more };
  for (let n = target; n; n = n.parentNode) {
    if (e.stopped) return e;
    for (const x of n.handlers.filter((q) => q.type === type)) x.fn(e);
  }
  for (const n of [doc, win]) if (!e.stopped) for (const x of n.handlers.filter((q) => q.type === type)) x.fn(e);
  return e;
}

export const { T } = await import('../internal/ui/web/js/copy.js');
export const { S, subscribe } = await import('../internal/ui/web/js/store.js');
const { initUI } = await import('../internal/ui/web/js/ui.js');
const { initGrid, renderGrid, moreOf } = await import('../internal/ui/web/js/cards.js');
const { adopt } = await import('../internal/ui/web/js/desk.js');
export const { initPane, openPane, closePane, updatePane, paneAt } = await import('../internal/ui/web/js/pane.js');
export const { PAGES } = await import('../internal/ui/web/js/pages.js');
export const edits = await import('../internal/ui/web/js/edits.js');
const { collect, dropReceipt } = await import('../internal/ui/web/js/notices.js');

byId.toasts = new Element('div');
initUI();
initGrid(grid);
initPane(host, PAGES, ({ id }) => moreOf(id) || grid.querySelector('.act-more'));
subscribe(() => { renderGrid(); updatePane(); });

// ---- instances: inst is Android 14, next Android 17
export const NEXT = { known: true, clone: true, boot: true, resume: true, bridge: true, play_store: false, kernelsu: false, app_proxy: true, proxy_next_boot: true, app_keepalive: true,
  smart_memory_optimization: true, diagnostics: true, gles32: false, disk: { info: true, compact: true, grow: true }, keymap: true, keymap_manage: true,
  min_cpu: 1, max_cpu: 6, default_cpu: 6, min_memory_mb: 1024, max_memory_mb: 8192, default_memory_mb: 6144, memory_choices: [1024, 1536, 2048, 3072, 4096, 6144, 8192],
  min_fps: 15, max_fps: 500, default_fps: 60, fps_choices: [15, 30, 60, 90, 120] };
// What the back end says on each computer: root (the list and GET /api/info), info, and caps, what the new engine has there.
// older: a back end of before these fields, on Windows
const HOST_CAPS = { reports: true, components_fetch: true, update: true, update_credentials: true, open_folders: true, windows_features: true, frame_generation: true };
const LATER = { force_stop: true, window_show: true, window_detach: true, window_fps: true, app_root: true, device_profile: true };
const STOCK = { clone: false, bridge: false, app_proxy: false, app_keepalive: false, smart_memory_optimization: false, diagnostics: false, disk: { info: true }, keymap: false, keymap_manage: false };
const WINDOWS = { keymap_supported: true, game_import_supported: true, arrange_windows_supported: true, homepage_supported: true };
export const HOSTS = {
  older: { root: WINDOWS, info: {}, caps: {} },
  windows: { root: { ...WINDOWS, capabilities: HOST_CAPS }, info: { window_start: true, desktop_shortcut: true }, caps: LATER },
  linux: { root: { homepage_supported: true, manual_sdk_advice: '请手动准备 SDK', capabilities: { ...HOST_CAPS, components_fetch: false, update_credentials: false, windows_features: false, frame_generation: false } },
    info: { window_start: true }, caps: { ...LATER, ...STOCK, app_root: false } },
  macos: { root: { homepage_supported: true, capabilities: { ...HOST_CAPS, windows_features: false, frame_generation: false } },
    info: { window_start: true }, caps: { ...LATER, ...STOCK, force_stop: false, window_fps: false, app_root: false, device_profile: false } },
};
const GB = 2 ** 30;
export const inst = (index, { config, ...more } = {}) => ({ index, name: 'mas_' + index, title: '实例 ' + index, status: 'offline', running: false, initialized: true, busy: '', bridge: 'installed', boss_key: 'Ctrl+Alt+Shift+' + index,
  data_space: { host_bytes: 23 * GB, host_free_bytes: 400 * GB }, app_proxy: null, config: { cpu: 6, memory_mb: 6144, fps: 60, resolution: 720, data_disk_mode: 'auto', data_partition_gb: 256, sound: 'off', ...config }, ...more });
export const next = (index, { config, ...more } = {}) => inst(index, { engine: 'next', engine_caps: NEXT, bridge: 'off', play_store: true, next_app_root: { enabled: false },
  config: { next_translator: 'auto', show_window_fps: false, device_profile: 'default', ...config }, ...more });
export const ON = { status: 'online', running: true, window: true };
export const OFF = { status: 'offline', running: false, window: false };
const drawn = async () => { renderGrid(); updatePane(); await settle(); };
export const show = (...instances) => { S.list = { root: 'X:\\ModAVD', instances, keymap_supported: true, game_import_supported: true, preview_engines: true }; return drawn(); };
export const change = (i, more) => { S.list = { ...S.list, instances: S.list.instances.map((x) => (x.index === i ? { ...x, ...more, config: { ...x.config, ...more.config } } : x)) }; return drawn(); };
let made = 0;
// a task of the server, newer than the ones before it; job(i, kind, {state: 'done', result}) replaces the one that runs
export const job = (i, kind, more = {}) => {
  const old = [...S.jobs.values()].find((j) => j.index === i && j.kind === kind && j.state === 'running');
  const j = { ...(old || { id: 't' + ++made, index: i, kind, state: 'running', created_at: new Date(Date.UTC(2030, 0, 1) + made * 1000).toISOString() }), ...more };
  S.jobs.set(j.id, j);
  return drawn();
};

// ---- what is on the page, and what a user does
const seen = (el) => !el.inHidden();
export const all = (q, from = host) => from.querySelectorAll(q).filter(seen);
export const one = (q, from) => all(q, from)[0] || null;
export const text = (q, from) => one(q, from)?.textContent;
export const button = (words, from = host) => all('button', from).find((x) => x.textContent === words || x.getAttribute('aria-label') === words);
export const isOff = (el) => el.getAttribute('aria-disabled') === 'true';
export const click = async (el, more) => { clock += 1000; fire(el, 'click', more); await settle(); };
export const type = async (el, value) => { el.value = value; fire(el, 'input'); await settle(); };
export const key = async (el, k, extra) => { const e = fire(el, 'keydown', { key: k, code: k, ctrlKey: false, altKey: false, shiftKey: false, metaKey: false, ...extra }); await settle(); return e; };
export const pass = (ms) => { clock += ms; };
export const patches = () => server.sent.filter(([m]) => m === 'PATCH').map(([, path, body]) => [Number(/(\d+)$/.exec(path)[1]), body]);
export const posts = () => server.sent.filter(([m]) => m === 'POST').map(([, path, body]) => [path, body]);
export const receipts = () => collect({}).filter((x) => x.key.startsWith('told'));
export const said = () => receipts().map((x) => [x.title, x.word, x.text].filter(Boolean).join('｜')).join('\n');
export const receipt = () => receipts()[0];
export const focused = () => document.activeElement;

export async function reset() {
  clock ||= 1000;
  closePane();
  for (let i = 0; i < 10; i++) edits.discard(i);
  for (const x of receipts()) dropReceipt(Number(x.key.slice(4)));
  Object.assign(S, { jobs: new Map(), pending: {}, check: null, conn: 'open', info: null, components: null, proxyMarks: {} });
  Object.assign(server, { sent: [], refuse: {}, answer: {} });
  document.activeElement = app;
  adopt({});
  await settle();
  server.sent.length = 0;
}
