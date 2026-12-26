import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import vm from 'node:vm';

async function loadWindowUI({ webview = true } = {}) {
  const messages = [];
  const listeners = {};
  const makeElement = (id) => {
    const element = {
      id,
      title: '',
      attributes: {},
      classes: new Set(),
      classList: { add() {}, toggle(name, on) { if (on) element.classes.add(name); else element.classes.delete(name); } },
      getBoundingClientRect: () => ({ left: 10, top: 20, right: id === 'windowControls' ? 100 : 56, bottom: 56 }),
      addEventListener(type, fn) { listeners[`${id}:${type}`] = fn; },
      setAttribute(name, value) { this.attributes[name] = value; },
    };
    return element;
  };
  const elements = Object.fromEntries(['windowControls', 'windowMinimize', 'windowMaximize', 'windowClose'].map((id) => [id, makeElement(id)]));
  const document = {
    documentElement: { classList: { add() {} }, dataset: {} },
    querySelector(selector) { return selector === '.top' ? makeElement('top') : null; },
    getElementById(id) { return elements[id]; },
    addEventListener(type, fn) { listeners[`document:${type}`] = fn; },
  };
  const windowObject = {
    devicePixelRatio: 1.5,
    matchMedia: () => ({ matches: false }),
    ResizeObserver: class { observe() {} },
  };
  if (webview) windowObject.chrome = { webview: { postMessage: (message) => messages.push(message) } };
  const context = {
    window: windowObject,
    document,
    location: { href: 'http://127.0.0.1:8765/?mock=normal', origin: 'http://127.0.0.1:8765' },
    addEventListener(type, fn) { listeners[`window:${type}`] = fn; },
    JSON, Math, console, URL,
    ResizeObserver: class { observe() {} },
  };
  context.window.window = context.window;
  vm.runInNewContext(await readFile(new URL('../internal/ui/web/js/window-ui.js', import.meta.url), 'utf8'), context);
  listeners['window:DOMContentLoaded']?.();
  return { context, elements, listeners, messages };
}

test('window controls are installed only for WebView2 and report scaled regions', async () => {
  const { elements, listeners, messages } = await loadWindowUI();
  assert.equal(messages[0].startsWith('wails:non-client-region:'), true);
  const payload = JSON.parse(messages[0].slice('wails:non-client-region:'.length));
  assert.equal(payload.version, 1);
  // The whole top bar must not be a caption region: that would swallow the header buttons.
  assert.deepEqual(payload.regions.map((region) => region.kind), ['minimize', 'maximize', 'close']);
  assert.deepEqual(payload.regions[0], { kind: 'minimize', left: 15, top: 30, right: 84, bottom: 84 });
  listeners['windowMinimize:click']({ preventDefault() {}, stopPropagation() {} });
  assert.equal(messages.at(-1), 'modavd:window:minimize');
  listeners['windowMaximize:click']({ preventDefault() {}, stopPropagation() {} });
  assert.equal(messages.at(-1), 'modavd:window:maximize');
  listeners['windowClose:click']({ preventDefault() {}, stopPropagation() {} });
  assert.equal(messages.at(-1), 'modavd:window:close');
  const maximize = elements.windowMaximize;
  listeners['window:modavd-window-maximized']({ detail: { maximized: true } });
  assert.equal(maximize.classes.has('is-max'), true);
  assert.equal(maximize.title, 'Restore');
  assert.equal(maximize.attributes['aria-label'], 'Restore');
  listeners['window:modavd-window-maximized']({ detail: { maximized: false } });
  assert.equal(maximize.classes.has('is-max'), false);
  assert.equal(maximize.title, 'Maximize');
  assert.equal(maximize.attributes['aria-label'], 'Maximize');
  const clickLink = (href) => {
    let prevented = false;
    listeners['document:click']({ target: { closest: () => ({ href }) },
      preventDefault() { prevented = true; }, stopPropagation() {} });
    return prevented;
  };
  assert.equal(clickLink('https://example.com/help'), true);
  assert.equal(messages.at(-1), 'modavd:open:https://example.com/help');
  assert.equal(clickLink('http://127.0.0.1:8765/settings'), false);
});

test('the maximize button has both drawings and is-max swaps the one that is seen', async () => {
  const read = (name) => readFile(new URL('../internal/ui/web/' + name, import.meta.url), 'utf8');
  const [html, css] = await Promise.all([read('index.html'), read('app.css')]);
  const button = html.match(/<button id="windowMaximize"[\s\S]*?<\/button>/)[0];
  assert.deepEqual([...button.matchAll(/<svg class="([^"]+)"/g)].map((m) => m[1]), ['is-maximize', 'is-restore']);
  assert.match(css, /\.window-controls \.is-restore, \.window-controls \.is-max \.is-maximize \{ display: none; \}/);
  assert.match(css, /\.window-controls \.is-max \.is-restore \{ display: block; \}/);
});

test('the page says that it is ready: only then does what the window has to say come through, the answer to window:state too', async () => {
  const { context, messages } = await loadWindowUI();
  assert.deepEqual(messages.slice(-2), ['wails:runtime:ready', 'modavd:window:state']);
  assert.equal(context.window._wails.setResizable(true), undefined, 'the window calls it at once');
});

test('nothing is installed without the WebView2 bridge', async () => {
  const { listeners, messages } = await loadWindowUI({ webview: false });
  assert.deepEqual(messages, []);
  assert.deepEqual(Object.keys(listeners), []);
});

test('instance archive picker keeps one native request active and returns only a selected path', async () => {
  const { context, listeners, messages } = await loadWindowUI();
  const choose = context.window.modavdChooseInstanceArchive;
  const reply = listeners['window:modavd-instance-archive-path'];
  const n = messages.length;
  assert.equal(await choose('invalid'), null);
  assert.equal(messages.length, n);
  const open = choose('open');
  assert.equal(messages.at(-1), 'modavd:instance-archive:open');
  assert.equal(await choose('save'), null);
  assert.equal(messages.length, n + 1);
  reply({ detail: { path: '', failed: false } });
  assert.equal((await open).path, '', 'cancelling the Windows dialog returns no path');
  const save = choose('save');
  assert.equal(messages.at(-1), 'modavd:instance-archive:save');
  const path = 'C:\\fixture\\实例.modavd';
  reply({ detail: { path, failed: false } });
  assert.equal((await save).path, path);
});
