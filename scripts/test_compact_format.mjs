import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import vm from 'node:vm';

const source = await readFile(new URL('../internal/ui/web/js/format.js', import.meta.url), 'utf8');
const fmt = await import(new URL('../internal/ui/web/js/format.js', import.meta.url));
const i18n = await import(new URL('../internal/ui/web/js/i18n.js', import.meta.url));
const { receiptOf } = await import(new URL('../internal/ui/web/js/receipts.js', import.meta.url));
const { diskCompactText } = fmt;
const read = (name) => readFile(new URL(`../internal/ui/web/js/${name}`, import.meta.url), 'utf8');
const moduleBody = (s) => s.replace(/^import .*;\r?\n/gm, '').replace(/^export /gm, '');

// what 最近任务和消息 says about these; the status line only names the outcome
test('a changed OpenGL ES version and an installed store keep their details for the task list', () => {
  const on = fmt.gles32Text('gles32-on', { state: 'on', prop: '196610', restarted: true, notes: ['清除数据'] });
  for (const part of [/ro\.opengles\.version=196610/, /冷启动过一次/, /清除数据/]) assert.match(on, part);
  assert.match(fmt.gles32Text('gles32-off', { state: 'off', prop: '196609', restarted: true }), /改回报 GLES 3\.1/);
  assert.match(fmt.playStoreText('playstore-install', { state: 'installed', restarted: true }), /冷启动过一次/);
});
test('compact text reports small growth without claiming a saving', () => {
  const text = diskCompactText({ before_on_disk_bytes: 2 ** 30, after_on_disk_bytes: 2 ** 30 + 1, freed_bytes: 0 });
  assert.match(text, /增加 1 B/);
  assert.doesNotMatch(text, /缩到|释放|省下/);
});
test('compact text reports shrinkage and unchanged allocation', () => {
  assert.match(diskCompactText({ before_on_disk_bytes: 2 ** 30, after_on_disk_bytes: 0, freed_bytes: 2 ** 30 }), /释放 1.0 GB/);
  assert.match(diskCompactText({ before_on_disk_bytes: 4096, after_on_disk_bytes: 4096, freed_bytes: 0 }), /释放 0 B/);
});
test('compact text uses signed delta when host sizes exceed exact JavaScript integers', () => {
  const text = diskCompactText({ before_on_disk_bytes: 2 ** 54, after_on_disk_bytes: 2 ** 54, freed_bytes: 0, on_disk_delta_bytes: 1 });
  assert.match(text, /增加 1 B/);
});
test('compact text distinguishes skip from rewrite', () => {
  const text = diskCompactText({ before_on_disk_bytes: 4096, after_on_disk_bytes: 4096, freed_bytes: 0, skipped: true, reclaim_threshold_bytes: 16 * 2 ** 20 });
  assert.match(text, /不足 16 MB，已跳过重写/);
  assert.match(text, /占用 4 KB/);
});

// The receipt only says whether space was freed; how much it grew and why it was skipped are in 问题反馈 (diskCompactText, above).
test('compact notifications: growth, skip, and a stale snapshot does not reopen a done job', async () => {
  const notices = [];
  const S = { jobs: new Map(), watch: new Set(), logs: [] };
  const scope = { ...i18n, ...fmt, S, instance: () => null, update() {}, receiptOf, zoomIn() {}, inDialog: () => false, toast: (r) => notices.push(r) };
  vm.runInNewContext(moduleBody(await read('actions.js')) + '\nglobalThis.accept = onJob;', scope);
  const send = (id, kind, result) => {
    S.watch.add(id);
    scope.accept({ id, index: 2, kind, state: 'done', result });
    return notices.at(-1);
  };
  const growth = send('growth', 'disk-compact', { before_on_disk_bytes: 32 * 2 ** 20, after_on_disk_bytes: 33 * 2 ** 20, on_disk_delta_bytes: 2 ** 20, freed_bytes: 0 });
  assert.deepEqual([growth.title, growth.text], ['「emu-2」暂无可释放的空间', undefined], 'growth is never called a saving');
  const skip = send('skip', 'disk-compact', { before_on_disk_bytes: 4096, skipped: true, reclaim_threshold_bytes: 16 * 2 ** 20 });
  assert.deepEqual([skip.title, skip.text], ['「emu-2」暂无可释放的空间', undefined]);
  assert.equal(notices.length, 2);
  // An old progress snapshot must not replace a completed job.
  scope.accept({ id: 'growth', kind: 'disk-compact', state: 'running' });
  assert.equal(S.jobs.get('growth').state, 'done');
  assert.equal(notices.length, 2);
});

test('最近任务 shows the name the user gave, never mas_N; the file name and the number are the hover text', async () => {
  const element = () => ({ hidden: false, style: {}, classList: { toggle() {} }, replaceChildren(...kids) { this.kids = kids; } });
  const row = () => Object.fromEntries(['title', 'meta', 'pill', 'prog', 'acts', 'cancel', 'cancelHint', 'why', 'err', 'warn', 'res', 'det', 'sum', 'msg', 'pctEl', 'bar', 'fill'].map((k) => [k, element()]));
  const insts = { 2: { index: 2, name: 'mas_2', title: '明日方舟 · 主号' }, 3: { index: 3, name: 'mas_3', title: 'mas_3' } };
  const scope = { ...i18n, ...fmt, S: { logs: [] }, instance: (i) => insts[i] || null, setText: (el, text) => { el.text = text; }, attr: (el, k, v) => { el[k] = v; }, h: element, icon: element };
  vm.runInNewContext(moduleBody(await read('panels.js')) + '\nglobalThis.render = updateJob;', scope);
  const common = { created_at: '2026-11-05T00:00:00Z', finished_at: '2026-11-05T00:00:02Z', kind: 'stop', state: 'done' };
  const named = row();
  scope.render(named, { ...common, id: 'a', index: 2 });
  assert.deepEqual(named.title.kids, ['关机「明日方舟 · 主号」']);
  assert.equal(named.title.title, 'mas_2 · 编号 2');
  // no title of its own: the card says emu-N, and mas_N stays out of the row
  const plain = row();
  scope.render(plain, { ...common, id: 'b', index: 3 });
  assert.deepEqual(plain.title.kids, ['关机「emu-3」']);
  assert.equal(plain.title.title, 'mas_3 · 编号 3');
  // an instance that is not in the list (yet / any more) has no hover text
  const gone = row();
  scope.render(gone, { ...common, id: 'c', index: 6 });
  assert.equal(gone.title.title, null);
  // a job of the root: no instance, no hover text
  const rootJob = row();
  scope.render(rootJob, { ...common, id: 'd', index: -1, kind: 'components' });
  assert.equal(rootJob.title.title, null);
  for (const r of [named, plain, gone, rootJob]) assert.doesNotMatch(JSON.stringify(r.title.kids), /mas_/);
});

test('activity shows compact cancellation while running and the result when done', async () => {
  const element = () => ({ hidden: false, style: {}, classList: { toggle() {} }, replaceChildren() {} });
  const row = () => Object.fromEntries(['title', 'meta', 'pill', 'prog', 'acts', 'cancel', 'cancelHint', 'why', 'err', 'warn', 'res', 'det', 'sum', 'msg', 'pctEl', 'bar', 'fill'].map((k) => [k, element()]));
  const scope = { ...i18n, ...fmt, S: { logs: [] }, instance: () => null, setText: (el, text) => { el.text = text; }, attr() {}, h: element, icon: element };
  vm.runInNewContext(moduleBody(await read('panels.js')) + '\nglobalThis.render = updateJob;', scope);
  const r = row();
  const common = { id: 'one', index: 2, created_at: '2026-11-05T00:00:00Z', finished_at: '2026-11-05T00:00:02Z' };
  scope.render(r, { ...common, kind: 'disk-compact', state: 'running', finished_at: undefined, progress: { done: 1, total: 10 } });
  assert.equal(r.acts.hidden, false);
  assert.equal(r.cancel.text, '取消整理');
  assert.match(r.meta.text, /已进行/);
  scope.render(r, { ...common, kind: 'disk-compact', state: 'done', result: { before_on_disk_bytes: 2 ** 54, after_on_disk_bytes: 2 ** 54, on_disk_delta_bytes: 1, freed_bytes: 0 } });
  assert.match(r.res.text, /增加 1 B/);
  assert.equal(r.acts.hidden, true);
  assert.equal(r.pill.text, '完成');
  assert.match(r.meta.text, /用时/);
});

test('an unfinished import says what is in the target and how a retry goes', () => {
  const text = fmt.gameImportText([{
    package: 'example.game', name: 'Example', apk_bytes: 100, resource_bytes: 200,
    apk_hash: 'match', incomplete: true, error: '已取消',
    skipped_dirs: ['data/example.game/files/denied'],
    resources_done: ['/sdcard/Android/data/example.game/files'],
    resources_left: ['/sdcard/Android/obb/example.game/main.obb'], retry: 'safe',
  }]);
  assert.match(text, /安装包哈希一致/);
  assert.ok(text.includes('源端无权读取，已跳过目录：data/example.game/files/denied'), text);
  assert.match(text, /已取消/);
  assert.match(text, /已写入资源：\/sdcard\/Android\/data\/example\.game\/files/);
  assert.match(text, /未完成的资源：\/sdcard\/Android\/obb\/example\.game\/main\.obb/);
  assert.match(text, /可以直接重试/);
  const blocked = fmt.gameImportText([{ package: 'other.app', apk_hash: 'mismatch', incomplete: true, retry: 'overwrite' }]);
  assert.match(blocked, /覆盖导入/);
  assert.doesNotMatch(blocked, /可以直接重试/);
});

test('a partial local import keeps exact skipped directories in the activity without asking for a retry', () => {
  const denied = ['data/example.game/files/locked[1]', 'obb/example.game/hidden'];
  const text = fmt.gameImportText([{
    package: 'example.game', resource_bytes: 18, skipped_dirs: denied,
  }]);
  assert.ok(text.includes('源端无权读取，已跳过目录：' + denied.join('、')), text);
  assert.doesNotMatch(text, /重试/);
});

test('the app list says denied directories are retried as the game, not that they will be skipped', () => {
  const text = fmt.importPartialHint(['data/example.game/files', 'obb/example.game']);
  assert.ok(text.includes('改用游戏自己的身份再读'), text);
  assert.ok(text.includes('data/example.game/files、obb/example.game'), text);
  assert.doesNotMatch(text, /将跳过/);
  // Only the result of the import names what was really skipped.
  assert.doesNotMatch(fmt.gameImportText([{ package: 'example.game', resource_bytes: 1 }]), /源端无权读取/);
});

test('the app list never promises to skip, and only the result names what was skipped', () => {
  const hints = [fmt.importUnreadableHint(3), fmt.importPartialHint(['data/x'])];
  assert.ok(hints[0].includes('3 个文件普通权限读不了，导入时改用游戏自己的身份再读，仍读不了的才跳过'), hints[0]);
  for (const text of hints) {
    assert.doesNotMatch(text, /将跳过|会跳过|will be skipped/);
    assert.match(text, /仍读不了的才跳过/);
  }
  assert.match(fmt.gameImportText([{ package: 'example.game', skipped_files: 1 }]), /跳过 1 个读不了的文件/);
});

test('a canceled or unfinished comparison never suggests overwrite', () => {
  for (const r of [
    { package: 'canceled.app', error: '已取消', incomplete: true, retry: 'safe' },
    { package: 'unfinished.app', error: 'sha256sum: I/O error', retry: 'safe' },
  ]) {
    const text = fmt.gameImportText([r]);
    assert.doesNotMatch(text, /不同/);
    assert.doesNotMatch(text, /覆盖/);
    assert.match(text, /可以直接重试/);
  }
});

test('disk-reclaim activity renders numbered progress without rounding up to completion', async () => {
  const element = () => ({ style: {}, classList: { toggle(k, on) { this[k] = on; } }, replaceChildren() {} });
  const r = Object.fromEntries(['title', 'meta', 'pill', 'prog', 'acts', 'cancel', 'cancelHint', 'why', 'err', 'warn', 'res', 'det', 'sum', 'msg', 'pctEl', 'bar', 'fill'].map((k) => [k, element()]));
  const scope = { ...i18n, ...fmt, S: { logs: [] }, instance: () => null, setText: (el, text) => { el.text = text; }, attr() {}, h: element, icon: element };
  vm.runInNewContext(moduleBody(await read('panels.js')) + '\nglobalThis.render = updateJob;', scope);
  const j = { id: 'r1', index: 3, created_at: '2026-11-05T00:00:00Z', kind: 'disk-reclaim', state: 'running' };
  for (const [done, text, width] of [[0, '0%', '0.0%'], [475, '47%', '47.5%'], [999, '99%', '99.9%'], [1000, '100%', '100.0%']]) {
    scope.render(r, { ...j, progress: { message: '实例 3 第 5/5 步：正在整理磁盘', done, total: 1000 } });
    assert.equal(r.msg.text, '第 5/5 步：正在整理磁盘');
    assert.equal(r.pctEl.text, text);
    assert.equal(r.bar.classList.indet, false);
    assert.equal(r.fill.style.width, width);
  }
});

test('reclaim text says what happened to the trim and the power state', () => {
  const done = fmt.diskReclaimText({
    trim_confirmed: true, restarted: true,
    compact: { before_on_disk_bytes: 3 * 2 ** 30, after_on_disk_bytes: 2 * 2 ** 30, freed_bytes: 2 ** 30 },
  });
  assert.match(done, /释放 1\.0 GB/);
  assert.match(done, /回收已确认完成/);
  assert.match(done, /按原来的方式开回来/);
  const late = fmt.diskReclaimText({
    trim_timed_out: true, stopped: true,
    compact: { before_on_disk_bytes: 4096, after_on_disk_bytes: 4096, freed_bytes: 0, skipped: true, reclaim_threshold_bytes: 16 * 2 ** 20 },
  });
  assert.match(late, /已跳过重写/);
  assert.match(late, /回收没确认完成/);
  assert.match(late, /做完已经关掉/);
  const why = fmt.diskReclaimText({ trim_message: 'Trim failed on /data', stopped: true, compact: {} });
  assert.match(why, /回收没确认完成：Trim failed on \/data/);
  // no root this boot: no trim was tried, only the compact
  const noRoot = fmt.diskReclaimText({
    reclaim_skipped: true, reclaim_message: '这次开机的实例没有 root', stopped: true,
    compact: { before_on_disk_bytes: 3 * 2 ** 30, after_on_disk_bytes: 2 * 2 ** 30, freed_bytes: 2 ** 30 },
  });
  assert.match(noRoot, /没回收，只整理：这次开机的实例没有 root/);
  assert.doesNotMatch(noRoot, /回收没确认完成/);
});
