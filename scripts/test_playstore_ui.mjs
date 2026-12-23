// Run: node --experimental-vm-modules --test scripts/test_playstore_ui.mjs
// The Google Play Store in the manager's page (ModAVD/ModAVD#125): its jobs. Its pages in the panel:
// test_pane_system.mjs, test_pane_manager.mjs. Runs the page's own modules, stubbing only their browser / HTTP neighbours.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';
import { zoomStub } from './zoom_stub.mjs';

const base = new URL('../internal/ui/web/js/', import.meta.url);
// every look at it is a second later, so no click counts as the second one of a double click (cards.js SETTLE_MS)
const slowClock = () => { let at = 0; return { now: () => (at += 1000) }; };

const noop = () => {};
const turn = () => new Promise(resolve => setImmediate(resolve));
// values made inside the page's realm compared by their content
const plain = x => JSON.parse(JSON.stringify(x));
const turns = async (n = 6) => { for (let k = 0; k < n; k++) await turn(); };

// A small DOM: what h(), the dialogs and the form code touch.
class Element {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.childNodes = [];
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
      add: name => this.classList.toggle(name, true),
      remove: name => this.classList.toggle(name, false),
    };
  }
  append(...kids) {
    for (const kid of kids.flat(Infinity)) if (kid != null && kid !== false && kid !== '') this.childNodes.push(kid);
  }
  replaceChildren(...kids) { this.childNodes = []; this.append(...kids); }
  get textContent() { return this.childNodes.map(x => x instanceof Element ? x.textContent : String(x)).join(''); }
  set textContent(text) { this.childNodes = [String(text)]; }
  setAttribute(key, value) {
    this.attrs.set(key, String(value));
    if (['id', 'name', 'type', 'class'].includes(key)) this[key === 'class' ? 'className' : key] = String(value);
  }
  getAttribute(key) { return this.attrs.get(key) ?? null; }
  hasAttribute(key) { return this.attrs.has(key); }
  removeAttribute(key) { this.attrs.delete(key); }
  addEventListener(type, fn) { this.events.set(type, [...(this.events.get(type) || []), fn]); }
  dispatch(type) { return Promise.all((this.events.get(type) || []).map(fn => fn())); }
  querySelector(selector) { return all(this).find(x => selector.startsWith('#') ? x.id === selector.slice(1) : x.tagName.toLowerCase() === selector) || null; }
  focus() {}
  click() { this.clicked = (this.clicked || 0) + 1; }
}
const all = root => root.childNodes.flatMap(x => x instanceof Element ? [x, ...all(x)] : []);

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
  h, icon: () => h('svg'), btn: (cls, kids, fn, more) => h('button', { class: cls, onclick: fn, ...more }, kids),
  ibtn: (ic, text, fn) => h('button', { onclick: fn, 'aria-label': text }), add: noop, hydrateIcons: noop,
  // dom.js's keyed on this small DOM: the rows made once, patched every time, in the items' order
  keyed: (parent, rows, items, key, make, upd) => {
    const seen = new Set();
    const els = [];
    for (const it of items) {
      const k = key(it);
      if (!rows.has(k)) rows.set(k, make(it));
      const row = rows.get(k);
      upd(row, it);
      seen.add(k);
      els.push(row.el);
    }
    for (const k of [...rows.keys()]) if (!seen.has(k)) rows.delete(k);
    parent.replaceChildren(...els);
  },
  attr: (el, key, value) => value == null || value === false ? el.removeAttribute(key) : el.setAttribute(key, value),
  hide: (el, off) => { el.hidden = !!off; },
  setText: (el, text) => { el.textContent = text == null ? '' : text; },
  showError: (el, e) => { el.textContent = e.message + (e.advice ? ' / ' + e.advice : ''); el.hidden = false; },
};

// load(entry, stubs): the page module entry with every module named in stubs replaced (the others are the real ones).
async function load(entry, stubs, context = {}) {
  const ctx = vm.createContext({ performance: slowClock(), requestAnimationFrame: noop, setTimeout, clearTimeout, FormData, File, URLSearchParams, console, ...context });
  const cache = new Map();
  const sources = new Map(); // name -> the file's text (a promise), read once
  async function get(name) {
    if (cache.has(name)) return cache.get(name);
    const values = typeof stubs[name] === 'function' ? stubs[name](cache) : stubs[name];
    let text = '';
    if (!values) {
      if (!sources.has(name)) sources.set(name, readFile(new URL(name, base), 'utf8'));
      text = await sources.get(name);
      // two modules importing this one while its file was read: one instance (the page's S is shared that way)
      if (cache.has(name)) return cache.get(name);
    }
    const mod = values
      ? new vm.SyntheticModule(Object.keys(values), function() {
        for (const [k, v] of Object.entries(values)) this.setExport(k, v);
      }, { context: ctx })
      : new vm.SourceTextModule(text, { context: ctx });
    cache.set(name, mod);
    return mod;
  }
  const mod = await get(entry);
  // linked once, from the entry: it takes its imports along, and nothing is instantiated before all of them are there
  await mod.link(specifier => get(specifier.replace(/^\.\//, '')));
  await mod.evaluate();
  const ns = name => cache.get(name)?.namespace;
  return { mod: mod.namespace, ns, S: ns('store.js')?.S };
}

// ---- the jobs (actions.js)

async function actions(post) {
  const r = { toasts: [], requests: [], opened: [], dialogOpen: false };
  const m = await load('actions.js', {
    'api.js': { api: {
      post: async (path, body) => { r.requests.push(['POST', path, body]); return post ? post(path) : { id: 'j5', kind: 'playstore-install', index: 3, state: 'running' }; },
      get: async path => { r.requests.push(['GET', path]); return { root: 'X', components: [], play_store: { ready: true } }; },
    } },
    'ui.js': { toast: t => r.toasts.push(t), toastError: e => r.toasts.push({ error: e }), copyText: noop, inDialog: () => r.dialogOpen },
    'panels.js': { openActivity: id => r.opened.push(id), runCheck: noop },
    'zoom.js': zoomStub(),
  });
  m.S.list = { instances: [{ index: 3, name: 'mas_3', title: 'mas_3' }] };
  return Object.assign(r, { A: m.mod, S: m.S });
}

test('补全 and 移除 post an empty body to their endpoints and watch the job', async () => {
  const a = await actions();
  await a.A.playStore(3, 'install', noop);
  await a.A.playStore(3, 'uninstall', noop);
  assert.deepEqual(plain(a.requests.map(x => x.slice(0, 3))), [['POST', '/api/instances/3/playstore-install', {}], ['POST', '/api/instances/3/playstore-uninstall', {}]]);
  assert.ok(a.S.watch.has('j5'));
});

test('a refusal before the job goes to the caller\'s handler, not the generic toast', async () => {
  const a = await actions(() => { throw Object.assign(new Error('没有五个文件'), { details: { reason: 'playstore_files_missing' } }); });
  const seen = [];
  await a.A.playStore(3, 'install', e => seen.push(e.details.reason));
  assert.deepEqual(seen, ['playstore_files_missing']);
  assert.equal(a.toasts.length, 0);
});

test('a refused import says what to give instead; the server\'s own advice wins', async () => {
  const a = await actions();
  const { importAdvice } = (await load('receipts.js', {})).mod;
  assert.match(importAdvice({ code: 'components_rejected', details: { reason: 'mismatch' } }), /重新下载/);
  assert.match(importAdvice({ code: 'components_rejected', details: { reason: 'unknown_file' } }), /x86_64-34_r14\.zip/);
  assert.equal(importAdvice({ code: 'components_rejected', advice: '把五个文件一起给出', details: { reason: 'incomplete' } }), '把五个文件一起给出');
  a.dialogOpen = true; // the files are picked in 组件
  a.S.watch.add('j7');
  a.A.onJob({ id: 'j7', kind: 'playstore-import', index: -1, state: 'running', created_at: '' });
  a.A.onJob({ id: 'j7', kind: 'playstore-import', index: -1, state: 'failed', created_at: '', error: { code: 'components_rejected', message: 'a.apk 的 SHA-256 对不上', advice: '', details: { reason: 'mismatch' } } });
  assert.equal(a.toasts[0].tone, 'err');
  assert.match(a.toasts[0].title, /导入 Play 商店组件.*操作失败/);
  assert.match(a.toasts[0].text, /SHA-256 对不上\n.*重新下载/);
  await turns();
  assert.ok(a.requests.some(x => x[1] === '/api/components'), 'the store state is read again');
});

// the server sends these refusals without advice (components.ImportReason*); the page has it
test('a refused import on the status line says what to give instead too', async () => {
  const m = await load('notices.js', {}, { localStorage: { getItem: () => null, setItem: noop } });
  m.S.list = { root: 'X', instances: [] };
  m.S.jobs.set('j7', { id: 'j7', kind: 'playstore-import', index: -1, state: 'failed', created_at: '', error: { code: 'components_rejected', message: 'a.apk 的 SHA-256 对不上', advice: '', details: { reason: 'mismatch' } } });
  const [x] = m.mod.collect({});
  assert.match(x.text, /SHA-256 对不上/);
  assert.match(x.text, /重新下载/);
});

test('a finished install says so and what the store needs next; one that is not whole is a warning', async () => {
  const a = await actions();
  a.S.watch.add('j6');
  a.A.onJob({ id: 'j6', kind: 'playstore-install', index: 3, state: 'running', created_at: '' });
  a.A.onJob({ id: 'j6', kind: 'playstore-install', index: 3, state: 'done', created_at: '',
    result: { index: 3, action: 'install', state: 'installed', installed: true, restarted: true, stopped: false, warnings: [] } });
  assert.equal(a.toasts[0].tone, 'ok');
  assert.match(a.toasts[0].title, /已安装 Play 商店/);
  // it points at 复制 GSF ID (whose dialog has the page's address), not at the documentation's script (instances it installs have none)
  assert.match(a.toasts[0].text, /设置中打开「Play 商店」，复制设备编号（GSF ID）/);
  assert.doesNotMatch(a.toasts[0].text, /文档/);
  a.A.notifyJob({ id: 'j8', kind: 'playstore-install', index: 3, state: 'done', result: { state: 'partial', installed: false } });
  assert.equal(a.toasts[1].tone, 'warn');
  assert.match(a.toasts[1].title, /安装不完整/);
  a.toasts[1].acts.find(x => x.text === '查看详情').run();
  assert.deepEqual(a.opened, ['j8']);
});
