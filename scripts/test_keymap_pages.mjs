// node --test scripts/test_keymap_pages.mjs: 按键映射, 从其他模拟器导入 and 宏 in the panel (js/pane-keymap*.js) and the document
// behind them (js/keymap.js). The page around them: pane_stub.mjs; the server: dev/mock-keymap.js, the one of ?mock=.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { beforeEach, test } from 'node:test';
import * as p from './pane_stub.mjs';
import { keymapMock, scheme, tap, back, runs, v1, MACROS } from '../internal/ui/web/dev/mock-keymap.js';

const { T, S, host, openPane, paneAt, show, change, inst, next, ON, all, one, text, button, isOff, click, type, key, said, receipt, settle, fire, focused } = p;
const { update } = await import('../internal/ui/web/js/store.js');
const { freeName, reference, misfit, same, keymapOf } = await import('../internal/ui/web/js/keymap.js');

// ---- the server
let server;
let sent; // the changes that were asked for
let wrong; // answers instead of the server: {'POST …/import': {status, code, message}}
const pageFetch = globalThis.fetch;
globalThis.fetch = async (path, init) => {
  if (!path.includes('/keymap')) return pageFetch(path, init);
  const url = new URL(path, 'http://x');
  const body = init.body && (typeof init.body === 'string' ? init.body : await init.body.text());
  if (init.method !== 'GET') sent.push(`${init.method} ${path}`);
  const no = wrong[`${init.method} ${url.pathname.split('/keymap')[1]}`];
  const r = no ? { status: no.status, json: { error: no } } : server.handle(init.method, url, body, S.list.instances.find((x) => x.index === Number(path.split('/')[3])));
  const words = JSON.stringify(r.json);
  return { ok: r.status < 400, status: r.status, headers: { get: () => 'application/json' }, json: async () => JSON.parse(words), blob: async () => new Blob([words]) };
};
const saved = []; // the files that were written
p.Element.prototype.click = function () { if (this.tagName === 'A') saved.push(this.getAttribute('download')); else fire(this, 'click'); };

beforeEach(async () => {
  await p.reset();
  server = keymapMock();
  sent = [];
  wrong = {};
  saved.length = 0;
  for (const d of document.body.querySelectorAll('dialog')) if (d.open) fire(d, 'close');
  S.list = { instances: [] };
  update(); // what is known of the instances before goes with them
  await settle();
});

const doc = (i = 0) => server.docs.get(i);
const set = (i, value) => server.docs.set(i, value);
const names = () => all('.km-pick').map((x) => x.querySelector('.line-name').children[0].textContent);
const pick = (name) => all('.km-pick').find((x) => x.querySelector('.line-name').children[0].textContent === name);
const chosen = () => all('.km-pick').filter((x) => x.getAttribute('aria-checked') === 'true').map((x) => x.querySelector('.line-name').children[0].textContent);
const tools = async (name) => click(button(`「${name}」，更多`));
const now = () => [one('.km-state')?.className.replace('km-state ', ''), ...(one('.km-state')?.querySelectorAll('b, span') || []).filter((x) => !x.inHidden()).map((x) => x.textContent)];
const entry = (name) => all('.is-entry').find((x) => x.querySelector('.line-name').children[0].textContent === name);
const undo = async () => { const r = receipt(); await click({ handlers: [], parentNode: null }); r.acts[0].run(); await settle(); };
const choose = async (value, name = 'a.json') => {
  const input = host.querySelectorAll('input').find((x) => x.getAttribute('type') === 'file');
  const data = typeof value === 'string' ? value : JSON.stringify(value);
  input.files = [Object.assign(new Blob([data]), { name })];
  fire(input, 'change');
  await settle();
};
const file = (...profiles) => ({ format: 'modavd-keymap', schemaVersion: 1, profiles });
const cursorSwipe = () => scheme('c', '指向', [{ ...tap('KeyQ', 0, 0), action: { type: 'swipeToCursor', from: [0.25, 0.5], durationMs: 250 } }]);
const macroFile = () => JSON.parse(readFileSync(new URL('../internal/keymap/testdata/two-fingers.modavd-macro.json', import.meta.url)));
const open = async (page = 'keymap', i = 0) => { openPane({ id: i, page }); await settle(); };
const dialog = () => document.body.querySelectorAll('dialog').filter((x) => x.open).at(-1);
const WIDE = { width: 1280, height: 720, orientation: 'landscape' };
const a17 = (i = 0, more = {}) => next(i, { ...ON, config: WIDE, ...more });
const a14 = (i = 0, more = {}) => inst(i, { ...ON, config: WIDE, ...more });
// somebody else has saved: the page has not read it
const elsewhere = (change) => { const d = structuredClone(doc()); d.revision += 5; change(d); set(0, d); };

// ---- the document
test('names, the picture of a new scheme, and whether an old one fits', () => {
  assert.deepEqual([freeName('基建', []), freeName('基建', [{ name: '基建' }]), freeName('基建', [{ name: '基建' }, { name: '基建 2' }])], ['基建', '基建 2', '基建 3']);
  assert.equal([...freeName('长'.repeat(128), [{ name: '长'.repeat(128) }])].length, 128);
  assert.deepEqual(reference({ width: 1280, height: 720, orientation: 'portrait' }), { width: 720, height: 1280, rotation: 90 });
  assert.deepEqual(reference({ width: 720, height: 1280, orientation: 'portrait' }), { width: 720, height: 1280, rotation: 0 });
  assert.deepEqual(reference({ width: 720, height: 1280, orientation: 'landscape' }), { width: 1280, height: 720, rotation: 270 });
  const view = (width, height, rotation = 0) => ({ viewport: { width, height, rotation } });
  assert.deepEqual([view(1920, 1080), view(1280, 960), view(720, 1280, 90)].map((x) => misfit(x, WIDE)), [false, true, true]);
});

// ---- which one is in use
test('the scheme in use, its keys on the picture, and another one: saved at once, with a way back', async () => {
  await show(a17());
  await open();
  assert.deepEqual(now(), ['is-ok', '正在使用「基建」', '6 个按键']);
  assert.deepEqual([names(), chosen()], [['不启用', '基建', '战斗'], ['基建']]);
  const keys = one('.km-map').querySelectorAll('kbd');
  assert.deepEqual(keys.map((x) => x.textContent), ['Q', 'E', '1', '2', '3', '空格']);
  assert.deepEqual([keys[0].style.left, keys[0].style.top, one('.km-map').getAttribute('aria-label')], ['12.00%', '22.00%', '6 个按键在画面上的位置']);
  await click(pick('战斗'));
  assert.deepEqual([sent, chosen(), said()], [['PUT /api/instances/0/keymap?revision=7'], ['战斗'], '已切换到方案「战斗」']);
  assert.deepEqual(one('.km-map').querySelectorAll('kbd').map((x) => x.textContent), ['W', 'S', 'A', 'D', '1', '2', 'F'], 'the four keys of the wheel');
  await undo();
  assert.deepEqual([chosen(), doc().activeProfileId], [['基建'], 'a']);
  await click(pick('不启用'));
  assert.deepEqual([now(), said().split('\n')[0], doc().enabled], [['is-idle', '未启用'], '已停用按键映射', false]);
  await click(pick('不启用'));
  assert.equal(sent.length, 3, 'nothing to change');
});

test('changed elsewhere in between: the change is made to what is there now', async () => {
  await show(a17());
  await open();
  const other = structuredClone(doc());
  other.revision = 12;
  other.profiles.push(scheme('c', '窗口中新建', [tap('KeyZ', 0.5, 0.5)]));
  set(0, other);
  await click(pick('战斗'));
  assert.deepEqual([names(), chosen(), doc().revision], [['不启用', '基建', '战斗', '窗口中新建'], ['战斗'], 13]);
  // what it was about is not the same any more: nothing is changed
  await tools('基建');
  const again = structuredClone(doc());
  again.revision = 20;
  again.profiles[0].bindings.pop();
  set(0, again);
  await click(button('删除'));
  assert.deepEqual([doc().revision, doc().profiles.length], [20, 3]);
  assert.match(said(), /方案已在其他位置更改，已重新读取。请重试。/);
  assert.match(pick('基建').textContent, /5 个按键/);
});

test('an undo that comes too late says so', async () => {
  await show(a17());
  await open();
  await click(pick('战斗'));
  set(0, { ...structuredClone(doc()), revision: 30, enabled: false });
  await undo();
  assert.match(said(), /方案已在其他位置更改，无法撤销/);
  assert.equal(doc().enabled, false);
});

test('an undo takes back what was done here and leaves what was done elsewhere just before', async () => {
  await show(a17());
  await open();
  elsewhere((d) => { d.activeProfileId = 'b'; });
  await click(pick('不启用'));
  await undo();
  assert.deepEqual([doc().enabled, doc().activeProfileId], [true, 'b'], 'back to the one chosen there');
  elsewhere((d) => d.profiles.push(scheme('c', '别处一', [])));
  await click(entry('空白方案'));
  await undo();
  assert.deepEqual(names(), ['不启用', '基建', '战斗', '别处一']);
  fire(entry('空白方案'), 'click');
  fire(entry('空白方案'), 'click');
  await settle();
  await undo();
  assert.deepEqual(names(), ['不启用', '基建', '战斗', '别处一', '新方案'], 'the second of two only');
  elsewhere((d) => d.profiles.push(scheme('d', '别处二', [])));
  await choose(file(scheme('x', '副本', [tap('KeyZ', 0.5, 0.5)])));
  assert.equal(said().split('\n')[0], '已导入为方案「副本」');
  await undo();
  assert.deepEqual(names(), ['不启用', '基建', '战斗', '别处一', '新方案', '别处二']);
  // chosen elsewhere, then deleted here: it was in use, and is again after the undo
  await tools('基建');
  elsewhere((d) => { d.enabled = true; d.activeProfileId = 'a'; });
  await click(button('删除'));
  assert.equal(said().split('\n')[0], '已删除「基建」，并停用按键映射');
  await undo();
  assert.deepEqual([doc().enabled, doc().activeProfileId], [true, 'a']);
});

test('an undo of an import or a new macro leaves what was added elsewhere just before', async () => {
  await show(a17());
  await open('keymap.vendor');
  elsewhere((d) => d.profiles.push(scheme('c', '别处一', [])));
  await click(button('导入 2 个按键'));
  assert.equal(said().split('\n')[0], '已导入为方案「明日方舟（雷电）」');
  await undo();
  assert.deepEqual(doc().profiles.map((x) => x.name), ['基建', '战斗', '别处一']);
  await open('keymap.macro');
  elsewhere((d) => d.macros.push({ ...d.macros[0], id: 'm9', name: '别处的宏' }));
  await click(entry('空白宏'));
  await undo();
  assert.deepEqual(doc().macros.map((x) => x.name), ['连点', '放技能', '别处的宏']);
});

test('a second click while something is taken takes nothing twice', async () => {
  set(1, { ...v1(), revision: 3, profiles: [scheme('z', '小号方案', [tap('KeyZ', 0.4, 0.4)])] });
  await show(a17(), a14(1));
  await open();
  await click(entry('从其他实例复制'));
  const copy = all('.km-wide').find((x) => x.textContent === '复制');
  fire(copy, 'click');
  fire(copy, 'click');
  await settle();
  assert.deepEqual(names(), ['不启用', '基建', '战斗', '小号方案']);
  await choose(file(scheme('x', '竖屏', [tap('KeyX', 0.5, 0.5)], { displayId: 0, width: 720, height: 1280, rotation: 90 })));
  const yes = button('导入');
  fire(yes, 'click');
  fire(yes, 'click');
  await settle();
  assert.deepEqual(names(), ['不启用', '基建', '战斗', '小号方案', '竖屏']);
});

test('a finished document of an older revision (the macro editor) is a conflict, not a wrong argument', async () => {
  await show(a17());
  const k = keymapOf(0);
  await k.read();
  const held = structuredClone(k.doc);
  elsewhere(() => {});
  await k.read();
  await assert.rejects(k.save(held), (e) => e.details?.reason === 'revision_conflict');
  assert.equal(doc().revision, held.revision + 5);
});

test('back from the window of the emulator, or with another window: read again', async () => {
  await show(a17());
  await open();
  set(0, { ...structuredClone(doc()), revision: 9, activeProfileId: 'b' });
  fire({ handlers: [], parentNode: null }, 'focus');
  await settle();
  assert.deepEqual(chosen(), ['战斗']);
  await change(0, { status: 'offline', running: false, window: false });
  assert.deepEqual(now(), ['is-idle', '「战斗」', '开机后生效']);
});

// ---- the window
test('the keys are set in the window: 开机 first, a window first, then there', async () => {
  await show(a17(0, { status: 'offline', running: false, window: false }), a14(1, { window: false }));
  await open();
  assert.deepEqual([text('p', one('.gate')), !!button('开机', one('.gate')), button('在窗口中设置按键')], [T.keymap.need, true, undefined]);
  await change(0, { ...ON, window: false });
  assert.deepEqual([now(), text('p', one('.gate'))], [['is-idle', '「基建」', '打开窗口后生效'], '正在后台运行，未打开窗口']);
  await click(button('打开窗口'));
  assert.deepEqual(p.posts().map(([path]) => path), ['/api/instances/0/window']);
  await change(0, { window: true });
  assert.equal(all('.gate').length, 0);
  await click(button('在窗口中设置按键'));
  assert.equal(p.posts().length, 2);
  assert.match(said(), /已切换到模拟器窗口，可以在画面上拖动按键/);
  await open('keymap', 1); // Android 14 cannot get a window while it runs
  assert.equal(text('p', one('.gate')), T.keymap.bareOld);
  await click(button('关机', one('.gate')));
  assert.deepEqual(p.posts().at(-1), ['/api/instances/1/stop', { grace: true }]);
});

test('what the window says about the scheme is said, never that it is in use when it is not', async () => {
  await show(a17());
  for (const [says, tone, line] of [['paused', 'is-warn', T.keymap.run.paused], ['incompatible', 'is-warn', T.keymap.run.incompatible], ['unsupported', 'is-warn', T.keymap.oldWin], ['old', 'is-warn', T.keymap.oldWin], ['other', 'is-warn', T.keymap.still('战斗')], ['', 'is-ok', '6 个按键']]) {
    server.says = says;
    await open();
    assert.deepEqual([now()[0], now().at(-1)], [tone, line], says);
    p.closePane();
  }
  server.says = 'old';
  set(0, { ...v1(), profiles: [scheme('a', '普通', [tap('KeyQ', 0.1, 0.1)])] });
  await open();
  assert.deepEqual(now(), ['is-idle', '「普通」', T.keymap.unsure]);
});

// ---- what is done with a scheme
test('the tools of a scheme: renamed, copied, exported, deleted and back', async () => {
  await show(a17());
  await open();
  await tools('基建');
  assert.deepEqual(all('.btn', one('.km-acts')).map((x) => x.textContent), ['重命名', '复制', '从文件替换…', '查看点位', '导出', '删除']);
  await click(button('重命名'));
  const input = one('.input', one('.km-form'));
  assert.deepEqual([input.value, focused() === input], ['基建', true]);
  await type(input, ' ');
  fire(one('.km-form'), 'submit');
  assert.equal(text('.tip.is-bad'), T.keymap.empty);
  await type(input, '战斗');
  fire(one('.km-form'), 'submit');
  assert.equal(text('.tip.is-bad'), T.keymap.dup);
  await change(0, { title: '新名字' });
  assert.equal(input.value, '战斗', 'an update leaves what is typed');
  await type(input, ' 基建二 ');
  fire(one('.km-form'), 'submit');
  await settle();
  assert.deepEqual([names(), one('.km-form'), focused().getAttribute('aria-label')], [['不启用', '基建二', '战斗'], null, '「基建二」，更多']);
  await click(button('复制'));
  assert.deepEqual([names(), said().split('\n')[0]], [['不启用', '基建二', '战斗', '基建二 2'], '已复制为「基建二 2」']);
  const [first, , copy] = doc().profiles;
  assert.ok(copy.bindings.every((b, k) => b.id !== first.bindings[k].id && same(b.action, first.bindings[k].action)));
  await undo();
  assert.deepEqual(names(), ['不启用', '基建二', '战斗']);
  await click(button('导出'));
  assert.deepEqual([saved, said().split('\n')[0]], [['基建二.modavd-keymap.json'], '已导出「基建二」']);
  receipt().acts[0].run();
  await settle();
  assert.deepEqual(p.posts().at(-1), ['/api/open', { what: 'downloads' }]);
  await click(button('删除'));
  assert.deepEqual([names(), now(), said().split('\n')[0]], [['不启用', '战斗'], ['is-idle', '未启用'], '已删除「基建二」，并停用按键映射']);
  await undo();
  assert.deepEqual([names(), chosen(), now()[0]], [['不启用', '基建二', '战斗'], ['基建二'], 'is-ok']);
});

test('a scheme that could not be put back is asked about before it is deleted; it cannot be chosen or changed without a window', async () => {
  set(0, { ...v1(), profiles: [scheme('a', '普通', [tap('KeyQ', 0.1, 0.1)]), scheme('b', '返回', [back('KeyF')])] });
  await show(a17(0, { status: 'offline', running: false, window: false }));
  await open();
  assert.deepEqual([isOff(pick('返回')), pick('返回').title, /打开模拟器窗口后才能启用和更改/.test(pick('返回').textContent)], [true, T.keymap.locked, true]);
  await click(pick('返回'));
  assert.equal(sent.length, 0);
  await tools('返回');
  assert.deepEqual(['重命名', '复制', '从文件替换…', '导出'].map((x) => isOff(button(x))), [true, true, true, false]);
  assert.match(text('.km-box'), /此方案中的 Esc 操作在安卓 17 实例中会执行返回/);
  await click(button('删除'));
  assert.deepEqual([text('p', one('.ask')), sent], ['将删除「返回」，且无法恢复', []]);
  await key(focused(), 'Escape');
  assert.deepEqual([one('.ask'), paneAt().page], [null, 'keymap']);
  await click(button('删除'));
  await click(button('删除', one('.ask')));
  assert.deepEqual([names(), receipt().acts.length], [['不启用', '普通'], 0]);
});

test('a selection that was left behind can be cleared', async () => {
  set(0, { ...v1(), enabled: false, activeProfileId: 'b', profiles: [scheme('b', '返回', [back('KeyF')])] });
  await show(a17());
  await open();
  await click(button('清除选择'));
  assert.deepEqual([doc().activeProfileId, button('清除选择')], ['', undefined]);
});

test('a swipe to the cursor shows only its start, while a fixed swipe still has both ends', async (t) => {
  const profile = cursorSwipe();
  profile.bindings.push({ ...tap('KeyE', 0, 0), action: { type: 'swipe', from: [0.25, 0.5], to: [1, 1], durationMs: 100 } });
  set(0, { ...v1(), activeProfileId: profile.id, profiles: [profile] });
  await show(a17());
  await open();
  const key = one('.km-map').querySelector('kbd');
  assert.deepEqual([key.textContent, key.style.left, key.style.top], ['Q', '25.00%', '50.00%']);
  await tools('指向');
  const create = document.createElement;
  const noop = () => {};
  t.mock.method(document, 'createElement', (tag) => {
    const el = create(tag);
    if (tag === 'canvas') el.getContext = () => ({ clearRect: noop, beginPath: noop, moveTo: noop, lineTo: noop, stroke: noop, arc: noop, fill: noop, fillText: noop });
    return el;
  });
  t.mock.method(globalThis, 'getComputedStyle', () => ({ getPropertyValue: () => '' }));
  await click(button('查看点位'));
  const detail = dialog().querySelector('.keymap-point-detail');
  assert.equal(detail.querySelector('strong').textContent, 'Q · 滑动到鼠标位置 · 250 ms');
  assert.equal(detail.querySelector('p').textContent, '320, 360');
  await click(dialog().querySelectorAll('.keymap-point-list button')[1]);
  assert.equal(detail.querySelector('p').textContent, '320, 360 → 1279, 719');
  fire(dialog(), 'close');
  await click(pick('不启用'));
  assert.deepEqual([doc().activeProfileId, doc().profiles[0]], ['', profile]);
});

test('macros distinguish a standalone modifier from a chord and require controls support', async () => {
  const { macroTrigger, keyEar, needsMacroControls, takenBy } = await import('../internal/ui/web/js/keymap-bindings.js');
  const { newStep } = await import('../internal/ui/web/js/keymap-macro-steps.js');
  const record = { focus() {} };
  const saved = [];
  const ear = keyEar(record, { on() {}, hold() {}, wrong: assert.fail, done: key => saved.push(key) });
  const event = (key, code, mods = []) => ({ key, code, preventDefault() {}, stopPropagation() {}, getModifierState: k => mods.includes(k) });
  const ctrl = event('Control', 'ControlLeft', ['Control']);
  ear.toggle();
  record.onkeydown(ctrl);
  record.onkeyup(ctrl);
  assert.deepEqual(saved, [{ code: 'Control', modifiers: [] }]);
  ear.toggle();
  record.onkeydown(ctrl);
  record.onkeydown(event('q', 'KeyQ', ['Control']));
  record.onkeyup(ctrl);
  record.onkeyup(event('q', 'KeyQ'));
  assert.deepEqual(saved[1], { code: 'KeyQ', modifiers: ['Control'] });
  const hold = macroTrigger({ mode: 'holdLoop' }, 'Control', []);
  const toggle = macroTrigger({ mode: 'toggleLoop' }, 'Control', []);
  assert.deepEqual(hold, { type: 'modifier', key: 'Control', mode: 'immediateHold' });
  assert.equal(toggle.mode, 'isolatedTap');
  assert.equal(macroTrigger({ onRelease: [] }, 'Control', []), null);
  assert.equal(macroTrigger({}, 'Control', ['Shift']), null);
  const chord = { trigger: macroTrigger({}, 'KeyQ', ['Control']) };
  assert.equal(takenBy({ bindings: [chord] }, hold), chord);
  assert.equal(takenBy({ bindings: [chord] }, toggle), undefined);
  assert.deepEqual(newStep('BACK'), { op: 'systemKey', key: 'BACK' });
  assert.equal(needsMacroControls({ macros: [{ onPress: [newStep('HOME')] }] }), true);
  assert.equal(needsMacroControls({ macros: [{ onPress: [newStep()], reentry: 'ignore' }] }), false);
  assert.equal(needsMacroControls({ macros: [{ onPress: [newStep()], reentry: 'restart' }] }), true);
  assert.equal(needsMacroControls({ profiles: [{ bindings: [{ trigger: toggle, action: { type: 'macroRef' } }] }] }), true);
});

test('extended inputs retain physical codes and require the paired window', async () => {
  const { keyEar, keyLabel, reservedShortcut, usesExtendedKeys } = await import('../internal/ui/web/js/keymap-bindings.js');
  const record = { focus() {} };
  const saved = [];
  const ear = keyEar(record, { on() {}, hold() {}, wrong: assert.fail, done: key => saved.push(key) });
  for (const code of ['Digit1', 'Numpad1', 'Enter', 'NumpadEnter', 'Semicolon', 'F1', 'F24']) {
    ear.toggle();
    const event = { code, preventDefault() {}, stopPropagation() {}, getModifierState: key => key === 'Shift' };
    record.onkeydown(event);
    record.onkeyup({ ...event, code: 'ShiftLeft' });
    record.onkeyup(event);
    assert.deepEqual(saved.at(-1), { code, modifiers: ['Shift'] });
  }
  assert.equal(new Set(saved.map(keyLabel)).size, saved.length);
  assert.equal(reservedShortcut('F4', ['Alt']), true);
  assert.equal(reservedShortcut('F11', []), true);
  assert.equal(reservedShortcut('F11', ['Control']), false);
  assert.equal(reservedShortcut('Delete', ['Control', 'Alt']), true);
  assert.equal(usesExtendedKeys({ bindings: [{ trigger: { up: 'Numpad8' } }] }), true);
  assert.equal(usesExtendedKeys({ bindings: [{ trigger: { code: 'MouseMiddle' } }] }), true);
  const profile = scheme('ext', 'Num', [tap('NumpadEnter', 0, 0)]);
  set(0, { ...v1(), activeProfileId: profile.id, profiles: [profile] });
  await show(a17());
  await open();
  const k = keymapOf(0);
  assert.equal(k.locked(profile), false);
  k.caps = { ...k.caps, edit: ['keymap.v1'] };
  assert.equal(k.locked(profile), true);
  assert.equal(k.locked(v1().profiles[0]), false);
});

test('a swipe to the cursor requires both capabilities from the paired window', async () => {
  const profile = cursorSwipe();
  set(0, { ...v1(), activeProfileId: profile.id, profiles: [profile] });
  await show(a17());
  await open();
  const k = keymapOf(0);
  const caps = k.caps;
  assert.equal(k.locked(profile), false);
  for (const missing of [{ runtime: null }, { source: 'offline' }, { edit: ['keymap.v1'] }, { execute: ['keymap.v1'] }, { edit: ['swipeToCursor.v1'] }]) {
    k.caps = { ...caps, ...missing };
    assert.equal(k.locked(profile), true);
    assert.equal(k.locked(v1().profiles[0]), false);
  }
  k.caps = { ...caps, edit: ['keymap.v1'] };
  update();
  await settle();
  assert.equal(now()[0], 'is-ok', 'an applied profile can still run in a window with execution support only');
  await tools('指向');
  assert.equal(isOff(button('复制')), true);
});

test('Classic and unpaired windows cannot import a swipe to the cursor', async () => {
  await show(a17(), a14(1));
  server.says = 'old';
  for (const [id, hint] of [[0, T.keymap.oldWin], [1, T.keymap.lockedOld]]) {
    await open('keymap', id);
    await choose(file(cursorSwipe()));
    assert.deepEqual([text('.tip.is-bad', one('.km-check')), isOff(button('导入'))], [hint, true]);
    p.closePane();
  }
});

test('a new one, and its picture while it has no keys', async () => {
  await show(a17(0, { config: { ...WIDE, orientation: 'portrait' } }));
  await open();
  await click(entry('空白方案'));
  const made = doc().profiles.at(-1);
  assert.deepEqual([made.name, made.viewport, said()], ['新方案', { displayId: 0, width: 720, height: 1280, rotation: 90 }, '已新建方案「新方案」']);
  assert.deepEqual(chosen(), ['基建'], 'the one in use stays');
  await tools('新方案');
  await click(button('参考画面'));
  const [w] = one('.km-form').querySelectorAll('input');
  await type(w, '0');
  fire(one('.km-form'), 'submit');
  assert.equal(text('.tip.is-bad'), T.keymap.frameBad);
  await type(w, '1080');
  fire(one('.km-form'), 'submit');
  await settle();
  assert.equal(doc().profiles.at(-1).viewport.width, 1080);
});

test('128 schemes are the most', async () => {
  set(0, { ...v1(), profiles: Array.from({ length: 128 }, (_, k) => scheme('s' + k, '方案 ' + k, [])) });
  await show(a17());
  await open();
  assert.deepEqual([isOff(entry('空白方案')), entry('空白方案').title], [true, T.keymap.full]);
});

// ---- files
test('a file: taken at once when there is nothing to know, once only', async () => {
  await show(a14());
  await open();
  const x = file(scheme('x', '副本', [tap('KeyZ', 0.5, 0.5)]));
  await choose(x);
  assert.deepEqual([names(), chosen(), said()], [['不启用', '基建', '战斗', '副本'], ['基建'], '已导入为方案「副本」']);
  await choose(x);
  assert.deepEqual([names().length, said().split('\n')[0]], [4, '此方案已存在']);
  await choose('{');
  assert.match(said(), /按键方案不是有效的 JSON/);
  await choose({ format: 'modavd-macro', schemaVersion: 2, macros: MACROS() });
  assert.deepEqual([text('.tip.is-bad', one('.km-check')), isOff(button('备份并升级'))], [T.keymap.noMacro, true]);
});

test('a file with something to know is looked at first', async () => {
  set(0, v1());
  await show(a17(0, { status: 'offline', running: false, window: false }));
  await open();
  await choose(file(scheme('x', '返回方案', [back('KeyF')], { displayId: 0, width: 720, height: 1280, rotation: 90 })));
  assert.match(text('.km-check'), /返回方案1 个按键，720 × 1280/);
  for (const words of [T.keymap.back, T.keymap.fit, T.keymap.openBack]) assert.ok(text('.km-check').includes(words), words);
  assert.equal(isOff(button('导入')), true);
  await change(0, ON); // the window is there now
  assert.equal(isOff(button('导入')), false);
  await click(button('取消'));
  assert.deepEqual([one('.km-check'), sent.filter((s) => s.includes('/instances/'))], [null, []]);
  await choose(file(scheme('x', '返回方案', [back('KeyF')])));
  await click(button('导入'));
  assert.deepEqual([names().at(-1), one('.km-check'), chosen()], ['返回方案', null, ['基建']]);
});

test('a swipe to the cursor can be inspected offline and imported once the window is ready', async () => {
  const profile = cursorSwipe();
  await show(a17(0, { status: 'offline', running: false, window: false }));
  await open();
  await choose(file(profile));
  assert.ok(text('.km-check').includes(T.keymap.cursorHint));
  assert.deepEqual([text('.tip.is-bad', one('.km-check')), isOff(button('导入'))], [T.keymap.openCursor, true]);
  await change(0, ON);
  assert.equal(isOff(button('导入')), false);
  await click(button('导入'));
  await click(pick('指向'));
  assert.deepEqual([chosen(), doc().profiles.at(-1).bindings[0].action], [['指向'], profile.bindings[0].action]);
});

test('the first macros: the file is made one that has them once, and can be brought back', async () => {
  set(0, v1());
  await show(a17());
  await open();
  assert.equal(button(T.keymap.v1), undefined);
  await choose(macroFile());
  assert.match(text('.km-check'), /双指交错7 个步骤，0.16 秒.*旧版 ModAVD 无法读取/);
  await click(button('备份并升级'));
  assert.deepEqual([sent.at(-1), said(), entry(T.page.macro).querySelector('.line-value').textContent], ['POST /api/instances/0/keymap/import?upgrade=2&revision=4', '已导入宏，请设置触发按键', '1 个']);
  await click(button(T.keymap.v1));
  await click(button('取消', one('.ask')));
  assert.equal(focused().textContent, T.keymap.v1);
  await click(button(T.keymap.v1));
  await click(button('备份并恢复'));
  assert.deepEqual([sent.at(-1), doc().schemaVersion, button(T.keymap.v1)], ['POST /api/instances/0/keymap/restore-v1?revision=5', 1, undefined]);
});

test('brought back with the mapping off only after a second question', async () => {
  await show(a17(0, { status: 'offline', running: false, window: false }));
  server.asks = true;
  await open();
  await click(button(T.keymap.v1));
  await click(button('备份并恢复'));
  assert.deepEqual([text('p', one('.ask')), doc().revision], [T.keymap.v1Off, 7]);
  await click(button('停用并恢复'));
  assert.deepEqual([sent.at(-1), doc().enabled, said()], ['POST /api/instances/0/keymap/restore-v1?disabled=1&revision=7', false, T.keymap.v1DoneOff]);
});

test('replaced by a file, and back, also later on', async () => {
  await show(a17());
  await open();
  await tools('基建');
  await click(button('从文件替换…'));
  await choose(file(scheme('x', '新的', [tap('KeyZ', 0.5, 0.5)]), scheme('y', '另一个', [])));
  assert.equal(text('.tip.is-bad'), T.keymap.oneOnly);
  await click(button('从文件替换…'));
  await choose(file(scheme('x', '新的', [tap('KeyZ', 0.5, 0.5)])));
  assert.deepEqual([names(), now(), said()], [['不启用', '新的', '战斗'], ['is-idle', '未启用'], '已用文件内容替换「基建」，并停用按键映射']);
  p.closePane();
  await open();
  await tools('新的');
  await click(button('撤销替换'));
  assert.deepEqual([names(), chosen(), sent.at(-1)], [['不启用', '基建', '战斗'], ['基建'], 'POST /api/instances/0/keymap/undo-replace?revision=8']);
});

test('copied from another instance, by the revision that was read there', async () => {
  set(1, { ...v1(), revision: 3, profiles: [scheme('z', '小号方案', [tap('KeyZ', 0.4, 0.4)])] });
  await show(a17(), a14(1), a17(2, { engine_caps: { known: false, disk: {} } }));
  await open();
  await click(entry('从其他实例复制'));
  const [source, which] = all('.choice');
  assert.deepEqual([source.querySelectorAll('option').map((x) => x.textContent), which.value], [['', '实例 1'], 'z']);
  const mini = all('.km-wide').find((x) => x.textContent === '复制');
  await click(mini);
  assert.deepEqual([names().at(-1), said()], ['小号方案', '已复制为「小号方案」']);
  p.closePane();
  await show(a14(1), a17());
  await open('keymap', 1);
  assert.equal(entry('从其他实例复制'), undefined, 'Android 17 only');
  assert.equal(entry(T.page.macro), undefined);
});

// Simulate a response already queued at the time of cancellation.
function holdRecordings(t) {
  const original = globalThis.fetch;
  const pending = { requests: 0 };
  t.mock.method(globalThis, 'fetch', (path, init) => {
    if (path !== '/api/instances/0/keymap/recordings' || init.method !== 'GET') return original(path, init);
    pending.requests++;
    pending.signal = init.signal;
    return new Promise(resolve => {
      pending.release = () => resolve({
        ok: true, headers: { get: () => 'application/json' }, json: async () => ({ revision: 1, recordings: [] }),
      });
    });
  });
  return pending;
}

test('repeated clicks during a slow read open only one recording library', async t => {
  await show(a17());
  await open();
  const pending = holdRecordings(t);
  await click(entry(T.recordings.title));
  await click(entry(T.recordings.title));
  assert.equal(pending.requests, 1);
  pending.release();
  await settle();
  assert.equal(document.body.querySelectorAll('dialog').filter(d => d.open).length, 1);
  assert.deepEqual(sent, []);
});

for (const action of ['switching instances', 'closing the pane']) {
  test('a late recording library cannot open after ' + action, async t => {
    await show(a17(0), a17(1));
    await open();
    const pending = holdRecordings(t);
    await click(entry(T.recordings.title));
    if (action === 'switching instances') await open('keymap', 1);
    else p.closePane();
    pending.release();
    await settle();
    assert.ok(!dialog());
    assert.equal(pending.signal.aborted, true);
    assert.deepEqual(sent, []);
  });
}

test('a broken keymap still allows opening recordings and retrying the keymap', async t => {
  await show(a17());
  wrong['GET '] = { status: 500, code: 'internal', message: '读不了实例的按键映射文件' };
  await open();
  assert.deepEqual(now(), ['is-warn', T.keymap.bad, '读不了实例的按键映射文件']);
  assert.equal(entry(T.page.macro), undefined);
  const pending = holdRecordings(t);
  await click(entry(T.recordings.title));
  pending.release();
  await settle();
  assert.ok(dialog().textContent.includes(T.recordings.empty));
  fire(dialog(), 'close');
  wrong = {};
  await click(button('重试'));
  assert.deepEqual(chosen(), ['基建']);
});

// ---- another emulator
const vendor = () => ({ sources: names(), chosen: chosen(), says: now(), left: one('.km-lost') ? all('li', one('.km-lost')).length : undefined, yes: one('.pane-foot') ? text('.btn', one('.pane-foot')) : undefined });
test('from LDPlayer: read at once, what is left out is said, taken as a new scheme', async () => {
  await show(a17());
  await open();
  await click(entry('从其他模拟器导入'));
  assert.deepEqual(vendor(), { sources: ['雷电 · 主号', '雷电 · 小号', 'MuMu · 明日方舟'], chosen: ['雷电 · 主号'], says: ['is-ok', '可以导入 2 个按键', '4 个按键不支持，将跳过'], left: undefined, yes: '导入 2 个按键' });
  assert.deepEqual(one('.choice').querySelectorAll('option').map((x) => x.textContent).slice(1), ['com.hypergryph.arknights · 1280 × 720', 'com.example.app0 · 1920 × 1080']);
  await click(entry('不支持的按键（4 个）'));
  assert.deepEqual(all('li', one('.km-lost')).map((x) => x.children.map((y) => y.textContent)), [['W S A D', '需确认美式 QWERTY 键盘布局方向盘'], ['1', '需确认美式 QWERTY 键盘布局普通按键'], ['鼠标右键', '操作类型不受支持鼠标拖动'], ['F', '该操作的行为尚未验证宏']]);
  await click(one('.switch'));
  assert.deepEqual([vendor().says, vendor().yes, all('li', one('.km-lost')).length], [['is-ok', '可以导入 4 个按键', '2 个按键不支持，将跳过'], '导入 4 个按键', 2]);
  await click(button('导入 4 个按键'));
  assert.deepEqual(Object.fromEntries(new URL(sent.at(-1).split(' ')[1], 'http://x').searchParams), { vendor: 'ldplayer', rotation: '0', sourceInstall: 'ldplayer1', sourceIndex: '0', sourceFile: 'f1',
    keyboardLayout: 'us-qwerty', candidateHash: 'ctrue', sourceHash: 's', allowPartial: '1', revision: '7' });
  assert.deepEqual([paneAt().page, names().at(-1), chosen(), said()], ['keymap', '明日方舟（雷电）', ['基建'], '已导入为方案「明日方舟（雷电）」']);
  await undo();
  assert.deepEqual(names(), ['不启用', '基建', '战斗']);
});

test('the file or the window has changed since: read again, nothing is taken by itself', async () => {
  await show(a17());
  await open('keymap.vendor');
  wrong['POST /import'] = { status: 409, code: 'busy', message: '厂商方案已变更，请重新预览' };
  await click(button('导入 2 个按键'));
  assert.deepEqual([text('.tip.is-bad'), paneAt().page, doc().revision], [T.vendor.changed, 'keymap.vendor', 7]);
});

test('MuMu is only looked at; a source without a scheme; no other emulator; a file', async () => {
  await show(a17());
  await open('keymap.vendor');
  await click(pick('MuMu · 明日方舟'));
  assert.deepEqual([vendor().says, vendor().yes], [['is-warn', T.vendor.mumu], undefined]);
  await click(entry('转换详情'));
  assert.equal(dialog().querySelectorAll('select')[0].value, 'mumu', 'the whole table, at what is chosen');
  fire(dialog(), 'close');
  await click(pick('雷电 · 小号'));
  assert.match(host.textContent, /此来源中暂无按键方案/);
  server.sources = false;
  await click(button('刷新'));
  assert.deepEqual([names(), host.textContent.includes(T.vendor.noSrc)], [[], true]);
  await choose('{"keyboardMappings":[]}', 'profile.kmp');
  assert.deepEqual([names(), vendor().yes], [['profile.kmp'], '导入 2 个按键']);
  await click(entry('转换详情'));
  assert.deepEqual([dialog().querySelectorAll('tr').length, dialog().textContent.includes('profile.kmp')], [7, true]);
  fire(dialog(), 'close');
  await choose('{"info":{},"keymaps":[]}', 'mumu.json');
  assert.deepEqual([names(), vendor().says], [['mumu.json'], ['is-warn', T.vendor.mumu]]);
});

test('MuMu chosen while a scheme of LDPlayer is still read: nothing goes on being read', async () => {
  await show(a17());
  await open('keymap.vendor');
  fire(pick('雷电 · 小号'), 'click');
  fire(pick('MuMu · 明日方舟'), 'click');
  await settle();
  assert.deepEqual([vendor().says, all('.task-meter').length], [['is-warn', T.vendor.mumu], 0]);
});

test('saved elsewhere while the page is shown: 转换详情 imports to what is there now', async () => {
  await show(a17());
  await open('keymap.vendor');
  elsewhere((d) => d.profiles.push(scheme('c', '别处一', [])));
  await click(entry('转换详情'));
  const consent = dialog().querySelectorAll('label').find((x) => x.textContent.includes('仅导入可转换的操作')).querySelector('input');
  consent.checked = true;
  fire(consent, 'change');
  await click(button('导入方案', dialog()));
  assert.deepEqual(doc().profiles.map((x) => x.name), ['基建', '战斗', '别处一', '明日方舟（雷电）']);
});

test('back from the window of the emulator to 从其他模拟器导入: read again', async () => {
  await show(a17());
  await open('keymap.vendor');
  elsewhere(() => {});
  fire({ handlers: [], parentNode: null }, 'focus');
  await settle();
  await click(button('导入 2 个按键'));
  assert.deepEqual(sent.filter((x) => x.includes('/import?')).map((x) => new URL(x.split(' ')[1], 'http://x').searchParams.get('revision')), ['12']);
});

// ---- macros
const macroNames = () => all('.km-fold').map((x) => x.querySelector('.line-name').textContent);
const press = async (el, code, held = []) => { for (const kind of ['keydown', 'keyup']) el['on' + kind]({ code, key: code, getModifierState: (m) => held.includes(m), preventDefault() {}, stopPropagation() {} }); await settle(); };
test('the macros with their steps and the key in the scheme in use', async () => {
  await show(a17());
  await open('keymap.macro');
  assert.deepEqual([macroNames(), all('.km-key').map((x) => x.textContent)], [['连点4 个步骤，0.36 秒', '放技能4 个步骤，0.22 秒'], ['空格', '设置按键']]);
  assert.match(host.textContent, /触发按键保存在方案「基建」中，切换方案后需要重新设置/);
  await click(all('.km-fold')[1]);
  assert.deepEqual(all('li', host).filter((x) => x.classList.contains('line')).map((x) => x.querySelector('.line-name').textContent), ['按下指位 0，80%, 62%', '等待', '移动指位 0，80%, 40%', '点按指位 1，50%, 35%']);
  assert.deepEqual([all('h4').map((x) => x.textContent), isOff(all('.icon-btn').filter((x) => x.closest('.km-steps'))[3])], [['按下按键时', '松开按键时'], true], 'the last step of a part stays');
  await click(all('.icon-btn').filter((x) => x.closest('.km-steps'))[1]);
  assert.deepEqual([doc().macros[1].onPress.map((s) => s.op), said()], [['touchDown', 'touchMove'], '已移除第 2 步']);
  await undo();
  assert.deepEqual(doc().macros, MACROS());
  await click(button('添加步骤'));
  assert.deepEqual(doc().macros[1].onRelease.map((s) => s.op), ['tap', 'tap']);
});

test('a hold loop can replace its own Ctrl chord with Ctrl and back', async () => {
  const d = structuredClone(server.handle('GET', new URL('http://x/api/instances/0/keymap'), '', a17()).json);
  Object.assign(d.macros[0], { mode: 'holdLoop', loopIntervalMs: 100 });
  const chord = runs('KeyG', 'm1');
  chord.trigger.modifiers = ['Control'];
  d.profiles[0].bindings = [chord];
  set(0, d);
  await show(a17());
  await open('keymap.macro');
  const bind = async (code, mods) => {
    const el = all('.km-key')[0];
    await click(el);
    await press(el, code, mods);
  };
  await bind('Control');
  assert.deepEqual(doc().profiles[0].bindings[0].trigger, { type: 'modifier', key: 'Control', mode: 'immediateHold' });
  await bind('Control');
  assert.equal(sent.length, 1, 'the same trigger needs no write');
  await bind('KeyG', ['Control']);
  assert.deepEqual(doc().profiles[0].bindings[0].trigger, chord.trigger);
  assert.equal(sent.length, 2);
});

test('a window without extended keys cannot save a quick macro binding to F2', async () => {
  await show(a17());
  await open('keymap.macro');
  const k = keymapOf(0);
  k.caps = { ...k.caps, edit: k.caps.edit.filter(code => code !== 'extendedKeys.v1') };
  const el = all('.km-key')[0];
  await click(el);
  await press(el, 'F2');
  assert.equal(text('.tip.is-bad'), T.keymap.oldWin);
  assert.deepEqual(sent, []);
});

test('a key: the one that is pressed, unless it is taken', async () => {
  await show(a17());
  await open('keymap.macro');
  const el = all('.km-key')[1];
  await click(el);
  assert.deepEqual([el.textContent, el.getAttribute('aria-pressed'), focused() === el], ['请按下按键', 'true', true]);
  await press(el, 'KeyQ');
  assert.deepEqual([text('.tip.is-bad'), el.textContent], [T.macro.usedKey('Q'), '设置按键']);
  await click(el);
  await press(el, 'Space');
  assert.equal(text('.tip.is-bad'), T.macro.used('空格'));
  await click(el);
  await press(el, 'Tab', ['Alt']);
  assert.equal(text('.tip.is-bad'), T.macro.reserved);
  await press(el, 'KeyG', ['Control']);
  assert.deepEqual([el.textContent, said(), doc().profiles[0].bindings.at(-1).trigger], ['Ctrl + G', '「放技能」的按键已设置为 Ctrl + G', { type: 'button', device: 'keyboard', code: 'KeyG', modifiers: ['Control'] }]);
  await click(el);
  await press(el, 'KeyH');
  assert.equal(doc().profiles[0].bindings.filter((b) => b.action.macroId === 'm2').length, 1, 'another key instead of the one before');
  await click(el);
  el.onblur();
  await settle();
  assert.equal(el.textContent, 'H');
  await click(all('.km-fold')[1]);
  await click(button('清除按键'));
  assert.equal(el.textContent, '设置按键');
  await undo();
  assert.equal(el.textContent, 'H');
});

test('new, copied, exported, deleted with its key and back; no scheme in use: no keys', async () => {
  await show(a17());
  await open('keymap.macro');
  await click(entry('空白宏'));
  assert.deepEqual([macroNames().at(-1), said()], ['宏 31 个步骤，0.04 秒', '已新建宏「宏 3」']);
  await undo();
  await click(all('.km-fold')[0]);
  await click(button('复制'));
  assert.deepEqual([doc().macros.at(-1).name, all('.km-key').at(-1).textContent], ['连点 2', '设置按键']);
  await click(button('导出', all('.km-item')[0]));
  assert.deepEqual(saved, ['连点.modavd-macro.json']);
  const before = structuredClone(doc());
  await click(button('删除', all('.km-item')[0]));
  assert.deepEqual([doc().macros.map((m) => m.name), doc().profiles[0].bindings.length], [['放技能', '连点 2'], 5]);
  await undo();
  assert.deepEqual([doc().macros, doc().profiles], [before.macros, before.profiles]);
  set(0, { ...structuredClone(doc()), enabled: false, revision: 50 });
  p.closePane();
  await open('keymap.macro');
  assert.deepEqual([isOff(all('.km-key')[0]), all('.km-key')[0].title], [true, T.macro.noScheme]);
});

test('a macro used elsewhere says so; another picture takes no key', async () => {
  const d = structuredClone((server.handle('GET', new URL('http://x/api/instances/0/keymap'), '', a17())).json);
  d.profiles[1].bindings.push(runs('KeyG', 'm1'));
  d.macros[1].viewport = { displayId: 0, width: 1920, height: 1080, rotation: 0 };
  set(0, d);
  await show(a17());
  await open('keymap.macro');
  await click(all('.km-fold')[0]);
  assert.match(text('.km-box'), /更改会同时影响其他使用此宏的方案：战斗/);
  assert.equal(all('.km-key')[1].title, T.macro.otherView('基建'));
});

test('without a window the macros are only shown; a window that cannot run them says so', async () => {
  await show(a17(0, { status: 'offline', running: false, window: false }));
  await open('keymap.macro');
  assert.deepEqual([text('p', one('.gate')), isOff(entry('空白宏')), isOff(all('.km-key')[0])], [T.macro.needWin, true, true]);
  await click(all('.km-fold')[0]);
  assert.deepEqual(['添加步骤', '编辑步骤', '复制', '导出', '删除'].map((x) => isOff(button(x))), [true, false, true, false, true]);
  server.says = 'old';
  await change(0, ON);
  assert.deepEqual([now(), isOff(entry('空白宏'))], [['is-warn', T.macro.oldWin], true]);
});

test('the first macro is asked about once', async () => {
  set(0, v1());
  await show(a17());
  await open('keymap.macro');
  assert.match(host.textContent, /暂无宏/);
  await click(entry('空白宏'));
  await click(button('取消', one('.ask')));
  assert.deepEqual([sent, doc().revision], [[], 4]);
  await click(entry('空白宏'));
  await click(button('备份并升级'));
  assert.deepEqual([sent, macroNames()], [['PUT /api/instances/0/keymap?revision=4&upgrade=2'], ['宏 11 个步骤，0.04 秒']]);
  await choose(macroFile());
  assert.deepEqual([macroNames().length, said().split('\n')[0]], [2, '已导入宏，请设置触发按键']);
});
