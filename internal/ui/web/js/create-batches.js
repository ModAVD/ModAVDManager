// Batch creation uses one server-side cancel request. Never simulate it by canceling each job in succession.
import { t } from './i18n.js';
import { h, btn, icon, keyed, setText, attr } from './dom.js';
import { S, newestFirst } from './store.js';
import { cancelCreateBatch, loadCreateBatch } from './actions.js';
import { openActivity } from './panels.js';

export function createBatchStats(batch) {
  const jobs = [...batch.jobs.values()].sort(newestFirst);
  const counts = { done: 0, canceled: 0, notStarted: 0, failed: 0, active: 0, queued: 0 };
  for (const j of jobs) {
    if (j.state === 'done') counts.done++;
    else if (j.state === 'failed') counts.failed++;
    else if (j.state === 'canceled') {
      if (j.batch_stage === 'not_started') counts.notStarted++;
      else counts.canceled++;
    } else if (j.batch_stage === 'active') counts.active++;
    else counts.queued++;
  }
  const detail = jobs.find(j => j.state === 'failed') || jobs.find(j => j.batch_stage === 'active') || jobs[0];
  return { ...counts, total: jobs.length, running: counts.active + counts.queued > 0, first: jobs[0], detail };
}

const rows = new Map();
export function renderCreateBatches(parent) {
  if (!parent) return;
  const views = [...S.createBatches.values()].map(b => ({ b, ...createBatchStats(b) })).filter(v => v.first)
    .sort((a, b) => newestFirst(a.first, b.first));
  // Keep the latest result even if a different batch is still running. No wall of old banners.
  const latestResult = views.find(v => !v.running);
  const visible = views.filter(v => v.running || v === latestResult);
  for (const { b } of visible) {
    if (!b.loaded) void loadCreateBatch(b.id);
  }
  parent.hidden = !visible.length;
  keyed(parent, rows, visible, v => v.b.id, makeRow, fillRow);
}

function makeRow({ b }) {
  const title = h('h2');
  const info = h('p');
  const word = h('span');
  const cancel = btn('btn btn-secondary btn-sm', [icon('x'), word], () => cancelCreateBatch(b.id), {
    title: t('已完成的实例会保留，排队的实例不会开建。'),
  });
  const detail = btn('btn btn-ghost btn-sm', t('查看详情'), () => detail.job && openActivity(detail.job));
  const retry = btn('btn btn-secondary btn-sm', t('重试'), () => loadCreateBatch(b.id, true));
  const el = h('section', { class: 'create-batch', 'data-batch-id': b.id },
    h('div', { role: 'status', 'aria-atomic': 'true' }, title, info), cancel, detail, retry);
  return { el, title, info, cancel, word, detail, retry };
}

function fillRow(r, v) {
  r.retry.hidden = !v.b.readFailed;
  r.retry.disabled = v.b.reading;
  if (v.b.readFailed) {
    setText(r.title, v.b.reading ? t('正在读取批次详情…') : t('无法读取批次详情'));
    setText(r.info, '');
    r.cancel.hidden = r.detail.hidden = true;
    return;
  }
  const stopping = v.b.cancelRequested || v.b.cancelPending;
  // A reconnect may have seen only earlier, finished members. Until GET completes, this is not a final result.
  const awaitingDetails = !v.b.loaded && !v.running;
  setText(r.title, awaitingDetails ? t('正在读取批次详情…') : v.running ? stopping ? t('正在取消本批新建…') :
    v.b.loaded ? t('正在依次新建 {n} 台实例', { n: v.total }) : t('正在批量新建实例') : t('本批新建已结束'));
  const pieces = [];
  if (!v.b.loaded) {
    if (!awaitingDetails) pieces.push(t('正在读取批次详情…'));
  } else if (!v.running || stopping) pieces.push(t('已完成 {n} 台', { n: v.done }),
    t('已取消 {n} 台', { n: v.canceled }), t('未开始 {n} 台', { n: v.notStarted }));
  else {
    pieces.push(t('已完成 {n} 台', { n: v.done }), t('正在新建 {n} 台', { n: v.active }), t('排队 {n} 台', { n: v.queued }));
    if (v.canceled) pieces.push(t('已取消 {n} 台', { n: v.canceled }));
    if (v.notStarted) pieces.push(t('未开始 {n} 台', { n: v.notStarted }));
  }
  if (v.b.loaded && v.failed) pieces.push(t('失败 {n} 台', { n: v.failed }));
  setText(r.info, pieces.join(' · '));
  r.cancel.hidden = !v.running;
  r.cancel.disabled = stopping;
  attr(r.cancel, 'aria-busy', v.b.cancelPending || null);
  setText(r.word, stopping ? t('正在取消…') : t('取消本批新建'));
  r.detail.job = v.detail?.id;
  r.detail.hidden = !v.b.loaded || v.running || !r.detail.job;
}
