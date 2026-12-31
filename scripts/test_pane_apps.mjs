// node --test scripts/test_pane_apps.mjs: the pages 应用, 导入游戏 and 应用代理, and an APK that is dropped on a card. The page
// around them: pane_stub.mjs.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import * as p from './pane_stub.mjs';

const { T, S, server, host, openPane, paneAt, show, change, job, inst, next, ON, OFF, all, one, text, button, isOff, click, type, key, posts, said, settle } = p;
const { appsChanged } = await import('../internal/ui/web/js/apps.js');
const { allCards } = await import('../internal/ui/web/js/cards.js');
const { initDrop } = await import('../internal/ui/web/js/drop.js');
const A = await import('../internal/ui/web/js/actions.js');
const { maybeShowClassicHint } = await import('../internal/ui/web/js/classic-hint.js');
const { draftOf } = await import('../internal/ui/web/js/edits.js');
const { dropReceipt } = await import('../internal/ui/web/js/notices.js');

// files are no JSON, and a request that is given up ends
const plain = globalThis.fetch;
const files = [];
let hold = null; // answers of these wait: a promise for each address
globalThis.fetch = async (address, init) => {
  const path = address.replace('?fresh=1', '');
  const until = hold?.(path, init);
  if (until) await Promise.race([until, new Promise((_, no) => init.signal?.addEventListener('abort', () => no(new DOMException('', 'AbortError'))))]);
  if (init.body instanceof FormData) {
    files.push([path, init.body.get('apk').name]);
    init = { ...init, body: undefined };
  }
  return plain(path, init);
};
document.documentElement = new p.Element('html'); // where the native window leaves its mark
document.body.querySelector('main').children[0].setAttribute('id', 'grid');
initDrop(document.body.querySelector('main').children[0]);

const APPS = [{ package: 'com.example.one', name: '示例一', system: false }, { package: 'com.example.two', name: '示例二', system: false }, { package: 'com.android.settings', name: '设置', system: true }];
const has = async (i, apps, at = 'x') => { server.answer[`GET /api/instances/${i}/apps`] = { apps, at }; appsChanged(i); await settle(); };
const go = async (i, page) => { openPane({ id: i, page }); await settle(); };
const name = (x) => x.querySelector('.line-name').children[0].textContent;
const note = (x) => { const s = x.querySelector('small'); return s && !s.hidden ? s.textContent : ''; };
const lines = (q = '.line') => all(q).map(name);
const row = (words) => all('.line').find((x) => name(x) === words);
const notes = (q = '.line') => all(q).map(note);
const ticked = () => all('.is-pick').filter((x) => x.getAttribute('aria-checked') === 'true').map(name);
const notice = () => { const n = one('.notice'); return n && [n.className.split('-').at(-1), ...n.querySelector('.notice-text').children.slice(0, 2).map((x) => x.textContent)].filter(Boolean); };
const tips = () => all('.tip').map((x) => x.textContent);
const foot = () => one('.pane-foot')?.querySelector('span').textContent;
const picks = () => all('.game').map((x) => x.querySelector('.is-pick')); // the stub looks at the last part of a selector only

beforeEach(async () => {
  hold = null;
  files.length = 0;
  p.every.length = 0;
  await p.reset();
  await show();
});

// ---- 应用
test('the apps: opened, put on the card and taken off, the ones of the system folded', async () => {
  await show(next(0, ON));
  await has(0, APPS);
  await go(0, 'apps');
  assert.deepEqual([lines('.is-app'), notes('.is-app'), text('.sec-more')], [['示例一', '示例二'], ['com.example.one', 'com.example.two'], '2 个']);
  const pin = () => all('.app-pin')[0];
  assert.deepEqual([pin().title, pin().getAttribute('aria-label')], ['从卡片上移除', '示例一，从卡片上移除']);
  await click(pin());
  assert.equal(pin().title, '在卡片上显示');
  await click(pin());
  assert.equal(pin().title, '从卡片上移除');
  assert.ok(tips().includes(T.app.drag));
  document.documentElement.classList.add('wails-window'); // no files come through that window
  await change(0, {});
  assert.ok(!tips().includes(T.app.drag));
  document.documentElement.classList.remove('wails-window');
  server.answer['POST /api/instances/0/launch'] = { app: { ok: true } };
  await click(button('打开「示例二」'));
  assert.deepEqual([posts(), said()], [[['/api/instances/0/launch', { app: 'com.example.two' }]], '已在「实例 0」中打开「示例二」']);
  const fold = button('系统应用3', host) || row('系统应用');
  assert.equal(fold.getAttribute('aria-expanded'), 'false');
  await click(fold);
  assert.deepEqual([fold.getAttribute('aria-expanded'), lines('.is-app').at(-1)], ['true', '设置']);
  // what is unfolded and typed stays when there is news
  await has(0, APPS.slice(1));
  assert.deepEqual([fold.getAttribute('aria-expanded'), lines('.is-app')], ['true', ['示例二', '设置']]);
});

test('off: 打开 starts it, 安装 asks for 开机 first; nothing is claimed about an instance nobody has read', async () => {
  await show(next(1));
  await has(1, APPS);
  await go(1, 'apps');
  assert.deepEqual([text('.gate p'), !!button('安装 APK…'), tips()], ['开机后才能安装应用', false, ['实例已关机时，点击「打开」会先开机']]);
  await click(button('打开「示例一」'));
  assert.deepEqual(posts(), [['/api/instances/1/start', { launch: 'com.example.one' }]]);
  S.jobs.clear();
  await has(1, [], '');
  assert.deepEqual([tips()[0], !!button('导入游戏')], ['开机后显示已安装的应用', false]);
  await has(1, []);
  assert.equal(tips()[0], T.app.none);
  await click(button('导入游戏'));
  assert.equal(paneAt().page, 'import');
  S.list.game_import_supported = false;
  await go(1, 'apps');
  assert.equal(tips()[0], '暂无已安装的应用');
});

test('the list cannot be read: said, and asked for again', async () => {
  await show(next(2, ON));
  server.refuse['GET /api/instances/2/apps'] = 'x';
  await go(2, 'apps');
  assert.deepEqual([tips().includes('无法读取应用列表'), !!button('重试')], [true, true]);
  delete server.refuse['GET /api/instances/2/apps'];
  server.answer['GET /api/instances/2/apps'] = { apps: APPS, at: 'x' };
  await click(button('重试'));
  assert.equal(lines('.is-app').length, 2);
});

test('by the package: checked here, with an activity, and as a game session where there are some', async () => {
  await show(next(0));
  await has(0, APPS);
  await go(0, 'apps');
  await click(row('按包名打开'));
  const input = one('.input');
  assert.equal(p.focused() === input, true);
  const open = one('.field-row').lastElementChild;
  assert.equal(isOff(open), true, 'nothing typed');
  await type(input, 'nodots');
  await click(open);
  assert.deepEqual([posts(), tips()[0], input.getAttribute('aria-invalid')], [[], '包名格式不正确，应类似 com.example.game', 'true']);
  await type(input, ' com.manual.game/.Main ');
  assert.equal(input.getAttribute('aria-invalid'), null);
  await key(input, 'Enter');
  assert.deepEqual(posts(), [['/api/instances/0/start', { launch: 'com.manual.game/.Main' }]]);
  S.jobs.clear();
  server.sent.length = 0;
  S.info = { game_sessions: true };
  await change(0, {});
  assert.deepEqual(host.querySelectorAll('option').map((x) => x.value), ['com.example.one', 'com.example.two']);
  await key(input, 'Enter');
  assert.deepEqual(posts(), [['/api/instances/0/start', { launch: 'com.manual.game/.Main', game: true }]]);
  S.jobs.clear();
  await change(0, ON); // also while it runs: the back end waits for the window of the game
  server.sent.length = 0;
  await key(input, 'Enter');
  assert.deepEqual(posts(), [['/api/instances/0/start', { launch: 'com.manual.game/.Main', game: true }]]);
});

test('installing: the file on its way can be stopped, then the step, then why it failed until it is put away', async () => {
  await show(next(0, ON));
  await has(0, APPS);
  await go(0, 'apps');
  hold = (path) => path.endsWith('/install') && new Promise(() => {});
  void A.install(0, new File(['x'], 'game.apk'));
  await settle();
  assert.deepEqual([text('.task-head b'), text('.task-line'), !!button('安装 APK…')], ['正在安装「game.apk」', '传输文件', false]);
  await click(button('取消'));
  assert.deepEqual([text('.task'), said(), !!button('安装 APK…')], [undefined, '', true]);
  hold = null;
  await job(0, 'install', { target: 'game.apk', progress: { step: 'install', done: 0, total: 1000 } });
  await go(0, '');
  await go(0, 'apps');
  assert.deepEqual([text('.task-head b'), text('.task-line'), !!button('取消')], ['正在安装「game.apk」', '安装', false]);
  await job(0, 'install', { state: 'failed', error: { code: 'internal', message: '安装 game.apk 失败：Failure [INSTALL_FAILED_VERSION_DOWNGRADE]' } });
  assert.deepEqual(notice(), ['err', '安装失败', T.apk.older]);
  await click(button('关闭'));
  assert.equal(notice(), null);
});

test('where Windows can ask for the file, it does; the task begins when one was chosen', async () => {
  S.info = { apk_dialog: true };
  await show(next(0, ON));
  await has(0, APPS);
  await go(0, 'apps');
  server.sent.length = 0;
  let choose;
  server.answer['POST /api/instances/0/install/pick'] = () => new Promise((yes) => { choose = yes; });
  await click(button('安装 APK…'));
  await click(button('安装 APK…'));
  assert.deepEqual([posts(), text('.task')], [[['/api/instances/0/install/pick', {}]], undefined], 'one dialog, and nothing to wait for yet');
  choose({});
  await settle();
  assert.deepEqual([text('.task'), said()], [undefined, ''], 'canceled');
  await click(button('安装 APK…'));
  choose({ id: 'j900', index: 0, kind: 'install', target: 'game.apk', state: 'running', created_at: '2026-01-01T00:00:00Z', progress: { step: 'install', done: 0, total: 1000 } });
  await settle();
  assert.deepEqual([text('.task-head b'), text('.task-line')], ['正在安装「game.apk」', '安装']);
  assert.deepEqual(files, []);
});

test('发送到桌面: offered where the computer has it, asked for also while the instance is off, and what came of it', async () => {
  const sends = () => all('.app-send').map((x) => x.getAttribute('aria-label'));
  for (const [host, shown] of Object.entries({ older: false, linux: false, macos: false, windows: true })) {
    S.info = p.HOSTS[host].info;
    await show(next(1));
    await has(1, APPS);
    await go(1, 'apps');
    assert.equal(sends().length > 0, shown, host);
  }
  assert.deepEqual(sends(), ['示例一，发送到桌面', '示例二，发送到桌面']);
  assert.deepEqual(all('.app-send').map((x) => x.title), sends());
  let answer;
  server.answer['POST /api/instances/1/shortcut'] = () => new Promise((yes) => { answer = yes; });
  server.sent.length = 0;
  const busy = () => all('.app-send').map((x) => x.getAttribute('aria-busy'));
  await click(button('示例二，发送到桌面'));
  await click(button('示例二，发送到桌面'));
  assert.deepEqual(busy(), [null, 'true']);
  answer({ name: '示例二 - 实例 1' });
  await settle();
  assert.deepEqual(busy(), [null, null]);
  assert.deepEqual([posts(), said()], [[['/api/instances/1/shortcut', { app: 'com.example.two' }]], '已将「示例二 - 实例 1」发送到桌面']);
  for (const x of p.receipts()) dropReceipt(Number(x.key.slice(4)));
  server.refuse['POST /api/instances/1/shortcut'] = { status: 500, code: 'internal', message: '无法发送到桌面', advice: '请检查磁盘剩余空间' };
  await click(button('示例一，发送到桌面'));
  assert.equal(said(), '操作失败｜无法发送到桌面｜请检查磁盘剩余空间');
});

// ---- an APK dropped on a card
const drag = (files, types = ['Files']) => ({ types, items: files.map((f) => ({ kind: 'file', type: f.type })), files, dropEffect: '' });
const over = (type, target, dataTransfer) => p.fire(target, type, { dataTransfer });
const card = (i) => allCards().find((c) => c.i === i).el;
const apk = (name = 'game.apk', type = '') => new File(['x'], name, { type });

test('held over a card it says what letting go does; anywhere else the file is not opened', async () => {
  await show(next(0, ON), next(1));
  const mark = (i) => [card(i).getAttribute('data-drop'), card(i).classList.contains('is-nodrop')];
  let data = drag([apk()]);
  let e = over('dragover', allCards().find((c) => c.i === 0).title, data);
  assert.deepEqual([e.defaultPrevented, data.dropEffect, mark(0)], [true, 'copy', ['松开鼠标即可安装', false]]);
  e = over('dragover', card(1), data);
  assert.deepEqual([data.dropEffect, mark(0)[0], mark(1)], ['none', null, ['开机后才能安装应用', true]]);
  over('drop', card(1), data);
  await settle();
  assert.deepEqual([files, said(), mark(1)[0]], [[], '开机后才能安装应用', null]);
  e = over('dragover', host, data);
  assert.deepEqual([e.defaultPrevented, data.dropEffect], [true, 'none']);
  assert.equal(over('drop', host, data).defaultPrevented, true);
  over('dragover', card(0), data);
  p.fire(card(0), 'dragleave', { relatedTarget: null });
  assert.equal(mark(0)[0], null, 'out of the window');
  data = drag([apk('a.png', 'image/png')]);
  over('dragover', card(0), data);
  assert.deepEqual([data.dropEffect, mark(0)], ['none', ['仅支持安装 APK 文件', true]]);
  e = over('dragover', card(0), drag([], ['text/plain']));
  assert.equal(e.defaultPrevented, false, 'text is not ours');
  await job(0, 'import-game', {});
  over('dragover', card(0), drag([apk()]));
  assert.deepEqual(mark(0), ['当前操作完成后可用', true]);
});

test('let go: installed; not another file, and one at a time', async () => {
  await show(next(0, ON));
  over('drop', card(0), drag([apk('b.zip')]));
  assert.equal(said(), '仅支持安装 APK 文件');
  over('drop', card(0), drag([apk(), apk('c.apk')]));
  assert.match(said(), /每次只能安装一个 APK 文件/);
  await settle();
  assert.deepEqual(files, []);
  over('drop', card(0), drag([apk('GAME.APK')]));
  await settle();
  assert.deepEqual(files, [['/api/instances/0/install', 'GAME.APK']]);
});

// ---- 导入游戏
const MUMU = { kind: 'mumu', index: 0, installation: 'm', edition: 'MuMu 12', name: '主号', running: true };
const SOURCES = [MUMU, { ...MUMU, index: 1, name: '小号', running: false }, { ...MUMU, index: 2, name: '小号', running: false }, { kind: 'ldplayer', index: -1, installation: 'l', error_code: -1, error: 'exit 1' },
  { kind: 'modavd', index: 1, name: 'mas_1', running: true }];
const GAMES = [{ package: 'a.game', name: '同名' }, { package: 'b.game', name: '同名' }, { package: 'c.unnamed' }, 'd.legacy'];
const TREE = { '': [{ name: 'files', directory: true }, { name: 'files-extra', directory: true }], files: [{ name: 'Unity', directory: true }, { name: 'save.dat', directory: false }], 'files/Unity': [{ name: 'assets.bin', directory: false }] };
const importing = async (more = {}) => {
  server.answer['GET /api/game-sources?target=0'] = SOURCES;
  server.answer['POST /api/game-sources/browse'] = (b) => (b.package ? TREE[b.path] : b.player === 'modavd' ? [{ package: 'a.game', name: 'A', apk_bytes: 2 ** 30, resource_bytes: 3 * 2 ** 30 }] : GAMES);
  server.answer['POST /api/game-sources/browse/end'] = {};
  server.answer['POST /api/game-sources/estimate'] = { seconds: 420, bytes: 5.5 * 2 ** 30 };
  await show(next(0, { ...ON, ...more }), inst(1, ON));
  await go(0, 'import');
};
const asked = (path) => posts().filter(([x]) => x === path).map(([, b]) => b);
const estimates = () => asked('/api/game-sources/estimate').map((b) => b.games);
const branch = row;

test('it has to be on; the sources are read then, and none is started by itself', async () => {
  await show(next(0));
  await go(0, 'import');
  assert.deepEqual([text('.gate p'), !!one('[role="radiogroup"]')], ['开机后才能导入', false]);
  assert.equal(server.sent.some(([, x]) => x.includes('game-sources')), false);
  await importing();
  assert.deepEqual(lines('.is-pick'), ['MuMu 12 · 主号', 'MuMu 12 · 小号 (1)', 'MuMu 12 · 小号 (2)', '雷电模拟器', '实例 1']);
  assert.deepEqual(notes('.is-pick'), ['运行中', '已关机，选择后将自动开机', '已关机，选择后将自动开机', T.imp.no, 'ModAVD 实例']);
  assert.deepEqual([isOff(row('雷电模拟器')), row('雷电模拟器').title, ticked(), asked('/api/game-sources/browse')], [true, 'exit 1', [], []]);
  // the arrows only go through them
  row('MuMu 12 · 主号').focus();
  await key(p.focused(), 'ArrowDown');
  assert.deepEqual([p.focused() === row('MuMu 12 · 小号 (1)'), ticked()], [true, []]);
});

test('choosing an installation explains its scope, merges sources and keeps a selection on cancel', async () => {
  await importing();
  const path = '/api/game-sources/pick';
  const picked = { ...MUMU, name: 'Manual', installation: 'picked' };
  assert.match(button(T.imp.chooseFolder).parentNode.textContent, /仅支持 MuMu 和雷电/);
  for (const answer of [[picked, { ...picked, index: 1, name: 'Old' }], [picked]]) {
    server.answer['POST ' + path] = answer;
    await click(button(T.imp.chooseFolder));
  }
  assert.deepEqual(asked(path), [{}, {}]);
  assert.deepEqual(lines('.is-pick').slice(0, 2), ['MuMu 12 · Manual', 'MuMu 12 · 主号']);
  assert.equal(lines('.is-pick').length, SOURCES.length + 1);
  assert.deepEqual(asked('/api/game-sources/browse'), []);
  await click(row('MuMu 12 · Manual'));
  assert.equal(asked('/api/game-sources/browse')[0].installation, 'picked');
  server.answer['POST ' + path] = [];
  await click(button(T.imp.chooseFolder));
  assert.equal(row('MuMu 12 · Manual').getAttribute('aria-checked'), 'true');
  assert.deepEqual(asked('/api/game-sources/browse/end'), []);
});

test('identical instances in two picked installations keep distinct names when refresh reverses their order', async () => {
  await importing();
  const first = { ...MUMU, edition: 'MuMu', installation: 'abcd1234a' + '0'.repeat(55) };
  const second = { ...first, installation: 'abcd1234b' + '0'.repeat(55) };
  const pick = async (source) => {
    server.answer['POST /api/game-sources/pick'] = [source];
    await click(button(T.imp.chooseFolder));
  };
  await pick(first);
  assert.equal(lines('[role="radio"]')[0], 'MuMu · 主号');
  await pick(second);
  const a = 'MuMu · 主号 (0) · #abcd1234a';
  const b = 'MuMu · 主号 (0) · #abcd1234b';
  assert.deepEqual(lines('[role="radio"]').slice(0, 2), [b, a]);
  await click(row(a));
  server.answer['GET /api/game-sources?target=0'] = [...SOURCES, first, second];
  await click(button('刷新'));
  assert.deepEqual(lines('[role="radio"]').slice(-2), [a, b]);
  assert.equal(row(a).getAttribute('aria-checked'), 'true');
  await click(row(b));
  assert.deepEqual(asked('/api/game-sources/browse').map((x) => x.installation), [first.installation, second.installation]);
});

test('local ADB uses the selected boot for apps, files, estimate and import even without automatic sources', async () => {
  await importing();
  server.answer['GET /api/game-sources?target=0'] = [];
  await click(button('刷新'));
  const input = one('.import-port input');
  for (const value of ['0', '5037', '65536', '127.0.0.1:58526', '1e4']) {
    await type(input, value);
    await click(button('连接设备'));
    assert.equal(asked('/api/game-sources/adb').length, 0);
  }
  const id = 'a'.repeat(64);
  server.answer['POST /api/game-sources/adb'] = { kind: 'adb', index: 58526, installation: id, name: '127.0.0.1:58526', running: true };
  await type(input, '58526');
  await click(button('连接设备'));
  assert.deepEqual(asked('/api/game-sources/adb'), [{ port: 58526 }]);
  assert.equal(row('ADB · 127.0.0.1:58526').getAttribute('aria-checked'), 'true');
  assert.ok(tips().includes(T.imp.adbData));
  await click(button('刷新'));
  server.refuse['POST /api/game-sources/browse'] = { status: 422, code: 'not_ready', message: '读取权限不足' };
  await click(row('c.unnamed'));
  assert.equal(isOff(button('导入')), true);
  assert.equal(text('.fold .line-value'), '读取权限不足');
  delete server.refuse['POST /api/game-sources/browse'];
  await click(row('要导入的数据'));
  await click(button('导入'));
  for (const path of ['/api/game-sources/browse', '/api/game-sources/estimate', '/api/instances/0/import-game']) {
    assert.ok(asked(path).length, path);
    for (const b of asked(path)) assert.deepEqual([b.player, b.source, b.installation], ['adb', 58526, id]);
  }
});

test('editing the port clears the old ADB source and game selection even after refreshing', async () => {
  await importing();
  const input = one('.import-port input');
  server.answer['POST /api/game-sources/adb'] = { kind: 'adb', index: 58526, installation: 'a'.repeat(64), name: '127.0.0.1:58526' };
  await type(input, '58526');
  await click(button('连接设备'));
  await click(row('c.unnamed'));
  await type(input, '58527');
  await click(button('刷新'));
  assert.deepEqual(ticked(), []);
  assert.ok(!all('.is-pick').map(name).includes('ADB · 127.0.0.1:58526'));
  assert.equal(asked('/api/game-sources/browse/end').length, 1);
  await click(row('MuMu 12 · 主号'));
  assert.ok(!tips().includes(T.imp.adbData));
});

test('a completed ADB import reports skipped files', async () => {
  await importing();
  await job(0, 'import-game', { state: 'done', target: 'adb-58526 a.game', result: [{ package: 'a.game', skipped_files: 2 }] });
  assert.deepEqual(notice(), ['warn', T.imp.ok, T.imp.skipped + '\n' + T.imp.okNote]);
});

test('local ADB reports a failed probe and never falls back to a vendor instance', async () => {
  await importing();
  server.refuse['POST /api/game-sources/adb'] = { status: 422, code: 'not_ready', message: '请允许调试' };
  await type(one('.import-port input'), '58526');
  await click(button('连接设备'));
  assert.deepEqual(notice(), ['err', T.imp.connectFailed, '请允许调试']);
  assert.deepEqual(asked('/api/game-sources/browse'), []);
  assert.deepEqual(ticked(), []);
});

test('another source, or leaving: the one before is let go; no source, and one that cannot be read', async () => {
  await importing();
  await click(row('MuMu 12 · 主号'));
  assert.deepEqual(asked('/api/game-sources/browse')[0], { player: 'mumu', source: 0, installation: 'm', target: 0, names: true });
  assert.deepEqual([picks().map(name), picks().map(note)], [['同名', '同名', 'c.unnamed', 'd.legacy'], ['a.game', 'b.game', '', '']]);
  server.refuse['POST /api/game-sources/browse'] = { status: 504, code: 'timeout', message: '等待超时' };
  await click(row('实例 1'));
  assert.deepEqual(asked('/api/game-sources/browse/end'), [{ player: 'mumu', source: 0, installation: 'm' }]);
  assert.deepEqual([notice(), foot()], [['err', '无法读取应用列表', '等待超时'], undefined]);
  delete server.refuse['POST /api/game-sources/browse'];
  await click(button('重试'));
  assert.deepEqual([picks().map(name), picks().map(note)], [['A'], ['安装包和数据 4 GB']]);
  await go(0, '');
  assert.equal(asked('/api/game-sources/browse/end').length, 2);
  server.answer['GET /api/game-sources?target=0'] = [];
  await go(0, 'import');
  assert.equal(tips()[0], T.imp.noFrom);
  server.refuse['GET /api/game-sources?target=0'] = { status: 422, code: 'unsupported', message: '需要 Windows' };
  await click(button('刷新'));
  assert.deepEqual(notice(), ['err', '无法读取导入来源', '需要 Windows']);
});

test('a ticked game brings its files folder; a folder covers what is in it', async () => {
  await importing();
  await click(row('MuMu 12 · 主号'));
  assert.equal(isOff(button('导入')), true);
  let answer;
  hold = (path) => path.endsWith('/browse') && new Promise((r) => { answer = r; });
  await click(row('c.unnamed'));
  assert.equal(isOff(button('导入')), true, 'its folders are not known yet');
  answer();
  hold = null;
  await settle();
  const data = () => text('.fold .line-value');
  assert.deepEqual([data(), estimates(), foot(), isOff(button('导入'))], ['游戏资源（files）', [[{ package: 'c.unnamed', data: ['files'] }]], '5.5 GB，约需 7 分钟', false]);
  await click(row('要导入的数据'));
  await click(all('.is-unfold')[0]);
  await click(all('.is-unfold').find((x) => x.title === '展开「Unity」'));
  const state = (...names) => names.map((x) => [branch(x).getAttribute('aria-checked'), isOff(branch(x))]);
  assert.deepEqual(state('游戏资源（files）', 'Unity', 'save.dat', 'assets.bin', 'files-extra'), [['true', false], ['true', true], ['true', true], ['true', true], ['false', false]]);
  await click(branch('Unity'));
  assert.equal(estimates().length, 1, 'covered: nothing to change');
  await click(branch('游戏资源（files）'));
  assert.deepEqual([data(), state('Unity', 'save.dat'), estimates().at(-1)], ['不导入', [['false', false], ['false', false]], [{ package: 'c.unnamed', data: [] }]]);
  await click(branch('Unity'));
  assert.deepEqual([data(), state('assets.bin'), estimates().at(-1)[0].data], ['files/Unity', [['true', true]], ['files/Unity']]);
  await click(branch('游戏资源（files）'));
  assert.deepEqual(estimates().at(-1)[0].data, ['files']);
  await click(picks()[1]);
  assert.deepEqual(estimates().at(-1).map((g) => g.package), ['b.game', 'c.unnamed']);
});

test('folders that cannot be read, or are not there yet, keep 导入 off', async () => {
  await importing();
  await click(row('MuMu 12 · 主号'));
  const data = () => text('.fold .line-value');
  server.refuse['POST /api/game-sources/browse'] = 'x';
  await click(row('c.unnamed'));
  assert.deepEqual([data(), isOff(button('导入')), estimates()], ['无法读取文件夹', true, []]);
  delete server.refuse['POST /api/game-sources/browse'];
  await click(row('要导入的数据')); // opened: read once more
  assert.deepEqual([data(), isOff(button('导入')), estimates()], ['游戏资源（files）', false, [[{ package: 'c.unnamed', data: ['files'] }]]]);
  await click(row('c.unnamed'));
  // off and on again while the folders are on their way: one request, and both wait for it
  let answer;
  hold = (path) => path.endsWith('/browse') && new Promise((r) => { answer = r; });
  server.sent.length = 0;
  await click(row('d.legacy'));
  await click(row('d.legacy'));
  await click(row('d.legacy'));
  assert.equal(isOff(button('导入')), true);
  hold = null;
  answer();
  await settle();
  assert.deepEqual([asked('/api/game-sources/browse').length, isOff(button('导入')), estimates().at(-1)], [1, false, [{ package: 'd.legacy', data: ['files'] }]]);
});

test('重试 that is refused at once: what failed is still there to be tried again', async () => {
  await importing();
  await click(row('实例 1'));
  await click(row('A'));
  await click(button('导入'));
  const [id] = S.jobs.keys();
  S.jobs.set(id, { ...S.jobs.get(id), state: 'failed', result: [{ package: 'a.game', name: 'A', error: '哈希不一致' }] });
  await change(0, {});
  const failed = ['err', '导入失败', 'A：哈希不一致'];
  assert.deepEqual(notice(), failed);
  server.refuse['POST /api/instances/0/import-game'] = '实例正忙';
  await click(button('重试'));
  assert.deepEqual([notice(), !!button('重试')], [failed, true]);
  delete server.refuse['POST /api/instances/0/import-game'];
  server.sent.length = 0;
  await click(button('重试'));
  assert.deepEqual(posts(), [['/api/instances/0/import-game', { player: 'modavd', source: 1, games: [{ package: 'a.game', overwrite: false, data: [] }] }]]);
  S.jobs.delete([...S.jobs.keys()].at(-1)); // the one that was taken: of the failed one nothing is shown again
  await change(0, {});
  assert.equal(notice(), null);
});

test('the time belongs to the last tick, and one that does not come holds nothing back', async () => {
  await importing();
  await click(row('实例 1'));
  const waiting = [];
  server.answer['POST /api/game-sources/estimate'] = (b) => new Promise((r) => waiting.push([b, r]));
  await click(row('A'));
  assert.deepEqual([foot(), waiting[0][0].games, isOff(button('导入'))], ['正在计算大小', [{ package: 'a.game', apk_bytes: 2 ** 30, resource_bytes: 3 * 2 ** 30 }], false]);
  await click(row('A'));
  assert.deepEqual([foot(), isOff(button('导入'))], ['', true]);
  waiting[0][1]({ seconds: 60, bytes: 1 });
  await settle();
  assert.equal(foot(), '', 'late');
  server.refuse['POST /api/game-sources/estimate'] = 'x';
  await click(row('A'));
  assert.deepEqual([foot(), said(), isOff(button('导入'))], ['', '', false]);
});

test('no room on the drive: how much is needed, and 导入 is off', async () => {
  await importing({ data_space: { host_bytes: 1, host_free_bytes: 3 * 2 ** 30 } });
  await click(row('实例 1'));
  await click(row('A'));
  assert.deepEqual([notice(), isOff(button('导入'))], [['err', '磁盘空间不足', '需要 5.5 GB，X 盘仅剩 3 GB。请清理 X 盘后重试。'], true]);
});

test('importing: how far, canceled in its place, and there again after leaving; then what came of it', async () => {
  await importing();
  await click(row('实例 1'));
  await click(row('A'));
  await click(button('覆盖已安装的游戏'));
  server.sent.length = 0;
  await click(button('导入'));
  assert.deepEqual(posts(), [['/api/instances/0/import-game', { player: 'modavd', source: 1, games: [{ package: 'a.game', overwrite: true, data: [] }] }]], 'the import has the source now: it is not let go');
  const [id] = S.jobs.keys();
  const now = (more) => { S.jobs.set(id, { ...S.jobs.get(id), ...more }); return change(0, {}); };
  await now({ progress: { step: 'copy', done: 560, total: 1000, remaining: 9 } });
  await go(0, '');
  await go(0, 'import');
  assert.deepEqual([text('.task-head b'), text('.task-line'), tips()[0], foot()], ['正在从「实例 1」导入', '复制游戏数据剩余约 9 秒56%', T.imp.bg, undefined]);
  await click(button('取消'));
  assert.match(posts().at(-1)[0], /\/cancel$/);
  await now({ state: 'done', result: [{ package: 'a.game' }] });
  assert.deepEqual([notice(), !!button('重试')], [['ok', '游戏已导入', T.imp.okNote], false]);
  await click(button('打开游戏'));
  assert.deepEqual(posts().at(-1), ['/api/instances/0/launch', { app: 'a.game' }]);
  await click(button('导入其他游戏'));
  assert.deepEqual([notice(), ticked(), lines('.is-pick').length], [null, [], 5]);
  await go(0, '');
  await go(0, 'import');
  assert.equal(notice(), null, 'seen');
});

test('some failed: why, and only those are tried again; what differs has to be allowed first', async () => {
  await importing();
  await click(row('MuMu 12 · 主号'));
  await click(picks()[0]);
  await click(row('c.unnamed'));
  await click(button('导入'));
  const [id] = S.jobs.keys();
  S.jobs.set(id, { ...S.jobs.get(id), state: 'failed', result: [{ package: 'a.game' }], error: { code: 'already_exists', message: '目标已有不同的 c.unnamed 安装包' } });
  await change(0, {});
  assert.deepEqual(notice(), ['warn', '已导入 1 个，1 个失败', T.imp.differs]);
  server.sent.length = 0;
  await click(button('覆盖已安装的游戏'));
  await click(button('重试'));
  assert.deepEqual(posts(), [['/api/instances/0/import-game', { player: 'mumu', source: 0, installation: 'm', games: [{ package: 'c.unnamed', overwrite: true, data: ['files'] }] }]]);
  S.jobs.clear();
  await job(0, 'import-game', { state: 'failed', target: 'mumu-0 a.game+files', error: { code: 'not_ready', message: '目标实例未就绪' } });
  assert.deepEqual([notice().slice(0, 2), !!button('重试'), !!button('覆盖已安装的游戏')], [['err', '导入失败'], false, false], 'sent from another window: nothing to repeat it with');
  await job(0, 'import-game', { state: 'done', result: [{ package: 'a.game', name: 'A', error: '哈希不一致', retry: 'safe' }, { package: 'b.game', skipped_files: 2 }] });
  assert.deepEqual(notice(), ['warn', '已导入 1 个，1 个失败', 'A：哈希不一致']);
  S.jobs.clear();
  await job(0, 'import-game', { state: 'done', target: 'mumu-0 a.game+files/My Own Folder', result: [{ package: 'a.game', name: 'A' }] });
  assert.equal(notice()[1], T.imp.ok, 'the spaces are in the name of a folder');
});

test('the hint about Android 14 leads to the page of the new instance', async () => {
  await show(next(0, ON), inst(1));
  S.list.engines = [{ kind: 'next' }];
  server.answer['POST /api/classic-migration-hint'] = { show: true };
  void maybeShowClassicHint(S.list.instances[1], (i) => openPane({ id: i, page: 'import' }));
  await settle();
  await click(button('导入游戏', document.body.querySelector('dialog')));
  assert.deepEqual([paneAt().id, paneAt().page], [0, 'import']);
});

// ---- 应用代理
const VIEW = { index: 0, enabled: true, server: 'socks5://10.0.2.2:7890', apps: ['com.example.one', 'com.gone.app'], applied: '', notes: [], mark: null };
const PKGS = [{ package: 'com.example.one', name: '' }, { package: 'com.example.two', name: '示例二' }, { package: 'com.google.android.gms', name: 'Google Play 服务', system: true }];
const puts = () => server.sent.filter(([m]) => m === 'PUT').map(([, , b]) => b);
const proxied = async (make, state, view = {}) => {
  const v = { ...VIEW, ...view };
  const summary = { enabled: v.enabled, server: v.server, apps: v.apps.length };
  server.answer['GET /api/instances/0/proxy'] = v;
  server.answer['GET /api/instances/0/packages'] = { packages: PKGS };
  await show(make(0, { ...state, app_proxy: summary }));
  await has(0, APPS);
  await go(0, 'proxy');
  server.sent.length = 0;
};
const ok = { index: 0, tone: 'ok', text: '已生效' };

test('how it does, in one line', async () => {
  for (const [state, view, want] of [
    [ON, { mark: ok }, ['ok', '2 个应用正在使用代理']],
    [OFF, {}, ['idle', '已选择 2 个应用，开机后使用代理']],
    [OFF, { enabled: false }, ['idle', '未开启，所有应用直接联网']],
    [OFF, { apps: [] }, ['warn', '未选择应用', '请在下方选择需要使用代理的应用']],
    [ON, { mark: { index: 0, tone: 'err', text: 'x', unreachable: true } }, ['err', '无法连接代理', '2 个应用当前无法联网，请检查代理是否正在运行']],
    [ON, { mark: { index: 0, tone: 'err', text: '规则未生效，名单中的应用正在直接联网' } }, ['err', '应用代理未正常工作', '规则未生效，名单中的应用正在直接联网']],
    [ON, { mark: { index: 0, tone: 'info', text: 'x' } }, ['idle', '已选择 2 个应用', '下次开机后生效']],
    [ON, { enabled: false, mark: { index: 0, tone: 'info', text: 'x' } }, ['idle', '未开启，所有应用直接联网', '下次开机后生效']],
  ]) {
    await proxied(next, state, view);
    assert.deepEqual(notice(), want);
    await go(0, '');
  }
  await proxied(next, ON, { mark: { index: 0, tone: 'err', text: 'x', unreachable: true } });
  server.answer['GET /api/instances/0/proxy'] = { ...VIEW, mark: ok };
  await click(button('重试'));
  assert.deepEqual(notice(), ['ok', '2 个应用正在使用代理']);
});

test('the changes wait, also while the page is left, and are saved together; the address is written as people know it', async () => {
  await proxied(next, ON, { mark: ok });
  const address = () => all('.input')[0];
  assert.deepEqual([address().value, foot()], ['socks5://127.0.0.1:7890', undefined]);
  assert.deepEqual([lines('.is-pick'), notes('.is-pick'), ticked()], [['示例一', '示例二', 'Google Play 服务', 'com.gone.app'], ['com.example.one', 'com.example.two', 'com.google.android.gms', '未安装，安装后使用代理'], ['示例一', 'com.gone.app']]);
  await click(row('示例二'));
  assert.equal(foot(), '1 项修改尚未保存，保存后下次开机生效');
  await type(address(), 'socks5://127.0.0.1:7897');
  await click(button('使用代理'));
  assert.equal(foot(), '3 项修改尚未保存，保存后下次开机生效');
  await click(button('使用代理'));
  await click(row('com.gone.app'));
  await go(0, '');
  assert.equal(row('应用代理').classList.contains('is-dirty'), true);
  await go(0, 'proxy');
  assert.deepEqual([address().value, ticked(), lines('.is-pick').includes('com.gone.app')], ['socks5://127.0.0.1:7897', ['示例一', '示例二'], true]);
  server.answer['PUT /api/instances/0/proxy'] = (b) => ({ ...VIEW, ...b, applied: 'next_boot', mark: { index: 0, tone: 'info', text: 'x' } });
  await click(button('保存'));
  assert.deepEqual(puts(), [{ server: 'socks5://10.0.2.2:7897', apps: ['com.example.one', 'com.example.two'] }]);
  assert.deepEqual([foot() ?? null, said(), S.list.instances[0].app_proxy], [null, '已保存，下次开机后生效', { enabled: true, server: 'socks5://10.0.2.2:7897', apps: 2 }]);
  // back to what is saved is no change, whatever the order
  await click(row('示例一'));
  await click(row('示例一'));
  assert.equal(foot(), undefined);
  await click(row('示例一'));
  await click(button('不保存'));
  assert.deepEqual([ticked(), draftOf(0, 'proxy')], [['示例一', '示例二'], {}]);
});

test('when it is there: at once on Android 14 while it runs, at the next start otherwise', async () => {
  for (const [make, state, applied, before, after] of [
    [inst, ON, 'now', '1 项修改尚未保存，保存后立即生效', '已保存并生效'],
    [inst, OFF, 'next_boot', '1 项修改尚未保存', '已保存，开机后生效'],
    [inst, { ...ON, status: 'starting' }, 'booting', '1 项修改尚未保存', '已保存，开机后生效'],
    [next, ON, 'next_boot', '1 项修改尚未保存，保存后下次开机生效', '已保存，下次开机后生效'],
    [next, OFF, 'next_boot', '1 项修改尚未保存', '已保存'],
  ]) {
    await p.reset();
    await show();
    await proxied(make, state);
    await click(row('示例二'));
    server.answer['PUT /api/instances/0/proxy'] = (b) => ({ ...VIEW, ...b, applied });
    assert.equal(foot(), before);
    await click(button('保存'));
    assert.equal(said(), after);
  }
  server.answer['PUT /api/instances/0/proxy'] = (b) => ({ ...VIEW, ...b, applied: 'failed', error: '安卓系统无法授予按应用代理所需的权限' });
  await click(row('示例二'));
  await click(button('保存'));
  assert.match(said(), /已保存，但未生效｜安卓系统无法授予按应用代理所需的权限/);
});

test('the address: tested, taken from the system, wrong or not there', async () => {
  await proxied(inst, OFF);
  const address = all('.input')[0];
  const line = () => { const x = all('.tip').find((q) => q.textContent.includes('代理') && q !== all('.tip').at(-1)); return [x.className, x.textContent]; };
  const probe = 'POST /api/proxy/probe';
  server.answer[probe] = { server: 'socks5://10.0.2.2:7890', kind: 'socks5', udp: 'ok', notes: [] };
  await click(button('测试连接'));
  assert.deepEqual([posts(), line()], [[['/api/proxy/probe', { server: 'socks5://10.0.2.2:7890' }]], ['tip is-ok', '代理可用，支持 UDP']]);
  server.answer[probe] = { server: 'http://10.0.2.2:7891', kind: 'http', udp: 'unsupported', notes: [] };
  await type(address, 'socks5://127.0.0.1:7891');
  await click(button('测试连接'));
  assert.deepEqual([address.value, line()], ['http://127.0.0.1:7891', ['tip is-warn', T.proxy.noUdp]], 'the kind that answers there');
  server.refuse[probe] = { status: 400, code: 'invalid_argument', message: 'x' };
  await type(address, 'abc');
  await key(address, 'Enter');
  assert.deepEqual([line(), address.getAttribute('aria-invalid')], [['tip is-err', T.proxy.addrBad], 'true']);
  server.refuse[probe] = { status: 502, code: 'proxy_unavailable', message: 'x' };
  await click(button('测试连接'));
  assert.deepEqual(line(), ['tip is-err', T.proxy.testBad]);
  server.refuse['GET /api/proxy/suggest'] = { status: 502, code: 'proxy_unavailable', message: 'x' };
  await click(button('使用系统代理'));
  assert.deepEqual([line(), address.value], [['tip is-err', T.proxy.noSys], 'abc']);
  server.refuse = {};
  server.answer['GET /api/proxy/suggest'] = { server: 'socks5://10.0.2.2:1080', notes: [] };
  server.answer[probe] = { server: 'socks5://10.0.2.2:1080', kind: 'socks5', udp: 'ok', notes: [] };
  await click(button('使用系统代理'));
  assert.deepEqual([address.value, line()[1]], ['socks5://127.0.0.1:1080', '代理可用，支持 UDP']);
  // the server refuses the address when it is saved: said at the address, and the change is still there
  server.refuse['PUT /api/instances/0/proxy'] = { status: 400, code: 'invalid_argument', message: 'x' };
  await click(button('保存'));
  assert.deepEqual([line()[1], foot(), p.focused() === address], [T.proxy.addrBad, '1 项修改尚未保存', true]);
});

test('a package that is typed: added and ticked, or what is wrong with it; no more than 64', async () => {
  await proxied(inst, OFF, { apps: [] });
  const input = all('.input')[1];
  assert.equal(isOff(button('添加')), true);
  await type(input, 'nodots');
  await key(input, 'Enter');
  assert.deepEqual([tips().includes(T.app.pkgBad), ticked()], [true, []]);
  await type(input, 'com.new.game');
  assert.equal(tips().includes(T.app.pkgBad), false);
  await click(button('添加'));
  assert.deepEqual([ticked(), input.value, one('.hint') != null], [['com.new.game'], '', true]);
  await click(button('选择'));
  assert.deepEqual([ticked(), text('.hint')], [['Google Play 服务', 'com.new.game'], undefined]);
  await click(row('com.new.game'));
  assert.equal(lines('.is-pick').includes('com.new.game'), true, 'to be ticked again');
  await p.reset();
  await show();
  await proxied(inst, OFF, { apps: Array.from({ length: 64 }, (_, k) => 'com.many.a' + k) });
  await click(row('示例一'));
  assert.deepEqual([tips().includes('最多可以添加 64 个应用'), foot()], [true, undefined]);
});

test('the apps cannot be listed, the setting cannot be read, or it is changed elsewhere', async () => {
  await proxied(inst, ON, { mark: ok });
  await go(0, '');
  server.refuse['GET /api/instances/0/packages'] = { status: 502, code: 'internal', message: 'x' };
  await go(0, 'proxy');
  assert.deepEqual([tips().includes(T.proxy.noList), lines('.is-pick')], [true, ['示例一', '示例二', 'com.gone.app']]);
  server.answer['GET /api/instances/0/proxy'] = { ...VIEW, enabled: false };
  await change(0, { app_proxy: { enabled: false, server: VIEW.server, apps: 2 } });
  assert.equal(notice()[1], '未开启，所有应用直接联网');
  await go(0, '');
  server.refuse['GET /api/instances/0/proxy'] = { status: 500, code: 'internal', message: '读不出', advice: '请重试' };
  await go(0, 'proxy');
  assert.deepEqual([notice(), lines()], [['err', '读不出', '请重试'], []]);
  server.refuse = {};
  await click(button('重试'));
  assert.equal(lines('.is-pick').length, 4);
});

test('an instance that never had a setting is not read again with every list; while it is read, 保存 is off', async () => {
  const none = { ...VIEW, enabled: false, server: '', apps: [] };
  server.answer['GET /api/instances/0/proxy'] = none;
  server.answer['GET /api/instances/0/packages'] = { packages: PKGS };
  await show(next(0, ON));
  await go(0, 'proxy');
  server.sent.length = 0;
  await change(0, { app_proxy: null });
  await change(0, { app_proxy: null });
  assert.equal(server.sent.some(([, x]) => x === '/api/instances/0/proxy'), false);
  await click(button('使用代理'));
  assert.equal(isOff(button('保存')), false);
  // set from the command line: it is read, and the button says that it has to wait
  let answer;
  hold = (path) => path.endsWith('/proxy') && new Promise((r) => { answer = r; });
  await change(0, { app_proxy: { enabled: false, server: 'socks5://10.0.2.2:2', apps: 0 } });
  assert.equal(isOff(button('保存')), true);
  hold = null;
  answer();
  await settle();
  assert.equal(isOff(button('保存')), false);
});

test('a proxy that asks for a password: said, whether the test passes or not', async () => {
  await proxied(inst, OFF);
  const address = all('.input')[0];
  const lines = () => tips().filter((x) => [T.proxy.good, T.proxy.testBad, T.proxy.noSys, T.proxy.auth, T.proxy.addrTip].includes(x));
  const probe = 'POST /api/proxy/probe';
  const wants = { status: 502, code: 'proxy_unavailable', message: 'x', details: { reason: 'proxy_auth' } };
  server.answer['GET /api/proxy/suggest'] = { server: 'socks5://10.0.2.2:1080', notes: [], auth_dropped: true };
  server.answer[probe] = { server: 'socks5://10.0.2.2:1080', kind: 'socks5', udp: 'ok', notes: [] };
  await click(button('使用系统代理'));
  assert.deepEqual(lines(), ['代理可用，支持 UDP', '不支持需要账号密码的代理']);
  await click(button('测试连接'));
  assert.deepEqual(lines(), ['代理可用，支持 UDP', '不支持需要账号密码的代理'], 'still the address of the system');
  server.refuse[probe] = { status: 502, code: 'proxy_unavailable', message: 'x' };
  await click(button('测试连接'));
  assert.deepEqual(lines(), [T.proxy.testBad, T.proxy.auth]);
  server.refuse[probe] = wants;
  await click(button('测试连接'));
  assert.deepEqual(lines(), [T.proxy.auth], 'once');
  server.refuse = {};
  await type(address, 'socks5://127.0.0.1:7891');
  await click(button('测试连接'));
  assert.deepEqual(lines(), ['代理可用，支持 UDP'], 'another address');
  server.refuse[probe] = wants;
  await click(button('测试连接'));
  assert.deepEqual(lines(), [T.proxy.auth], 'typed by hand');
  server.refuse = { 'GET /api/proxy/suggest': wants };
  await click(button('使用系统代理'));
  assert.deepEqual(lines(), [T.proxy.auth]);
});

test('no page where there is nothing to it', async () => {
  await show(inst(0, { engine_caps: { ...p.NEXT, app_proxy: false } }));
  assert.equal(openPane({ id: 0, page: 'proxy' }), false);
  S.list.game_import_supported = false;
  assert.equal(openPane({ id: 0, page: 'import' }), false);
  assert.equal(openPane({ id: 0, page: 'apps' }), true);
});

test('the mark on the card leads to the page', async () => {
  await proxied(inst, ON, { mark: ok });
  await go(0, '');
  await click(allCards().find((c) => c.i === 0).pmark);
  assert.equal(paneAt().page, 'proxy');
});
