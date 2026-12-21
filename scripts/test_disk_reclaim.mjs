// Run: node --test scripts/test_disk_reclaim.mjs
// 整理磁盘 is the whole manual reclaim now (API.md "disk-reclaim"): a running instance is asked first and comes back
// the same way, a stopped one just goes. Runs the page's own disk-reclaim.js, stubbing its browser neighbours.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import vm from 'node:vm';

const fmt = await import(new URL('../internal/ui/web/js/format.js', import.meta.url));
const source = await readFile(new URL('../internal/ui/web/js/disk-reclaim.js', import.meta.url), 'utf8');
const moduleBody = (s) => s.replace(/^import .*;\r?\n/gm, '').replace(/^export /gm, '');

// page(instances): disk-reclaim.js in a small fake page; returns its open function and what it did.
function page(instances) {
  const dialogs = [], posts = [];
  const diskReclaim = (i, yes) => posts.push({ i, yes });
  const scope = {
    t: (s, p) => (p ? s.replace(/\{(\w+)\}/g, (_, k) => (k in p ? String(p[k]) : `{${k}}`)) : s),
    tNode: (s, p) => s.replace(/\{(\w+)\}/g, (_, k) => p[k]?.kids?.[0] ?? p[k]?.props?.text ?? String(p[k])),
    h: (tag, props, ...kids) => ({ tag, props, kids }),
    icon: (name) => 'icon:' + name,
    instance: (i) => instances[i],
    openDialog: (o) => {
      const ctl = { options: o, onClose: [], closed: false, close() { if (!this.closed) { this.closed = true; for (const fn of this.onClose) fn(); } } };
      dialogs.push(ctl);
      return ctl;
    },
    A: { diskReclaim },
    quoted: (inst, i) => `「${inst.title}」`,
  };
  vm.runInNewContext(moduleBody(source) + '\nglobalThis.open = openDiskReclaim;', scope);
  return { open: scope.open, dialogs, posts };
}

test('a running instance is asked first, then shut down and brought back', () => {
  const p = page({ 3: { index: 3, title: '明日方舟', running: true } });
  p.open(3);
  assert.equal(p.posts.length, 0);
  const d = p.dialogs[0];
  assert.equal(d.options.title, '要关机整理磁盘吗？');
  const text = JSON.stringify(d.options.body);
  assert.match(text, /要关机整理，做完按原来的方式开回来/);
  assert.match(text, /「明日方舟」正开着/);
  // asking again while the question is open opens nothing more
  p.open(3);
  assert.equal(p.dialogs.length, 1);
  d.options.onSubmit();
  assert.equal(d.closed, true);
  assert.deepEqual(p.posts, [{ i: 3, yes: true }]);
  // asking again is possible once it closed
  p.open(3);
  assert.equal(p.dialogs.length, 2);
});

test('a stopped instance just goes, no question', () => {
  const p = page({ 4: { index: 4, title: '星铁', running: false } });
  p.open(4);
  assert.equal(p.dialogs.length, 0);
  assert.deepEqual(p.posts, [{ i: 4, yes: false }]);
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
