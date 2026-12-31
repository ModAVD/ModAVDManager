// node --test scripts/test_notices.mjs: what there is to say and in which order (notices.js), and what is said when a task has
// ended (receipts.js). The real modules: none of them touches the page when it is loaded.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

globalThis.requestAnimationFrame = () => 0;
const { S } = await import('../internal/ui/web/js/store.js');
const { collect, isStale, tell, dropReceipt, holdReceipts, LEVEL } = await import('../internal/ui/web/js/notices.js');
const { receiptOf } = await import('../internal/ui/web/js/receipts.js');

const asked = []; // [what, ...arguments] of every button pressed
const does = new Proxy({}, { get: (_, what) => (...args) => asked.push([what, ...args]) });
let seq = 0;
const inst = (index, title, more = {}) => ({ index, name: 'mas_' + index, title, status: 'offline', running: false, initialized: true, busy: '', config: {}, ...more });
const online = (index, title, more = {}) => inst(index, title, { status: 'online', running: true, window: true, started_at: 'then', ...more });
const show = (...instances) => { S.list = { root: 'X:\\ModAVD', instances }; };
const job = (kind, index, more = {}) => {
  const j = { id: 'j' + ++seq, index, kind, state: 'running', created_at: new Date(Date.UTC(2026, 0, 1) + seq * 1000).toISOString(), ...more };
  S.jobs.set(j.id, j);
  return j;
};
const failed = (kind, index, error = {}) => job(kind, index, { state: 'failed', error });
const all = (now) => collect(does, now);
const says = (x) => [x.k, x.title, x.word + (x.tail || '')];
const press = (x, text) => {
  const a = [...x.acts, x.got].find((b) => b?.text === text);
  assert.ok(a, `${x.title}: ${text}`);
  asked.length = 0;
  a.run();
  return asked[0];
};

beforeEach(() => {
  for (let x; (x = all(Infinity).find((q) => q.key.startsWith('told'))); ) dropReceipt(Number(x.key.slice(4)));
  Object.assign(S, { jobs: new Map(), pending: {}, check: null, conn: 'open', lostAt: 0 });
  show();
});

test('nothing going on: nothing to say', () => {
  show(online(1, '主号'), inst(2, '小号'));
  assert.deepEqual(all(), []);
});

test('the order: what is wrong, a question, what can still be canceled, what is done, what is being done', () => {
  show(online(1, '主号', { software_renderer: true }), inst(2, '小号'), inst(3, '日常', { status: 'starting', boot_progress: 420 }), online(4, '备用'));
  failed('start', 2, { code: 'timeout', message: 'x' });
  job('stop', 4, { progress: { step: 'grace', done: 0, total: 1000 } });
  tell({ title: '已复制' });
  assert.deepEqual(all().map(says), [
    ['bad', '小号', '开机失败'], ['ask', '主号', '未使用显卡加速，游戏可能卡顿'], ['ask', '备用', '3 秒后关机'], ['done', '已复制', ''], ['busy', '日常', '启动安卓系统']]);
  assert.deepEqual(all().map((x) => x.level), [LEVEL.wrong, LEVEL.ask, LEVEL.now, LEVEL.done, LEVEL.doing]);
});

test('a failed start: with a known reason the way out first, without one the logs', () => {
  show(inst(1, '主号'), inst(2, '小号'));
  failed('start', 1, { code: 'insufficient_memory', message: 'emulator.exe …' });
  let [x] = all();
  assert.deepEqual([...says(x), x.acts.map((a) => a.text)], ['bad', '主号', '开机失败，内存不足', ['重新开机', '导出日志', '查看详情']]);
  assert.doesNotMatch(x.text, /emulator/); // the emulator's own words are in 问题反馈
  assert.deepEqual(press(x, '重新开机'), ['start', 1]);
  assert.deepEqual(press(x, '导出日志'), ['log', 1]);
  assert.deepEqual(press(x, '查看详情'), ['detail', 'j' + seq, undefined]);
  press(x, '知道了');
  assert.deepEqual(all(), []);

  failed('start', 2, { code: 'unheard_of', message: '原因', advice: '办法' });
  [x] = all();
  assert.deepEqual([x.text, x.acts.map((a) => a.text)], ['原因\n办法', ['导出日志', '重新开机', '查看详情']]);
  job('start', 2); // the next try answers it
  assert.deepEqual(all().map((q) => q.k), ['busy']);
});

test('a start that failed with the emulator still up is said as well, instead of 正在开机', () => {
  show(inst(1, '主号', { status: 'starting', running: true, boot_progress: 300 }), online(2, '小号'));
  failed('start', 1, { code: 'timeout', message: 'x', advice: '模拟器没有关' });
  failed('start', 2, { code: 'launch_failed', message: '未应用所选机型', advice: '再启动一次' });
  const [b, a] = all();
  assert.deepEqual([...says(a), a.acts.map((x) => x.text)], ['bad', '主号', '开机失败', ['重试', '导出日志', '查看详情']]);
  assert.match(a.text, /模拟器仍在运行/);
  assert.deepEqual([...says(b), b.text], ['bad', '小号', '开机未完成', '未应用所选机型\n再启动一次']);
  assert.equal(all().length, 2);
  assert.deepEqual(press(a, '重试'), ['start', 1]);
  job('stop', 1, { state: 'done' }); // it was shut down since
  show(inst(1, '主号'), online(2, '小号'));
  assert.deepEqual(all().map((x) => x.title), ['小号']);
});

test('started elsewhere since: the failure before that is over, also when that run has ended', () => {
  show(inst(1, '主号'));
  const j = failed('start', 1, { code: 'insufficient_memory' });
  j.finished_at = '2026-01-01T10:00:00+01:00';
  assert.equal(all().length, 1);
  show(inst(1, '主号', { status: 'starting', running: true, boot_progress: 300, started_at: '2026-01-01T09:59:58+01:00' })); // this is the run that failed
  assert.deepEqual(all().map(says), [['bad', '主号', '开机失败']]);
  show(inst(1, '主号', { status: 'starting', running: true, boot_progress: 300, started_at: '2026-01-01T10:05:00+01:00' }));
  assert.deepEqual(all().map(says), [['busy', '主号', '启动安卓系统']]);
  show(online(1, '主号', { started_at_ms: Date.parse('2026-01-01T10:05:00+01:00') }));
  assert.deepEqual(all(), []);
  show(inst(1, '主号'));
  assert.deepEqual(all(), []);
});

test('a number that is used again does not bring the failures of the instance that had it', () => {
  show(inst(3, '旧的', { status: 'online' }));
  failed('install', 3, { message: 'x' });
  assert.equal(all().length, 1);
  job('create', 3, { state: 'done' });
  show(inst(3, '全新的'));
  assert.deepEqual(all(), []);
  failed('install', 3, { message: 'x' });
  assert.deepEqual(all().map((x) => x.title), ['全新的：安装 APK']);
  job('clone', 1, { state: 'done', result: { instance: { index: 3 } } });
  assert.deepEqual(all(), []);
});

test('a full drive is said for a creation and a start as well', () => {
  const full = { message: '写不进 config.ini', details: { reason: 'disk_full', volume: 'E:' } };
  S.list = { root: 'E:\\ModAVD', instances: [inst(1, '主号'), inst(2, '新的', { status: 'create_failed' })] };
  failed('start', 1, full);
  failed('create', 2, full);
  assert.deepEqual(all().map((x) => [x.title, x.text.slice(0, 11), x.acts.map((a) => a.text)]), [
    ['新的', 'E 盘空间已用尽，操作', ['查看占用', '继续新建', '导出日志', '删除']], ['主号', 'E 盘空间已用尽，操作', ['查看占用', '重新开机', '查看详情']]]);
});

test('of one slot only the last receipt stays', () => {
  tell({ title: '「主号」已移到第 2 位', slot: 'layout' });
  tell({ title: '已复制' });
  tell({ title: '「主号」已移到第 1 位', slot: 'layout' });
  assert.deepEqual(all().map((x) => x.title), ['「主号」已移到第 1 位', '已复制']);
});

test('知道了 on storage is for this time: once there is room again, the next time is said', () => {
  const space = (index, state) => inst(index, '主号' + index, { data_space: { state, free_bytes: 2 ** 30, host_free_bytes: 2 ** 32 } });
  show(space(1, 'low'), space(2, 'host_low'));
  for (const x of all()) press(x, '知道了');
  assert.deepEqual(all(), []);
  show(inst(1, '主号1'), inst(2, '主号2')); // not known: nothing changes
  assert.deepEqual(all(), []);
  show(space(1, 'low'), space(2, 'host_low'));
  assert.deepEqual(all(), []);
  show(space(1, ''), space(2, ''));
  assert.deepEqual(all(), []);
  show(space(1, 'low'), space(2, 'host_low'));
  assert.equal(all().length, 2);
});

test('what is only told has no check mark', () => {
  tell({ tone: 'info', title: '已停止等待' });
  tell({ tone: 'warn', title: '正在导出其他日志' });
  tell({ title: '已复制' });
  assert.deepEqual(all().map((x) => [x.title, x.k, x.icon]), [['已复制', 'done', 'check'], ['正在导出其他日志', 'ask', 'alert'], ['已停止等待', 'info', 'info']]);
});

test('why a start failed: what is known in words, the emulator that quit without its log, everything else as the server says it', () => {
  const why = (error, more) => { S.jobs.clear(); show(inst(1, '主号', more)); failed('start', 1, error); return all()[0].text; };
  const denied = { code: 'launch_failed', message: 'ModAVD 实例 1 启动失败：Windows 拒绝了创建虚拟机（emulator.exe 退出码 1）', advice: '先退出带反作弊的游戏', details: { reason: 'hypervisor_access_denied' } };
  assert.match(why(denied), /^Windows 拒绝启动虚拟机/);
  assert.match(why({ ...denied, code: 'timeout' }, { status: 'starting', running: true }), /^Windows 拒绝启动虚拟机/);
  assert.match(why({ code: 'launch_failed', message: 'ModAVD 实例 1 的模拟器启动后意外退出，没能识别原因', output: 'emulator.exe 退出码 1\na | b' }), /^模拟器启动后意外退出/);
  assert.match(why({ code: 'launch_failed', message: '实例 1 的模拟器已不在运行', output: 'pid 4321' }), /^模拟器启动后意外退出/);
  assert.equal(why({ code: 'launch_failed', message: 'Digitalis 未就绪：x', advice: '改用 Google 转译' }), 'Digitalis 未就绪：x\n改用 Google 转译');
  assert.equal(why({ code: 'launch_failed', message: 'KernelSU 初始化失败' }), 'KernelSU 初始化失败');
});

test('why another task failed, and the button for it', () => {
  S.list = { root: 'E:\\ModAVD', instances: [inst(1, '主号', { engine: 'next' })] };
  const got = (kind, error) => { S.jobs.clear(); failed(kind, 1, error); const [x] = all(); return [x.title, x.word, x.text.slice(0, 12), x.acts.map((a) => a.text)]; };
  const apk = (code) => got('install', { message: `安装 a.apk 失败：Failure [${code}: x]` });
  assert.equal(got('install', { message: '安装失败', output: 'Failure [INSTALL_FAILED_VERSION_DOWNGRADE]' })[2], '已安装更高的版本，无法安');
  got('install', { message: '安装失败', output: 'Failure [INSTALL_FAILED_OTHER]' });
  assert.doesNotMatch(all()[0].text, /INSTALL_FAILED_OTHER/);
  assert.deepEqual(apk('INSTALL_FAILED_UPDATE_INCOMPATIBLE'), ['主号：安装 APK', '安装失败', '安装包与已安装的版本来源', ['查看详情']]);
  assert.equal(apk('INSTALL_FAILED_VERSION_DOWNGRADE')[2], '已安装更高的版本，无法安');
  assert.equal(apk('INSTALL_PARSE_FAILED_NOT_APK')[2], '安装包不完整或已损坏。请');
  assert.equal(apk('INSTALL_FAILED_NO_MATCHING_ABIS')[2], '此应用不支持安卓 17，');
  assert.equal(apk('INSTALL_FAILED_INSUFFICIENT_STORAGE')[2], '此实例的存储容量不足。请');
  assert.deepEqual(apk('INSTALL_FAILED_OTHER')[3], ['导出日志', '查看详情']);
  assert.match(all()[0].text, /INSTALL_FAILED_OTHER: x\]\n请重试/);
  assert.deepEqual(got('import-game', { message: 'write E:\\a', details: { reason: 'disk_full', volume: 'E:' } }), ['主号：导入游戏', '操作失败', 'E 盘空间已用尽，操作已', ['查看占用', '查看详情']]);
  // the temporary folder is on another drive, or nobody can say which: 设置 shows nothing about it
  assert.deepEqual(got('app-root', { message: 'x', details: { reason: 'disk_full', volume: 'C:' } }).slice(2), ['C 盘空间已用尽，操作已', ['查看详情']]);
  assert.deepEqual(got('app-root', { message: 'x', details: { reason: 'disk_full' } }).slice(2), ['磁盘空间已用尽，操作已停', ['查看详情']]);
  assert.deepEqual(got('ksu-install', { message: 'x' })[3], ['导出日志', '查看详情']);
  assert.deepEqual(got('ksu-install', { message: 'x', advice: 'y' })[3], ['查看详情']);
  S.jobs.clear();
  failed('components', -1, { message: 'x' });
  assert.deepEqual([all()[0].word, all()[0].acts.map((a) => a.text), press(all()[0], '继续下载')], ['下载未完成', ['继续下载', '查看详情'], ['components', true]]);
  failed('collect-info', -1, { message: '无法写入问题包' });
  assert.deepEqual([all()[0].acts.map((a) => a.text), press(all()[0], '重试')], [['重试', '查看详情'], ['log']]);
  assert.match(all()[0].text, /^无法写入问题包\n请确认磁盘有剩余空间/);
});

test('the execution bridge of the new engine is turned off, not put back: the same in every sentence', () => {
  show(inst(1, '主号', { engine: 'next', bridge_recovery: true }));
  const [x] = all();
  assert.deepEqual([x.word, x.acts.map((a) => a.text)], ['无法开机', ['停用并开机']]);
  assert.match(x.text, /停用后即可开机/);
  job('bridge-restore', 1);
  assert.deepEqual(all().map((q) => [q.title, q.word]), [['主号：停用执行桥', '正在停用执行桥']]);
});

test('知道了 on a bridge that has to be put back is not for the next time it fails', () => {
  show(inst(1, '主号', { bridge_recovery: true }));
  press(all()[0], '知道了');
  assert.deepEqual(all(), []);
  failed('bridge-restore', 1, { message: 'x' });
  assert.deepEqual(all().map((x) => [x.word, x.acts.map((a) => a.text)]), [['无法开机', ['恢复并开机', '查看详情']]]);
});

test('of several tries only the latest counts', () => {
  show(inst(1, '主号'), inst(2, '新的', { status: 'create_failed' }));
  failed('start', 1);
  failed('start', 1);
  failed('create', 2);
  failed('resume', 2);
  assert.deepEqual(all().map((x) => [x.title, x.word]), [['新的', '新建未完成'], ['主号', '开机失败']]);
  press(all()[1], '知道了');
  assert.deepEqual(all().map((x) => x.title), ['新的'], 'the earlier failure does not come back');
  S.jobs.clear();
  failed('components', -1);
  failed('install', 1);
  job('components', -1, { state: 'done' });
  job('install', 1, { state: 'done' });
  show(inst(1, '主号'));
  assert.deepEqual(all(), []);
});

test('another APK is another thing, and a try that was canceled changes nothing', () => {
  show(online(1, '主号'));
  failed('install', 1, { message: 'a' }).target = 'a.apk';
  const b = job('install', 1, { target: 'b.apk' });
  assert.deepEqual(all().filter((x) => x.k === 'bad').length, 1, 'while b.apk is being installed');
  b.state = 'done';
  assert.equal(all().length, 1);
  const again = job('install', 1, { target: 'a.apk' });
  assert.equal(all().filter((x) => x.k === 'bad').length, 0, 'tried again');
  again.state = 'canceled';
  assert.equal(all().length, 1);
  job('install', 1, { target: 'a.apk', state: 'done' });
  assert.deepEqual(all(), []);
});

test('two instances of which only the request is on its way (an upload) are no group of anything', () => {
  show(online(1, '主号'), online(2, '小号'));
  S.pending = { 1: 'install', 2: 'install' };
  assert.deepEqual(all().filter((x) => x.k === 'busy').map((x) => x.verb), ['', '']);
  S.pending = {};
});

test('the bridge that has to be put back: 知道了 is for this time and this failure only', () => {
  const said = () => all().filter((x) => x.key.includes(':bridge')).map((x) => x.word);
  const broken = () => inst(1, '主号', { bridge_recovery: true });
  show(broken());
  assert.equal(said().length, 1);
  all()[0].got.run();
  assert.deepEqual(said(), []);
  failed('bridge-restore', 1, { message: 'x' });
  assert.equal(said().length, 1, 'putting it back did not work');
  all()[0].got.run();
  assert.deepEqual(said(), []);
  const old = [...S.jobs.values()].at(-1);
  S.jobs.set(old.id, { ...old, created_at: '2027-01-05T10:00:00Z' }); // the ids start over with the manager
  assert.equal(said().length, 1);
  S.jobs.clear();
  show(inst(1, '主号')); // it is as it was
  all();
  show(broken());
  assert.equal(said().length, 1, 'weeks later');
});

test('why a creation failed: a cause the server names, an emulator that quit without its log, else only that it can go on', () => {
  const why = (error) => { S.jobs.clear(); show(inst(3, '新号', { status: 'create_failed' })); failed('create', 3, error); return all()[0].text; };
  const driver = { code: 'launch_failed', message: 'ModAVD 实例 3 新建失败：显卡驱动太旧', advice: '用 modavd create --resume 3 重新初始化',
    details: { reason: 'graphics_driver_too_old', graphics_card: 'NVIDIA GeForce GTX 750 Ti', driver_current: '526.47', driver_required: '553.35' } };
  assert.match(why(driver), /^显卡驱动过旧（当前 526\.47），需要更新到 553\.35 或以上。.*GTX 750 Ti/);
  assert.match(why({ ...driver, details: { ...driver.details, driver_current: '', driver_required: 'Adrenalin 22.2.1' } }), /^显卡驱动过旧，需要更新到 Adrenalin 22\.2\.1 或以上。/);
  assert.match(why({ ...driver, details: { reason: 'graphics_card_too_old', graphics_card: 'Intel(R) UHD Graphics 630' } }), /^显卡 Intel\(R\) UHD Graphics 630 过旧，更新驱动也达不到要求。/);
  const quit = why({ code: 'launch_failed', message: 'ModAVD 实例 3 新建失败：ModAVD 实例 3 的模拟器启动后意外退出，没能识别原因', output: 'emulator.exe 退出码 1\na | b', advice: '用 modavd create --resume 3 重新初始化' });
  assert.match(quit, /^模拟器启动后意外退出。请继续新建/);
  assert.doesNotMatch(quit, /a \| b|modavd create/);
  assert.match(why({ code: 'internal', message: 'x' }), /可以继续新建/);
});

test('知道了 also holds after the manager was started again, when the task is gone', () => {
  const half = () => inst(3, '新号', { status: 'create_failed', creation_log: 'logs/a.log' });
  show(half());
  failed('create', 3, { message: 'x' });
  all()[0].got.run();
  S.jobs.clear();
  show(half());
  assert.deepEqual(all(), []);
  show(inst(1, '主号', { bridge_recovery: true }));
  failed('bridge-restore', 1, { message: 'x' });
  all()[0].got.run();
  S.jobs.clear();
  show(inst(1, '主号', { bridge_recovery: true }));
  assert.deepEqual(all(), []);
});

test('a drive that gets fuller is said again, once below 5 GB and once below 1 GB; with room again all of it is forgotten', () => {
  const left = (gb) => show(inst(1, '主号', { data_space: { state: gb < 20 ? 'host_low' : 'ok', host_free_bytes: gb * 2 ** 30 } }));
  const said = () => all().map((x) => x.key);
  left(19);
  assert.deepEqual(said(), ['drive']);
  all()[0].got.run();
  left(12);
  assert.deepEqual(said(), []);
  left(4);
  assert.deepEqual(said(), ['drive:5']);
  all()[0].got.run();
  left(8);
  assert.deepEqual(said(), [], 'a little better is no news');
  left(0.5);
  assert.deepEqual(said(), ['drive:1']);
  all()[0].got.run();
  left(3);
  assert.deepEqual(said(), []);
  left(50);
  all();
  left(19);
  assert.deepEqual(said(), ['drive']);
});

test('low space is remembered by drive, across folders, letter case and changes on the other drive', () => {
  const disk = (index, path, gb) => inst(index, '实例', { path, data_space: { state: gb < 20 ? 'host_low' : 'ok', host_free_bytes: gb * 2 ** 30 } });
  const left = (x, d) => show(disk(1, 'x:/ModAVD/avd', x), disk(2, 'D:/games', d), disk(3, 'd:/more', d));
  const said = () => all().map((x) => x.title);
  left(4, 4);
  assert.deepEqual(said(), ['X 盘仅剩 4 GB', 'D 盘仅剩 4 GB']);
  assert.equal(all()[0].key, 'drive:5');
  all()[0].got.run();
  assert.deepEqual(said(), ['D 盘仅剩 4 GB']);
  all()[0].got.run();
  left(4, 0.5);
  assert.deepEqual(said(), ['D 盘仅剩 0.5 GB']);
  all()[0].got.run();
  left(50, 4);
  assert.deepEqual(said(), []);
  left(4, 4);
  assert.deepEqual(said(), ['X 盘仅剩 4 GB']);
  all()[0].got.run();
  left(4, 50);
  assert.deepEqual(said(), []);
  left(4, 4);
  assert.deepEqual(said(), ['D 盘仅剩 4 GB']);
  left(50, 50);
  assert.deepEqual(said(), []);
});

test('paths without drive letters share the original disk warning', () => {
  const data_space = { state: 'host_low', host_free_bytes: 3 * 2 ** 30 };
  show(inst(1, '主号', { path: '/one', data_space }), inst(2, '小号', { path: '/two', data_space }));
  S.list.root = '/bundle';
  assert.deepEqual(all().map((x) => [x.key, x.title]), [['drive:5', '磁盘仅剩 3 GB']]);
});

test('a creation that got no instance, and creations waiting for their turn', () => {
  show(inst(1, '新的 1', { status: 'creating', creation: 'creating' }));
  job('create', 1, { progress: { step: 'boot', done: 400, total: 1000 } });
  const second = job('create', 2, { progress: { step: 'queued', done: 0, total: 1000 } });
  assert.deepEqual(all().map((x) => [x.title, x.word, x.verb]), [['新的 1', '首次开机', 'creating'], ['emu-2', '等待新建', 'creating']]);
  assert.deepEqual(press(all()[1], '取消'), ['cancelJob', second.id]);
  second.state = 'failed';
  second.error = { code: 'precheck_failed', message: '磁盘空间不足', advice: '清理磁盘' };
  const x = all()[0];
  assert.deepEqual([...says(x), x.text, x.acts.map((a) => a.text)], ['bad', 'emu-2', '新建失败', '磁盘空间不足\n清理磁盘', ['查看详情']]);
});

test('failures of an instance that is gone, or of a list not read yet, are not guessed at', () => {
  failed('start', 7);
  failed('install', 7);
  assert.deepEqual(all(), []);
  S.info = { root: { root: S.list.root } };
  S.list = null;
  failed('collect-info', -1, { message: 'x' });
  assert.deepEqual(all().map((x) => x.title), ['导出日志']);
  S.info = null;
});

test('a creation that was not finished stays until it is resumed or deleted', () => {
  show(inst(3, '新的', { status: 'create_failed', creation_error: '超时' }));
  const [x] = all();
  assert.deepEqual([...says(x), x.acts.map((a) => a.text)], ['bad', '新的', '新建未完成', ['继续新建', '导出日志', '删除']]);
  assert.deepEqual(press(x, '继续新建'), ['resume', 3]);
  assert.deepEqual(press(x, '删除'), ['remove', 3]);
  failed('create', 3, { code: 'insufficient_memory' });
  assert.match(all()[0].text, /内存不足/);
  show(inst(3, '新的'));
  assert.deepEqual(all(), []);
});

test('another task that failed says which one, with the reason of the server', () => {
  show(online(1, '主号'));
  failed('clone', 1, { message: '读取失败' });
  failed('collect-info', -1, { message: '写不进去', advice: '清理磁盘' });
  assert.deepEqual(all().map((x) => [...says(x), x.text]), [['bad', '导出日志', '操作失败', '写不进去\n清理磁盘'], ['bad', '主号：复制实例', '操作失败', '读取失败\n请重试；如果仍然失败，可以导出日志并反馈问题']]);
});

test('an instance of the early preview, and one whose bridge has to be put back', () => {
  show(inst(1, '预览', { legacy_next_image: true }), inst(2, '小号', { bridge_recovery: true }));
  const [old, bridge] = all();
  assert.deepEqual([...says(old), old.acts.map((a) => a.text)], ['bad', '预览', '版本过旧，无法开机', ['打开文件夹', '新建实例', '删除']]);
  assert.deepEqual([...says(bridge), bridge.acts.map((a) => a.text)], ['bad', '小号', '无法开机', ['恢复并开机']]);
  assert.deepEqual(press(bridge, '恢复并开机'), ['start', 2]);
  failed('bridge-restore', 2, { message: 'x' });
  assert.equal(all().length, 2); // one thing about one instance, not two
  assert.deepEqual(all()[1].acts.map((a) => a.text), ['恢复并开机', '查看详情']);
  for (const x of all()) press(x, '知道了');
  assert.deepEqual(all().map((x) => x.title), []);
});

test('storage: a full drive is said once, an instance of its own size by itself', () => {
  const drive = { data_space: { state: 'host_low', host_free_bytes: 6.4 * 2 ** 30, message: '宿主盘 …', advice: '…' } };
  const own = (config) => ({ config, data_space: { state: 'low', free_bytes: 1.82 * 2 ** 30, message: '数据盘 …', advice: 'modavd set …' } });
  show(inst(1, '主号', drive), inst(2, '小号', drive), inst(3, '日常', own({ data_disk_mode: 'manual', data_partition_gb: 48 })));
  const [x, y] = all();
  assert.deepEqual([x.title, x.text, x.acts.map((a) => a.text)], ['X 盘仅剩 6.4 GB', 'X 盘空间用尽后，实例将无法保存数据。请及时清理 X 盘。', ['查看占用']]);
  assert.deepEqual(says(y), ['ask', '日常', '存储容量仅剩 1.8 GB']);
  assert.match(y.text, /提高容量上限/);
  assert.equal(all().length, 2);
  press(x, '知道了');
  press(y, '知道了');
  assert.deepEqual(all(), []);
  S.list = { root: '/home/me/ModAVD', instances: [inst(4, '主号', drive), inst(5, '小号', own({ data_disk_mode: 'auto', data_partition_gb: 64 })), inst(6, '日常', own({ data_partition_gb: 512 }))] };
  assert.deepEqual(all().map((q) => [q.title, q.text]), [['小号', '下次开机时会自动扩大存储容量'], ['日常', '存储容量用尽后，应用将无法保存数据。请删除不用的应用和游戏。']]);
});

test('an instance that stopped answering, unless it is being shut down', () => {
  const now = Date.now();
  const stuck = online(1, '主号', { busy: 'stopping', closing_itself: true });
  show(stuck);
  // a closed window looks the same for some seconds
  assert.deepEqual(all(now).map(says), [['busy', '主号', '正在关机']]);
  assert.deepEqual(all(now + 11000).map((q) => q.k), ['busy']);
  const later = now + 13000;
  const [x, ...more] = all(later);
  assert.deepEqual(more, [], 'not 正在关机 as well');
  assert.deepEqual([...says(x), x.acts.map((a) => a.text)], ['ask', '主号', '可能无响应', ['继续等待', '强制关机']]);
  assert.deepEqual(press(x, '强制关机'), ['force', 1]);
  press(x, '继续等待');
  assert.deepEqual(all(later).map((q) => q.k), ['busy']);
  show(online(1, '主号')); // it answers again
  assert.deepEqual(all(later), []);
  show({ ...stuck, started_at: 'later' }); // another run of it is another matter, and has its own time
  assert.deepEqual(all(later).map((q) => q.k), ['busy']);
  assert.deepEqual(all(later + 13000).map((q) => q.k), ['ask']);
  job('stop', 1);
  assert.deepEqual(all(later + 30000).map((q) => q.k), ['busy']);
});

test('it cannot be shut down by force: only waiting is offered', () => {
  const now = Date.now();
  show(online(1, '主号', { busy: 'stopping', closing_itself: true, started_at: 'mac', engine: 'next', engine_caps: { known: true, force_stop: false } }));
  all(now);
  const [x] = all(now + 13000);
  assert.deepEqual([x.acts.map((a) => a.text), x.text], [['继续等待'], '安卓系统已停止响应，可以继续等待']);
});

test('logs and folders are offered only where the manager can export and open them', () => {
  show(inst(1, '主号'), inst(2, '旧的', { legacy_next_image: true }));
  failed('start', 1, { code: 'launch_failed', message: 'emulator.exe 退出' });
  const seen = () => all().map((x) => [x.acts.map((a) => a.text), x.text.includes('导出日志')]);
  const before = [[['导出日志', '重新开机', '查看详情'], true], [['打开文件夹', '新建实例', '删除'], false]];
  assert.deepEqual(seen(), before);
  S.list.capabilities = { reports: true, open_folders: true };
  assert.deepEqual(seen(), before);
  S.list.capabilities = { reports: false, open_folders: false };
  assert.deepEqual(seen(), [[['重新开机', '查看详情'], false], [['新建实例', '删除'], false]]);
});

test('software rendering is news only where the driver is to blame', () => {
  const soft = (more) => online(1, '主号', { software_renderer: true, ...more });
  for (const [more, n] of [[{}, 1], [{ renderer_stale: true }, 0], [{ engine: 'next', gpu_mode: 'software' }, 0], [{ status: 'offline' }, 0]]) {
    show(soft(more));
    assert.equal(all().length, n, JSON.stringify(more));
  }
});

test('a start that ended because only adb does not reach Android says so, once', () => {
  const now = Date.now();
  const error = { code: 'timeout', message: '实例 1 的安卓已开机并在运行', advice: 'x', details: { reason: 'adb_unavailable' } };
  show(online(1, '主号', { started_at: 'now', adb_unavailable: true }));
  failed('start', 1, error);
  all(now);
  const [x, ...more] = all(now + 13000);
  assert.deepEqual(more, [], 'the same thing is not said twice');
  assert.deepEqual(says(x), ['bad', '主号', '开机未完成']);
  assert.match(x.text, /^安卓已开机，但管理器无法连接（ADB）.*请关机后重新开机/);
  press(x, '知道了');
  assert.deepEqual(all(now + 26000), [], 'nor after 知道了');
  show(inst(1, '主号')); // it is off by now
  S.jobs.clear();
  failed('start', 1, error);
  assert.match(all()[0].text, /^安卓已开机，但管理器无法连接（ADB）。请重新开机/);
  S.jobs.clear();
  show(inst(1, '主号', { status: 'create_failed' }));
  failed('create', 1, error);
  assert.match(all()[0].text, /^安卓已开机，但管理器无法连接（ADB）。请继续新建/);
});

test('Android runs but adb does not reach it: said once it lasts', () => {
  const now = Date.now();
  const cut = online(1, '主号', { adb_unavailable: true });
  show(cut);
  assert.deepEqual(all(now), []);
  assert.deepEqual(all(now + 11000), []);
  const later = now + 13000;
  const [x, ...more] = all(later);
  assert.deepEqual(more, []);
  assert.deepEqual(says(x), ['ask', '主号', '无法从管理器打开应用']);
  show(online(1, '主号')); // adb is back
  assert.deepEqual(all(later), []);
  show(cut);
  assert.deepEqual(all(later), [], 'the time begins anew');
  press(all(later + 13000)[0], '知道了');
  assert.deepEqual(all(later + 13000), []);
});

test('what keeps this computer from starting anything', () => {
  const item = (id) => ({ id, blocking: true, ok: false, reason: id + ' 不行', advice: '办法' });
  S.check = { ready: false, items: [item('components'), item('acceleration')], engine_checks: [{ kind: 'next', ready: false, missing: ['system-image'] }] };
  assert.deepEqual([...says(all()[0]), all()[0].acts[0].text], ['bad', '缺少组件', '无法新建和开机', '下载组件']);
  assert.deepEqual(press(all()[0], '下载组件'), ['components', true]);
  S.check.engine_checks = [{ kind: 'next', ready: false, missing: ['emulator'] }]; // it comes with ModAVD, not as a download
  assert.deepEqual([all()[0].title, all()[0].text, all()[0].acts[0].text], ['暂时无法开机', '模拟器文件不完整，请重新安装或更新 ModAVD', '查看帮助']);
  S.check = { ready: false, items: [item('acceleration')] };
  assert.deepEqual([...says(all()[0]), all()[0].acts[0].text], ['bad', '电脑的虚拟化功能未开启', '无法开机', '查看帮助']);
  S.check = { ready: false, items: [item('path')] };
  assert.deepEqual([all()[0].title, all()[0].text], ['暂时无法开机', 'path 不行\n办法']);
  S.check = { ready: true, items: [item('components')] };
  assert.deepEqual(all(), []);
});

test('no connection: nothing else is said meanwhile', () => {
  show(inst(1, '主号'));
  failed('start', 1);
  const now = Date.now();
  Object.assign(S, { conn: 'lost', lostAt: now - 3000 });
  assert.deepEqual([all(now).map(says), isStale(now)], [[['busy', '正在重新连接', '']], false]);
  S.lostAt = now - 11000;
  assert.deepEqual([all(now).map(says), isStale(now)], [[['bad', 'ModAVD 后台程序未响应', '']], true]);
  assert.deepEqual(press(all(now)[0], '重新连接'), ['relink']);
  S.conn = 'auth';
  assert.deepEqual([all(now).map(says), all(now)[0].acts, isStale(now)], [[['bad', '连接已断开', '请关闭窗口并重新打开 ModAVD']], [], true]);
});

test('what is being done: a start and a creation can be canceled, a shutdown cannot', () => {
  show(inst(1, '主号', { status: 'starting' }), inst(2, '新的', { status: 'creating' }), online(3, '小号'), inst(4, '日常'), online(5, '备用'));
  job('start', 1, { progress: { step: 'boot', done: 420, total: 1000 } });
  job('stop', 3, { progress: { step: 'stop', done: 0, total: 1000 } });
  const reclaim = job('disk-reclaim', 4, { progress: { step: 'reclaim_compact', done: 500, total: 1000 } });
  const games = job('import-game', 5, { progress: { step: 'copy', done: 100, total: 1000, remaining: 120 } });
  const export_ = job('collect-info', -1);
  const [start, create, stop, free, import_, info] = all();
  assert.deepEqual([start.title, start.word, start.progress.percent, start.verb], ['主号', '启动安卓系统', '42%', 'starting']);
  assert.deepEqual(press(start, '取消开机'), ['stop', 1]);
  assert.deepEqual(press(create, '取消新建'), ['cancelCreate', 2]);
  assert.deepEqual([stop.word, stop.acts], ['正在关机', []]);
  assert.deepEqual([free.title, free.word], ['日常：释放空间', '压缩存储文件']);
  assert.deepEqual(press(free, '取消'), ['cancelJob', reclaim.id]);
  assert.deepEqual([import_.title, import_.word, import_.progress.left], ['备用：导入游戏', '复制游戏数据', '剩余约 2 分钟']);
  assert.deepEqual(press(import_, '取消'), ['cancelJob', games.id]);
  assert.equal(info.title, '导出日志');
  assert.deepEqual(press(info, '取消'), ['cancelJob', export_.id]);
  job('update', -1, { progress: { step: 'extracting', done: 850, total: 1000 } });
  assert.deepEqual([all().at(-1).title, all().at(-1).word, all().at(-1).acts], ['更新 ModAVD', '解压', []]);
});

test('关机 can be taken back while the server still waits', () => {
  show(online(1, '主号'));
  const j = job('stop', 1, { progress: { step: 'grace', done: 0, total: 1000 } });
  const [x] = all();
  assert.deepEqual([...says(x), x.drain], ['ask', '主号', '3 秒后关机', true]);
  assert.deepEqual(press(x, '取消'), ['cancelJob', j.id]);
  S.jobs.clear();
  S.pending[1] = 'grace'; // just clicked, the server has not answered yet
  assert.deepEqual([all()[0].word, all()[0].acts], ['3 秒后关机', []]);
});

test('receipts: a few seconds, longer with something to click, longer still under the pointer; several starts become one', () => {
  const now = Date.now();
  tell({ title: '已复制' });
  assert.equal(all(now + 3000).length, 1);
  assert.equal(all(now + 3300).length, 0);

  tell({ kind: 'start', name: '主号', acts: [{ text: '查看画面', run: () => asked.push(['view']) }] });
  assert.deepEqual([all()[0].title, all()[0].icon], ['「主号」已开机', 'check']);
  tell({ kind: 'start', name: '小号' });
  tell({ kind: 'start', name: '小号' });
  assert.deepEqual(all().map((x) => [x.title, x.acts.length]), [['2 台均已开机', 0]]);
  holdReceipts(now + 3000);
  assert.equal(all(now + 4400).length, 1);

  tell({ title: '新的', acts: [{ text: '查看画面', run: () => asked.push(['view']) }] });
  assert.equal(all()[0].title, '新的', 'the newest first');
  assert.deepEqual(press(all()[0], '查看画面'), ['view']);
  assert.equal(all().length, 1, 'it is gone once it was used');

  tell({ tone: 'err', title: '失败' });
  assert.equal(all()[0].k, 'bad');
  press(all()[0], '知道了');
  assert.equal(all().length, 1);
});

// ---- receipts.js
const end = (kind, index, more) => receiptOf({ id: 'j1', kind, index, state: 'done', ...more }, does);
const brief = (r) => r && [r.tone, r.title || r.kind, r.text || '', (r.acts || []).map((a) => a.text)];

test('a start that went well, and what may be missing from it', () => {
  show(online(1, '主号'));
  assert.deepEqual(brief(end('start', 1)), ['ok', 'start', '', ['查看画面']]);
  assert.deepEqual(brief(end('start', 1, { result: { app: { ok: false, package: 'com.a', code: 'app_not_installed', message: '没有 com.a', advice: 'modavd install' } } })), ['warn', '「主号」已开机，应用未能打开', '此实例未安装「com.a」。请安装后重试。', ['查看详情']]);
  assert.deepEqual(brief(end('start', 1, { result: { app: { ok: false, package: 'com.a', code: 'timeout', message: 'x', advice: 'modavd shell' } } })).slice(2), ['「com.a」可能仍在启动，或正在等待授权、更新。请查看画面。', ['查看画面', '查看详情']]);
  assert.equal(end('start', 1, { result: { game: { end: 'else' }, app: { ok: false, package: 'com.a', code: 'launch_failed', message: 'am start' } } }).text, '「com.a」启动失败。请查看画面中的提示，或重新安装此应用。');
  assert.deepEqual(brief(end('start', 1, { result: { game: { window: 'drawn' }, app: { ok: true } } })), ['ok', '「主号」已打开游戏', '', ['查看画面']]);
  assert.equal(end('start', 1, { result: { game: { end: 'crash' }, app: { ok: true } } }).title, '「主号」的游戏已中断');
});

test('a warning of a start says itself; 系统设置 is only what the result marks as owed', () => {
  show(online(1, '主号'));
  const up = '「主号」已开机';
  const said = (more) => { const r = end('start', 1, more); return [r.tone, r.title, r.word || '', r.text]; };
  assert.deepEqual(said({ result: { warnings: ['客体日志采集没有就绪'] }, warnings: ['客体日志采集没有就绪'] }), ['warn', up, '', '客体日志采集没有就绪']);
  assert.deepEqual(said({ result: { warnings: ['a', 'b'] }, warnings: ['a'] }), ['warn', up, '有 2 条提示', 'a\nb']);
  assert.deepEqual(said({ result: { setup_pending: true, warnings: ['a', 'b'] } }), ['warn', up, '', '有 1 项系统设置未完成']);
  assert.deepEqual(said({ result: { setup_pending: true, language_pending: true } }), ['warn', up, '', '有 2 项系统设置未完成']);
  // the count is on the line, each of them below it
  tell(end('start', 1, { warnings: ['a', 'b'] }));
  assert.deepEqual([all()[0].title, all()[0].word, all()[0].text], [up, '有 2 条提示', 'a\nb']);
});

test('canceled and failed tasks', () => {
  show(inst(1, '主号'));
  assert.equal(end('start', 1, { state: 'failed' }), null); // the status line has it until it is looked at
  assert.equal(end('stop', 1, { state: 'canceled' }), null);
  assert.equal(end('start', 1, { state: 'canceled', error: { details: { reason: 'stopped' } } }), null);
  assert.deepEqual(brief(end('start', 1, { state: 'canceled', error: {} })), ['info', '已停止等待，「主号」将继续开机', '', []]);
  assert.deepEqual(brief(end('start', 1, { state: 'canceled', error: { message: '已取消更新', advice: '先恢复', details: { bridge_recovery: 'true' } } })), ['warn', '已取消更新', '先恢复', ['查看详情']]);
  // a copy or an import that left something behind says so; one that did not needs no word
  assert.equal(end('clone', 1, { state: 'canceled', error: { message: '已取消复制，没复制完的实例已删掉' } }), null);
  assert.deepEqual(brief(end('clone', 1, { state: 'canceled', error: { message: '已取消复制，但实例 2 的部分文件没有删掉', advice: 'modavd delete 2 --yes' } })), ['warn', '已取消复制，但实例 2 的部分文件没有删掉', 'modavd delete 2 --yes', ['查看详情']]);
  assert.equal(end('clone', 1, { state: 'canceled', error: { message: 'x', advice: 'y' } }).ms, 15000); // longer than usual: it is nowhere else but in the records
  assert.equal(end('import-game', 1, { state: 'canceled', error: { message: '已取消' }, result: [{ package: 'a' }] }), null);
  assert.equal(end('import-game', 1, { state: 'canceled', error: { message: '已取消' } }), null);
  assert.deepEqual(brief(end('import-game', 1, { state: 'canceled', error: { message: '已取消，b 没有搬完' }, result: [{ package: 'a' }, { package: 'b', incomplete: true }] })), ['warn', '已取消，b 没有搬完', '', ['查看详情']]);
});

test('a shutdown is worth a word only when it was not a normal one', () => {
  show(inst(1, '主号'));
  assert.equal(end('stop', 1, { result: { method: 'graceful' } }), null);
  assert.deepEqual(brief(end('stop', 1, { result: { method: 'force+terminate' } })), ['ok', '「主号」已强制关机', '', []]);
  assert.deepEqual(brief(end('stop', 1, { result: { method: 'sync_kill' } })), ['warn', '「主号」已强制关机', '安卓系统未能正常关机，数据已保存', ['查看详情']]);
  assert.deepEqual(brief(end('stop', 1, { result: { method: 'sync_kill', synced: true } }))[2], '安卓系统未能正常关机，数据已保存');
  assert.match(end('stop', 1, { result: { method: 'sync_kill', synced: false } }).text, /可能丢失/);
  assert.match(end('stop', 1, { result: { method: 'console_kill' } }).text, /可能丢失/);
  assert.deepEqual(brief(end('stop', 1, { result: { method: 'graceful', synced: true, system_crashed: true } })), ['warn', '「主号」已关机', '安卓系统在关机途中崩溃，最后的更改可能未保存', ['查看详情']]);
});

test('other tasks name the instance and what came of it', () => {
  show(online(1, '主号'), inst(2, '副本'));
  assert.deepEqual(brief(end('create', 2)), ['ok', 'create', '', ['开机']]);
  assert.equal(end('install', 1, { result: { package: 'com.example.app' } }).title, '已将「com.example.app」安装到「主号」');
  assert.equal(end('disk-reclaim', 1, { result: { compact: { freed_bytes: 3 * 2 ** 30 } } }).title, '「主号」已释放 3 GB');
  assert.equal(end('disk-compact', 1, { result: { skipped: true, freed_bytes: 0 } }).title, '「主号」暂无可释放的空间');
  assert.deepEqual(brief(end('clone', 1, { result: { instance: inst(2, '副本') } })), ['ok', '已复制为「副本」', '新实例与原实例会被识别为同一台设备，请勿同时登录同一账号', ['开机']]);
  assert.deepEqual(brief(end('import-game', 1, { result: [{ package: 'a' }, { package: 'b', error: 'x' }] })), ['warn', '已导入 1 个，1 个失败', '', ['查看详情']]);
  assert.equal(end('import-game', 1, { result: [{ package: 'a' }] }).tone, 'ok');
  assert.equal(end('import-game', 1, { result: [{ package: 'a', skipped_files: 2 }] }).tone, 'warn');
  assert.deepEqual(brief(end('collect-info', -1, { result: { zip_bytes: 5 * 2 ** 20 } })).slice(0, 2), ['ok', '日志已导出（5 MB）']);
  assert.equal(end('update', -1), null);
  assert.equal(end('app-root', 1, { result: { cleanup_pending: true } }).title, '「主号」将在下次开机时收回 root 权限');
  // without KernelSU the next start takes nothing back
  assert.deepEqual(brief(end('app-root', 1, { result: { cleanup_pending: true, blocked: true } })).slice(0, 3), ['warn', '「主号」的 root 权限尚未收回', '需要启用 KernelSU。请将 modavd.toml 中的 next_kernelsu 改为 on 或 auto，然后重新开机。']);
  for (const [kind, good, title, poor] of [
    ['ksu-install', { installed: true }, '「主号」已启用 KernelSU', { installed: false }],
    ['ksu-uninstall', { state: 'absent' }, '「主号」已停用 KernelSU', { state: 'absent', warnings: ['x'] }],
    ['playstore-install', { installed: true }, '「主号」已安装 Play 商店', { installed: false }],
    ['playstore-uninstall', { state: 'absent' }, '「主号」已卸载 Play 商店', { state: 'partial' }],
    ['gles32-on', { state: 'on' }, '「主号」的 OpenGL ES 版本已更改为 3.2', { state: 'off' }],
    ['gles32-off', { state: 'off' }, '「主号」的 OpenGL ES 版本已更改为 3.1', { state: 'on' }],
  ]) {
    assert.deepEqual([end(kind, 1, { result: good }).tone, end(kind, 1, { result: good }).title], ['ok', title], kind);
    assert.equal(end(kind, 1, { result: poor }).tone, 'warn', kind);
  }
});

test('an archive export or import stays cancelable in the status line and its receipt opens the same task', () => {
  show(inst(1, '原实例'));
  for (const [kind, index, title] of [['export-instance', 1, '导出实例'], ['import-instance', -1, '导入实例']]) {
    const j = job(kind, index, { progress: { message: '复制磁盘', done: 2, total: 10 } });
    const x = all().find(x => x.k === 'busy');
    assert.ok(x.title.includes(title));
    assert.deepEqual(press(x, '取消'), ['cancelJob', j.id]);
    j.state = 'canceled';
    assert.equal(receiptOf(j, does).title, '已取消');
    j.error = {message: '尚有文件', advice: '请检查保留的目录'};
    assert.equal(receiptOf(j, does).text, j.error.advice);
    j.state = 'done';
    j.result = index === -1 ? {instance: {index: 2, title: '恢复副本'}} : {path: 'C:/temp/test.modavd'};
    const receipt = receiptOf(j, does);
    assert.ok(index === -1 ? receipt.title.includes('恢复副本') : receipt.text.includes(j.result.path));
    assert.deepEqual(press(receipt, '查看详情'), ['detail', j.id]);
  }
});
