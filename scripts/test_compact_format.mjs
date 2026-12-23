import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import vm from 'node:vm';

const fmt = await import(new URL('../internal/ui/web/js/format.js', import.meta.url));
const i18n = await import(new URL('../internal/ui/web/js/i18n.js', import.meta.url));
const { receiptOf } = await import(new URL('../internal/ui/web/js/receipts.js', import.meta.url));
const read = (name) => readFile(new URL(`../internal/ui/web/js/${name}`, import.meta.url), 'utf8');
const moduleBody = (s) => s.replace(/^import .*;\r?\n/gm, '').replace(/^export /gm, '');

// The receipt only says whether space was freed.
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
