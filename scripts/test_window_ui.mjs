import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import vm from 'node:vm';

async function loadWindowUI() {
  const messages = [];
  const listeners = {};
  const makeElement = (id) => ({
    id,
    firstElementChild: { textContent: id === 'windowMaximize' ? '\uE922' : '' },
    title: '',
    attributes: {},
    classList: { add() {} },
    getBoundingClientRect: () => ({ left: 10, top: 20, right: id === 'windowControls' ? 100 : 56, bottom: 56 }),
    addEventListener(type, fn) { listeners[`${id}:${type}`] = fn; },
    setAttribute(name, value) { this.attributes[name] = value; },
  });
  const elements = Object.fromEntries(['windowControls', 'windowMinimize', 'windowMaximize', 'windowClose'].map((id) => [id, makeElement(id)]));
  const document = {
    documentElement: { classList: { add() {} }, dataset: {} },
    querySelector(selector) { return selector === '.top' ? makeElement('top') : null; },
    getElementById(id) { return elements[id]; },
    addEventListener(type, fn) { listeners[`document:${type}`] = fn; },
  };
  const context = {
    window: {
      chrome: { webview: { postMessage: (message) => messages.push(message) } },
      devicePixelRatio: 1.5,
      matchMedia: () => ({ matches: false }),
      ResizeObserver: class { observe() {} },
    },
    document,
    addEventListener(type, fn) { listeners[`window:${type}`] = fn; },
    JSON, Math, console,
    ResizeObserver: class { observe() {} },
  };
  context.window.window = context.window;
  vm.runInNewContext(await readFile(new URL('../internal/ui/web/js/window-ui.js', import.meta.url), 'utf8'), context);
  listeners['window:DOMContentLoaded']();
  return { context, elements, listeners, messages };
}

test('window controls are installed only for WebView2 and report scaled regions', async () => {
  const { elements, listeners, messages } = await loadWindowUI();
  assert.equal(messages[0].startsWith('wails:non-client-region:'), true);
  const payload = JSON.parse(messages[0].slice('wails:non-client-region:'.length));
  assert.equal(payload.version, 1);
  assert.deepEqual(payload.regions[1], { kind: 'minimize', left: 15, top: 30, right: 84, bottom: 84 });
  listeners['windowMinimize:click']({ preventDefault() {}, stopPropagation() {} });
  assert.equal(messages.at(-1), 'modavd:window:minimize');
  listeners['windowMaximize:click']({ preventDefault() {}, stopPropagation() {} });
  assert.equal(messages.at(-1), 'modavd:window:maximize');
  listeners['windowClose:click']({ preventDefault() {}, stopPropagation() {} });
  assert.equal(messages.at(-1), 'modavd:window:close');
  listeners['window:modavd-window-maximized']?.({ detail: { maximized: true } });
  assert.equal(elements.windowMaximize.firstElementChild.textContent, '\uE923');
});
