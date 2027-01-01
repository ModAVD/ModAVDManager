// Run: node --experimental-vm-modules --test scripts/test_kernelsu_ui.mjs
// KernelSU (实验) in the manager's page (ModAVD/ModAVD#124): the page offers it only where the root does (GET
// /api/components kernelsu: ready, or download_available) or the instance has it, and the block under 组件 says what it
// risks and the way back. Its page in the panel: test_pane_system.mjs. Runs the page's own modules, stubbing only
// their browser / HTTP neighbours (the same small DOM as test_playstore_ui.mjs).
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import vm from 'node:vm';
import { zoomStub } from './zoom_stub.mjs';

const base = new URL('../internal/ui/web/js/', import.meta.url);
// every look at it is a second later, so no click counts as the second one of a double click (cards.js SETTLE_MS)
const slowClock = () => { let at = 0; return { now: () => (at += 1000) }; };

const noop = () => {};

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
    this.title = '';
    this.classList = {
      toggle: (name, on) => {
        const names = new Set(this.className.split(' ').filter(Boolean));
        if (on) names.add(name); else names.delete(name);
        this.className = [...names].join(' ');
      },
      add: name => this.classList.toggle(name, true),
      remove: name => this.classList.toggle(name, false),
      contains: name => this.className.split(' ').includes(name),
    };
  }
  append(...kids) {
    for (const kid of kids.flat(Infinity)) if (kid != null && kid !== false && kid !== '') this.childNodes.push(kid);
  }
  replaceChildren(...kids) { this.childNodes = []; this.append(...kids); }
  get firstChild() { return this.childNodes[0] || null; }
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
  closest() { return null; }
  focus() { this.focused = true; }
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
  ibtn: (ic, text, fn) => h('button', { onclick: fn, 'aria-label': text }), keyed: noop, add: noop, hydrateIcons: noop,
  attr: (el, key, value) => value == null || value === false ? el.removeAttribute(key) : el.setAttribute(key, value),
  hide: (el, off) => { el.hidden = !!off; },
  setText: (el, text) => { el.textContent = text == null ? '' : text; },
  showError: (el, e) => { el.textContent = e.message + (e.advice ? ' / ' + e.advice : ''); el.hidden = false; },
};
const FORMAT = ['label', 'fmtMem', 'ownTitle', 'defaultName', 'stripInst', 'pct', 'cfgText', 'quoted', 'dur', 'diskCompactText', 'diskReclaimText', 'gameStatusText', 'gameImportText', 'playStoreText', 'gles32Text', 'ksuText', 'clock', 'parseTime', 'stopMethod', 'fmtBytes', 'shortBytes', 'diskUsage', 'softwareSetting'];

// load(entry, stubs): the page module entry with every module named in stubs replaced (the others are the real ones).
async function load(entry, stubs, context = {}) {
  const ctx = vm.createContext({ performance: slowClock(), requestAnimationFrame: fn => setImmediate(fn), setTimeout, clearTimeout, FormData, File, URLSearchParams, console,
    matchMedia: () => ({ matches: true }), ...context });
  const cache = new Map();
  const sources = new Map();
  async function get(name) {
    if (cache.has(name)) return cache.get(name);
    const values = stubs[name];
    const extra = name === 'cards.js' ? '\nexport { makeCard, updateCard };' : '';
    let text = '';
    if (!values) {
      if (!sources.has(name)) sources.set(name, readFile(new URL(name, base), 'utf8'));
      text = await sources.get(name);
      if (cache.has(name)) return cache.get(name);
    }
    const mod = values
      ? new vm.SyntheticModule(Object.keys(values), function() {
        for (const [k, v] of Object.entries(values)) this.setExport(k, v);
      }, { context: ctx })
      : new vm.SourceTextModule(text + extra, { context: ctx });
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

// The kernelsu object of GET /api/components: the official module not published (no download), the files imported
// from the command line (ready), the official module published (download_available).
const KSU = {
  none: { install_supported: true, ready: false, download_available: false, kernel_version: '6.1.23', version: '', files: [] },
  ready: { install_supported: true, ready: true, download_available: false, kernel_version: '6.1.23', version: '3.3.1', files: [] },
  download: { install_supported: true, ready: false, download_available: true, kernel_version: '6.1.23', version: '', files: [] },
  mac: { install_supported: false, ready: false, download_available: false, kernel_version: '', version: '', files: [] },
};
const components = ksu => (ksu === undefined ? null : { root: 'X', components: [], play_store: null, kernelsu: ksu });

// ---- the settings page of an instance (inst-rows.js) and the mark on the card (cards.js)

// every entry of the settings page (inst-rows.js), with the actions behind one in its place
const entries = (m, inst) => [...m.quickRows(inst), ...m.moreRows(inst), ...m.systemRows(inst)].flatMap(x => x.items || [x]);

async function menuFor(ksu, inst = {}, context = {}) {
  const m = await load('cards.js', {
    'api.js': { api: {} },
    'dom.js': dom,
    'land.js': { landscape: () => ({ el: h('svg'), light: noop }) },
    'format.js': Object.fromEntries(FORMAT.map(k => [k, noop])),
    'ui.js': { toast: noop, toastError: noop, copyText: noop, inDialog: () => false, openMenu: noop, openDialog: noop },
    'delete.js': { openDelete: noop },
    'proxy.js': { markOf: noop },
    'zoom.js': zoomStub(),
    'panels.js': { openActivity: noop, runCheck: noop },
  }, context);
  m.S.list = { game_import_supported: true, instances: [] };
  m.S.components = components(ksu);
  const items = entries(m.ns('inst-rows.js'), { index: 3, status: 'offline', running: false, initialized: true, bridge: 'installed', ...inst });
  // spread: an array of this realm (the page's arrays compare unequal to ours)
  return { cards: m.mod, ksu: [...items.filter(x => /KernelSU/.test(x.label || '')).map(x => x.label)] };
}

test('the card marks a configured KernelSU instance and hides the mark after removal', async () => {
  const { cards } = await menuFor(KSU.ready, {}, {
    IntersectionObserver: class { observe() {} },
    setInterval: noop,
    addEventListener: noop,
    document: { getElementById: () => new Element('input'), addEventListener: noop },
  });
  cards.initGrid(new Element('div'));
  const card = cards.makeCard(3);
  const inst = { index: 3, status: 'offline', initialized: true };
  cards.updateCard(card, { ...inst, kernelsu: true });
  const mark = card.kmark;
  assert.ok(all(card.el).includes(mark));
  assert.equal(mark.className, 'mk');
  assert.equal(mark.hidden, false);
  // one glyph (see the rule in cards.js): the letter K, the name only in title and aria-label
  assert.equal(mark.textContent, 'K');
  assert.equal(mark.getAttribute('title'), 'KernelSU 已启用');
  assert.equal(mark.getAttribute('aria-label'), 'KernelSU 已启用');

  cards.updateCard(card, { ...inst, kernelsu_partial: true });
  assert.equal(mark.hidden, true);
  cards.updateCard(card, inst);
  assert.equal(mark.hidden, true);
});

test('the page of KernelSU is offered where the root has its files or can get them, or the instance has something of it', async () => {
  for (const [ksu, inst, there] of [[undefined, {}, false], [KSU.none, {}, false], [KSU.mac, {}, false], [KSU.ready, {}, true], [KSU.download, {}, true], [KSU.none, { kernelsu: true }, true], [KSU.none, { kernelsu_partial: true }, true]]) {
    assert.equal((await menuFor(ksu, inst)).ksu.length > 0, there, JSON.stringify([ksu, inst]));
  }
});
