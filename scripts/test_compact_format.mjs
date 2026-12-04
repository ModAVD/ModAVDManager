import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import vm from 'node:vm';

const source = await readFile(new URL('../internal/ui/web/js/format.js', import.meta.url), 'utf8');
const fmt = await import(new URL('../internal/ui/web/js/format.js', import.meta.url));
const i18n = await import(new URL('../internal/ui/web/js/i18n.js', import.meta.url));
const { diskCompactText } = fmt;
const read = (name) => readFile(new URL(`../internal/ui/web/js/${name}`, import.meta.url), 'utf8');
const moduleBody = (s) => s.replace(/^import .*;\r?\n/gm, '').replace(/^export /gm, '');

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
