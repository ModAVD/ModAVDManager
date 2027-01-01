// node --test scripts/test_cardlook.mjs: what a card, a list row say about an instance (cardlook.js), and the progress in
// steps (steps.js). The real modules: none of them touches the page when it is loaded.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import { S } from '../internal/ui/web/js/store.js';
import { failureOf, hasSettings, look, spaceNote, viewState } from '../internal/ui/web/js/cardlook.js';
import { leftText, progressOf } from '../internal/ui/web/js/steps.js';

let seq = 0;
beforeEach(() => { S.jobs.clear(); S.pending = {}; S.list = null; seq = 0; });

const inst = (more = {}) => ({ index: 3, name: 'mas_3', title: '主号', status: 'offline', running: false, initialized: true, busy: '', config: {}, ...more });
const online = (more = {}) => inst({ status: 'online', running: true, window: true, ...more });
const job = (kind, more = {}) => {
  const j = { id: 'j' + ++seq, index: 3, kind, state: 'running', created_at: new Date(Date.UTC(2026, 0, 1) + seq * 1000).toISOString(), ...more };
  S.jobs.set(j.id, j);
  return j;
};
const see = (i, ctx) => look(i, viewState(i), ctx);
const does = (s) => [s.power.off ? '' : s.power.act, s.show.off ? '' : s.show.act, s.screen || ''];

test('a missing instance folder shows recovery advice and no boot action', () => {
  const x = inst({ storage_unavailable: true, engine: 'next', engine_caps: {} });
  const s = see(x);
  assert.deepEqual([s.st, s.word, ...does(s)], ['warn', '无法访问实例文件夹', 'forget-storage', '', '']);
  assert.equal(s.power.text, '移除登记');
  assert.match(s.screenWhy, /原位置/);
  const moved = see({ ...x, storage_root_moved: true });
  assert.deepEqual([moved.word, moved.sub, ...does(moved)], ['安装位置已更改', '请从原安装位置打开 ModAVD', 'forget-storage', '', '']);
  assert.equal(see({ ...x, busy: 'clone' }).power.off, true);
  assert.equal(see({ ...x, creation: 'creating' }).power.off, true);
  assert.equal(hasSettings(x), false);
  S.list = { root: 'X:\\ModAVD' };
  const low = inst({ path: 'D:\\Games\\mas_3.avd', data_space: { state: 'host_low', host_free_bytes: 6 * 2 ** 30 } });
  assert.match(spaceNote(low).title, /D 盘/);
});

test('a shared disk does not promise growth on the next boot and copy steps name the work', () => {
  const low = inst({ config: { data_disk_mode: 'auto', data_partition_gb: 64 }, data_space: { state: 'low', free_bytes: 1, shared_object: 'pool' } });
  assert.match(spaceNote(low).text, /删除/);
  for (const [name, label] of Object.entries({ hash: '核对数据块', store: '准备共享存储', layer: '准备独立写入空间', compare: '核对存储内容' })) {
    assert.equal(progressOf('clone', { share: 0.4, name }).text, label);
  }
});

test('only an unfinished deletion offers to finish removing the folder, and only when idle', () => {
  const x = inst({ storage_unavailable: true, storage_removing: true });
  const s = see(x);
  assert.deepEqual([s.st, s.word, s.note.text, s.power.text, ...does(s)],
    ['warn', '删除未完成', '删除未完成', '继续删除', 'resume-delete', '', '']);
  assert.match(s.sub, /关闭占用实例文件夹的程序/);
  assert.equal(hasSettings(x), false);
  for (const more of [{ busy: 'clone' }, { running: true }, { status: 'starting' }, { status: 'creating' }, { creation: 'creating' }]) {
    assert.deepEqual(does(see({ ...x, ...more })), ['', '', '']);
  }
  job('stop', { progress: { step: 'grace' } });
  assert.equal(see(x).power.off, true);
});

test('off, starting, running, shutting down', () => {
  let s = see(inst());
  assert.deepEqual([s.st, s.word, s.power.text, s.power.go, ...does(s)], ['off', '已关机', '开机', true, 'start', '', 'start']);
  assert.equal(s.show.why, '开机后即可查看画面');

  job('start', { progress: { step: 'boot', done: 420, total: 1000 } });
  s = see(inst({ status: 'starting' }));
  assert.deepEqual([s.st, s.word, s.progress.text, s.progress.percent, s.power.text, ...does(s)], ['busy', '正在开机 42%', '启动安卓系统', '42%', '取消', 'stop', '', '']);

  S.jobs.clear();
  s = see(online());
  assert.deepEqual([s.st, s.word, s.power.text, s.progress, ...does(s)], ['on', '运行中', '关机', null, 'stop-soon', 'view', 'view']);

  job('stop');
  s = see(online());
  assert.deepEqual([s.st, s.word, s.progress.roam, ...does(s)], ['stop', '正在关机', true, '', '', '']);
  assert.equal(s.power.why, '正在关机'); // a button that does nothing says why
});

test('关机 can be taken back while the server waits: a countdown, and 取消 cancels that task', () => {
  S.pending[3] = 'grace'; // sent, not answered: there is no task to cancel yet
  let s = see(online());
  assert.deepEqual([s.st, s.word, s.progress.text, s.progress.drain, s.progress.roam, s.power.text, ...does(s)], ['stop', '3 秒后关机', '3 秒后关机', true, false, '取消', '', '', '']);
  S.pending = {};
  const j = job('stop', { progress: { step: 'grace', done: 0, total: 1000 } });
  s = see(online());
  assert.deepEqual([s.word, s.power.text, s.show.why, ...does(s)], ['3 秒后关机', '取消', '3 秒后关机', 'cancel-job', '', '']);
  j.progress = { step: 'stop', done: 0, total: 1000 }; // the wait is over
  s = see(online());
  assert.deepEqual([s.word, !!s.progress.drain, ...does(s)], ['正在关机', false, '', '', '']);
  j.state = 'canceled'; // taken back
  assert.deepEqual([see(online()).word, ...does(see(online()))], ['运行中', 'stop-soon', 'view', 'view']);
});

test('a start just sent cannot be canceled before the server knows it', () => {
  S.pending[3] = 'start';
  assert.equal(see(inst()).power.off, true);
  S.pending = {};
  assert.equal(see(inst({ status: 'starting' })).power.off, false); // started by the command line: a shutdown stops it
});

test('a boot started elsewhere shows the progress the instance carries', () => {
  const s = see(inst({ status: 'starting', boot_progress: 705 }));
  assert.deepEqual([s.progress.text, s.progress.percent], ['完成系统设置', '70%']);
  assert.equal(see(inst({ status: 'starting' })).progress.roam, true); // nothing says how far: no percentage, no stuck 0%
});

test('the bridge restarting the guest is part of the start and cannot be canceled', () => {
  const s = see(online({ busy: 'bridging' }));
  assert.deepEqual([s.st, s.power.off, s.show.off], ['busy', true, true]);
  // while a start does it the instance reads starting, and only the step says so
  assert.equal(see(inst({ status: 'starting', busy: 'starting', setup_step: 'bridge-restart' })).power.off, true);
  job('start', { progress: { step: 'bridge-restart', done: 500, total: 1000 } });
  assert.deepEqual([see(inst({ status: 'starting' })).power.off, see(inst({ status: 'starting' })).power.why], [true, '正在开机']);
});

test('opening an app on an instance that runs already: the button still says that it shuts it down', () => {
  job('start', { progress: { step: 'launch', done: 0, total: 1000 } });
  const s = see(online());
  assert.deepEqual([s.power.text, ...does(s)], ['关机', 'stop-soon', 'view', 'view']);
  const setup = see(online({ busy: 'starting' })); // the settings after a boot are not done yet: that can be canceled
  assert.deepEqual([setup.power.text, setup.power.why, ...does(setup)], ['取消', '取消开机', 'stop', 'view', 'view']);
});

test('a failed start: the reason, another try, the log', () => {
  const failed = job('start', { state: 'failed', error: { code: 'timeout', message: '开机超时', advice: '重新开机' } });
  const i = inst();
  const s = see(i);
  assert.deepEqual([s.st, s.word, s.sun, s.note.more, s.power.text, s.show.text, ...does(s)], ['bad', '开机失败', 'alert', '查看原因', '重新开机', '导出日志', 'start', 'log', 'failure']);
  assert.deepEqual(failureOf(i, viewState(i)), { text: '开机超时', advice: '重新开机', job: failed.id, inst: null });
  job('start'); // the next start: the failure is over
  assert.equal(see(inst({ status: 'starting' })).st, 'busy');
  assert.equal(failureOf(i, viewState(i)), null);
});

test('a creation that failed can be continued or deleted, also when it was started elsewhere', () => {
  const i = inst({ status: 'create_failed', creation_error: '磁盘空间不足', creation_log: 'X:\\log' });
  const s = see(i);
  assert.deepEqual([s.st, s.word, s.power.text, s.show.text, ...does(s)], ['bad', '新建未完成', '继续新建', '删除', 'resume', 'delete', 'failure']);
  assert.deepEqual(failureOf(i, viewState(i)), { text: '磁盘空间不足', advice: '日志：X:\\log', job: null, inst: 3 });
  const task = job('create', { state: 'failed' });
  assert.deepEqual([failureOf(i, viewState(i)).job, failureOf(i, viewState(i)).inst], [task.id, null]);
});

test('creating: the clock counts down between two reports, the bar does not pass the step it is at', () => {
  const now = 1_000_000;
  const eta = { total_ms: 60_000, end_ms: now + 24_000 };
  job('create', { progress: { step: 'boot', done: 300, total: 1000, create_eta: eta } });
  const i = inst({ status: 'creating', creation: 'creating' });
  let s = see(i, { now });
  assert.deepEqual([s.progress.text, s.progress.left, s.progress.percent, s.power.text, s.power.act], ['首次开机', '剩余约 24 秒', '60%', '取消', 'cancel-create']);
  s = see(i, { now: now + 23_500 });
  assert.equal(s.progress.left, '剩余约 1 秒');
  s = see(i, { now: now + 90_000 });
  assert.deepEqual([s.progress.left, s.progress.percent], ['', '76%'], 'where the first start ends');
  S.jobs.clear();
  job('create', { progress: { step: 'create', done: 0, total: 1000, create_eta: eta } });
  assert.deepEqual([see(i, { now }).progress.text, see(i, { now }).progress.percent], ['准备存储空间', '4%']);
});

test('a step never goes back, whoever asks', () => {
  const j = job('create', { progress: { step: 'tune', done: 300, total: 1000 } });
  const i = inst({ status: 'creating', creation: 'creating' });
  assert.equal(see(i).progress.text, '初始化系统');
  j.progress = { step: 'boot', done: 310, total: 1000 }; // it starts a second time
  assert.deepEqual([see(i).progress.text, see(i).progress.text], ['初始化系统', '初始化系统']);
  S.jobs.clear();
  job('create', { progress: { step: 'boot', done: 100, total: 1000 } });
  assert.equal(see(i).progress.text, '首次开机', 'another job starts from its own beginning');
});

test('a creation from the command line: the instance has the clock, there is no task', () => {
  const now = 5_000;
  const s = see(inst({ status: 'creating', creation: 'creating', creation_progress: 10, create_eta: { total_ms: 100_000, end_ms: now + 50_000 } }), { now });
  assert.deepEqual([s.progress.percent, s.progress.left], ['50%', '剩余约 50 秒']);
});

test('jobs that have the instance to themselves', () => {
  job('clone', { progress: { step: 'copy', done: 359, total: 1000 } });
  let s = see(inst());
  assert.deepEqual([s.st, s.word, s.sub, s.progress.text, s.power.text, ...does(s)], ['busy', '正在处理 35%', '正在复制实例', '复制数据', '取消', 'cancel-job', '', '']);
  S.jobs.clear();
  job('ksu-install', { progress: { step: 'ksu-install', done: 0, total: 1000 } });
  s = see(online());
  assert.deepEqual([s.st, s.progress.roam, s.power.off, s.power.why, ...does(s)], ['busy', true, true, '正在启用 KernelSU', '', '', '']);
});

test('installing an app or importing a game leaves the instance usable', () => {
  job('install', { progress: { step: 'install', done: 0, total: 1000 } });
  const s = see(online());
  assert.deepEqual([s.st, s.sub, s.progress.text, ...does(s)], ['on', '正在安装 APK', '安装', 'stop-soon', 'view', 'view']);
  S.jobs.clear();
  S.pending[3] = 'install'; // the file is still on its way to the server
  assert.deepEqual([see(online()).sub, see(online()).progress.text, see(online()).progress.steps], ['正在安装 APK', '传输文件', ['传输文件', '安装']]);
  delete S.pending[3];
});

test('the picture: on its way, cannot be read, there', () => {
  assert.equal(see(online(), { shot: 'ing' }).progress.text, '正在加载画面');
  const s = see(online(), { shot: 'bad' });
  assert.deepEqual([s.note.text, s.note.more, s.screen, s.show.act], ['画面加载失败', '重试', 'retry', 'view']);
});

test('what keeps the computer from starting it is not the fault of the instance', () => {
  let s = see(inst(), { gate: { fetch: true, why: '缺少系统镜像' } });
  assert.deepEqual([s.st, s.sun, s.power.text, ...does(s)], ['off', 'puzzle', '下载组件', 'gate', '', 'gate']);
  assert.equal(s.power.why, '缺少系统镜像');
  s = see(inst(), { gate: { fetch: false, why: '虚拟化未开启' } });
  assert.equal(s.power.text, '查看帮助');
  assert.equal(see(online(), { gate: { fetch: false, why: 'x' } }).st, 'on'); // running already: nothing to say
});

test('an instance this version cannot start sends nothing', () => {
  S.list = { preview_engines: true, engines: ['next'] };
  const unknown = see(inst({ engine: 'mystery', engine_caps: { known: false } }));
  assert.deepEqual([unknown.power.off, unknown.screen, unknown.power.why], [true, '', '无法识别此实例的系统版本']);
  const old = see(inst({ engine: 'next', legacy_next_image: true, engine_caps: { known: true } }));
  assert.deepEqual([old.st, old.word, old.power.text, old.show.text, ...does(old)], ['warn', '版本过旧', '打开文件夹', '删除', 'folder', 'delete', '']);
});

test('a bridge that could not be updated is put back before the start', () => {
  const s = see(inst({ bridge_recovery: true }));
  assert.deepEqual([s.st, s.power.text, ...does(s)], ['warn', '恢复并开机', 'start', '', 'start']);
  assert.equal(see(inst({ bridge_recovery: true, bridge_retry: true })).power.text, '开机');
  // what keeps the computer from starting it comes first; a boot that failed does not hide the way out
  const blocked = see(inst({ bridge_recovery: true }), { gate: { fetch: true, why: '缺少系统镜像' } });
  assert.deepEqual([blocked.power.text, blocked.screenWhy, ...does(blocked)], ['下载组件', '缺少系统镜像', 'gate', '', 'gate']);
  job('bridge-restore', { state: 'failed', error: { message: 'x' } });
  const again = see(inst({ bridge_recovery: true }));
  assert.deepEqual([again.st, again.word, again.note.more, ...does(again)], ['bad', '执行桥更新失败', '查看原因', 'start', 'log', 'failure']);
  assert.equal(again.power.text, '恢复并开机');
  assert.equal(see(inst({ engine: 'next', engine_caps: { known: true, boot: true }, bridge_recovery: true })).power.text, '停用并开机'); // there it is turned off instead
  assert.equal(see(inst({ bridge_recovery: true, bridge_retry: true })).power.text, '重新开机');
});

test('the first start says that it takes longer', () => {
  assert.equal(see(inst({ initialized: false })).power.why, '首次开机需要初始化，约需 1 至 2 分钟');
  assert.equal(see(inst()).power.why, '');
});

test('a boot goes by its share, not by the name of its step', () => {
  const at = (share, name) => { const p = progressOf('start', { share, name }); return [p.at, p.text, p.percent]; };
  assert.deepEqual(at(0.05), [0, '启动模拟器', '5%']);
  assert.deepEqual(at(0.3, 'vulkan_fix'), [1, '启动安卓系统', '30%']); // reported early
  assert.deepEqual(at(0.7, 'ime'), [2, '完成系统设置', '70%']);
  assert.equal(progressOf('start', { share: 0.9999 }).percent, '99%'); // never rounded up to done
  assert.deepEqual(progressOf('start', { share: 0.355 }).fills.map((f) => f.toFixed(2)), ['1.00', '0.50', '0.00']);
});

test('creating never goes back a step: a classic instance boots several times', () => {
  let from = 0;
  const seen = ['queued', 'create', 'launch', 'boot', 'setup', 'bridge', 'launch', 'boot', 'tune', 'create_stop'].map((name) => {
    const p = progressOf('create', { share: 0.5, name, from });
    from = p.at;
    return p.text;
  });
  assert.deepEqual(seen, ['等待新建', '准备存储空间', '首次开机', '首次开机', '初始化系统', '初始化系统', '初始化系统', '初始化系统', '初始化系统', '完成并关机']);
});

test('the time left', () => {
  assert.equal(leftText(0.2), '剩余约 1 秒');
  assert.equal(leftText(90), '剩余约 90 秒');
  assert.equal(leftText(91), '剩余约 2 分钟');
  assert.equal(progressOf('create', { share: 0.5, name: 'boot', left: 0 }).left, '');
});

test('导出日志 and 打开文件夹 are on a card only where the manager can do that', () => {
  const broken = inst({ started_at: '' });
  job('start', { state: 'failed', error: { message: 'x' }, finished_at: '2026-01-02T00:00:00Z' });
  S.list = { capabilities: { reports: true, open_folders: true } };
  assert.deepEqual(does(see(broken)), ['start', 'log', 'failure']);
  S.list = { capabilities: { reports: false, open_folders: false } };
  assert.deepEqual(does(see(broken)), ['start', '', 'failure']);
  S.jobs.clear();
  const old = inst({ engine: 'next', legacy_next_image: true });
  assert.deepEqual(does(see(old)), ['', 'delete', '']);
  S.list = null;
  assert.deepEqual(does(see(old)), ['folder', 'delete', '']);
});