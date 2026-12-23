// Run: node --test scripts/test_engine_ui.mjs
// The new engine in the manager's page (ModAVD/ModAVD#576 B9): the create form's engine choice,
// the card's engine marks and the menu items an engine cannot do. Runs the page's own modules,
// stubbing only their browser / HTTP neighbours, the way test_compact_format.mjs does: each module
// as a plain script in a vm context (no --experimental-vm-modules).
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';

const base = new URL('../internal/ui/web/js/', import.meta.url);
// every look at it is a second later, so no click counts as the second one of a double click (cards.js SETTLE_MS)
const slowClock = () => { let at = 0; return { now: () => (at += 1000) }; };

const noop = () => {};
const turn = () => new Promise((resolve) => setImmediate(resolve));
const turns = async (n = 8) => { for (let k = 0; k < n; k++) await turn(); };
const plain = (x) => JSON.parse(JSON.stringify(x));
// A response the test lets through when it wants: the check is in flight until resolve().
const deferred = () => { let resolve; const promise = new Promise((r) => { resolve = r; }); return { promise, resolve }; };

// A small DOM: what h(), the dialogs and the form / card code touch.
class Element {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.childNodes = [];
    this.parentNode = null;
    this.attrs = new Map();
    this.events = new Map();
    this.dataset = {};
    this.style = {};
    this.checked = false;
    this.disabled = false;
    this.hidden = false;
    this.value = '';
    this.className = '';
    this.classList = {
      toggle: (name, on) => {
        const names = new Set(this.className.split(' ').filter(Boolean));
        if (on) names.add(name); else names.delete(name);
        this.className = [...names].join(' ');
      },
      add: (name) => this.classList.toggle(name, true),
      remove: (name) => this.classList.toggle(name, false),
      contains: (name) => this.className.split(' ').includes(name),
    };
  }
  append(...kids) {
    for (const kid of kids.flat(Infinity)) {
      if (kid == null || kid === false || kid === '') continue;
      this.childNodes.push(kid);
      if (kid instanceof Element) kid.parentNode = this;
    }
  }
  replaceChildren(...kids) { for (const k of this.childNodes) if (k instanceof Element) k.parentNode = null; this.childNodes = []; this.append(...kids); }
  insertBefore(node, ref) {
    const i = this.childNodes.indexOf(ref);
    this.childNodes.splice(i < 0 ? this.childNodes.length : i, 0, node);
    node.parentNode = this;
    return node;
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    return this.parentNode.childNodes[this.parentNode.childNodes.indexOf(this) + 1] ?? null;
  }
  remove() {
    if (!this.parentNode) return;
    const i = this.parentNode.childNodes.indexOf(this);
    if (i >= 0) this.parentNode.childNodes.splice(i, 1);
    this.parentNode = null;
  }
  get textContent() { return this.childNodes.map((x) => x instanceof Element ? x.textContent : String(x)).join(''); }
  set textContent(text) { this.childNodes = [String(text)]; }
  setAttribute(key, value) {
    this.attrs.set(key, String(value));
    if (['id', 'name', 'type', 'class'].includes(key)) this[key === 'class' ? 'className' : key] = String(value);
  }
  getAttribute(key) { return this.attrs.get(key) ?? null; }
  hasAttribute(key) { return this.attrs.has(key); }
  removeAttribute(key) { this.attrs.delete(key); }
  addEventListener(type, fn) { this.events.set(type, [...(this.events.get(type) || []), fn]); }
  dispatch(type) { return Promise.all((this.events.get(type) || []).map((fn) => fn())); }
  querySelector(selector) { return all(this).find((x) => selector.startsWith('#') ? x.id === selector.slice(1) : x.tagName.toLowerCase() === selector) || null; }
  focus() {}
  click() {}
}
const all = (root) => root.childNodes.flatMap((x) => x instanceof Element ? [x, ...all(x)] : []);

function h(tag, props, ...kids) {
  const el = new Element(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (key === 'checked') el.checked = !!value;
    else if (value == null || value === false) continue;
    else if (key === 'text') el.textContent = value;
    else if (key === 'value') el.value = value;
    else if (key === 'hidden') el.hidden = value;
    else if (key.startsWith('on') && typeof value === 'function') el.addEventListener(key.slice(2), value);
    else el.setAttribute(key, value === true ? '' : value);
  }
  el.append(...kids);
  return el;
}
const dom = {
  h, icon: (name) => h('svg', { class: 'ic', 'data-icon': name }), btn: (cls, kids, fn, more) => h('button', { class: cls, onclick: fn, ...more }, kids),
  ibtn: (ic, text, fn) => h('button', { onclick: fn, 'aria-label': text }), keyed: noop, add: noop, hydrateIcons: noop,
  attr: (el, key, value) => value == null || value === false ? el.removeAttribute(key) : el.setAttribute(key, value),
  setText: (el, text) => { el.textContent = text == null ? '' : text; },
  showError: (el, e) => { el.textContent = e.message + (e.advice ? ' / ' + e.advice : ''); el.hidden = false; },
};

// load(entry, stubs): the page module entry with every module named in stubs replaced (the others are the real ones).
// A real module runs as a script in the shared context: its import lines become local bindings of what the
// dependencies put there, and its exports are put back on the context (test_compact_format.mjs's moduleBody way).
// The wrapper is async because i18n.js has a top-level await.
const extraExports = { 'cards.js': ['makeCard', 'updateCard'] };
const importLine = /^import\s+(?:([^;]*?)\s+from\s+)?['"]\.\/([^'"]+)['"];?[ \t\r]*$/gm;
const exportNames = (text) => [...text.matchAll(/^export\s+(?:async\s+)?(?:function|const|let|var|class)\s+([A-Za-z_$][\w$]*)/gm)].map((m) => m[1]);
function importBinding(clause, file) {
  if (!clause) return '';
  const from = `__deps[${JSON.stringify(file)}]`;
  if (clause.startsWith('* as ')) return `const ${clause.slice(5).trim()} = ${from};`;
  if (clause.startsWith('{')) {
    const names = clause.slice(1, -1).split(',').map((s) => s.trim()).filter(Boolean).map((s) => s.replace(/\s+as\s+/, ': '));
    return `const { ${names.join(', ')} } = ${from};`;
  }
  return `const ${clause.trim()} = ${from}.default;`;
}

async function load(entry, stubs, extra = {}) {
  const ctx = vm.createContext({ performance: slowClock(), requestAnimationFrame: noop, setInterval: noop, setTimeout, clearTimeout,
    addEventListener: noop, FormData, File, URLSearchParams, console, ...extra });
  const cache = new Map();
  async function get(name) {
    if (cache.has(name)) return cache.get(name);
    const values = stubs[name];
    if (values) {
      const ns = { ...values };
      Object.assign(ctx, ns);
      cache.set(name, ns);
      return ns;
    }
    const text = await readFile(new URL(name, base), 'utf8');
    if (cache.has(name)) return cache.get(name);
    // the dependencies first, in the order this module names them (the page's paths loaded here have no cycles)
    const deps = {};
    for (const m of text.matchAll(importLine)) deps[m[2]] = await get(m[2]);
    const names = [...exportNames(text), ...(extraExports[name] || [])];
    const body = text
      .replace(importLine, (_, clause, file) => importBinding(clause, file))
      .replace(/^export\s+(?=(?:async\s+)?(?:function|const|let|var|class)\b)/gm, '');
    ctx.__deps = deps;
    await vm.runInContext(`(async function (__deps) {\n'use strict';\n${body}\n`
      + `Object.assign(globalThis, { ${names.map((n) => `${n}: ${n}`).join(', ')} });\n})(__deps)`, ctx);
    const ns = Object.fromEntries(names.map((n) => [n, ctx[n]]));
    cache.set(name, ns);
    return ns;
  }
  const mod = await get(entry);
  const ns = (name) => cache.get(name);
  return { mod, ns, get, S: ns('store.js')?.S };
}

// ---- 新建: the engine choice (forms.js)

const ENGINE_OK = { engine: 'next', components: [
  { id: 'platform-tools', name: '平台工具（adb）', installed: true },
  { id: 'emulator', name: 'Android 模拟器（emulator）', installed: true },
  { id: 'system-image', name: '系统镜像 Android 37.0 Google Play x86_64', installed: true },
] };
const ENGINE_NO_IMAGE = { engine: 'next', components: [
  { id: 'platform-tools', name: '平台工具（adb）', installed: true },
  { id: 'emulator', name: 'Android 模拟器（emulator）', installed: true },
  { id: 'system-image', name: '系统镜像 Android 37.0 Google Play x86_64', installed: false },
] };
const ENGINE_NO_ENGINE = { engine: 'next', components: [
  { id: 'platform-tools', name: '平台工具（adb）', installed: true },
  { id: 'emulator', name: 'Android 模拟器（emulator）', installed: false },
  { id: 'system-image', name: '系统镜像 Android 37.0 Google Play x86_64', installed: true },
] };

async function createForm({ preview = false, engines, errors = [], report = ENGINE_OK, get, check, instances = [] } = {}) {
  const posts = [];
  const gets = [];
  const fetches = [];
  const dialogs = [];
  const m = await load('forms.js', {
    'dom.js': dom,
    'api.js': { api: {
      get: async (path) => {
        gets.push(path);
        if (get) return get(path);
        if (path === '/api/components?engine=next') return plain(report);
        return {};
      },
      post: async (path, body) => {
        posts.push({ path, body: plain(body) });
        if (errors.length) throw errors.shift();
        return { id: 'j1', kind: 'create', index: 0, state: 'running' };
      },
    } },
    'ui.js': {
      openDialog: (o) => {
        const form = h('form', null, o.body, o.actions?.ok);
        // like ui.js: closing runs the onClose callbacks (once)
        const ctl = { form, options: o, onClose: [], busy: false, closed: false, close() { if (this.closed) return; this.closed = true; for (const fn of this.onClose) fn(); } };
        dialogs.push(ctl);
        return ctl;
      },
      toast: noop, toastError: noop, copyText: noop,
    },
    'actions.js': { onJob: noop, copy: noop, openFolder: noop, stop: noop },
  });
  m.S.list = { instances, preview_engines: preview, ...(engines ? { engines } : {}) };
  if (check) m.S.check = check;
  m.mod.openCreate({ fetch: (o) => { fetches.push(o); } });
  const dlg = dialogs[0];
  const control = (id) => all(dlg.form).find((x) => x.id === id);
  const choose = (value) => { const el = control('c-engine'); el.value = value; return el.dispatch('change'); };
  return { ...m, posts, gets, fetches, dialogs, dlg, control, choose, submit: () => dlg.options.onSubmit() };
}

const NEXT = { kind: 'next', known: true, boot: false, resume: false, bridge: false, play_store: true, kernelsu: false,
  guest_lib_patches: false, app_proxy: false, app_keepalive: false, diagnostics: false, gles32: false,
  disk: { info: true, compact: true, trim: true, download_disk: true, grow: false },
  keymap: false, memory_choices: [3072, 4096, 6144], default_memory_mb: 6144 };
const optionValues = (select) => select.childNodes.filter((x) => x.tagName === 'OPTION').map((x) => x.value);

// ModAVD/ModAVD#658: the name hint is the number the server picks first (avd.FreeIndex: the first free one after the
// highest instance, a gap only when none is left there), not the smallest free one.
test('the name hint takes the first number after the highest instance, not the smallest gap', async () => {
  const hintOf = (c) => all(c.dlg.options.body).find((x) => /不填就显示/.test(x.textContent))?.textContent;
  const instances = (...indexes) => indexes.map((index) => ({ index }));
  const gap = hintOf(await createForm({ instances: instances(0, 1, 3) }));
  assert.match(gap, /emu-4/);
  assert.doesNotMatch(gap, /emu-2/);
  // nothing free after the highest: the smallest gap
  assert.match(hintOf(await createForm({ instances: instances(0, 2, 3, 4, 6, 7, 8, 9) })), /emu-1/);
  // the reserved 5 is skipped, and with no instance the first is 0
  assert.match(hintOf(await createForm({ instances: instances(0, 1, 2, 3, 4) })), /emu-6/);
  assert.match(hintOf(await createForm({})), /emu-0/);
});

test('the create form has no engine choice; with the Next engine it sends Next', async () => {
  const c = await createForm({ engines: [NEXT] });
  assert.equal(c.control('c-engine'), undefined);
  assert.doesNotMatch(c.dlg.options.body.textContent, /引擎/);
  await c.submit();
  await turns();
  assert.deepEqual(c.gets, ['/api/components?engine=next']);
  assert.equal(c.posts.length, 1);
  assert.equal(c.posts[0].body.engine, 'next');
});

test('without an engine beyond classic the form is the classic one, with no component check', async () => {
  const c = await createForm({});
  await c.submit();
  await turns();
  assert.deepEqual(c.gets, []);
  assert.equal(c.posts.length, 1);
  assert.equal(c.posts[0].body.engine, 'classic');
});

test('the offered Next engine sets the memory steps and the fixed disk', async () => {
  const c = await createForm({ preview: false, engines: [NEXT] });
  assert.deepEqual(optionValues(c.control('c-memory_mb')), ['3072', '4096', '6144']);
  assert.equal(c.control('c-memory_mb').value, '6144');
  const seg = all(c.dlg.form).find((x) => x.className === 'seg');
  assert.equal(seg.hidden, true, 'uses the Next engine’s fixed-disk option');
  await c.submit();
  await turns();
  assert.deepEqual(c.gets, ['/api/components?engine=next']);
  assert.equal(c.posts.length, 1);
  assert.equal(c.posts[0].body.engine, 'next');
  assert.equal(c.posts[0].body.memory_mb, 6144);
  assert.equal(c.posts[0].body.data_partition_gb, 64);
});

const NEXT_CUSTOM = { ...NEXT, min_cpu: 1, max_cpu: 6, default_cpu: 6, cpu_choices: [1, 2, 4, 6],
  min_memory_mb: 1024, max_memory_mb: 6144, memory_choices: [1024, 1536, 2048, 3072, 4096, 6144],
  min_fps: 15, max_fps: 500, fps_choices: [15, 30, 60, 75, 90, 100, 120, 144, 165, 180, 200, 240, 280, 300, 360, 480, 500], default_fps: 60 };

test('a Next back end with ranges gets the custom create fields; a bad value stops the create', async () => {
  const c = await createForm({ engines: [NEXT_CUSTOM] });
  assert.equal(c.control('c-cpu').getAttribute('max'), '6');
  assert.equal(c.control('c-memory_mb').getAttribute('min'), '1024');
  assert.equal(c.control('c-fps').tagName, 'SELECT');
  assert.deepEqual(optionValues(c.control('c-fps')), NEXT_CUSTOM.fps_choices.map(String));
  c.control('c-cpu').value = '3';
  c.control('c-memory_mb').value = '512';
  c.control('c-fps').value = '500';
  await c.submit();
  assert.deepEqual(c.gets, []);
  assert.deepEqual(c.posts, []);
  c.control('c-memory_mb').value = '1537';
  await c.submit();
  await turns();
  assert.equal(c.posts[0].body.engine, 'next');
  assert.equal(c.posts[0].body.memory_mb, 1537);
  assert.equal(c.posts[0].body.cpu, 3);
  assert.equal(c.posts[0].body.fps, 500);
});

test('a create the server refuses shows its message in the dialog, not a generic one', async () => {
  const e = Object.assign(new Error('新引擎的系统镜像还没准备好：X 不在'), { code: 'not_ready' });
  const c = await createForm({ preview: true, engines: [NEXT], errors: [e] });
  await c.submit();
  await turns();
  const box = all(c.dlg.form).find((x) => x.className === 'form-error' && /系统镜像还没准备好/.test(x.textContent));
  assert.ok(box, 'the error box with the server message');
  assert.equal(box.hidden, false);
});

test('without the API 37 image the form offers the download and does not create', async () => {
  const c = await createForm({ preview: false, engines: [NEXT], report: ENGINE_NO_IMAGE });
  await c.submit();
  await turns();
  assert.equal(c.posts.length, 0, 'no create request');
  assert.deepEqual(c.gets, ['/api/components?engine=next']);
  const note = all(c.dlg.form).find((x) => x.className === 'form-error');
  assert.equal(note.hidden, false);
  assert.match(note.textContent, /Android 17.*2\.2 GB/);
  assert.doesNotMatch(note.textContent, /Android 14/);
  const dl = all(note).find((x) => x.tagName === 'BUTTON' && /下载 API 37 镜像/.test(x.textContent));
  assert.ok(dl, 'the download entry is there');
  assert.equal(dl.hidden, false);
  await dl.dispatch('click');
  assert.deepEqual(plain(c.fetches), [{ engine: 'next' }]);
});

test('default Android 17 missing bundled KernelSU calls for the release package, with no download button', async () => {
  const report = { engine: 'next', components: [...ENGINE_OK.components, { id: 'kernelsu-next', optional: true, installed: false }] };
  const c = await createForm({ preview: false, engines: [NEXT], report });
  await c.submit();
  await turns();
  const note = all(c.dlg.form).find((x) => x.className === 'form-error');
  assert.equal(c.posts.length, 0);
  assert.match(note.textContent, /KernelSU.*解压/);
  assert.equal(all(note).find((x) => x.tagName === 'BUTTON').hidden, true);
});

test('new engine itself missing or not ours: the form says to update the package and offers no download', async () => {
  const c = await createForm({ preview: true, engines: [NEXT], report: ENGINE_NO_ENGINE });
  await c.submit();
  await turns();
  assert.equal(c.posts.length, 0, 'no create request');
  const note = all(c.dlg.form).find((x) => x.className === 'form-error');
  assert.equal(note.hidden, false);
  assert.match(note.textContent, /重新安装或更新 ModAVD/);
  const dl = all(note).find((x) => x.tagName === 'BUTTON');
  assert.ok(dl);
  assert.equal(dl.hidden, true, 'no download entry for the engine itself');
});

test('manual SDK hosts explain how to install missing files on create and boot', async () => {
  const advice = 'Install the SDK manually';
  for (const [report, id] of [[ENGINE_NO_ENGINE, 'emulator'], [ENGINE_NO_IMAGE, 'system-image']]) {
    const form = await createForm({ preview: true, engines: [NEXT], report });
    form.S.list.manual_sdk_advice = advice;
    await form.submit();
    await turns();
    const note = all(form.dlg.form).find((x) => x.className === 'form-error');
    assert.equal(note.hidden, false);
    assert.ok(note.textContent.includes(advice));
    assert.ok(all(note).find((x) => x.tagName === 'BUTTON').hidden);
    assert.deepEqual(form.posts, []);

    const check = CHECK({ nextReady: false, nextMissing: [id] });
    const n = await card({ engine: 'next' }, { caps: BOOT_CAPS, check, manualAdvice: advice });
    assert.equal(n.c.acts.power, 'gate');
    assert.ok(tip(n.c.power).includes(advice));
    n.c.power.dispatch('click');
    await turns();
    assert.deepEqual(n.fetches, []);
    assert.deepEqual(n.posts, []);
    assert.equal(n.toasts[0].text, advice);
  }
});

test('after the image download the same form creates, fields kept, no reopening', async () => {
  let report = ENGINE_NO_IMAGE;
  const c = await createForm({ preview: true, engines: [NEXT], get: (path) => path === '/api/components?engine=next' ? report : {} });
  c.control('c-title').value = '明日方舟 · 主号';
  await c.submit();
  await turns();
  assert.equal(c.posts.length, 0);
  report = ENGINE_OK; // the download job finished
  await c.submit();
  await turns();
  assert.equal(c.dialogs.length, 1, 'the same dialog, not a new one');
  assert.equal(c.posts.length, 1);
  assert.equal(c.posts[0].body.engine, 'next');
  assert.equal(c.posts[0].body.title, '明日方舟 · 主号');
});

// ---- a slow component check: one snapshot per 新建, the form locked while the answer is on its way

test('while the engine report is on its way the whole form is locked', async () => {
  const gate = deferred();
  const c = await createForm({ preview: true, engines: [NEXT], get: () => gate.promise });
  await c.submit();
  await turns();
  for (const id of ['c-title', 'c-count', 'c-memory_mb', 'c-cpu', 'c-fps', 'c-resolution', 'c-dpi', 'c-orientation', 'c-disk']) {
    assert.equal(c.control(id)?.disabled, true, id);
  }
  gate.resolve(ENGINE_OK);
  await turns();
  for (const id of ['c-title', 'c-memory_mb', 'c-disk']) {
    assert.equal(c.control(id).disabled, false, id);
  }
  assert.equal(c.posts.length, 1);
});

test('a late "image missing" report: the download asks for the Next engine', async () => {
  const gate = deferred();
  const c = await createForm({ preview: true, engines: [NEXT], get: () => gate.promise });
  await c.submit();
  await turns();
  assert.equal(c.control('c-title').disabled, true, 'the form cannot change while the check runs');
  gate.resolve(ENGINE_NO_IMAGE);
  await turns();
  assert.equal(c.posts.length, 0);
  const note = all(c.dlg.form).find((x) => x.className === 'form-error');
  assert.equal(note.hidden, false);
  const dl = all(note).find((x) => x.tagName === 'BUTTON' && /下载 API 37 镜像/.test(x.textContent));
  assert.ok(dl, 'the download entry is there');
  await dl.dispatch('click');
  assert.deepEqual(plain(c.fetches), [{ engine: 'next' }]);
});

test('a late "all there" report creates from the snapshot taken at 新建, not from the form as it is then', async () => {
  const gate = deferred();
  const c = await createForm({ preview: true, engines: [NEXT], get: () => gate.promise });
  c.control('c-title').value = '快照标题';
  c.control('c-count').value = '2';
  c.control('c-memory_mb').value = '3072';
  c.control('c-cpu').value = '2';
  c.control('c-fps').value = '30';
  c.control('c-resolution').value = '720';
  c.control('c-dpi').value = '240';
  c.control('c-orientation').value = 'portrait';
  c.control('c-disk').value = '77';
  await c.submit();
  await turns();
  // the form is locked; change everything behind its back while the answer is on its way
  c.control('c-title').value = '改过的标题';
  c.control('c-count').value = '3';
  c.control('c-memory_mb').value = '4096';
  c.control('c-cpu').value = '4';
  c.control('c-fps').value = '15';
  c.control('c-resolution').value = '1080';
  c.control('c-dpi').value = '480';
  c.control('c-orientation').value = 'landscape';
  c.control('c-disk').value = '88';
  gate.resolve(ENGINE_OK);
  await turns();
  assert.equal(c.posts.length, 1);
  assert.deepEqual(c.posts[0].body, {
    memory_mb: 3072, cpu: 2, fps: 30, engine: 'next', title: '快照标题',
    resolution: 720, dpi: 240, orientation: 'portrait', data_partition_gb: 77, count: 2,
  });
});

test('closing the form while the report is on its way drops the answer', async () => {
  const gate = deferred();
  const c = await createForm({ preview: true, engines: [NEXT], get: () => gate.promise });
  await c.submit();
  await turns();
  c.dlg.close();
  gate.resolve(ENGINE_OK);
  await turns();
  assert.equal(c.posts.length, 0);
  assert.deepEqual(c.fetches, []);
});

test('after the image download the next 新建 creates from the same snapshot', async () => {
  let report = ENGINE_NO_IMAGE;
  const c = await createForm({ preview: true, engines: [NEXT], get: () => report });
  c.control('c-title').value = '第一次的标题';
  c.control('c-memory_mb').value = '3072';
  await c.submit();
  await turns();
  assert.equal(c.posts.length, 0);
  assert.deepEqual(c.gets, ['/api/components?engine=next']);
  report = ENGINE_OK; // the download finished
  await c.submit();
  await turns();
  assert.equal(c.posts.length, 1);
  assert.equal(c.posts[0].body.engine, 'next');
  assert.equal(c.posts[0].body.title, '第一次的标题');
  assert.equal(c.posts[0].body.memory_mb, 3072);
});

test('an edit after the answer drops the pending choice: the next 新建 reads the form again', async () => {
  let report = ENGINE_NO_IMAGE;
  const c = await createForm({ preview: true, engines: [NEXT], get: () => report });
  c.control('c-title').value = '旧';
  await c.submit();
  await turns();
  report = ENGINE_OK;
  c.control('c-title').value = '新';
  await c.dlg.form.dispatch('input');
  const note = all(c.dlg.form).find((x) => x.className === 'form-error');
  assert.equal(note.hidden, true, 'the note of the old choice is gone');
  await c.submit();
  await turns();
  assert.equal(c.posts.length, 1);
  assert.equal(c.posts[0].body.title, '新');
  assert.equal(c.posts[0].body.engine, 'next');
});

// ---- the card's engine marks (cards.js)

const UNKNOWN_ENGINE = '无法识别此实例的系统版本';

async function card(inst, { preview = true, caps, check, manualAdvice, get, migration = null, engines = migration ? [NEXT] : undefined } = {}) {
  const posts = [];
  const opened = [];
  const fetches = [];
  const gets = [];
  const toasts = [];
  const dialogs = [];
  const imports = [];
  const activity = [];
  const m = await load('cards.js', {
    'api.js': { api: {
      get: async (path) => {
        gets.push(path);
        return get ? get(path) : {};
      },
      post: async (path, body) => {
        posts.push({ path, body: plain(body) });
        if (path === '/api/classic-migration-hint') {
          if (migration.error) throw migration.error;
          if (migration.wait) await migration.wait;
          const show = !migration.seen;
          migration.seen = true;
          return { show };
        }
        if (migration?.rejectStart) throw new Error('start refused');
        return { id: 'j' + (posts.length + 1), kind: 'start', index: 3, state: 'running' };
      },
    } },
    'dom.js': dom,
    'land.js': { landscape: () => ({ el: h('svg', { class: 'land' }), light: noop }) },
    'ui.js': { toast: (o) => toasts.push(o), toastError: noop, copyText: noop, openMenu: noop, openDialog: (o) => { dialogs.push(o); return { close: noop }; } },
    'forms.js': { openSettings: noop, openDelete: noop },
    'proxy.js': { openProxy: noop, markOf: () => null },
    'viewer.js': { openViewer: noop, openLogs: noop },
    'panels.js': { openActivity: (job, inst) => activity.push([job, inst]), runCheck: noop },
    'playstore.js': { openPlayStore: noop, openGSFID: noop },
    'kernelsu.js': { openKernelSU: noop, openKernelSUModules: noop },
    'gles32.js': { openGLES32: noop, GLES32_NOTE: '' },
  }, { document: { visibilityState: 'hidden', addEventListener: noop, getElementById: () => h('input') },
    IntersectionObserver: class { observe() {} unobserve() {} } });
  // where a blocked boot leads is wired by app.js in the page; here it is what the test collects
  m.ns('bootgate.js').setBootGateOpeners({
    openComponents: () => opened.push('components'),
    openComponentFetch: (o) => fetches.push(o),
    toast: (o) => toasts.push(o),
  });
  if (migration) {
    const hint = await m.get('classic-hint.js');
    m.ns('actions.js').setOnStartQueued((inst) => hint.maybeShowClassicHint(inst, (i) => imports.push(i)));
  }
  const full = { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false, initialized: true, config: {}, ports: {}, screencap: {}, ...inst, ...(caps ? { engine_caps: caps } : {}) };
  m.S.list = { instances: [full], preview_engines: preview, engines, manual_sdk_advice: manualAdvice };
  if (check) m.S.check = check;
  m.mod.initGrid(h('div'));
  const c = m.mod.makeCard(3);
  m.mod.updateCard(c, full);
  const menuItems = m.ns('card-menu.js').menuItems;
  const labels = () => menuItems({ acts: {}, i: 3, inst: full }).filter(Boolean).map((x) => x.label);
  return { ...m, c, inst: full, menuItems, labels, posts, opened, fetches, gets, toasts, dialogs, imports, activity };
}

const marksOf = (c) => all(c.el).find((x) => x.className === 'marks');
const shownMarks = (c) => marksOf(c).childNodes.filter((x) => !x.hidden);
const off = (b) => b.getAttribute('aria-disabled') === 'true';
const tip = (b) => b.getAttribute('title');

test('a classic card is marked 14 after its name, with hover text; the order of the marks is fixed', async () => {
  const { c } = await card({});
  assert.deepEqual(all(c.el).find((x) => x.className === 'card-who').childNodes, [c.title, marksOf(c)]);
  assert.deepEqual(marksOf(c).childNodes, [c.pmark, c.nmark, c.umark, c.kmark, c.hmark, c.adbTag]);
  assert.deepEqual(shownMarks(c), [c.nmark]);
  assert.equal(c.nmark.className, 'mk');
  assert.equal(c.nmark.textContent, '14');
  assert.equal(c.nmark.getAttribute('role'), 'img');
  assert.equal(tip(c.nmark), '安卓 14');
  assert.equal(c.nmark.getAttribute('aria-label'), '安卓 14');
});

test('preview off: a classic card has no version mark', async () => {
  const { c } = await card({}, { preview: false });
  assert.deepEqual(shownMarks(c), []);
});

test('the new engine is what every new instance has: its card carries no version mark', async () => {
  const { c } = await card({ engine: 'next' }, { caps: NEXT });
  assert.deepEqual(shownMarks(c), []);
});

test('the version mark follows the engine, not the image API level', async () => {
  for (const api_level of [34, 35, 36, 37, '37', 99, null]) {
    const next = await card({ engine: 'next', api_level }, { caps: NEXT });
    assert.deepEqual(shownMarks(next.c), [], `next ${api_level}`);
    const classic = await card({ api_level });
    assert.deepEqual(shownMarks(classic.c), [classic.c.nmark], `classic ${api_level}`);
    assert.equal(classic.c.nmark.textContent, '14');
  }
});

test('an engine value this version does not know gets the question mark, not a version', async () => {
  for (const engineValue of ['unknown', 'bogus']) {
    const { c } = await card({ engine: engineValue }, { caps: UNKNOWN_CAPS });
    assert.deepEqual(shownMarks(c), [c.umark], engineValue);
    assert.equal(tip(c.umark), UNKNOWN_ENGINE);
    assert.equal(c.umark.getAttribute('aria-label'), UNKNOWN_ENGINE);
    assert.equal(c.umark.childNodes[0].getAttribute('data-icon'), 'unknown');
  }
});

test('preview off: even an engine value adds no mark', async () => {
  for (const engine of ['next', 'bogus']) {
    const { c } = await card({ engine }, { preview: false, caps: NEXT });
    assert.deepEqual(shownMarks(c), [], engine);
  }
});

// ---- the menu: only what the engine can do (cards.js)

const NEXT_CAPS = { known: true, clone: true, boot: false, resume: false, bridge: false, play_store: true, kernelsu: false,
  guest_lib_patches: false, app_proxy: false, app_keepalive: false, diagnostics: false, gles32: false,
  disk: { info: true, compact: true, trim: true, download_disk: true, grow: false }, keymap: false, keymap_manage: true };
const UNKNOWN_CAPS = { known: false, clone: false, boot: false, resume: false, bridge: false, play_store: false, kernelsu: false,
  guest_lib_patches: false, app_proxy: false, app_keepalive: false, diagnostics: false, gles32: false,
  disk: { info: false, compact: false, trim: false, download_disk: false, grow: false }, keymap: false };

async function menu(inst, { preview = true, caps, get } = {}) {
  const m = await card(inst, { preview, caps, get });
  m.S.components = { kernelsu: { install_supported: true, ready: true } };
  m.S.list.keymap_supported = true;
  const items = m.menuItems({ acts: {}, i: 3, inst: m.inst }).filter(Boolean);
  const labels = items.map((x) => x.label);
  return { ...m, items, labels, named: (label) => items.find((x) => x.label === label) };
}

test('the Play image menu offers offline compaction and clone without store transplant or classic installers', async () => {
  const caps = { ...NEXT_CAPS, play_store: false };
  const inst = { engine: 'next', play_store: true };
  const off = await menu({ ...inst, status: 'offline', running: false }, { caps });
  const on = await menu({ ...inst, status: 'online', running: true }, { caps });
  assert.equal(off.named('复制实例').disabled, false);
  assert.equal(off.named('释放空间').disabled, false);
  assert.match(off.named('释放空间').title, /回收/);
  // a running instance is offered too now: the reclaim shuts it down and starts it again
  assert.equal(on.named('释放空间').disabled, false);
  for (const label of ['安装 Play 商店', '卸载 Play 商店', '启用 KernelSU',
    '恢复执行桥', 'OpenGL ES 更改为 3.2', '应用代理']) {
    assert.equal(off.labels.includes(label), false, label);
    assert.equal(on.labels.includes(label), false, label);
  }
  for (const m of [off, on]) {
    assert.equal(m.named('按键映射')?.disabled, false);
    assert.equal(m.labels.indexOf('按键映射'), m.labels.indexOf('设置') + 1);
    m.S.list.keymap_supported = false;
    assert.ok(!m.menuItems({ acts: {}, i: 3, inst: m.inst }).some(x => x?.label === '按键映射'));
  }
});

test('keymap management falls back to the previous menu flag only for older engines', async () => {
  for (const [caps, shown] of [
    [{ known: true, keymap: true }, true],
    [{ known: true, keymap: false }, false],
    [{ known: true, keymap: true, keymap_manage: false }, false],
    [{ ...UNKNOWN_CAPS, keymap_manage: true }, false],
  ]) {
    const m = await menu({ status: 'offline', running: false }, { caps });
    assert.equal(m.labels.includes('按键映射'), shown);
  }
});

test('only next offers app root and asks about both risks before enabling it', async () => {
  const entry = '允许应用申请 root 权限';
  const statusEntry = '检查 KernelSU 应用';
  const classic = await menu({});
  assert.equal(classic.named(entry), undefined);
  assert.equal(classic.named(statusEntry), undefined);
  const show = (state, get) => menu({ engine: 'next', next_app_root: state }, { caps: NEXT_CAPS, get });
  assert.equal((await show({ blocked: true })).named(entry).disabled, true);
  const m = await show({ enabled: false });
  m.named(entry).run();
  assert.equal(m.posts.length, 0);
  const d = m.dialogs[0];
  assert.match(d.body.textContent, /可以读取和修改此实例中的全部数据/);
  assert.match(d.body.textContent, /KernelSU 应用.*选择要授权的应用/);
  await d.onSubmit();
  assert.deepEqual(m.posts, [{ path: '/api/instances/3/app-root', body: { enabled: true } }]);
  const on = await show({ enabled: true });
  const off = on.named('收回 root 权限');
  off.run();
  assert.match(on.dialogs[0].body.textContent, /将收回已授予的全部 root 权限/);
  // The status entry reports what the backend says, including "unknown" when adb could not answer.
  for (const [installed, text] of [[true, 'KernelSU 应用已安装'], [false, 'KernelSU 应用未安装'], [undefined, '无法确认 KernelSU 应用是否已安装']]) {
    const q = await show({ enabled: false }, async () => ({ manager_installed: installed }));
    await q.named(statusEntry).run();
    assert.deepEqual(q.gets, ['/api/instances/3/app-root']);
    assert.equal(q.toasts.at(-1).title, text);
  }
  // An unreadable state file keeps the real grants: no switch-off that can only fail.
  const bad = await show({ enabled: true, unreadable: true });
  assert.equal(bad.named('收回 root 权限'), undefined);
  assert.equal(bad.named(entry).disabled, true);
  assert.match(bad.named(entry).hint, /无法读取配置文件，当前授权保持不变/);
  const pending = await show({ cleanup_pending: true, settings_invalid: true });
  assert.equal(pending.named(entry).disabled, true);
  assert.match(pending.named(entry).hint, /无法自动收回授权/);
  assert.match(pending.named(entry).title, /next_app_root/);
  const invalid = await show({ settings_invalid: true });
  assert.match(invalid.named(entry).hint, /当前授权保持不变/);
});

test('the classic menu keeps every item (no caps, preview on or off)', async () => {
  for (const preview of [true, false]) {
    const off = await menu({ status: 'offline', running: false, bridge: 'off' }, { preview });
    assert.equal(off.named('安装 Play 商店').disabled, true);
    const m = await menu({ status: 'offline', running: false, bridge: 'installed' }, { preview });
    for (const kept of ['安装 Play 商店', '启用 KernelSU', 'OpenGL ES 更改为 3.2', '释放空间', '按键映射', '设置']) {
      assert.ok(m.labels.includes(kept), `${kept} (preview ${preview})`);
    }
  }
});

test('an engine this version does not know offers nothing that would change it', async () => {
  const m = await menu({ status: 'offline', running: false, engine: 'bogus' }, { caps: UNKNOWN_CAPS });
  for (const gone of ['设置', '应用代理', '复制实例', '安装 Play 商店', '启用 KernelSU', '释放空间']) {
    assert.equal(m.labels.includes(gone), false, gone);
  }
  for (const kept of ['强制关机', '查看日志', '打开文件夹', '删除']) assert.ok(m.labels.includes(kept), kept);
});

// ---- the power button, the screen and the list row: the same judgment as the menu (cards.js, cardlook.js)

test('an offline instance of an unknown engine: the card screen and the list 开机 send nothing', async () => {
  const m = await card({ engine: 'bogus' }, { caps: UNKNOWN_CAPS });
  assert.equal(m.c.power.textContent, '开机');
  assert.equal(off(m.c.power), true);
  assert.equal(tip(m.c.power), UNKNOWN_ENGINE);
  assert.equal(m.c.screen.getAttribute('tabindex'), null);
  assert.equal(off(m.c.screen), true);
  assert.equal(m.c.screen.getAttribute('aria-label'), '「emu-3」，已关机，' + UNKNOWN_ENGINE);
  assert.equal(tip(m.c.screen), UNKNOWN_ENGINE);
  m.c.screen.dispatch('click');
  m.mod.setView('list'); // the list row's 开机 is the same button
  m.mod.updateCard(m.c, m.inst);
  assert.equal(off(m.c.power), true);
  m.c.power.dispatch('click');
  m.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(m.posts, []);
});

test('a new-engine instance whose back end says it cannot boot yet: 开机 is unavailable', async () => {
  const m = await card({ engine: 'next' }, { caps: NEXT_CAPS });
  assert.equal(off(m.c.power), true);
  assert.equal(tip(m.c.power), '当前版本不支持此操作');
  m.c.screen.dispatch('click');
  m.c.power.dispatch('click');
  await turns();
  assert.deepEqual(m.posts, []);
});

test('开机 follows the back end capability, not the engine name', async () => {
  const m = await card({ engine: 'next' }, { caps: { ...NEXT_CAPS, boot: true } });
  assert.equal(off(m.c.power), false);
  m.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(m.posts.map((p) => p.path), ['/api/instances/3/start']);
});

test('an unfinished creation of an unknown engine: 继续新建 is unavailable and sends nothing', async () => {
  const m = await card({ engine: 'bogus', status: 'create_failed', running: false, initialized: false }, { caps: UNKNOWN_CAPS });
  assert.equal(m.c.power.textContent, '继续新建');
  assert.equal(off(m.c.power), true);
  assert.equal(tip(m.c.power), UNKNOWN_ENGINE);
  // the screen still opens the failure details (that stays), but it is no resume
  assert.equal(m.c.screen.getAttribute('tabindex'), '0');
  assert.equal(m.c.acts.screen, 'failure');
  assert.equal(m.c.screen.getAttribute('aria-label'), '「emu-3」，新建未完成，查看原因');
  assert.equal(m.labels().some((x) => /继续新建|重试初始化/.test(x)), false);
  m.c.power.dispatch('click');
  m.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(m.posts, []);
  assert.deepEqual(m.activity, [[null, 3]], 'the click on the screen led to the details');
});

test('a failed boot of an unknown engine offers no boot, on the card or in 更多', async () => {
  const m = await card({ engine: 'bogus' }, { caps: UNKNOWN_CAPS });
  m.S.jobs.set('j9', { id: 'j9', index: 3, kind: 'start', state: 'failed', created_at: '2026-12-02T10:00:00Z' });
  m.mod.updateCard(m.c, m.inst);
  assert.equal(m.labels().includes('开机'), false);
  assert.equal(m.c.power.textContent, '重新开机');
  assert.equal(off(m.c.power), true);
  assert.equal(tip(m.c.power), UNKNOWN_ENGINE);
  m.c.power.dispatch('click');
  await turns();
  assert.deepEqual(m.posts, []);
});

test('a classic instance keeps 开机 from the screen and 继续新建 from the button', async () => {
  const m = await card({});
  assert.equal(m.c.power.textContent, '开机');
  assert.equal(off(m.c.power), false);
  assert.equal(tip(m.c.power), null);
  m.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(m.posts.map((p) => p.path), ['/api/instances/3/start']);

  const f = await card({ status: 'create_failed', running: false, initialized: false });
  assert.equal(f.c.power.textContent, '继续新建');
  assert.equal(off(f.c.power), false);
  // the button of the card is the one place for it: 更多 does not repeat it
  assert.equal(f.labels().some((x) => /继续新建|重试初始化/.test(x)), false);
  f.c.power.dispatch('click');
  await turns();
  assert.deepEqual(f.posts.map((p) => p.path), ['/api/instances/3/resume']);
});

// ---- the boot gate: the instance's engine's components, not the classic check alone (bootgate.js)

// CHECK is a CheckResult as the page reads it: the items are the classic engine's, engine_checks each engine's.
function CHECK({ classicReady = true, nextReady = true, commonReady = true, classicMissing = [], nextMissing = [] } = {}) {
  const ready = (own) => own && commonReady;
  return {
    ready: ready(classicReady),
    items: [
      { id: 'path', title: '目录路径', blocking: true, ok: true, reason: 'E:\\r' },
      ...(commonReady ? [] : [{ id: 'disk', title: '磁盘', blocking: true, ok: false, reason: '盘满了' }]),
      { id: 'components', title: '组件', blocking: true, ok: !classicMissing.some((x) => x !== 'emulator'), reason: '' },
      { id: 'emulator', title: '模拟器版本', blocking: true, ok: !classicMissing.includes('emulator'), reason: '' },
    ],
    engine_checks: [
      { kind: 'classic', ready: ready(classicReady), ...(classicMissing.length ? { missing: classicMissing } : {}) },
      { kind: 'next', ready: ready(nextReady), ...(nextMissing.length ? { missing: nextMissing } : {}) },
    ],
  };
}
const BOOT_CAPS = { ...NEXT_CAPS, boot: true };

test('API 37 complete, API 34 missing: the new engine starts, the classic instance is told its image is gone', async () => {
  const check = CHECK({ classicReady: false, classicMissing: ['system-image'] });
  const n = await card({ engine: 'next' }, { caps: BOOT_CAPS, check });
  assert.equal(n.c.acts.power, 'start');
  assert.equal(off(n.c.power), false);
  n.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(n.posts.map((p) => p.path), ['/api/instances/3/start']);

  const c = await card({}, { check });
  assert.equal(c.c.acts.power, 'gate');
  assert.match(tip(c.c.power), /缺少安卓 14 系统镜像，此镜像已不再提供下载/);
  c.mod.setView('list'); // the list row's button is the same one, with the same gate
  c.mod.updateCard(c.c, c.inst);
  c.c.power.dispatch('click');
  await turns();
  assert.deepEqual(c.posts, []);
  assert.deepEqual(c.opened, ['components']);
  assert.deepEqual(plain(c.fetches), []);
});

test('a retired Android 17 instance cannot start even with a complete Play image', async () => {
  const legacy = await card({ engine: 'next', legacy_next_image: true },
    { caps: { ...BOOT_CAPS, boot: false, resume: false, play_store: false }, check: CHECK({}) });
  // no 开机 at all: the two buttons are the way to its files and the way to get rid of it
  assert.equal(legacy.c.word.textContent, '版本过旧');
  assert.equal(legacy.c.el.dataset.st, 'warn');
  assert.deepEqual([legacy.c.power.textContent, legacy.c.show.textContent], ['打开文件夹', '删除']);
  assert.match(tip(legacy.c.screen), /早期预览版.*已不支持/);
  assert.equal(off(legacy.c.screen), true);
  legacy.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(legacy.posts, []);
  legacy.c.power.dispatch('click');
  await turns();
  assert.deepEqual(legacy.posts, [{ path: '/api/open', body: { what: 'instance', index: 3 } }]);
  assert.equal(legacy.labels().includes('开机'), false);
});

test('API 34 complete, API 37 missing: the classic instance starts, the new one gets the download', async () => {
  const check = CHECK({ nextReady: false, nextMissing: ['system-image'] });
  const c = await card({}, { check });
  assert.equal(c.c.acts.power, 'start');
  c.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(c.posts.map((p) => p.path), ['/api/instances/3/start']);

  const n = await card({ engine: 'next' }, { caps: BOOT_CAPS, check });
  assert.equal(n.c.acts.power, 'gate');
  assert.equal(n.c.power.textContent, '下载组件');
  n.c.power.dispatch('click');
  await turns();
  assert.deepEqual(n.posts, []);
  assert.deepEqual(plain(n.fetches), [{ engine: 'next' }]);
});

test('the boot gate is each engine\'s own: only the failing engine is blocked', async () => {
  for (const [classicReady, nextReady] of [[false, true], [true, false], [true, true], [false, false]]) {
    const check = CHECK({ classicReady, nextReady });
    const c = await card({}, { check });
    assert.equal(c.c.acts.power, classicReady ? 'start' : 'gate', `classic ${classicReady}/${nextReady}`);
    const n = await card({ engine: 'next' }, { caps: BOOT_CAPS, check });
    assert.equal(n.c.acts.power, nextReady ? 'start' : 'gate', `next ${classicReady}/${nextReady}`);
  }
});

test('bridge recovery menu follows the selected engine, even with an older mixed-root summary', async () => {
  for (const [classicReady, nextReady] of [[true, false], [false, true], [false, false]]) {
    for (const kind of ['classic', 'next']) {
      const next = kind === 'next';
      const label = next ? '停用执行桥' : '恢复执行桥';
      const inst = { engine: kind, bridge_recovery: true };
      const caps = next ? { ...BOOT_CAPS, bridge: true } : undefined;
      const isReady = next ? nextReady : classicReady;
      // Test both the old all-engines summary and the new any-engine summary.
      for (const ready of new Set([classicReady && nextReady, classicReady || nextReady])) {
        const check = { ...CHECK({ classicReady, nextReady }), ready };
        const m = await card(inst, { caps, check });
        const action = m.menuItems({ acts: {}, i: 3, inst: m.inst }).filter(Boolean).find((x) => x.label === label);
        assert.ok(action, label);
        assert.equal(action.disabled, !isReady, JSON.stringify([kind, classicReady, nextReady, ready]));
        action.run();
        assert.equal(m.dialogs.length, isReady ? 1 : 0);
        assert.deepEqual(m.opened, isReady ? [] : ['components']);
        assert.deepEqual(m.posts, [], 'no recovery request before confirmation');
      }
    }
  }
});

test('bridge recovery keeps the root gate for older back ends without engine checks', async () => {
  const m = await card({ bridge_recovery: true }, { check: { ready: false } });
  const action = m.menuItems({ acts: {}, i: 3, inst: m.inst }).filter(Boolean).find((x) => x.label === '恢复执行桥');
  assert.ok(action?.disabled);
});

test('a common component missing blocks both engines', async () => {
  const check = CHECK({ commonReady: false });
  for (const [inst, caps] of [[{}, undefined], [{ engine: 'next' }, BOOT_CAPS]]) {
    const m = await card(inst, { caps, check });
    assert.equal(m.c.acts.power, 'gate', JSON.stringify(inst));
    m.c.power.dispatch('click');
    m.c.screen.dispatch('click');
    await turns();
    assert.deepEqual(m.posts, [], JSON.stringify(inst));
  }
});

test('the new engine itself missing: the gate says to update the package, no download', async () => {
  const check = CHECK({ nextReady: false, nextMissing: ['emulator', 'system-image'] });
  const m = await card({ engine: 'next' }, { caps: BOOT_CAPS, check });
  m.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(m.posts, []);
  assert.deepEqual(m.fetches, []);
  assert.equal(m.toasts.length, 1);
  assert.match(m.toasts[0].text, /重新安装或更新 ModAVD/);
});

test('the retry after a failed boot uses the same gate', async () => {
  const check = CHECK({ classicReady: false, classicMissing: ['system-image'] });
  const m = await card({ engine: 'next' }, { caps: BOOT_CAPS, check });
  m.S.jobs.set('j9', { id: 'j9', index: 3, kind: 'start', state: 'failed', created_at: '2026-12-02T10:00:00Z' });
  m.mod.updateCard(m.c, m.inst);
  assert.equal(m.c.power.textContent, '重新开机', 'the retry is offered');
  m.c.power.dispatch('click');
  await turns();
  assert.deepEqual(m.posts.map((p) => p.path), ['/api/instances/3/start']);

  // the same failure on an instance whose own engine is not ready: the gate, not a boot that fails again
  const b = await card({}, { check });
  b.S.jobs.set('j9', { id: 'j9', index: 3, kind: 'start', state: 'failed', created_at: '2026-12-02T10:00:00Z' });
  b.mod.updateCard(b.c, b.inst);
  b.c.power.dispatch('click');
  await turns();
  assert.deepEqual(b.posts, []);
  assert.deepEqual(b.opened, ['components']);
});

test('a failed boot that is now blocked: the picture still leads to the failure, the button to what is missing', async () => {
  const m = await card({}, { check: CHECK({ classicReady: false, classicMissing: ['system-image'] }) });
  m.S.jobs.set('j9', { id: 'j9', index: 3, kind: 'start', state: 'failed', created_at: '2026-12-02T10:00:00Z', error: { message: '旧的失败原因' } });
  m.mod.updateCard(m.c, m.inst);
  assert.deepEqual([m.c.word.textContent, m.c.acts.screen, m.c.acts.power], ['开机失败', 'failure', 'gate']);
  assert.equal(tip(m.c.screen), '旧的失败原因');
  assert.match(tip(m.c.power), /缺少安卓 14 系统镜像/);
  m.c.power.dispatch('click');
  await turns();
  assert.deepEqual([m.posts, m.opened], [[], ['components']]);
});

test('a blocked boot whose components cannot be downloaded does not promise a download', async () => {
  const classic = await card({}, { check: CHECK({ classicReady: false, classicMissing: ['system-image'] }) });
  const engine = await card({ engine: 'next' }, { caps: BOOT_CAPS, check: CHECK({ nextReady: false, nextMissing: ['emulator'] }) });
  const manual = await card({ engine: 'next' }, { caps: BOOT_CAPS, check: CHECK({ nextReady: false, nextMissing: ['system-image'] }), manualAdvice: 'Install the SDK manually' });
  assert.deepEqual([classic, engine, manual].map((m) => m.c.power.textContent), ['查看帮助', '查看帮助', '查看帮助']);
});

test('preview off: a classic instance keeps the old gate, the old texts and the old request', async () => {
  const m = await card({}, { preview: false, check: CHECK() });
  assert.equal(m.c.acts.power, 'start');
  assert.equal(tip(m.c.power), null);
  m.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(m.posts.map((p) => p.path), ['/api/instances/3/start']);

  // a new-engine instance is judged as a classic one (the page is what it was; no download)
  const n = await card({ engine: 'next' }, { preview: false, check: CHECK({ classicReady: false, classicMissing: ['system-image'] }) });
  assert.equal(n.c.acts.power, 'gate');
  n.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(n.fetches, []);
  assert.deepEqual(n.opened, ['components']);
});

test('an older back end without engine_checks: the one check result gates as before', async () => {
  const m = await card({ engine: 'next' }, { caps: BOOT_CAPS, check: { ready: false, items: [{ id: 'components', blocking: true, ok: false }] } });
  assert.equal(m.c.acts.power, 'gate');
});

// ---- 设置 of a new-engine instance: its memory steps, no data disk (forms.js)

async function settings(inst, { preview = true, disk, deviceOptions } = {}) {
  const dialogs = [];
  const gets = [];
  const patches = [];
  const m = await load('forms.js', {
    'dom.js': dom,
    'api.js': { api: {
      get: async (path) => {
        gets.push(path);
        if (path === `/api/instances/${inst.index}/disk`) return disk;
        if (path === `/api/instances/${inst.index}/device-options`) return deviceOptions;
        return { supported: false, taken: [] };
      },
      post: async () => ({}), patch: async (path, body) => {
        patches.push({ path, body: plain(body) });
        return {};
      },
    } },
    'ui.js': { openDialog: (o) => { const form = h('form', null, o.body, o.actions?.ok); const ctl = { form, options: o, onClose: [], busy: false, closed: false, close() { this.closed = true; } }; dialogs.push(ctl); return ctl; }, toast: noop, toastError: noop, copyText: noop },
    'actions.js': { onJob: noop, copy: noop, openFolder: noop, stop: noop },
  });
  m.S.list = { instances: [inst], preview_engines: preview };
  m.mod.openSettings(inst.index);
  const dlg = dialogs[0];
  return { ...m, dlg, gets, patches, control: (id) => all(dlg.form).find((x) => x.id === id) };
}

function settingsNextWithFPS(fps, invalid = false) {
  return { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false, engine: 'next', engine_caps: NEXT_CUSTOM,
    config: { memory_mb: 6144, cpu: 6, fps, ...(invalid ? { fps_invalid: true } : {}), resolution: 1080, data_partition_gb: 64 },
    ports: {}, screencap: {} };
}

test('smart memory optimization is shown only for supported Next instances and sends one boolean', async () => {
  const next = settingsNextWithFPS(60);
  const supported = { ...next, engine_caps: { ...next.engine_caps, smart_memory_optimization: true } };
  assert.equal((await settings(next)).control('s-smart-memory'), undefined);
  assert.equal((await settings({ ...supported, engine: 'classic' })).control('s-smart-memory'), undefined);
  for (const initial of [undefined, true]) {
    const s = await settings({ ...supported, config: { ...supported.config, smart_memory_optimization: initial } });
    const input = s.control('s-smart-memory');
    assert.equal(input.checked, initial === true);
    assert.equal(input.getAttribute('aria-describedby'), 's-smart-memory-h');
    assert.equal(s.control('s-smart-memory-h').textContent, '运行时智能管理内存，减低内存使用率，可能对游戏流畅性造成影响');
    assert.equal(s.dlg.options.actions.ok.getAttribute('aria-disabled'), 'true');
    await s.dlg.options.onSubmit();
    assert.deepEqual(s.patches, []);
    input.checked = !input.checked;
    await s.dlg.form.dispatch('change');
    await s.dlg.options.onSubmit();
    assert.deepEqual(s.patches, [{ path: '/api/instances/3', body: { smart_memory_optimization: initial !== true } }]);
  }
});

test('Next device profile appears when the API supports it and patches only a selected change', async () => {
  const next = settingsNextWithFPS(60);
  assert.equal((await settings(next)).control('s-device-profile'), undefined);
  const cfg = { ...next.config, device_profile: 'default' };
  const options = { profile_available: true, device_profiles: [{ id: 'galaxy-a08', name: 'Galaxy A08', model: 'SM-A085F' }] };
  const s = await settings({ ...next, config: cfg }, { deviceOptions: options });
  await turns();
  assert.deepEqual(s.gets.filter((path) => path.endsWith('/device-options')), ['/api/instances/3/device-options']);
  const input = s.control('s-device-profile');
  assert.equal(input.value, 'default');
  assert.notEqual(input.disabled, true);
  await s.dlg.options.onSubmit();
  assert.deepEqual(s.patches, []);
  input.value = 'galaxy-a08';
  await s.dlg.form.dispatch('change');
  await s.dlg.options.onSubmit();
  assert.deepEqual(s.patches, [{ path: '/api/instances/3', body: { device_profile: 'galaxy-a08' } }]);
  const blocked = await settings({ ...next, config: cfg }, { deviceOptions: { ...options, profile_available: false } });
  await turns();
  assert.equal(blocked.control('s-device-profile').disabled, true);
});

test('invalid saved Next rate is announced and the suggested 60 can be saved without changing the input', async () => {
  const s = await settings(settingsNextWithFPS(60, true));
  assert.equal(s.control('s-fps').value, '60');
  assert.match(s.control('s-fps-repair').textContent, /保存的帧率无效/);
  assert.equal(s.control('s-fps').getAttribute('aria-describedby'), 's-fps-repair');
  assert.notEqual(s.dlg.options.actions.ok.getAttribute('aria-disabled'), 'true');
  await s.dlg.options.onSubmit();
  assert.deepEqual(s.patches, [{ path: '/api/instances/3', body: { fps: 60 } }]);
});

test('changing CPU preserves a legacy target above the new highest preset', async () => {
  const s = await settings(settingsNextWithFPS(777));
  assert.equal(s.control('s-fps').value, '777');
  s.control('s-cpu').value = '3';
  await s.dlg.form.dispatch('input');
  await s.dlg.options.onSubmit();
  assert.deepEqual(s.patches, [{ path: '/api/instances/3', body: { cpu: 3 } }]);
});

test('legacy Next rates remain visible but are not selectable targets', async () => {
  const s = await settings(settingsNextWithFPS(173));
  assert.equal(s.control('s-fps').value, '173');
  const legacy = s.control('s-fps').childNodes.find(n => n.value === '173');
  assert.ok(legacy.disabled || legacy.getAttribute('disabled') !== null);
  assert.equal(s.control('s-fps-repair'), undefined);
  assert.equal(s.dlg.options.actions.ok.getAttribute('aria-disabled'), 'true');
  await s.dlg.options.onSubmit();
  assert.deepEqual(s.patches, []);
  s.control('s-fps').value = '165';
  await s.dlg.form.dispatch('input');
  await s.dlg.options.onSubmit();
  assert.deepEqual(s.patches, [{ path: '/api/instances/3', body: { fps: 165 } }]);
});

test('classic host limits apply without enabling the engine preview', async () => {
  // Stock Linux supports boot and resume, with no optional features or disk tools.
  const caps = { ...UNKNOWN_CAPS, known: true, boot: true, resume: true };
  const inst = { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false, engine_caps: caps,
    config: { memory_mb: 4096, cpu: 4, fps: 60, resolution: 1080, data_partition_gb: 64 }, ports: {}, screencap: {} };
  const m = await menu(inst, { preview: false });
  for (const gone of ['复制实例', '释放空间', '应用代理', '按键映射', '安装 Play 商店']) {
    assert.equal(m.labels.includes(gone), false, gone);
  }
  assert.ok(m.labels.includes('设置'));
  assert.equal(m.c.acts.power, 'start');
  assert.equal(off(m.c.power), false);
  const s = await settings(inst, { preview: false });
  assert.equal(s.control('s-disk-l').hidden, true);
  for (const id of ['s-keepalive', 's-diagnostics']) {
    let cell = s.control(id);
    while (cell && cell.className !== 'f-ctl') cell = cell.parentNode;
    assert.equal(cell.hidden, true, id);
  }
});

test('the settings of a new-engine instance offer its memory steps, no data disk field and no keepalive or diagnostics', async () => {
  const inst = { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false, engine: 'next', engine_caps: NEXT,
    config: { memory_mb: 6144, cpu: 6, fps: 60, resolution: 1080, data_partition_gb: 64, data_disk_mode: 'manual' }, ports: {}, screencap: {} };
  const s = await settings(inst);
  assert.deepEqual(optionValues(s.control('s-memory_mb')), ['3072', '4096', '6144']);
  // the data disk row (its label and its cell) is hidden; the input is inside it
  const label = all(s.dlg.form).find((x) => x.id === 's-disk-l');
  assert.equal(label.hidden, true);
  let cell = s.control('s-disk').parentNode;
  while (cell && cell.className !== 'f-ctl') cell = cell.parentNode;
  assert.equal(cell.hidden, true, 'the data disk cell is hidden');
  // The new engine has neither app keepalive nor diagnostics.
  const cellOf = (id) => { let el = s.control(id); while (el && el.className !== 'f-ctl') el = el.parentNode; return el; };
  assert.equal(cellOf('s-keepalive').hidden, true, 'app keepalive is hidden');
  assert.equal(cellOf('s-diagnostics').hidden, true, 'diagnostics is hidden');
});

test('the settings of a classic instance are exactly as before', async () => {
  const inst = { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false,
    config: { memory_mb: 6144, cpu: 6, fps: 60, resolution: 1080, data_partition_gb: 64 }, ports: {}, screencap: {} };
  const s = await settings(inst);
  assert.deepEqual(optionValues(s.control('s-memory_mb')), ['3072', '4096', '5120', '6144', '8192']);
  assert.equal(all(s.dlg.form).find((x) => x.id === 's-disk-l').hidden, false);
  const cellOf = (id) => { let el = s.control(id); while (el && el.className !== 'f-ctl') el = el.parentNode; return el; };
  assert.equal(cellOf('s-keepalive').hidden, false);
  assert.equal(cellOf('s-diagnostics').hidden, false);
});

// ---- the renderer rows of 设置 (forms.js, format.js; ModAVD/ModAVD#612)

const RENDERER_INST = { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false, engine: 'next', engine_caps: NEXT,
  config: { memory_mb: 6144, cpu: 6, fps: 60, resolution: 1080, data_partition_gb: 64, data_disk_mode: 'manual' },
  ports: {}, screencap: {},
  renderer: 'GLES: Google (Google Inc.), Android Emulator OpenGL ES Translator (lavapipe (Mesa 24.2)), OpenGL ES 3.2' };

test('classic settings ignore hw.gpu.mode and still report a driver fallback', async () => {
  for (const gpu_mode of ['host', 'software']) {
    const s = await settings({ ...RENDERER_INST, engine: '', engine_caps: undefined, gpu_mode, software_renderer: true });
    const text = s.dlg.form.textContent;
    assert.ok(!text.includes('渲染方式'), text);
    assert.ok(text.includes('显卡驱动有问题，退回了软件渲染'), text);
  }
});

test('设置 shows the render setting and the renderer apart, and says 退回 only when hardware was chosen', async () => {
  const fell = await settings({ ...RENDERER_INST, gpu_mode: 'host', software_renderer: true });
  const fellText = fell.dlg.form.textContent;
  assert.ok(fellText.includes('渲染方式'), fellText);
  assert.ok(fellText.includes('硬件（host）'), fellText);
  assert.ok(fellText.includes('显卡驱动有问题，退回了软件渲染'), fellText);
  const chose = await settings({ ...RENDERER_INST, gpu_mode: 'software', software_renderer: true });
  const choseText = chose.dlg.form.textContent;
  assert.ok(choseText.includes('渲染方式'), choseText);
  assert.ok(choseText.includes('软件（software）'), choseText);
  assert.ok(choseText.includes('lavapipe'), choseText);
  assert.ok(!choseText.includes('退回'), choseText);
});

test('设置 says a record made with another render setting is the last result, not a driver problem', async () => {
  // The user changed the setting after the detection (or the re-detection after a boot gave nothing): the
  // renderer shown belongs to another setting, so it is not reported as the driver having fallen back.
  const stale = await settings({ ...RENDERER_INST, gpu_mode: 'host', software_renderer: true, renderer_stale: true });
  const text = stale.dlg.form.textContent;
  assert.ok(text.includes('上次检测的结果，下次开机会重新检测'), text);
  assert.ok(!text.includes('退回'), text);
  assert.ok(!text.includes('显卡驱动有问题'), text);
});

// ---- 数据盘详情: read on demand, never with the list poll (forms.js)

const DETAIL_INST = { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false, engine: 'next',
  engine_caps: { ...NEXT, disk: { ...NEXT.disk, info: true } },
  config: { memory_mb: 6144, cpu: 6, fps: 60, resolution: 1080, data_partition_gb: 64, data_disk_mode: 'manual' }, ports: {}, screencap: {} };

async function openDetails(s) {
  const b = all(s.dlg.form).find((x) => x.tagName === 'BUTTON' && x.textContent === '详情');
  assert.ok(b, 'the 详情 button is there');
  await b.dispatch('click');
  await turns();
}

test('the data disk details are read only when 详情 is opened', async () => {
  const disk = { index: 3, overlay: 'C:\\x\\userdata-qemu.img.qcow2', logical_bytes: 64 * 2 ** 30, on_disk_bytes: 2 * 2 ** 30, sparse: true,
    backing: { path: 'C:\\x\\userdata.img', logical_bytes: 64 * 2 ** 30, on_disk_bytes: 1 * 2 ** 30, sparse: false } };
  const s = await settings(DETAIL_INST, { disk });
  assert.ok(!s.gets.some((p) => p.endsWith('/disk')), 'nothing is read before the details are opened');
  await openDetails(s);
  assert.deepEqual(s.gets.filter((p) => p.endsWith('/disk')), ['/api/instances/3/disk']);
  const text = s.dlg.form.textContent;
  for (const label of ['逻辑大小', '宿主占用', '稀疏文件', '后备盘 · 逻辑大小', '后备盘 · 宿主占用', '后备盘 · 稀疏文件']) {
    assert.ok(text.includes(label), label);
  }
  assert.match(text, /64\.0 GB/);
  assert.match(text, /2\.0 GB/);
  assert.match(text, /1\.0 GB/);
  // the details were read once: no button to ask again
  assert.equal(all(s.dlg.form).find((x) => x.tagName === 'BUTTON' && x.textContent === '详情'), undefined);
});

test('a classic instance shows only the disk details it has', async () => {
  const inst = { index: 3, name: 'mas_3', title: 'mas_3', status: 'offline', running: false,
    config: { memory_mb: 6144, cpu: 6, fps: 60, resolution: 1080, data_partition_gb: 64 }, ports: {}, screencap: {} };
  const disk = { index: 3, overlay: 'C:\\x\\userdata-qemu.img.qcow2', logical_bytes: 8 * 2 ** 30, on_disk_bytes: 3 * 2 ** 30 };
  const s = await settings(inst, { disk });
  await openDetails(s);
  const text = s.dlg.form.textContent;
  assert.ok(text.includes('逻辑大小'));
  assert.ok(text.includes('宿主占用'));
  assert.ok(!text.includes('稀疏文件'), 'no sparse attribute to show');
  assert.ok(!text.includes('后备盘'), 'no backing disk to show');
  const labels = all(s.dlg.form).filter((x) => x.tagName === 'DT').map((x) => x.textContent);
  assert.deepEqual(labels.filter((x) => x.includes('无')), [], 'nothing is written as 无');
});

// ---- 补全组件 for the new engine (diagnostics.js)

async function engineFetchDialog(legacy = null, prune = null) {
  const posts = [], notices = [];
  let reads = 0;
  const preview = () => {
    reads++;
    return plain(legacy || { blocked: false, instances: [], items: [], bytes: 0 });
  };
  const dialogs = [];
  const m = await load('diagnostics.js', {
    'dom.js': dom,
    'api.js': { api: {
      get: async (path) => path.startsWith('/api/components/license')
        ? { license: 'TERMS', license_source: 'mock', license_sha256: 'ab'.repeat(32) }
        : path === '/api/components' ? { root: 'X', components: [], play_store: { ready: false, files: [] } }
          : path === '/api/components/source' ? { source: 'auto', mirror_urls: [] }
            : path === '/api/components/legacy' ? preview() : {},
      post: async (path, body) => {
        posts.push({ path, body: plain(body) });
        if (path === '/api/components/prune-legacy') {
          if (prune) return prune(body);
          const removed = legacy.items.filter(it => body.ids.includes(it.id));
          const removed_bytes = removed.reduce((n, it) => n + it.bytes, 0);
          legacy.items = legacy.items.filter(it => !body.ids.includes(it.id));
          legacy.bytes -= removed_bytes;
          return { root: 'X', removed, removed_bytes };
        }
        return { id: 'j1', kind: 'components', index: -1, state: 'running' };
      },
      put: async () => ({}),
    } },
    'ui.js': {
      openDialog: (o) => {
        const ctl = { options: o, onClose: [], closed: false, close() { if (!this.closed) { this.closed = true; for (const fn of this.onClose) fn(); } } };
        dialogs.push(ctl);
        return ctl;
      },
      toast: n => notices.push(n), toastError: e => notices.push(e), copyText: noop,
    },
    'panels.js': {},
    'actions.js': { onJob: noop, notifyJob: noop, cancelJob: noop, importAdvice: (e) => e.advice || '' },
  });
  return { ...m, posts, dialogs, notices, reads: () => reads };
}

test('the image download keeps the license prompt and leaves the next store unchecked', async () => {
  const d = await engineFetchDialog();
  d.mod.openComponentFetch({ engine: 'next' });
  await turns();
  assert.match(d.dialogs[0].options.title, /许可协议/);
  await d.dialogs[0].options.actions.ok.dispatch('click');
  await turns();
  const post = d.posts.find((x) => x.path === '/api/components/fetch');
  assert.equal(post.body.engine, 'next');
  assert.equal('play_store' in post.body, false);
});

test('an older next store request uses only the Play system image', async () => {
  const d = await engineFetchDialog();
  d.mod.openComponentFetch({ engine: 'next', playStore: true });
  await agree(d);
  assert.equal(fetchPost(d).body.engine, 'next');
  assert.equal('play_store' in fetchPost(d).body, false);
});

test('the retired classic 补全组件 does nothing on a host with the Next engine', async () => {
  const d = await engineFetchDialog();
  d.S.list = { engines: [NEXT] };
  d.mod.openComponentFetch({ engine: 'classic' });
  await turns();
  assert.equal(d.dialogs.length, 0);
  assert.deepEqual(d.posts, []);
});

test('the 0.51 leftovers are listed with their size and deleted only after the confirmation', async () => {
  const legacy = { blocked: false, instances: [], bytes: 2 * 2 ** 30 + 300 * 2 ** 20, items: [
    { id: 'system-image', name: 'Android 17 调试版系统镜像', path: 'sdk\\system-images\\android-37.0\\google_apis\\x86_64', bytes: 2 * 2 ** 30 },
    { id: 'play-store', name: '商店组件 play-store-next', path: 'sdk\\playstore-next', bytes: 300 * 2 ** 20 },
  ] };
  const d = await engineFetchDialog(legacy);
  d.mod.openComponentFetch({ engine: 'next' });
  await turns();
  const body = d.dialogs[0].options.body;
  const block = all(body).find((x) => x.className.includes('legacy-opt'));
  assert.ok(block, 'the cleanup block is in the dialog');
  assert.equal(block.hidden, false);
  assert.match(body.textContent, /可以清理的旧组件/);
  assert.match(body.textContent, /Android 17 调试版系统镜像：2\.0 GB/);
  assert.match(body.textContent, /商店组件（play-store-next）：300 MB/);
  assert.match(body.textContent, /共可腾出 2\.3 GB/);
  const clean = all(block).find((x) => x.tagName === 'BUTTON' && x.textContent.includes('清理'));
  assert.ok(clean, 'the cleanup button');
  await clean.dispatch('click');
  await turns();
  assert.equal(d.dialogs.length, 2, 'a confirmation dialog opens');
  assert.equal(d.posts.filter((x) => x.path === '/api/components/prune-legacy').length, 0, 'nothing is deleted before the confirmation');
  await d.dialogs[1].options.actions.ok.dispatch('click');
  await turns();
  const post = d.posts.find((x) => x.path === '/api/components/prune-legacy');
  assert.deepEqual(post.body, { ids: ['system-image', 'play-store'] });
  assert.equal(block.hidden, true, 'the block goes once the leftovers are gone');
  assert.equal(d.reads(), 2);
  assert.match(d.notices.at(-1).title, /已删除Android 17 调试版系统镜像、商店组件（play-store-next）/);
});

test('cleanup uses the IDs shown when confirmation opened, even if another item appears', async () => {
  const legacy = { blocked: false, instances: [], bytes: 10, items: [{ id: 'play-store', bytes: 10 }] };
  const d = await engineFetchDialog(legacy);
  d.mod.openComponentFetch({ engine: 'next' });
  await turns();
  const block = all(d.dialogs[0].options.body).find(x => x.className.includes('legacy-opt'));
  await all(block).find(x => x.tagName === 'BUTTON' && x.textContent.includes('清理')).dispatch('click');
  await turns();
  legacy.items.push({ id: 'system-image', bytes: 99 });
  await d.dialogs[1].options.actions.ok.dispatch('click');
  await turns();
  const post = d.posts.find(x => x.path === '/api/components/prune-legacy');
  assert.deepEqual(post.body, { ids: ['play-store'] });
  assert.equal(block.hidden, false);
  assert.match(block.textContent, /Android 17 调试版系统镜像/);
  assert.doesNotMatch(block.textContent, /商店组件/);
});

test('cleanup does not claim an item that disappeared before deletion', async () => {
  const legacy = { items: [{ id: 'play-store', bytes: 10 }], bytes: 10 };
  const d = await engineFetchDialog(legacy);
  d.mod.openComponentFetch({ engine: 'next' });
  await turns();
  const block = all(d.dialogs[0].options.body).find(x => x.className.includes('legacy-opt'));
  await all(block).find(x => x.tagName === 'BUTTON' && x.textContent.includes('清理')).dispatch('click');
  legacy.items = [];
  legacy.bytes = 0;
  await d.dialogs[1].options.actions.ok.dispatch('click');
  await turns();
  assert.equal(d.reads(), 2);
  assert.equal(d.notices.at(-1).title, '没有删除旧组件');
  assert.equal(block.hidden, true);
});

test('partial cleanup reports both items and retries only the refreshed list', async () => {
  const legacy = { blocked: false, instances: [], bytes: 30, items: [
    { id: 'system-image', bytes: 20 }, { id: 'play-store', bytes: 10 },
  ] };
  const d = await engineFetchDialog(legacy, () => {
    legacy.items = [{ id: 'play-store', bytes: 10 }];
    legacy.bytes = 10;
    throw { message: '路径已变化', advice: '请检查目录', details: { removed_components: 'system-image', failed_component: 'play-store' } };
  });
  d.mod.openComponentFetch({ engine: 'next' });
  await turns();
  const block = all(d.dialogs[0].options.body).find(x => x.className.includes('legacy-opt'));
  const clean = all(block).find(x => x.tagName === 'BUTTON' && x.textContent.includes('清理'));
  await clean.dispatch('click');
  await d.dialogs[1].options.actions.ok.dispatch('click');
  await turns();
  assert.equal(d.dialogs[1].closed, true);
  assert.equal(d.reads(), 2);
  assert.equal(block.hidden, false);
  assert.equal(clean.disabled, false);
  assert.match(block.textContent, /已删除Android 17 调试版系统镜像。未能删除商店组件（play-store-next）：路径已变化/);
  assert.equal(d.notices.at(-1).advice, '请检查目录');
  assert.deepEqual(all(block).filter(x => x.tagName === 'LI').map(x => x.textContent.split('：')[0]), ['商店组件（play-store-next）']);
  await clean.dispatch('click');
  await d.dialogs[2].options.actions.ok.dispatch('click');
  assert.deepEqual(d.posts.at(-1).body, { ids: ['play-store'] });
});

// ---- 任务详情: a new-type not_ready points at the engine's own components (panels.js)

const moduleBody = (s) => s.replace(/^import .*;\r?\n/gm, '').replace(/^export /gm, '');

async function jobDetail(inst, { preview = true } = {}) {
  const opened = [];
  const element = () => ({ hidden: false, style: {}, classList: { toggle() {} }, replaceChildren(...kids) { this.kids = kids; } });
  const row = () => Object.fromEntries(['title', 'meta', 'pill', 'prog', 'acts', 'cancel', 'cancelHint', 'why', 'err', 'warn', 'res', 'det', 'sum', 'msg', 'pctEl', 'bar', 'fill'].map((k) => [k, element()]));
  const h = (tag, props, ...kids) => { const el = element(); el.tag = tag; el.kids = kids; return el; };
  const btn = (cls, kids, fn) => { const b = element(); b.kids = kids; b.run = fn; return b; };
  const scope = {
    t: (s, p) => p ? s.replace(/\{(\w+)\}/g, (_, k) => p[k] ?? '') : s,
    cap: (x) => x || '', gap: () => ' ', quote: (x) => x || '', comma: () => ', ', enumComma: () => ', ',
    clock: () => '', dur: () => '', pct: () => 0, stripInst: (x) => x || '', label: () => 'X', defaultName: () => 'emu-3',
    parseTime: () => 0,
    KIND: { create: '新建' }, KIND_ICON: {}, STATE: {}, STATE_TONE: {},
    S: { logs: [] }, instance: () => inst, update: noop, previewEngines: () => preview,
    setText: (el, text) => { el.text = text; }, attr: (el, k, v) => { el[k] = v; },
    h, icon: element, btn, openComponentFetch: (o) => opened.push(o), openSettings: noop,
  };
  vm.runInNewContext(moduleBody(await readFile(new URL('panels.js', base), 'utf8')) + '\nglobalThis.render = updateJob;', scope);
  const render = (error) => {
    const r = row();
    scope.render(r, { id: 'j1', index: inst.index, kind: 'create', state: 'failed', created_at: '', finished_at: '', error });
    const links = [];
    const walk = (x) => { if (!x || typeof x !== 'object') return; if (x.run) links.push(x); for (const k of x.kids || []) walk(k); };
    walk(r.err);
    return { r, links };
  };
  return { render, opened };
}

test('a failed new-engine create: a missing image offers the engine download, a missing engine does not', async () => {
  const d = await jobDetail({ index: 3, name: 'mas_3', engine: 'next' });
  const errBase = { code: 'not_ready', message: '这个目录里缺少：X', advice: '...' };
  const image = d.render({ ...errBase, details: { missing_components: 'system-image' } });
  assert.equal(image.links.length, 1);
  await image.links[0].run();
  assert.deepEqual(plain(d.opened), [{ engine: 'next' }]);
  const engine = d.render({ ...errBase, details: { missing_components: 'emulator' } });
  assert.equal(engine.links.length, 0, 'the engine itself: package update only, no download');
  const both = d.render({ ...errBase, details: { missing_components: 'emulator,system-image' } });
  assert.equal(both.links.length, 0, 'the engine first: no download while it is missing too');
  const classic = await jobDetail({ index: 3, name: 'mas_3' });
  assert.equal(classic.render({ ...errBase, details: { missing_components: 'system-image' } }).links.length, 0, 'classic instances are unchanged');
});

// ---- the system image is a choice: Android 14 or Android 17 (images.js, forms.js, diagnostics.js, bootgate.js; ModAVD/ModAVD#576)

// A CheckResult as the page reads it: the required rows are the new engine's
// image (and, with classicRow, a classic instance's Android 14 image under its
// own id), and engine_checks has each engine's own gate. engine: true = the new
// engine is in the package; 'missing' = it is offered but its programs are not
// there; false = no engine beyond classic (no engine_checks at all).
const NEXT_IMAGE_NAME = '系统镜像 Android 37.0 Google Play x86_64';
const CLASSIC_IMAGE_NAME = '系统镜像 Android 14 Google APIs x86_64';

function IMG({ classic = false, next = false, engine = true, adb = true, classicRow = false } = {}) {
  const usable = engine === true;
  const gate = (kind, image) => {
    const missing = [...(adb ? [] : ['platform-tools']), ...(image ? [] : ['system-image']), ...(kind === 'next' && engine === 'missing' ? ['emulator'] : [])];
    // 'marker': every file is there but the engine's marker does not match: no id is missing, its emulator item fails
    return { kind, ready: !missing.length && !(kind === 'next' && engine === 'marker'), ...(missing.length ? { missing } : {}) };
  };
  const components = [
    { id: 'platform-tools', name: '平台工具（adb）', version: '37.0.1', build: '', installed: adb },
    { id: 'emulator', name: 'Android 模拟器（emulator）', version: '', build: '0.50.1', installed: true },
    { id: 'system-image', name: NEXT_IMAGE_NAME, version: next ? '7' : '', build: '', installed: next },
    { id: 'launcher', name: '应用列表桌面', optional: true, installed: true },
  ];
  if (classicRow) components.splice(3, 0, { id: 'classic-system-image', name: CLASSIC_IMAGE_NAME, version: classic ? '14' : '', build: '', installed: classic });
  const systemImage = usable ? { system_image: { choice: false, satisfied_by: [], images: [
    { kind: 'next', name: NEXT_IMAGE_NAME, installed: next },
    ...(classicRow ? [{ kind: 'classic', name: CLASSIC_IMAGE_NAME, installed: classic }] : []),
  ] } } : {};
  return {
    ready: adb && next,
    items: [{ id: 'components', title: '组件', blocking: true, ok: adb && next, reason: '' }],
    components,
    ...(engine ? { engine_checks: [gate('classic', classic), gate('next', next)] } : {}),
    ...systemImage,
  };
}

test('images: the required rows are exactly the check\'s own', async () => {
  const { mod } = await load('images.js', {});
  assert.deepEqual(plain(mod.requiredComponents(null)), []);
  const c = IMG({ next: true, classicRow: true });
  assert.deepEqual(plain(mod.requiredComponents(c)), plain(c.components.filter((x) => !x.optional)));
  assert.deepEqual(mod.requiredComponents(c).map((x) => x.id), ['platform-tools', 'emulator', 'system-image', 'classic-system-image']);
  // no classic instance: no Android 14 row
  assert.deepEqual(mod.requiredComponents(IMG({ next: true })).map((x) => x.id), ['platform-tools', 'emulator', 'system-image']);
});

// Android 17 put on a fresh root by any entry (the create form's download, a refused boot's download, components fetch
// --engine next): the check says ready, so there is no banner and no required "Android 14 缺少".
test('only Android 17 installed: the root can boot, the page shows no missing required component', async () => {
  const m = await load('store.js', {});
  const { mod } = await load('images.js', {});
  m.S.check = IMG({ next: true });
  assert.equal(m.mod.rootBlocked(), false, 'no 暂时不能开机');
  assert.equal(mod.requiredComponents(m.S.check).filter((x) => !x.installed).length, 0);
  assert.equal(mod.requiredComponents(m.S.check).some((x) => /Android 14/.test(x.name)), false);
});

async function fetchDialog(check) {
  const d = await engineFetchDialog();
  d.S.check = check;
  d.S.list = { ...(d.S.list || {}), engines: [NEXT] }; // the page of a Windows host
  return d;
}
const radiosOf = (dlg) => all(dlg.options.body).filter((x) => x.tagName === 'INPUT' && x.type === 'radio');
const fetchPost = (d) => d.posts.find((x) => x.path === '/api/components/fetch');
async function agree(d) {
  await turns();
  await d.dialogs[0].options.actions.ok.dispatch('click');
  await turns();
}

test('补全组件 downloads the Next image and never asks for the store', async () => {
  const d = await fetchDialog(IMG());
  d.mod.openComponentFetch({ type: 'click' });
  await turns();
  assert.equal(radiosOf(d.dialogs[0]).length, 0, 'no engine choice');
  const text = d.dialogs[0].options.body.textContent;
  assert.doesNotMatch(text, /Android 14/);
  assert.match(text, /API 37 Google Play 系统镜像（约 2\.2 GB）/);
  await agree(d);
  const post = fetchPost(d);
  assert.equal(post.body.engine, 'next');
  assert.equal(post.body.license_sha256, 'ab'.repeat(32));
  assert.equal('play_store' in post.body, false);
});

test('the named entries: engine next opens, engine classic is retired', async () => {
  const next = await fetchDialog(IMG({ next: true }));
  next.mod.openComponentFetch({ engine: 'next' });
  await agree(next);
  assert.equal(fetchPost(next).body.engine, 'next');
  const classic = await fetchDialog(IMG({ classic: true, classicRow: true }));
  classic.mod.openComponentFetch({ engine: 'classic' });
  await turns();
  assert.equal(classic.dialogs.length, 0, 'no classic download dialog');
  assert.deepEqual(classic.posts, []);
});

test('the classic instance of a root that has only Android 17: its 开机 says the image is gone; the new one starts', async () => {
  const check = IMG({ next: true, classicRow: true });
  const c = await card({}, { check });
  assert.equal(c.c.acts.power, 'gate');
  assert.match(tip(c.c.power), /缺少安卓 14 系统镜像，此镜像已不再提供下载/);
  c.c.power.dispatch('click');
  await turns();
  assert.deepEqual(c.posts, []);
  assert.deepEqual(c.opened, ['components']);
  assert.deepEqual(plain(c.fetches), []);
  const n = await card({ engine: 'next' }, { caps: BOOT_CAPS, check });
  assert.equal(n.c.acts.power, 'start');
  n.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(n.posts.map((p) => p.path), ['/api/instances/3/start']);
});

test('a broken Next marker still lists its rows; the emulator item is what fails', async () => {
  const { mod } = await load('images.js', {});
  const bad = IMG({ next: true, engine: 'marker', classicRow: true });
  assert.deepEqual(bad.engine_checks.find((x) => x.kind === 'next').missing || [], [], 'its files are all there');
  assert.deepEqual(mod.requiredComponents(bad).map((x) => [x.id, x.installed]), [
    ['platform-tools', true], ['emulator', true], ['system-image', true], ['classic-system-image', false]]);
});

test('the create form cannot create on a root with an unusable engine marker', async () => {
  const c = await createForm({ preview: false, engines: [NEXT], check: IMG({ next: true, engine: 'marker' }), report: ENGINE_NO_ENGINE });
  await c.submit();
  await turns();
  assert.equal(c.posts.length, 0);
  assert.match(c.dlg.options.body.textContent, /重新安装或更新 ModAVD/);
});

test('E33 keeps diagnostics on Android 17 for a declared Next-only package', async () => {
  const { mod } = await load('images.js', { 'i18n.js': { t: (x) => x } });
  for (const installed of [false, true]) {
    const row = { id: 'system-image', name: 'Android 17', installed };
    const check = {
      components: [row, { id: 'window', optional: true, installed: false }],
      system_image: { choice: false, images: [{ kind: 'next', installed }], satisfied_by: installed ? ['next'] : [] },
      engine_checks: [{ kind: 'next', ready: installed, missing: installed ? [] : ['system-image'] }],
    };
    assert.deepEqual(plain(mod.requiredComponents(check)), [row]);
  }
});

// ---- F3: use the actual card action and replace only I/O, not the hint or boot flow.

test('the first Classic start queues boot before the migration hint; a later Classic start in a fresh root does not show it', async () => {
  const pending = deferred();
  const migration = { wait: pending.promise };
  const a = await card({}, { migration });
  a.S.list.instances.push({ engine: 'next', index: 7, status: 'online' });
  await a.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(a.posts.map((p) => p.path), ['/api/instances/3/start', '/api/classic-migration-hint']);
  assert.equal(a.S.jobs.size, 1, 'boot is queued even while preference storage is responding');
  assert.deepEqual(a.dialogs, []);
  pending.resolve();
  await turns();
  assert.match(a.dialogs[0].title, /经典引擎不再更新/);
  assert.match(a.dialogs[0].sub, /安卓 17/);
  assert.equal(a.dialogs[0].actions.ok.textContent, '导入游戏');
  await a.dialogs[0].actions.ok.dispatch('click');
  assert.deepEqual(a.imports, [7], 'opens the real entry with the Next target, not the Classic source');

  const b = await card({ index: 4 }, { migration });
  await b.ns('actions.js').start(4);
  await turns();
  assert.equal(b.posts[0].path, '/api/instances/4/start');
  assert.equal(b.dialogs.length, 0);
});

test('Next or an unrecognized engine does not reserve the Classic hint', async () => {
  const migration = {};
  for (const engine of ['next', 'bogus']) {
    const m = await card({ engine }, { migration });
    await m.ns('actions.js').start(3);
    await turns();
    assert.deepEqual(m.posts.map((p) => p.path), ['/api/instances/3/start']);
    assert.equal(m.dialogs.length, 0);
    assert.equal(migration.seen, undefined);
  }
});

test('a refused boot does not use up the hint; a refused preference write never affects a queued boot', async () => {
  const a = await card({}, { migration: { rejectStart: true } });
  await a.c.screen.dispatch('click');
  await turns();
  assert.deepEqual(a.posts.map((p) => p.path), ['/api/instances/3/start']);
  assert.equal(a.dialogs.length, 0);

  const b = await card({}, { migration: { error: new Error('settings unavailable') } });
  await b.c.screen.dispatch('click');
  await turns();
  assert.equal(b.S.jobs.size, 1);
  assert.equal(b.dialogs.length, 0);
});

test('opening the hint import entry without a running target explains how to proceed, without starting anything', async () => {
  for (const hasNext of [false, true]) {
    const m = await card({}, { migration: {} });
    if (hasNext) m.S.list.instances.push({ engine: 'next', index: 5, status: 'offline' });
    await m.c.screen.dispatch('click');
    await turns();
    await m.dialogs[0].actions.ok.dispatch('click');
    assert.equal(m.dialogs[1].title, '导入游戏');
    assert.match(m.dialogs[1].sub, hasNext ? /请先开机一台安卓 17/ : /请先新建并开机一台安卓 17/);
    assert.deepEqual(m.imports, []);
    assert.deepEqual(m.posts.map((p) => p.path), ['/api/instances/3/start', '/api/classic-migration-hint']);
  }
});

test('the import picker offers only online Android 17 targets and opens the one selected', async () => {
  const m = await card({}, { migration: {} });
  m.S.list.instances.push(...[4, 5, 6].map(index => ({
    engine: 'next', index, status: index === 6 ? 'offline' : 'online',
  })), { engine: 'classic', index: 7, status: 'online' });
  await m.c.screen.dispatch('click');
  await turns();
  await m.dialogs[0].actions.ok.dispatch('click');
  const select = m.dialogs[1].body.querySelector('select');
  assert.deepEqual(select.childNodes.map(o => o.value), ['4', '5']);
  select.value = '5';
  await m.dialogs[1].actions.ok.dispatch('click');
  assert.deepEqual(m.imports, [5]);
});

test('closing the hint without importing still leaves it dismissed across reloads', async () => {
  const migration = {};
  const a = await card({}, { migration });
  await a.c.screen.dispatch('click');
  await turns();
  assert.equal(a.dialogs[0].actions.left.textContent, '关闭');
  await a.dialogs[0].actions.left.dispatch('click');
  assert.deepEqual(a.imports, []);
  const b = await card({}, { migration });
  await b.c.screen.dispatch('click');
  await turns();
  assert.equal(b.dialogs.length, 0);
});

test('a host with no creatable Next engine never claims the reminder even if it advertises preview', async () => {
  for (const engines of [null, [], [{ kind: 'classic' }]]) {
    const migration = {};
    const m = await card({}, { migration, preview: true, engines });
    await m.c.screen.dispatch('click');
    await turns();
    assert.deepEqual(m.posts.map((p) => p.path), ['/api/instances/3/start']);
    assert.equal(m.S.jobs.size, 1);
    assert.equal(migration.seen, undefined, 'the account-wide marker is not used up');
    assert.equal(m.dialogs.length, 0);
  }
});
