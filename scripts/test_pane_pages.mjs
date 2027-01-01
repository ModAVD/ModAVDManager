// node --test scripts/test_pane_pages.mjs: the shared parts of the panel's pages (pane-parts.js) and the pages 存储空间,
// 老板键, 机型, 复制实例, 实例信息 and 日志. The page around them: pane_stub.mjs.
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import * as p from './pane_stub.mjs';

const { T, S, server, host, PAGES, openPane, paneAt, show, change, job, inst, next, ON, OFF, all, one, text, button, isOff, click, type, key, patches, posts, said, settle } = p;
const { gate, taskOf } = await import('../internal/ui/web/js/pane-parts.js');
const { h } = await import('../internal/ui/web/js/dom.js');
const { setPreference } = await import('../internal/ui/web/js/i18n.js');

beforeEach(p.reset);

// ---- gate: the instance has to be on, or off, first
for (const need of ['on', 'off']) {
  PAGES['inst.' + need] = { title: need, open(ctx) {
    const g = gate(ctx, need, need === 'on' ? '开机后才能导入' : '关机后才能复制');
    const body = h('p', { class: 'free', text: 'free' });
    return { body: [g.el, body], update(x) { body.hidden = g.set(x); } };
  } };
}
const gateNow = () => { const g = one('.gate'); return g && { say: text('p', g) || '', button: all('.gate-box .btn', g).filter((x) => x.classList.contains('btn'))[0]?.textContent, step: text('.task-line', g) }; };

test('needs it on: 开机, then how far that is, then the page', async () => {
  await show(next(0));
  openPane({ id: 0, page: 'on' });
  await settle();
  assert.deepEqual([gateNow(), !!one('.free')], [{ say: '开机后才能导入', button: '开机', step: undefined }, false]);
  await click(button('开机', one('.gate')));
  assert.deepEqual(posts(), [['/api/instances/0/start', {}]]);
  S.jobs.clear();
  await change(0, { status: 'starting', running: true });
  await job(0, 'start', { progress: { step: 'boot', done: 420, total: 1000 } });
  assert.deepEqual(gateNow(), { say: '正在开机，完成后即可使用', button: undefined, step: '启动安卓系统42%' });
  assert.equal(one('.gate [role="progressbar"]').getAttribute('aria-valuenow'), '42');
  await change(0, ON);
  await job(0, 'start', { state: 'done', result: {} });
  assert.deepEqual([gateNow(), !!one('.free')], [null, true]);
  await change(0, OFF);
  assert.equal(gateNow().button, '开机', 'and back');
});

test('needs it off: 关机 that can be taken back, or the end of a boot', async () => {
  await show(next(0, ON));
  openPane({ id: 0, page: 'off' });
  await settle();
  assert.deepEqual(gateNow(), { say: '关机后才能复制', button: '关机', step: undefined });
  const go = button('关机', one('.gate'));
  go.focus();
  await click(go);
  assert.deepEqual([posts(), gateNow()], [[['/api/instances/0/stop', { grace: true }]], { say: '3 秒后关机', button: '取消', step: undefined }]);
  p.fire(go, 'click'); // the second click of a double click is not meant for 取消
  await settle();
  assert.equal(posts().length, 1);
  await click(go);
  assert.match(posts()[1][0], /^\/api\/jobs\/.*\/cancel$/);
  S.jobs.clear();
  await change(0, { busy: 'stopping' });
  assert.deepEqual(gateNow(), { say: '正在关机', button: undefined, step: '保存数据并关机' });
  assert.equal(p.focused() === host, true, 'the focus stays in the panel');
  await change(0, { ...OFF, busy: '' });
  assert.equal(gateNow(), null);
  await change(0, { status: 'starting', running: true, busy: 'starting' });
  assert.deepEqual(gateNow(), { say: '关机后才能复制', button: '取消开机', step: undefined });
  await click(button('取消开机'));
  assert.deepEqual(posts().at(-1), ['/api/instances/0/stop', { force: false }]);
});

test('what cannot be started leads where the card does; another task comes first', async () => {
  await show(next(0));
  S.check = { ready: false, engine_checks: [{ kind: 'next', ready: false, missing: ['system-image'] }] };
  openPane({ id: 0, page: 'on' });
  await settle();
  assert.equal(gateNow().button, '下载组件');
  S.check = null;
  await change(0, { engine_caps: { ...p.NEXT, boot: false } });
  assert.deepEqual([isOff(button('开机', one('.gate'))), button('开机', one('.gate')).title], [true, T.card.cant]);
  await change(0, { ...ON, engine_caps: p.NEXT });
  await job(0, 'import-game', { progress: { step: 'copy', done: 300, total: 1000, remaining: 24 } });
  assert.equal(gateNow(), null, 'it is on: the page shows its own task');
  openPane({ id: 0, page: 'off' });
  await settle();
  assert.deepEqual([text('.gate .task-head b'), text('.gate .task-line'), gateNow().button], ['导入游戏', '复制游戏数据剩余约 24 秒30%', undefined]);
  await click(button('取消', one('.gate')));
  assert.match(posts()[0][0], /cancel$/);
  S.jobs.clear();
  await job(0, 'ksu-install');
  assert.deepEqual([taskOf(S.list.instances[0]).title, taskOf(S.list.instances[0]).cancel, taskOf(S.list.instances[0], ['clone'])], ['启用 KernelSU', null, null]);
  assert.equal(button('取消', one('.gate')), undefined, 'nothing to click where it cannot be canceled');
});

// ---- 存储空间
const GB = 2 ** 30;
const limit = () => one('.with-suffix input');
const noteOf = () => text('.with-suffix') && all('.line').find((x) => x.querySelector('.with-suffix')).querySelector('small');
const foot = () => text('.pane-foot span');
const way = (words) => click(all('.radios button').find((x) => x.textContent === words));
const open = async (page, id = 0) => { openPane({ id, page }); await settle(); };
const MANUAL = { data_disk_mode: 'manual', data_partition_gb: 64 };

test('the storage: what it takes beside what is left; the row on the settings page leads here', async () => {
  await show(next(0, { config: { data_encryption: 'none' } }));
  openPane({ id: 0 });
  await settle();
  const row = one('[data-page="disk"]');
  await click(row);
  assert.deepEqual([paneAt().page, text('.disk-now div'), text('.disk-now > span')], ['disk', '已占用 23 GB', 'X 盘剩余 400 GB']);
  assert.equal(one('.disk-bar').children[0].style.width, '5.4%');
  await change(0, { path: 'D:\\Games\\mas_0.avd' });
  assert.equal(text('.disk-now > span'), 'D 盘剩余 400 GB');
  assert.match(text('.pane-body'), /数据加密新建时设置，无法更改已关闭/);
  await change(0, { data_space: { host_bytes: 5 * GB, host_free_bytes: -1 }, config: { data_encryption: 'aes' } });
  assert.deepEqual([one('.disk-bar'), one('.disk-now > span')], [null, null], 'nothing is made up');
  assert.match(text('.pane-body'), /已开启/);
  await change(0, { data_space: { host_bytes: -1, host_free_bytes: -1 } });
  assert.equal(one('.disk-now'), null);
  await change(0, { data_growth: { state: 'pending', message: '数据盘待扩容', advice: '空间不足' } });
  assert.deepEqual([text('.notice b'), text('.notice-text > span')], ['数据盘待扩容', '空间不足']);
});

test('a shared disk shows both allocations, pauses growth and blocks reclaim', async () => {
  await show(next(0, { config: MANUAL, data_space: { host_bytes: GB / 16, shared_bytes: 33 * GB, host_free_bytes: 3 * GB } }));
  await open('disk');
  assert.equal(text('.disk-now div'), '独占 64 MB · 共享 33 GB');
  assert.equal(one('.disk-bar').children[0].style.width, '91.7%');
  assert.ok(limit().disabled);
  assert.ok(all('.radios button').every(isOff));
  assert.ok(isOff(button('释放空间')));
  await click(button('释放空间'));
  assert.deepEqual(posts(), []);
  assert.match(text('.pane-body'), /modavd disk 0 detach/);
  await open('info');
  assert.equal(facts().占用空间, '独占 64 MB · 共享 33 GB');
});

test('sharing without a size estimate holds only the disk edit until detached', async () => {
  await show(next(0, { config: MANUAL }));
  await open('disk');
  await type(limit(), '96');
  p.edits.change(S.list.instances[0], 'cpu', 4);
  await change(0, { data_space: { host_bytes: GB, shared_object: 'pool' } });
  assert.ok(limit().disabled);
  assert.equal(one('.disk-bar'), null);
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { cpu: 4 }]]);
  assert.match(said(), /modavd disk 0 detach/);
  await change(0, { data_space: { host_bytes: GB } });
  assert.equal(limit().disabled, false);
  await click(button('保存'));
  assert.deepEqual(patches().at(-1), [0, { data_partition_gb: 96 }]);
});

test('Android 17: the limit changes only while off, and waiting for that it does not keep the rest from being saved', async () => {
  await show(next(0, { config: MANUAL }));
  await open('disk');
  await type(limit(), '96');
  p.edits.change(S.list.instances[0], 'cpu', 4);
  await change(0, ON);
  const ways = () => all('.radios button').map(isOff);
  assert.deepEqual([limit().disabled, ways(), text('.line-later')], [true, [true, true], T.disk.off]);
  await way('自动扩展');
  assert.equal(limit().value, '96', 'the choice cannot be changed now');
  await click(button('返回'));
  await click(button('保存'));
  assert.deepEqual([patches(), foot()], [[[0, { cpu: 4 }]], '1 项修改尚未保存']);
  assert.match(said(), /关机后才能修改/);
  assert.equal(p.receipts().at(-1).k, 'ask', 'no tick: it is not all saved');
  await click(button('保存'));
  assert.deepEqual([paneAt().page, patches().length], ['disk', 1], 'it leads to where the reason is');
  assert.deepEqual(p.receipts().map((x) => [x.k, x.title])[0], ['ask', '存储容量：关机后才能修改']);
  await change(0, OFF);
  assert.deepEqual([limit().disabled, ways()], [false, [false, false]]);
  await click(button('保存'));
  assert.deepEqual(patches().at(-1), [0, { data_partition_gb: 96 }]);
});

test('the limit can only grow, waits for 保存 with the other settings, and may go back to growing by itself', async () => {
  await show(inst(0, { ...ON, config: MANUAL })); // Android 14 takes it while it runs
  await open('disk');
  assert.deepEqual([limit().value, noteOf().textContent, foot()], ['64', '只能增大', undefined]);
  await type(limit(), '3');
  assert.deepEqual([noteOf().textContent, noteOf().classList.contains('is-bad'), limit().getAttribute('aria-invalid'), foot()], ['请输入 64–512', true, 'true', '1 项修改尚未保存']);
  await click(button('保存'));
  assert.deepEqual([patches(), p.focused() === limit()], [[], true], 'saving leads to what is wrong');
  await type(limit(), '');
  assert.equal(limit().value, '');
  await type(limit(), '9x6');
  assert.deepEqual([limit().value, limit().getAttribute('aria-invalid')], ['96', null]);
  await change(0, { title: '别的' });
  assert.equal(limit().value, '96', 'news do not touch it');
  assert.ok(one('.line-later'), 'it runs: from the next start on');
  // on the settings page the row says there is something, and the bar there saves it as well
  await click(button('返回'));
  assert.ok(one('[data-page="disk"]').classList.contains('is-dirty'));
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { data_partition_gb: 96 }]]);
  assert.match(said(), /已保存，下次开机后生效/);
  await change(0, { config: { data_partition_gb: 96 } });
  assert.ok(!one('[data-page="disk"]').classList.contains('is-dirty'));
  await click(one('[data-page="disk"]'));
  await way('自动扩展');
  assert.deepEqual([limit(), text('.tip')], [null, T.disk.autoTip]);
  await click(button('保存'));
  assert.deepEqual(patches().at(-1), [0, { data_disk_auto: true }]);
});

test('a wrong limit is said on the settings page too: 保存 there goes to it', async () => {
  await show(next(0, { config: MANUAL }));
  await open('disk');
  await type(limit(), '8');
  await click(button('返回'));
  await click(button('保存'));
  assert.deepEqual([paneAt().page, limit().value, p.focused() === limit(), patches()], ['disk', '8', true, []]);
  await click(button('不保存'));
  assert.deepEqual([limit().value, foot()], ['64', undefined]);
});

test('from growing by itself to a limit; one that has not come true yet can be taken back', async () => {
  await show(next(0), next(1, { config: { data_disk_mode: 'manual', data_partition_gb: 128 }, data_growth: { actual_bytes: 64 * GB, message: 'x' } }));
  await open('disk');
  assert.equal(text('.tip'), T.disk.autoTip);
  await way('设置上限');
  assert.deepEqual([limit().value, limit().getAttribute('aria-invalid')], ['256', null]);
  await way('自动扩展');
  assert.equal(foot(), undefined, 'back at what it has');
  await open('disk', 1);
  await type(limit(), '64');
  await click(button('保存'));
  assert.deepEqual(patches(), [[1, { data_partition_gb: 64 }]]);
});

test('an engine that cannot change its storage only shows it', async () => {
  await show(inst(0, { engine_caps: { known: true, boot: true, disk: { compact: true } }, config: MANUAL }));
  await open('disk');
  assert.deepEqual([one('.radios'), limit(), text('.line-value')], [null, null, '64 GB']);
  assert.ok(button('释放空间'));
  await change(0, { engine_caps: { known: true, boot: true, disk: { grow: true } } });
  assert.equal(button('释放空间'), undefined);
});

const tidyRow = () => all('.sec').at(-1);
test('释放空间: off, it goes at once; the progress is that of the card, and what came out of it', async () => {
  await show(next(0));
  await open('disk');
  assert.match(tidyRow().textContent, /回收实例中已删除文件占用的空间/);
  await click(button('释放空间'));
  assert.deepEqual(posts(), [['/api/instances/0/disk-reclaim', { yes: false }]]);
  await job(0, 'disk-reclaim', { progress: { step: 'reclaim_compact', done: 520, total: 1000 } });
  assert.deepEqual([text('.task b'), text('.task-line'), button('释放空间')], ['释放空间', '压缩存储文件52%', undefined]);
  // gone from the page and back
  p.closePane();
  await open('disk');
  assert.equal(text('.task-line'), '压缩存储文件52%');
  await click(button('取消'));
  assert.match(posts().at(-1)[0], /\/cancel$/);
  const done = (result) => job(0, 'disk-reclaim', { state: 'done', result });
  await done({ trim_confirmed: true, compact: { freed_bytes: 3 * GB } });
  assert.deepEqual([one('.task'), !!button('释放空间')], [null, true]);
  assert.match(tidyRow().textContent, /已释放 3 GB/);
  for (const [result, words] of [[{ trim_confirmed: true, compact: { skipped: true, freed_bytes: 0 } }, T.disk.freedNone], [{ reclaim_skipped: true, compact: { freed_bytes: 0 } }, T.done.freedRoot],
    [{ trim_timed_out: true, compact: { freed_bytes: GB } }, '已释放 1 GB' + '释放空间' + T.done.freedLater]]) {
    await job(0, 'disk-reclaim');
    await done(result);
    assert.ok(tidyRow().textContent.includes(words), words + ' | ' + tidyRow().textContent);
  }
  await job(0, 'start', { state: 'done', result: {} });
  assert.match(tidyRow().textContent, /回收实例中/, 'it has been used since');
});

test('释放空间 of one that runs is asked first; it cannot be done while the instance starts or something else is done', async () => {
  await show(next(0, ON));
  await open('disk');
  await click(button('释放空间'));
  assert.deepEqual([posts(), text('.ask p'), p.focused().textContent], [[], T.disk.tidyAsk, '取消']);
  await key(p.focused(), 'Escape');
  assert.deepEqual([one('.ask'), paneAt().page, p.focused().textContent], [null, 'disk', '释放空间']);
  await click(button('释放空间'));
  await click(button('关机并释放空间'));
  assert.deepEqual(posts(), [['/api/instances/0/disk-reclaim', { yes: true }]]);
  S.jobs.clear();
  await change(0, { status: 'starting', busy: 'starting' });
  assert.deepEqual([isOff(button('释放空间')), button('释放空间').title], [true, T.menu.wait]);
  await change(0, { ...ON, busy: '' });
  await job(0, 'install');
  assert.equal(text('.task b'), '安装 APK');
});

test('释放空间 that fails says why here until it is closed; a refusal too', async () => {
  await show(next(0));
  await open('disk');
  await job(0, 'disk-reclaim', { state: 'failed', error: { code: 'internal', message: '写不进去', details: { reason: 'disk_full', volume: 'X:' } } });
  assert.deepEqual([text('.notice b'), text('.notice-text > span'), all('.notice button').map((b) => b.textContent)], ['操作失败', 'X 盘空间已用尽，操作已停止。请清理 X 盘后重试。', ['查看占用', '查看详情', '']]);
  await click(button('关闭', one('.notice')));
  assert.equal(one('.notice'), null);
  server.refuse['POST /api/instances/0/disk-reclaim'] = { code: 'busy', message: '实例正忙', advice: '请稍后重试' };
  await click(button('释放空间'));
  assert.deepEqual([text('.notice b'), text('.notice-text > span')], ['实例正忙', '请稍后重试']);
  server.refuse = {};
  await click(button('释放空间'));
  assert.equal(one('.notice'), null);
});

// ---- 老板键
const { bossKeyOf, bossKeyName } = await import('../internal/ui/web/js/pane-boss.js');
test('a keydown becomes a boss key only with Ctrl, Alt or Shift and never with Win', () => {
  const of = (e) => bossKeyOf({ ctrlKey: false, altKey: false, shiftKey: false, metaKey: false, key: 'x', ...e });
  assert.deepEqual(of({ code: 'Digit1', ctrlKey: true, altKey: true, shiftKey: true }), { key: 'Ctrl+Alt+Shift+1' });
  assert.deepEqual(of({ code: 'KeyA', altKey: true }), { key: 'Alt+A' });
  assert.deepEqual(of({ code: 'F12', shiftKey: true }), { key: 'Shift+F12' });
  assert.deepEqual(of({ code: 'Numpad0', ctrlKey: true }), { key: 'Ctrl+Num0' });
  assert.deepEqual(of({ code: 'ArrowUp', ctrlKey: true }), { key: 'Ctrl+Up' });
  assert.equal(of({ code: 'Digit1' }).error, T.boss.bad);
  assert.equal(of({ code: 'Digit1', ctrlKey: true, metaKey: true }).error, T.boss.win);
  assert.equal(of({ code: 'Minus', ctrlKey: true }).error, T.boss.key);
  assert.equal(of({ code: 'ShiftLeft', key: 'Shift', shiftKey: true, ctrlKey: true }).partial, 'Ctrl+Shift');
  for (const k of ['Tab', 'Escape', 'Enter']) assert.equal(of({ code: k, key: k }), null, k);
  assert.equal(bossKeyName('F25'), '');
});

const field = () => one('.boss-key');
const kbds = () => all('.boss-key kbd').map((x) => x.textContent);
const MODS = { ctrlKey: true, altKey: true, shiftKey: true };
test('the boss key: a click, the keys, and it counts at once', async () => {
  await show(next(0), next(1));
  server.answer['POST /api/boss-keys/check'] = { taken: false };
  await open('boss');
  assert.deepEqual([kbds(), text('.tip'), field().getAttribute('aria-label')], [['Ctrl', 'Alt', 'Shift', '0'], T.boss.note, '老板键，Ctrl+Alt+Shift+0']);
  assert.deepEqual(posts(), [['/api/boss-keys/check', { key: 'Ctrl+Alt+Shift+0' }]]);
  await key(field(), '7', { code: 'Digit7', ...MODS });
  assert.deepEqual(patches(), [], 'not before the click');
  field().focus();
  await click(field());
  assert.deepEqual([field().textContent, field().getAttribute('aria-pressed')], ['请按下快捷键', 'true']);
  await key(field(), 'Shift', { code: 'ShiftLeft', ctrlKey: true, shiftKey: true });
  assert.deepEqual(kbds(), ['Ctrl', 'Shift']);
  p.fire(field(), 'keyup', { ctrlKey: false, altKey: false, shiftKey: false });
  assert.equal(field().textContent, '请按下快捷键');
  await key(field(), '8', { code: 'Digit8' });
  assert.deepEqual([text('.tip'), one('.tip').classList.contains('is-bad'), field().getAttribute('aria-pressed')], [T.boss.bad, true, 'true']);
  await key(field(), 'Escape');
  assert.deepEqual([paneAt()?.page, field().getAttribute('aria-pressed'), text('.tip')], ['boss', 'false', T.boss.note]);
  await click(field());
  await key(field(), '1', { code: 'Digit1', ...MODS });
  assert.deepEqual([patches(), kbds().at(-1), field().getAttribute('aria-pressed')], [[[0, { boss_key: 'Ctrl+Alt+Shift+1' }]], '1', 'false']);
  assert.equal(text('.tip'), '与「实例 1」使用相同的快捷键，窗口会同时隐藏或显示');
  assert.match(said(), /已保存/);
});

test('the boss key: held by another program it is kept and said; cleared, with 撤销', async () => {
  await show(next(0));
  server.answer['POST /api/boss-keys/check'] = { taken: true };
  await open('boss');
  assert.equal(text('.tip'), T.boss.used);
  server.answer['PATCH /api/instances/0'] = (body) => ({ instance: next(0, body), boss_key_taken: body.boss_key === 'Ctrl+F5' });
  await click(field());
  await key(field(), 'F5', { code: 'F5', ctrlKey: true });
  assert.deepEqual([kbds(), text('.tip')], [['Ctrl', 'F5'], T.boss.used]);
  await click(button('清除'));
  assert.deepEqual([patches().at(-1), text('.boss-key'), button('清除')], [[0, { boss_key: '' }], '点击此处，然后按下快捷键', undefined]);
  const undo = p.receipt();
  assert.deepEqual([undo.title, undo.acts[0].text], [T.boss.cleared, '撤销']);
  undo.acts[0].run();
  await settle();
  assert.deepEqual(patches().at(-1), [0, { boss_key: 'Ctrl+F5' }]);
  await change(0, { ...ON, window: false, boss_key: 'Ctrl+F6' });
  assert.equal(text('.tip'), T.boss.bare);
  server.refuse['PATCH /api/instances/0'] = '写不进配置';
  await click(field());
  await key(field(), 'F7', { code: 'F7', ctrlKey: true });
  assert.deepEqual([text('.tip'), kbds()], ['写不进配置', ['Ctrl', 'F6']]);
});

// ---- 机型
const DEVICES = { profile_available: true, device_profiles: [{ id: 'galaxy-a08', name: 'Galaxy A08', model: 'SM-A085F', manufacturer: 'samsung' }, { id: 'pixel-8', name: 'Google Pixel 8', model: 'Pixel 8', manufacturer: 'Google' }] };
const devices = () => all('.pick').map((x) => [...x.querySelector('.line-name').children].filter((n) => !n.hidden).map((n) => n.textContent).join('|') + (x.getAttribute('aria-checked') === 'true' ? ' *' : ''));
test('the device: found by its name, chosen by mouse or arrows, saved with the bar', async () => {
  await show(next(0, ON));
  server.answer['GET /api/instances/0/device-options'] = DEVICES;
  await open('model');
  assert.deepEqual(devices(), ['系统默认 *', 'Galaxy A08|SM-A085F', 'Google Pixel 8']);
  await type(one('input'), 'samsung');
  assert.deepEqual(devices(), ['Galaxy A08|SM-A085F']);
  await type(one('input'), 'nothing like it');
  assert.deepEqual([devices(), text('.tip')], [[], '未找到匹配的机型']);
  await type(one('input'), '');
  await key(all('.pick')[0], 'ArrowDown');
  assert.deepEqual([devices()[1], p.focused() === all('.pick')[1], foot()], ['Galaxy A08|下次开机后生效|SM-A085F *', true, '1 项修改尚未保存']);
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { device_profile: 'galaxy-a08' }]]);
});

test('device names are filled explicitly, kept across model changes and saved independently', async () => {
  const preset = { soc_manufacturer: 'QTI', soc_model: 'SM8850', gl_vendor: 'Qualcomm', gl_renderer: 'Adreno (TM) 840' };
  await show(next(0, { config: { device_profile: 'pixel-8', soc_model: 'Custom CPU' } }));
  server.answer['GET /api/instances/0/device-options'] = { ...DEVICES, hardware_presets: { 'pixel-8': preset } };
  await open('model');
  const inputs = all('input').slice(1);
  assert.equal(inputs[1].value, 'Custom CPU');
  await click(button(T.model.fill));
  assert.deepEqual(inputs.map((input) => input.value), Object.values(preset));
  await type(inputs[3], 'Custom GPU');
  await click(all('.pick')[0]);
  assert.equal(inputs[3].value, 'Custom GPU');
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { ...preset, gl_renderer: 'Custom GPU', device_profile: 'default' }]]);
});

test('device names can be cleared even when profiles are no longer available', async () => {
  await show(next(0, { config: { device_profile: 'default', soc_model: 'Custom CPU' } }));
  server.answer['GET /api/instances/0/device-options'] = { ...DEVICES, profile_available: false, hardware_presets: {} };
  await open('model');
  assert.equal(button(T.model.fill).disabled, true);
  await click(button(T.model.clear));
  await click(button('保存'));
  assert.deepEqual(patches(), [[0, { soc_model: '' }]]);
});

test('the device: only what the image can do; what cannot be read can be tried again', async () => {
  await show(next(0, { config: { device_profile: 'pixel-8' } }), next(1));
  const none = { ...DEVICES, profile_available: false };
  Object.assign(server.answer, { 'GET /api/instances/0/device-options': none, 'GET /api/instances/1/device-options': none });
  await open('model');
  assert.deepEqual(devices(), ['系统默认', 'Google Pixel 8 *'], 'the way back stays');
  await open('model', 1);
  assert.deepEqual([devices(), one('input'), text('.tip')], [[], null, T.model.none]);
  server.refuse['GET /api/instances/0/device-options'] = 'x';
  await open('model');
  assert.equal(text('.notice b'), T.model.bad);
  server.refuse = {};
  await click(button('重试'));
  assert.equal(devices().length, 2);
});

// ---- 复制实例
const copyForm = () => one('form');
test('a copy: the instance has to be off, then its name and 复制', async () => {
  await show(next(0, { ...ON, title: '主号' }), next(1, { title: '主号 2' }));
  await open('clone');
  assert.deepEqual([text('.gate p'), copyForm()], ['关机后才能复制', null]);
  await change(0, OFF);
  assert.deepEqual([one('.gate'), one('input').value, text('.tip')], [null, '主号 3', T.clone.note('23 GB')]);
  await type(one('input'), '小号');
  await change(1, { title: 'x' });
  assert.equal(one('input').value, '小号');
  p.fire(copyForm(), 'submit');
  await settle();
  assert.deepEqual(posts(), [['/api/instances/0/clone', { title: '小号' }]]);
  await job(0, 'clone', { progress: { step: 'copy', done: 420, total: 1000 } });
  assert.deepEqual([text('.task b'), text('.task-line'), copyForm()], ['正在复制为「小号」', '复制数据42%', null]);
  p.closePane();
  await open('clone');
  assert.equal(text('.task b'), '正在复制为「小号」');
  S.list.instances.push(next(2, { title: '小号' }));
  await job(0, 'clone', { state: 'done', result: { instance: { index: 2, title: '小号' } } });
  assert.deepEqual([text('.notice b'), one('input').value], ['已复制为「小号」', '主号 2']);
  await click(button('开机', one('.notice')));
  assert.deepEqual(posts().at(-1), ['/api/instances/2/start', {}]);
});

test('a shared copy is opt-in and does not need room for a second full disk', async () => {
  await show(next(0, { data_space: { host_bytes: 23 * GB, host_free_bytes: 3 * GB } }));
  await open('clone');
  const mode = one('[role="switch"]', copyForm());
  assert.equal(mode.getAttribute('aria-checked'), 'false');
  assert.equal(isOff(button('复制')), true);
  await click(mode);
  assert.equal(mode.getAttribute('aria-checked'), 'true');
  assert.equal(isOff(button('复制')), false);
  assert.equal(text('.tip'), T.clone.warning);
  await type(one('input'), '共享副本');
  p.fire(copyForm(), 'submit');
  await settle();
  assert.deepEqual(posts(), [['/api/instances/0/clone', { title: '共享副本', shared: true }]]);
});

test('a full copy includes the shared disk in its estimate and leaves unknown sizes unknown', async () => {
  await show(next(0, { data_space: { host_bytes: GB, shared_bytes: 24 * GB, host_free_bytes: 5 * GB } }));
  await open('clone');
  assert.equal(text('.tip'), T.clone.note('25 GB'));
  assert.ok(isOff(button('复制')));
  await change(0, { data_space: { host_bytes: GB, shared_object: 'pool', host_free_bytes: 5 * GB } });
  assert.equal(text('.tip'), T.clone.note('—'));
});

test('a shared copy still needs the free-space reserve and room for private files', async () => {
  await show(next(0, { data_space: { host_bytes: 23 * GB, host_free_bytes: 2 * GB } }));
  await open('clone');
  await click(one('[role="switch"]', copyForm()));
  assert.ok(isOff(button('复制')));
  assert.match(text('.notice-text > span'), /保留 2 GB/);
  p.fire(copyForm(), 'submit');
  await settle();
  assert.deepEqual(posts(), []);
  await change(0, { data_space: { host_bytes: 23 * GB, host_free_bytes: 3 * GB } });
  assert.equal(isOff(button('复制')), false);
});

test('a custom destination clears the shared setting before submission', async () => {
  await show(next(0, { engine_caps: { ...p.NEXT, storage_dir: true } }));
  await open('clone');
  const mode = one('[role="switch"]', copyForm());
  const [name, storage] = all('input', copyForm());
  await click(mode);
  await type(name, '完整副本');
  await type(storage, 'Y:\\Games');
  assert.equal(mode.getAttribute('aria-checked'), 'false');
  assert.equal(mode.getAttribute('aria-disabled'), 'true');
  await click(mode);
  p.fire(copyForm(), 'submit');
  await settle();
  assert.deepEqual(posts(), [['/api/instances/0/clone', { title: '完整副本', storage_dir: 'Y:\\Games' }]]);
});

test('a copy: space on the source drive does not block a copy to another drive', async () => {
  await show(next(0, { engine_caps: { ...p.NEXT, storage_dir: true }, path: 'D:\\Games\\mas_0.avd',
    data_space: { host_bytes: 23 * GB, host_free_bytes: 3 * GB } }));
  await open('clone');
  assert.match(copyForm().textContent, /Windows.*无法使用或编辑按键映射/);
  assert.equal(one('[role="switch"]', copyForm()).getAttribute('aria-disabled'), 'true', 'the source uses a custom folder');
  assert.equal(isOff(button('复制')), false, 'an empty destination uses the installation drive');
  const [name, storage] = all('input', copyForm());
  await type(name, '小号');
  await type(storage, 'd:\\Another');
  assert.equal(isOff(button('复制')), true);
  assert.match(text('.notice-text > span'), /D 盘仅剩 3 GB/);
  await type(storage, ' E:\\Games Folder ');
  assert.equal(isOff(button('复制')), false);
  p.fire(copyForm(), 'submit');
  await settle();
  assert.deepEqual(posts(), [['/api/instances/0/clone', { title: '小号', storage_dir: 'E:\\Games Folder' }]]);
});

test('a copy: no room on the drive, nine already, refused, failed', async () => {
  await show(next(0, { data_space: { host_bytes: 23 * GB, host_free_bytes: 3 * GB } }));
  await open('clone');
  assert.deepEqual([text('.notice b'), text('.notice-text > span'), isOff(button('复制'))], ['磁盘空间不足', '需要 25 GB，X 盘仅剩 3 GB。请清理 X 盘后重试。', true]);
  p.fire(copyForm(), 'submit');
  await settle();
  assert.deepEqual(posts(), []);
  await change(0, { data_space: { host_bytes: 23 * GB, host_free_bytes: 300 * GB } });
  server.refuse['POST /api/instances/0/clone'] = { code: 'invalid_argument', message: '名称不能包含换行' };
  p.fire(copyForm(), 'submit');
  await settle();
  assert.equal(text('.notice b'), '名称不能包含换行');
  await click(button('关闭', one('.notice')));
  await job(0, 'clone', { state: 'failed', error: { code: 'precheck_failed', message: '空间不够', advice: '请清理磁盘' } });
  assert.deepEqual([text('.notice b'), text('.notice-text > span'), !!copyForm()], ['操作失败', '空间不够\n请清理磁盘', true]);
  S.jobs.clear();
  await show(...Array.from({ length: 9 }, (_, k) => next(k)));
  assert.deepEqual([text('.notice b'), text('.notice-text > span'), copyForm()], ['实例已达上限（9 台）', '删除不需要的实例后才能复制', null]);
});

// ---- 实例信息
const facts = () => Object.fromEntries(all('.fact').map((x) => [x.querySelector('dt').textContent, [x.querySelector('.fact-value').children[0].textContent, all('small', x)[0]?.textContent].filter(Boolean).join('|')]));
const NET = { serial: 'emulator-20000', adb_address: '127.0.0.1:20001', ports: { console: 20000, adb: 20001, grpc: 28000 }, path: 'X:\\ModAVD\\avd\\mas_0.avd' };
test('the facts of an instance, on and off', async () => {
  const started = new Date(Date.now() - (134 * 60 + 5) * 1000).toISOString();
  await show(next(0, { ...ON, ...NET, pid: 10371, started_at: started, renderer: 'NVIDIA', screencap: { shm: 'SHM_20000', shm_ready: true }, config: { width: 1920, height: 1080, dpi: 280 } }));
  S.list.adb_server_port = 20050;
  await open('info');
  assert.deepEqual(facts(), { 状态: '运行中，已运行 2 小时 14 分钟', 进程: 'PID 10371', 编号: '0', 'ADB 地址': '127.0.0.1:20001', 序列号: 'emulator-20000', 端口: '控制台 20000，gRPC 28000', 'ADB 服务端口': '20050',
    安卓版本: '17', 机型: '系统默认', 分辨率: '1920 × 1080，DPI 280', 图形渲染: 'NVIDIA', 共享内存截图: '可用|SHM_20000', 占用空间: '23 GB', 文件路径: 'X:\\ModAVD\\avd\\mas_0.avd' });
  await change(0, { window: false, started_at: new Date().toISOString() });
  assert.equal(facts().状态, '后台运行中，已运行 不到 1 分钟');
  await change(0, { ...OFF, pid: 0, started_at: '', renderer: '', screencap: {}, initialized: false });
  assert.deepEqual([facts().状态, facts().进程, facts().图形渲染, facts().共享内存截图], ['已关机|' + T.card.first, undefined, '开机后才能查看', '开机后才能使用']);
  assert.ok(['复制 ADB 地址', '复制序列号', '复制文件路径', '打开文件夹'].every((x) => button(x)));
  await click(button('打开文件夹'));
  assert.deepEqual(posts(), [['/api/open', { what: 'instance', index: 0 }]]);
});

test('in English, instance facts retain literal values and use localized punctuation', async () => {
  server.answer['PUT /api/locale'] = { language: 'en', messages: { '运行中，已运行 {time}': 'running for {time}' } };
  await setPreference('en');
  try {
    const raw = { ...NET, path: 'x:\\mixedCase\\mas_0.avd', renderer: 'lavapipe' };
    await show(next(0, { ...ON, ...raw, started_at: new Date().toISOString(), config: { width: 1280, height: 720, dpi: 240 } }));
    await open('info');
    const actual = facts();
    assert.deepEqual([actual.序列号, actual.文件路径, actual.图形渲染, actual.分辨率], [raw.serial, raw.path, raw.renderer, '1280 × 720, DPI 240']);
    assert.match(actual.状态, /^Running for /);
  } finally {
    server.answer['PUT /api/locale'] = { language: 'zh-CN', messages: {} };
    await setPreference('zh-CN');
  }
});

// ModAVD/ModAVD#612
test('the renderer: no graphics card by choice, by a driver that fails, or measured with another setting', async () => {
  const at = async (x) => { await show(x); await open('info'); return facts().图形渲染; };
  const soft = { renderer: 'lavapipe', software_renderer: true };
  assert.equal(await at(next(0, { ...soft, gpu_mode: 'host' })), 'lavapipe|' + T.strip.softWhy);
  assert.equal(await at(next(0, { ...soft, gpu_mode: 'software' })), 'lavapipe|' + T.info.soft);
  assert.equal(await at(next(0, { ...soft, gpu_mode: 'host', renderer_stale: true })), 'lavapipe|' + T.info.stale);
  assert.equal(await at(next(0, { ...ON, renderer: '' })), '未知', 'it runs, and does not say');
  for (const gpu_mode of ['host', 'software']) assert.equal(await at(inst(0, { ...soft, gpu_mode })), 'lavapipe|' + T.strip.softWhy, 'classic ignores the setting');
});

test('the files of the storage are looked at only when asked; only what is known is written', async () => {
  await show(next(0));
  server.answer['GET /api/instances/0/disk'] = { index: 0, logical_bytes: 64 * GB, on_disk_bytes: 2 * GB, sparse: true, backing: { logical_bytes: 64 * GB, on_disk_bytes: GB } };
  await open('info');
  const reads = () => server.sent.filter(([, path]) => path.endsWith('/disk')).length;
  assert.equal(reads(), 0);
  server.refuse['GET /api/instances/0/disk'] = '读不出';
  await click(button('查看详情'));
  assert.equal(text('.notice b'), '读不出');
  server.refuse = {};
  await click(button('查看详情'));
  const got = facts();
  assert.deepEqual([got.逻辑大小, got.实际占用, got.稀疏文件, got['后备文件 · 实际占用'], got['后备文件 · 稀疏文件'], button('查看详情'), one('.notice')], ['64.0 GB', '2.0 GB', '是', '1.0 GB', undefined, undefined, null]);
  await show(inst(0, { engine: 'later', engine_caps: { known: false, disk: {} } }));
  await open('info');
  assert.deepEqual([facts().安卓版本, button('查看详情')], [undefined, undefined]);
});

test('disk details show the warning when the shared backing cannot be confirmed', async () => {
  await show(next(0));
  server.answer['GET /api/instances/0/disk'] = { index: 0, logical_bytes: 64 * GB, warnings: ['无法确认共享数据盘完整'] };
  await open('info');
  await click(button('查看详情'));
  assert.equal(facts()['后备文件 · 实际占用'], undefined);
  assert.equal(text('.notice b'), '无法确认共享数据盘完整');
});

test('a broken language section is named, and nothing is asked of Android for it', async () => {
  await show(inst(0, { ...ON, regional: { language: 'host', time_zone: 'host', error: 'regional.timeZone 无效' } }));
  await open('info');
  assert.deepEqual([text('.notice b'), text('.notice-text > span'), server.sent], ['语言和时区配置无效', 'regional.timeZone 无效\n' + T.info.regionalDo, []]);
});
