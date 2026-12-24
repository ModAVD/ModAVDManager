// node --test scripts/test_pane_system.mjs: the pages of the system of an instance: 应用 root 权限, KernelSU, Play 商店,
// OpenGL ES 版本 and 执行桥. The page around them: pane_stub.mjs.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import * as p from './pane_stub.mjs';

const { T, S, server, host, openPane, paneAt, show, change, job, inst, next, ON, OFF, all, one, text, button, isOff, click, posts, said, settle, fire, focused } = p;
const { systemRows, startOrRestore } = await import('../internal/ui/web/js/inst-rows.js');

const KSU = { ready: { install_supported: true, ready: true }, download: { install_supported: true, ready: false, download_available: true }, none: { install_supported: true, ready: false, download_available: false } };
const roots = (kernelsu = KSU.ready, store = true) => { S.components = { kernelsu, play_store: { ready: store } }; server.answer['GET /api/components'] = S.components; };
beforeEach(async () => { await p.reset(); roots(); });

const go = async (page, ...instances) => { await show(...instances); assert.equal(openPane({ id: 0, page }), true); await settle(); };
// the lines that say how things are: tone, title and text
const notices = () => all('.notice').map((x) => [/is-(\w+)/.exec(x.className)[1], text('b', x), text('span', x) || '']);
const words = () => all('.btn').map((x) => x.textContent);
const ask = () => { const x = one('.ask'); return x && [text('p', x), all('.btn', x).map((b) => b.textContent)]; };
const tips = () => all('.tip').map((x) => x.textContent);
const answer = (word) => click(button(word, one('.ask')));
const failed = (kind, error, more) => job(0, kind, { state: 'failed', error, ...more });
const busyPage = () => [text('.task b'), all('.notice').length, all('.ask').length, words()];

test('each page is only there where the instance has it', async () => {
  await show(inst(0), next(1));
  assert.deepEqual(['root', 'ksu', 'play', 'gles', 'bridge'].map((page) => [0, 1].map((id) => openPane({ id, page }))), [[false, true], [true, false], [true, false], [true, false], [false, false]]);
  await change(0, { bridge_recovery: true });
  assert.equal(openPane({ id: 0, page: 'bridge' }), true);
  await click(one('.pane-back'));
  assert.deepEqual(all('.is-entry').map((x) => x.getAttribute('data-page')).filter(Boolean).slice(-5), ['ksu', 'play', 'gles', 'bridge', 'info']);
  await click(one('[data-page="gles"]'));
  assert.deepEqual([paneAt().page, text('h2 span')], ['gles', 'OpenGL ES 版本']);
});

// ---- 应用 root 权限
const root = (state, more) => next(0, { next_app_root: state, ...more });
test('root: turned on at once, with what that means above the switch', async () => {
  await go('root', root({ enabled: false }));
  assert.deepEqual([notices(), ask()], [[['idle', '应用无法获取 root 权限', ''], ['warn', '获得 root 权限的应用可以读取和修改此实例中的全部数据', '']], null]);
  await click(one('.switch'));
  assert.deepEqual(posts(), [['/api/instances/0/app-root', { enabled: true }]]);
  assert.deepEqual(busyPage(), ['更改应用 root 权限', 0, 0, []]);
  S.jobs.clear();
  await change(0, { next_app_root: { enabled: true } });
  await job(0, 'app-root', { state: 'done', result: { enabled: true } });
  assert.deepEqual(notices(), [['ok', '应用可以申请 root 权限', '请在实例的 KernelSU 应用中选择要授权的应用']]);
  assert.equal(text('.line-later'), '下次开机后生效', 'the app comes with the next start');
  await change(0, { ...ON, started_at_ms: 5 });
  assert.equal(!!one('.line-later'), false);
});

test('root: taking it back asks first, and says whether it restarts', async () => {
  await go('root', root({ enabled: true }, ON));
  await click(one('.switch'));
  assert.deepEqual([ask(), posts()], [['将收回已授予的全部 root 权限，并重启此实例，约需几分钟。请先保存游戏进度。', ['取消', '收回并重启']], []]);
  await answer('取消');
  assert.deepEqual([ask(), focused() === one('.switch')], [null, true]);
  await change(0, OFF);
  await click(one('.switch'));
  assert.deepEqual(ask(), ['将收回已授予的全部 root 权限', ['取消', '收回']]);
  await answer('收回');
  assert.deepEqual(posts(), [['/api/instances/0/app-root', { enabled: false }]]);
});

test('root: the KernelSU app is looked for while the instance runs', async () => {
  for (const [there, word] of [[true, '已安装'], [false, '未安装'], [null, '无法确认']]) {
    server.answer['GET /api/instances/0/app-root'] = { manager_installed: there };
    await go('root', root({ enabled: true }, { ...ON, started_at_ms: 1 }));
    assert.equal(text('.line-value'), word);
    host.querySelector('.pane-x').handlers[0].fn();
  }
  server.sent.length = 0;
  await go('root', root({ enabled: true }));
  assert.deepEqual([!!one('.line-value'), server.sent.filter(([, path]) => path.endsWith('app-root'))], [false, []]);
});

test('root: what cannot be changed says why, and a taking back that did not finish can be done again', async () => {
  await go('root', root({ blocked: true }));
  assert.match(notices()[0][2], /next_kernelsu/);
  assert.equal(isOff(one('.switch')), true);
  await click(one('.switch'));
  await change(0, { next_app_root: { unreadable: true, enabled: true } });
  assert.deepEqual([notices(), !!one('.switch')], [[['warn', T.root.unread, '']], false]);
  await change(0, { next_app_root: { settings_invalid: true } });
  assert.deepEqual(notices(), [['warn', T.root.wrong, T.root.fix]]);
  await change(0, { next_app_root: { settings_invalid: true, cleanup_pending: true } });
  assert.deepEqual([notices(), words()], [[['warn', T.root.wrongLeft, T.root.fix]], []]);
  await change(0, { next_app_root: { cleanup_pending: true }, ...ON });
  assert.deepEqual([notices()[0], !!one('.switch'), words()], [['warn', 'root 权限尚未收回', '将在下次开机时收回'], false, ['收回 root 权限']]);
  assert.deepEqual(posts(), []);
  await click(button('收回 root 权限'));
  await answer('收回并重启');
  assert.deepEqual(posts(), [['/api/instances/0/app-root', { enabled: false }]]);
});

test('root: without KernelSU nothing is said to work, to restart or to happen at the next start', async () => {
  const rowNote = () => systemRows(S.list.instances[0]).find((x) => x.key === 'root').note;
  // the boot that runs has no KernelSU: it can still be turned off, with no restart to announce
  await go('root', root({ enabled: true, blocked: true, boot_blocked: true }, ON));
  assert.deepEqual([notices()[0], isOff(one('.switch')), rowNote()], [['warn', T.root.off, T.root.blocked], false, T.menu.ksu]);
  await click(one('.switch'));
  assert.deepEqual(ask(), [T.root.askOff, [T.part.cancel, T.root.yesOff]]);
  await answer(T.part.cancel);
  // modavd.toml says off by now, the boot that runs has KernelSU: it does restart
  await change(0, { next_app_root: { enabled: true, blocked: true } });
  assert.deepEqual(notices()[0], ['warn', T.root.on, T.root.blocked]);
  await click(one('.switch'));
  assert.deepEqual(ask(), [T.root.askOn, [T.part.cancel, T.root.yesOn]]);
  await answer(T.part.cancel);
  // off, and the next boot without it
  await change(0, OFF);
  assert.deepEqual(notices()[0], ['warn', T.root.off, T.root.blocked]);
  await change(0, { next_app_root: { cleanup_pending: true, blocked: true, boot_blocked: true }, ...ON });
  assert.deepEqual([notices()[0], rowNote()], [['warn', T.root.left, T.root.blocked], T.menu.ksu]);
  await click(button(T.root.again));
  assert.deepEqual(ask(), [T.root.askOff, [T.part.cancel, T.root.yesOff]]);
});

// ---- KernelSU
test('KernelSU: one that is off is started for it at once, one that runs is asked about', async () => {
  await go('ksu', inst(0));
  assert.deepEqual([notices().map((x) => x[1]), words(), tips()], [['未启用', T.ksu.warn], ['启用'], ['需要重启 2 次，约需几分钟']]);
  await click(button('启用'));
  assert.deepEqual(posts(), [['/api/instances/0/ksu-install', {}]]);
  assert.deepEqual([busyPage(), tips()], [['启用 KernelSU', 0, 0, []], ['完成后，此实例会恢复到之前的运行状态']]);
  S.jobs.clear();
  server.sent.length = 0;
  await change(0, ON);
  await click(button('启用'));
  assert.deepEqual([posts(), ask()], [[], ['需要先关机，再重启 2 次，约需几分钟。请先保存游戏进度。', ['取消', '关机并启用']]]);
  await answer('关机并启用');
  assert.deepEqual(posts(), [['/api/instances/0/ksu-install', {}]]);
});

test('KernelSU: without its files the way leads to 组件; without a source there is nothing to turn on', async () => {
  roots(KSU.download);
  await go('ksu', inst(0));
  assert.deepEqual([notices()[0], words()], [['idle', '未启用', '未下载 KernelSU 组件'], ['前往「组件」下载']]);
  roots(KSU.none);
  await change(0, { kernelsu_partial: true });
  assert.deepEqual([notices(), words()], [[['idle', '未启用', '']], ['停用 KernelSU']]);
});

test('KernelSU: turning it on failed: it is as before, and can be tried again', async () => {
  await go('ksu', inst(0));
  await failed('ksu-install', { message: '第 2 次重启后安卓系统未能启动', advice: '请重试', details: { kernelsu_restored: 'true' } });
  assert.deepEqual([notices()[0], !!button('启用')], [['err', '启用失败', '已恢复到启用前的状态，数据不受影响\n第 2 次重启后安卓系统未能启动\n请重试'], false]);
  await click(button('重试'));
  assert.deepEqual(posts(), [['/api/instances/0/ksu-install', {}]]);
  S.jobs.clear();
  await failed('ksu-install', { message: 'x', details: { kernelsu_recovery_error: 'y' } });
  assert.doesNotMatch(notices()[0][2], /已恢复/, 'going back did not work either');
  await failed('ksu-install', { message: '实例正忙' });
  assert.match(notices()[0][2], /^实例正忙/, 'it ended where it was: not said to be as before');
  await click(button('关闭'));
  assert.deepEqual([notices()[0][1], !!button('启用')], ['未启用', true]);
});

const MODS = [{ id: 'rezygisk', name: 'ReZygisk', version: 'v1', author: 'P' }, { id: 'other' }];
test('KernelSU: the modules are read from the running instance, and one is taken out', async () => {
  server.answer['GET /api/instances/0/ksu-modules'] = { modules: MODS };
  await go('ksu', inst(0, { kernelsu: true, kernelsu_data: true }));
  assert.equal(tips()[0], '开机后才能查看已安装的模块');
  await change(0, { ...ON, started_at_ms: 1 });
  assert.deepEqual([all('.mods .line-name').map((x) => x.textContent), tips()], [['ReZygiskv1 · P', 'other'], [T.ksu.modTip]]);
  await click(button('卸载 ReZygisk'));
  assert.deepEqual(ask(), ['卸载后需要重启 1 次，约需几分钟。请先保存游戏进度。', ['取消', '卸载并重启']]);
  server.answer['POST /api/instances/0/ksu-modules/remove'] = { id: 'm', index: 0, kind: 'ksu-module-remove', state: 'running', created_at: '2030-01-01T00:00:00Z' };
  await answer('卸载并重启');
  assert.deepEqual(posts(), [['/api/instances/0/ksu-modules/remove', { id: 'rezygisk' }]]);
  assert.deepEqual([!!one('.mods'), text('.task b')], [false, '卸载模块']);
  server.answer['GET /api/instances/0/ksu-modules'] = { modules: [] };
  S.jobs.clear();
  await change(0, { started_at_ms: 2 });
  assert.equal(tips()[0], '暂无模块');
  server.refuse['GET /api/instances/0/ksu-modules'] = 'x';
  await change(0, { started_at_ms: 3 });
  assert.deepEqual([tips()[0], !!button('重试')], ['无法读取已安装的模块', true]);
  delete server.refuse['GET /api/instances/0/ksu-modules'];
  await click(button('重试'));
  assert.equal(tips()[0], '暂无模块');
});

test('KernelSU: module files are chosen, asked about by their number, and sent together', async () => {
  await go('ksu', inst(0, { kernelsu: true }));
  const input = host.querySelector('input');
  input.click = () => { input.files = [new File(['a'], 'a.zip'), new File(['b'], 'b.zip')]; fire(input, 'change'); };
  await click(button('安装模块…'));
  assert.deepEqual(ask(), ['将安装 2 个模块。将在后台开机完成操作，然后自动关机，约需几分钟。', ['取消', '安装']]);
  await change(0, ON);
  assert.deepEqual(ask(), ['将安装 2 个模块，需要重启 1 次，约需几分钟。请先保存游戏进度。', ['取消', '安装并重启']]);
  const sent = [];
  const { fetch } = globalThis;
  globalThis.fetch = async (path, init) => { sent.push([path, init.body.getAll('file').map((f) => f.name)]); return { ok: true, status: 202, headers: { get: () => 'application/json' }, json: async () => ({ id: 'm', index: 0, kind: 'ksu-module-install', state: 'running', created_at: '2030-01-01T00:00:00Z' }) }; };
  try { await answer('安装并重启'); } finally { globalThis.fetch = fetch; }
  assert.deepEqual([sent, text('.task b')], [[['/api/instances/0/ksu-modules/install', ['a.zip', 'b.zip']]], '安装模块']);
});

test('KernelSU: turning it off keeps its data unless that is ticked, and only a restart is announced that comes', async () => {
  const off = () => click(button('停用 KernelSU'));
  await go('ksu', inst(0, { kernelsu: true, kernelsu_data: true }));
  await off();
  assert.deepEqual(ask(), ['停用后，应用和数据会保留', ['取消', '停用']]);
  const box = one('.ask input');
  box.checked = true;
  fire(box, 'change');
  await settle();
  assert.match(ask()[0], /后台开机/);
  await answer('停用');
  assert.deepEqual(posts(), [['/api/instances/0/ksu-uninstall', { purge: true }]]);
  S.jobs.clear();
  server.sent.length = 0;
  await change(0, { ...ON, kernelsu_data: false });
  await off();
  assert.deepEqual([ask()[0], !!one('.ask .checkbox')], ['停用后需要重启 1 次，约需几分钟，应用和数据会保留。请先保存游戏进度。', false]);
  await answer('停用');
  assert.deepEqual(posts(), [['/api/instances/0/ksu-uninstall', { purge: false }]]);
});

test('KernelSU: what it left behind after it was turned off can be deleted', async () => {
  await go('ksu', inst(0, { kernelsu_partial: true, kernelsu_data: true }));
  assert.deepEqual([notices()[0], words()], [['idle', '未启用', '此实例中仍保留 KernelSU 应用和授权记录'], ['启用', '删除保留的数据']]);
  assert.equal(systemRows(S.list.instances[0]).find((x) => x.key === 'ksu').value, '未启用');
  await click(button('删除保留的数据'));
  assert.match(ask()[0], /无法恢复。将在后台开机/);
  await answer('删除');
  assert.deepEqual(posts(), [['/api/instances/0/ksu-uninstall', { purge: true }]]);
});

// ---- Play 商店
test('Play Store: put in, asked about by whether the instance runs', async () => {
  await go('play', inst(0));
  assert.deepEqual([notices(), words()], [[['idle', '未安装', '']], ['安装']]);
  await click(button('安装'));
  assert.deepEqual(ask(), ['将在后台开机完成操作，然后自动关机，约需几分钟', ['取消', '安装']]);
  await change(0, ON);
  assert.match(ask()[0], /期间无法使用此实例。请先保存游戏进度/);
  await answer('安装');
  assert.deepEqual([posts(), busyPage()], [[['/api/instances/0/playstore-install', {}]], ['安装 Play 商店', 0, 0, []]]);
});

test('Play Store: without its files, or the bridge, there is no 安装 but what is missing', async () => {
  roots(KSU.ready, false);
  await go('play', inst(0));
  assert.deepEqual([notices()[0][2], words()], ['未下载 Play 商店组件', ['前往「组件」下载']]);
  S.list.engines = [{ kind: 'next' }]; // here they are not offered for download any more
  await change(0, {});
  assert.deepEqual([notices()[0][2], words()], ['未导入 Play 商店组件', ['前往「组件」导入']]);
  roots();
  await change(0, { bridge: 'off' });
  assert.deepEqual([notices()[0][2], words()], [T.bridge.first, []]);
  await change(0, { play_store: true });
  assert.deepEqual(words(), ['卸载', '开机'], 'taking it out needs neither');
});

test('Play Store: files the server misses are looked for again, nothing else is said', async () => {
  await go('play', inst(0));
  const { fetch } = globalThis;
  globalThis.fetch = async (path, init) => (init.method === 'POST' ? { ok: false, status: 422, headers: { get: () => 'application/json' }, json: async () => ({ error: { code: 'not_ready', message: 'x', details: { reason: 'playstore_files_missing' } } }) } : fetch(path, init));
  server.answer['GET /api/components'] = { play_store: { ready: false } };
  try { await click(button('安装')); await answer('安装'); } finally { globalThis.fetch = fetch; }
  assert.deepEqual([notices()[0][2], said()], ['未下载 Play 商店组件', '']);
});

test('Play Store: half of it: again, or out', async () => {
  await go('play', inst(0, { play_store_partial: true }));
  assert.deepEqual([notices(), words()], [[['warn', '安装不完整', '请重新安装或卸载']], ['重新安装', '卸载']]);
  await click(button('重新安装'));
  assert.deepEqual(ask()[1], ['取消', '重新安装']);
  await answer('取消');
  assert.equal(focused().textContent, '重新安装');
  await click(button('卸载'));
  assert.match(ask()[0], /依赖它们的应用可能无法使用。将在后台开机/);
  await answer('卸载');
  assert.deepEqual(posts(), [['/api/instances/0/playstore-uninstall', {}]]);
});

test('Play Store: the number to register: read from the running instance, copied, and the page opened', async () => {
  const copied = [];
  Object.defineProperty(globalThis, 'navigator', { value: { clipboard: { writeText: async (x) => { copied.push(x); } } }, configurable: true });
  server.answer['GET /api/instances/0/playstore-gsfid'] = { decimal: '388', hex: '35d' };
  await go('play', inst(0, { play_store: true }));
  assert.deepEqual([!!one('.ways'), text('p', one('.gate'))], [false, '开机后才能获取设备编号']);
  await change(0, ON);
  await click(button('复制'));
  assert.deepEqual([copied, all('dd').map((x) => x.textContent), !!button('已复制')], [['388'], ['388', '35d'], true]);
  await click(button('复制十六进制编号'));
  assert.equal(copied.at(-1), '35d');
  await click(button('打开'));
  assert.deepEqual(posts(), [['/api/open', { what: 'uncertified' }]]);
  assert.match(said(), /已在浏览器中打开登记页面/);
});

test('Play Store: an instance that has no number yet says to wait', async () => {
  await go('play', inst(0, { play_store: true, ...ON }));
  const { fetch } = globalThis;
  globalThis.fetch = async () => ({ ok: false, status: 422, headers: { get: () => 'application/json' }, json: async () => ({ error: { code: 'not_ready', message: 'x', details: { reason: 'no_gsf_id' } } }) });
  try { await click(button('复制')); } finally { globalThis.fetch = fetch; }
  assert.deepEqual([tips()[0], said(), !!one('.ids')], [T.gsf.none, '', false]);
});

// ---- OpenGL ES 版本
test('OpenGL ES: there and back, each asked about', async () => {
  await go('gles', inst(0, ON));
  assert.deepEqual([notices(), tips(), words()], [[['idle', '当前版本 3.1', '']], [T.gles.tip31], ['更改为 3.2']]);
  await click(button('更改为 3.2'));
  assert.deepEqual(ask(), ['需要重启 1 次，约需几分钟。请先保存游戏进度。', ['取消', '更改为 3.2']]);
  await answer('更改为 3.2');
  assert.deepEqual([posts(), busyPage()[0]], [[['/api/instances/0/gles32-on', {}]], '更改 OpenGL ES 版本']);
  S.jobs.clear();
  server.sent.length = 0;
  await change(0, { ...OFF, gles32: true });
  assert.deepEqual([notices(), tips()], [[['ok', '当前版本 3.2', '']], []]);
  await change(0, { play_store: true });
  assert.deepEqual(tips(), [T.gles.tip32]);
  await click(button('恢复为 3.1'));
  assert.deepEqual(ask(), ['将在后台开机完成更改，然后自动关机，约需几分钟', ['取消', '恢复为 3.1']]);
  await answer('恢复为 3.1');
  assert.deepEqual(posts(), [['/api/instances/0/gles32-off', {}]]);
});

test('OpenGL ES: 3.2 needs the bridge; a failure says why where it was asked', async () => {
  await go('gles', inst(0, { bridge: 'off' }));
  assert.deepEqual([notices()[0][2], words()], [T.bridge.first, []]);
  await change(0, { bridge: 'installed' });
  await failed('gles32-on', { message: '版本对不上', advice: '请重试' });
  assert.deepEqual(notices()[0], ['err', '操作失败', '版本对不上\n请重试']);
});

// ---- 执行桥
test('bridge, Android 14: an update that failed is put back, once the instance is off', async () => {
  await go('bridge', inst(0, { bridge_recovery: true, ...ON }));
  assert.deepEqual([notices()[0].slice(0, 2), text('p', one('.gate')), !!button('恢复并开机')], [['err', '更新失败，此实例无法开机'], '关机后才能恢复', false]);
  await change(0, OFF);
  assert.equal(!!one('.gate'), false);
  await click(button('恢复并开机'));
  assert.deepEqual(posts(), [['/api/instances/0/bridge-restore', {}]]);
  S.jobs.clear();
  await change(0, { bridge_retry: true });
  assert.deepEqual(notices()[0], ['err', '更新失败', T.bridge.badRetry]);
  await change(0, { bridge_recovery: false, bridge: 'off' });
  assert.deepEqual([notices(), tips(), words()], [[['idle', '已停用', '正在使用系统自带的版本']], [T.bridge.offTip], []]);
});

test('bridge, Android 17: turned off after a question', async () => {
  await go('bridge', next(0, { bridge: 'installed', ...ON }));
  assert.deepEqual([notices(), tips(), text('p', one('.gate'))], [[['ok', '已启用', '']], [T.bridge.tip], '关机后才能停用']);
  await change(0, OFF);
  await click(button('停用并开机'));
  assert.deepEqual([ask(), posts()], [['停用后，需要通过命令行才能重新安装', ['取消', '停用并开机']], []]);
  await answer('停用并开机');
  assert.deepEqual(posts(), [['/api/instances/0/bridge-restore', {}]]);
  S.jobs.clear();
  await change(0, { bridge: 'off' });
  assert.equal(notices()[0][1], '已停用', 'the page stays');
});

test('bridge: while the computer cannot start the instance, what is missing comes first', async () => {
  await go('bridge', inst(0, { bridge_recovery: true }));
  S.check = { ready: false };
  await change(0, {});
  assert.deepEqual([notices()[1], !!button('恢复并开机')], [['warn', '暂时无法开机，请在「组件」中查看原因', ''], false]);
});

test('bridge: the button of the card leads to the page, which asks', async () => {
  await show(inst(0, { bridge_recovery: true }), next(1, { bridge: 'installed', bridge_recovery: true }), inst(2, { bridge_recovery: true, bridge_retry: true }));
  startOrRestore(S.list.instances[0]);
  await settle();
  assert.deepEqual([paneAt(), focused().textContent, posts()], [{ kind: 'inst', id: 0, page: 'bridge' }, '恢复并开机', []]);
  startOrRestore(S.list.instances[1]);
  await settle();
  assert.deepEqual([paneAt().id, ask()[1], posts()], [1, ['取消', '停用并开机'], []]);
  startOrRestore(S.list.instances[2]);
  await settle();
  assert.deepEqual(posts(), [['/api/instances/2/start', {}]]);
});

// ---- all of them
test('while the instance starts or shuts down nothing can be done, and it says so; another task has the page', async () => {
  for (const [page, more] of [['ksu', {}], ['play', {}], ['gles', {}], ['root', null]]) {
    await go(page, more ? inst(0, { ...more, status: 'starting', running: true }) : root({ enabled: false }, { status: 'starting', running: true }));
    const main = one('.switch') || one('.is-wide');
    assert.deepEqual([page, isOff(main), main.title], [page, true, '开机或关机完成后可用']);
    await click(main);
    await job(0, 'disk-reclaim');
    assert.deepEqual([page, busyPage()], [page, ['释放空间', 0, 0, []]]);
    S.jobs.clear();
  }
  assert.deepEqual(posts(), []);
});

test('Escape takes the question back before it leaves the page', async () => {
  await go('gles', inst(0));
  await click(button('更改为 3.2'));
  await p.key(focused(), 'Escape');
  assert.deepEqual([ask(), paneAt().page, focused().textContent], [null, 'gles', '更改为 3.2']);
  await p.key(focused(), 'Escape');
  assert.equal(paneAt().page, '');
});
