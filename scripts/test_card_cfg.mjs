import assert from 'node:assert/strict';
import test from 'node:test';

const { cfgText } = await import(new URL('../internal/ui/web/js/format.js', import.meta.url));

const cfg = { memory_mb: 4096, cpu: 4, fps: 30, data_disk_mode: 'auto', data_partition_gb: 256 };

test('the card shows what the data disk takes on the computer', () => {
  assert.equal(cfgText(cfg, { host_bytes: 12.34 * 2 ** 30 }), '4 核 · 4 GB · 30 帧 · 已占用 12.3 GB');
  const manual = { ...cfg, memory_mb: 1536, data_disk_mode: 'manual', data_partition_gb: 64 };
  const space = { host_bytes: 512 * 2 ** 20 };
  // a fixed data disk: its limit is in the hover text only
  assert.equal(cfgText(manual, space), '4 核 · 1.5 GB · 30 帧 · 已占用 512 MB');
  assert.equal(cfgText(manual, space, true), '4 核 · 1.5 GB · 30 帧 · 存储容量上限 64 GB · 已占用 512 MB');
  assert.equal(cfgText(cfg, space, true), '4 核 · 4 GB · 30 帧 · 已占用 512 MB', 'an automatic data disk has no limit to tell');
});

test('an unknown size is left out, not shown as a dash', () => {
  assert.equal(cfgText(cfg, { host_bytes: -1 }), '4 核 · 4 GB · 30 帧');
  assert.equal(cfgText(cfg, null), '4 核 · 4 GB · 30 帧');
  assert.equal(cfgText(cfg), '4 核 · 4 GB · 30 帧');
  assert.equal(cfgText(cfg, null, true), '4 核 · 4 GB · 30 帧');
});
