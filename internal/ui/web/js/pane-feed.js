// 问题反馈: the logs to send with a report (导出日志, or their folder where the manager cannot collect them), and 操作记录: what was
// done, what failed and what to do about it.
//
// What is listed when the page is opened has been looked at (problems.js), except when it was opened for one record (查看详情 on
// the status line, a card): then only that one has. The page may stay open for hours: what fails meanwhile is listed too, but the
// status line goes on showing it until 知道了, 查看详情, or the page is opened again.

import { T } from './copy.js';
import { h, icon, btn, ibtn, attr, setText, keyed } from './dom.js';
import { comma, colon, cap, lang, enumComma } from './i18n.js';
import { S, update, instance, jobsSorted, subscribe, hostCan, canFetchComponents } from './store.js';
import { api } from './api.js';
import { label, defaultName, parseTime, clock, dur, fmtBytes, shortBytes, stripInst } from './format.js';
import { viewState, look, hasSettings } from './cardlook.js';
import { progressOf } from './steps.js';
import { problems, createFailures, markSeen } from './problems.js';
import { advise, failedWord, whyFailed, whyHalf, whyTask, receiptOf, isFull, inRoot } from './receipts.js';
import { activeJob, latestJob, startJob } from './diagnostics.js';
import { openComponentFetch } from './panels.js';
import { openPane } from './pane.js';
import { act } from './cards.js';
import { section, line, toggle, taskRow, notice, question, meter, showIn, showUsage } from './pane-parts.js';
import { foldRow, rootTask } from './pane-bits.js';
import { pick } from './pane-lists.js';
import { copyText, toast, toastError } from './ui.js';
import * as A from './actions.js';

const GITHUB_ATTACH = 25 * 2 ** 20; // GitHub's limit for a file attached to an issue (ModAVD/ModAVD#316)
const guide = () => (lang() === 'en' ? 'https://modavd.github.io/en/guide/feedback' : 'https://modavd.github.io/guide/feedback');

export const feed = {
  title: T.page.feed,
  open(ctx) {
    const logs = exportPart(ctx);
    const list = records(ctx.field?.one ? ctx.field : null);
    const lines = messages();
    const box = section('', lines.fold.el);
    return {
      body: [logs.el, list.el, box],
      update() {
        logs.set();
        list.set();
        lines.set();
      },
      // {job, inst, one, records}: that record, or the top of them
      show: list.go,
      escape: list.escape,
    };
  },
};

// ---- 导出日志
const wanted = new Map(); // index -> what the user chose, kept while the window is open
// only for the instances that are there: a new one may get the number of one that is gone
const keepThere = (map) => { if (S.list) for (const i of map.keys()) if (!instance(i)) map.delete(i); };
subscribe(() => keepThere(wanted)); // also while the page is closed
let wantFull = false;

function exportPart({ signal }) {
  let recent = null; // the instances that ran lately, null until the server has said
  let posting = false;
  let config = null; // {text, copied}: shown after it was asked for
  const usual = new Map(); // index -> whether it is in without a choice of the user: as it was when the page opened

  const go = btn('btn btn-primary is-wide is-lead', [icon('download'), T.act.log], () => void run());
  const again = btn('btn btn-secondary is-wide is-lead', [icon('download'), T.feed.again], () => void run());
  const before = h('p', { class: 'tip is-mid', text: T.feed.before });
  const task = taskRow();
  const done = notice();
  const noList = h('p', { class: 'tip', text: T.feed.noList, hidden: true });

  // what came with the file: where it is, what is in it, what may be made public
  const path = h('p', { class: 'mono-text' });
  const about = h('p', { class: 'say-text' });
  const left = h('p', { class: 'tip' });
  const mas = h('p', { class: 'tip', text: T.feed.noMas });
  const inside = foldRow(T.feed.inside, path, about, left, mas);

  // which instances are in it
  const boxes = h('div', { role: 'group', 'aria-label': T.feed.which });
  const ticks = new Map();
  const full = toggle(T.feed.full, (on) => { wantFull = on; update(); });
  const fullLine = line(T.feed.full, full.el, { note: T.feed.fullNote });
  const which = foldRow(T.feed.which, boxes, fullLine.el);

  const copyConfig = btn('line is-entry', [h('span', { class: 'line-name' }, h('span', { text: T.feed.cfg })), icon('copy')], async () => {
    try {
      const { text = '' } = await api.get('/api/diag/report-config', { signal });
      config = { text, copied: await copyText(text) };
      if (config.copied) toast({ icon: 'copy', title: T.feed.copied });
      update();
    } catch (e) { toastError(e); }
  });
  const configNote = h('p', { class: 'tip is-bad', role: 'alert', text: T.feed.uncopied, hidden: true });
  const configText = h('pre', { class: 'loglines', tabindex: '0', 'aria-label': T.feed.cfg, hidden: true });
  const folder = btn('line is-entry', [h('span', { class: 'line-name' }, h('span', { text: T.feed.dir })), icon('folder')], () => A.openFolder('logs'));
  const how = h('a', { class: 'line is-entry', href: guide(), target: '_blank', rel: 'noopener noreferrer' }, h('span', { class: 'line-name' }, h('span', { text: T.feed.how })), icon('expand'));

  const included = (inst) => wanted.get(inst.index) ?? usual.get(inst.index) ?? false;
  const list = () => (recent && S.list ? S.list.instances : []);

  async function run() {
    if (posting || activeJob('collect-info') || !recent) return;
    posting = true;
    update();
    const chosen = list().filter(included);
    const body = { instances: chosen.map((x) => x.index) };
    if (S.info?.bug_report_supported === true && wantFull && chosen.some((x) => x.running)) body.bug_report = true;
    try { await startJob(api.post('/api/diag/collect', body)); } catch (e) { toastError(e); } finally {
      posting = false;
      update();
    }
  }

  api.get('/api/diag/recent-instances', { signal }).then((r) => { recent = new Set(r.instances); }).catch(() => { recent = new Set(); }).finally(update);

  return {
    el: section('', task.el, done.el, go, before, again, noList, inside.el, which.el, copyConfig, configNote, configText, folder, how),
    set() {
      const can = hostCan('reports');
      copyConfig.hidden = !can;
      folder.hidden = can || !hostCan('open_folders');
      const job = activeJob('collect-info');
      const last = job ? null : latestJob('collect-info');
      const r = last?.state === 'done' && last.result;
      const failed = last?.state === 'failed' && last;
      const big = r && r.zip_bytes > GITHUB_ATTACH;
      task.set(job ? rootTask(job) : null);
      done.set(r ? { tone: big ? 'warn' : 'ok', title: T.done.log(r.zip_size || fmtBytes(r.zip_bytes)), text: big ? T.feed.big : r.folder ? T.feed.localAt(r.folder) : T.feed.local, acts: A.folderAct('collect-info', undefined, last.id) }
        : failed ? { tone: 'err', title: T.feed.bad, text: whyTask(failed).text, acts: [isFull(failed) && inRoot(failed) && showUsage, { text: T.act.retry, run: () => void run() }].filter(Boolean) } : null);
      showIn(go, can && !job && !r && !failed);
      showIn(again, !!r);
      before.hidden = go.hidden;
      const wait = posting || !recent || (!S.list && !S.loadError);
      for (const b of [go, again]) attr(b, 'aria-disabled', wait ? 'true' : null);
      noList.hidden = !can || !!S.list || !S.loadError;

      inside.shown(!!r);
      if (r) {
        setText(path, r.zip_path);
        setText(about, (r.privacy_note || '').replaceAll('\r\n', '\n'));
        setText(left, r.problems?.length ? T.feed.left(r.problems.length) : '');
        left.hidden = !r.problems?.length;
        mas.hidden = r.mas_found !== false;
      }

      const insts = list();
      keepThere(usual);
      for (const x of insts) if (!usual.has(x.index)) usual.set(x.index, !!x.running || recent.has(x.index));
      keyed(boxes, ticks, insts, (x) => x.index, tickRow, (row, x) => row.set({ name: label(x), on: included(x) }));
      const n = insts.filter(included).length;
      which.shown(can && insts.length > 0);
      which.set(!n ? T.feed.none : n === insts.length ? T.feed.all : T.unit.sets(n));
      // GET /api/info says whether this host has it; only a running instance can be asked for it
      const offered = S.info?.bug_report_supported === true;
      const canFull = offered && insts.some((x) => x.running && included(x));
      fullLine.el.hidden = !offered;
      full.set(wantFull && canFull, !canFull);
      fullLine.say(canFull ? T.feed.fullNote : insts.some((x) => x.running) ? T.feed.fullPick : T.feed.fullNeed, false);

      configNote.hidden = !config || config.copied;
      configText.hidden = !config?.text;
      if (config) setText(configText, config.text);
    },
  };

  function tickRow({ index }) {
    return pick('checkbox', (on) => { wanted.set(index, on); update(); });
  }
}

// ---- 操作记录
function records(one) {
  const title = h('h3', { text: T.feed.his, tabindex: '-1' });
  const list = h('ul', { class: 'recs' });
  const empty = h('p', { class: 'tip', text: T.feed.empty });
  const el = h('section', { class: 'sec' }, title, list, empty);
  const map = new Map();
  let target = null;
  const saw = (only) => markSeen(problems().filter((p) => !only || (p.job ? p.job === only.job : p.inst === only.inst)));

  saw(one);
  return {
    el,
    set() {
      // instances whose creation was not finished and has no task here first, then the tasks, the newest first
      const items = [...createFailures().map((inst) => ({ key: 'create:' + inst.index, inst })), ...jobsSorted().map((job) => ({ key: job.id, job }))];
      empty.hidden = items.length > 0;
      keyed(list, map, items, (x) => x.key, (x) => recordRow(x.job?.id), (row, x) => row.set(x.job ? ofJob(x.job, row) : ofInstance(x.inst, row)));
    },
    go(field) {
      if (!field) return;
      saw(field.one ? field : null);
      const row = (map.get(field.job) || map.get('create:' + field.inst))?.el || null;
      // it stays marked (a click gives no focus ring, and the row above may read the same): one at a time
      target?.classList.remove('is-target');
      target?.removeAttribute('aria-current');
      target = row;
      row?.classList.add('is-target');
      row?.setAttribute('aria-current', 'true');
      const to = row || (field.records ? title : null);
      to?.scrollIntoView({ block: row ? 'center' : 'start' });
      to?.focus({ preventScroll: true });
    },
    escape: () => [...map.values()].some((row) => row.escape()),
  };
}

// One record. set({state: 'run' | 'ok' | 'bad' | 'no', title, note, time, stamp, progress, cancel: {text, run}, why: what notice takes, warns,
// facts: [[name, value]], lines: more of the reason, remove: the instance that 删除 is about})
function recordRow(id) {
  const id2 = 'rec-' + (id || 'inst');
  const mark = h('span', { class: 'rec-ic' });
  const name = h('b', { id: id2 });
  const note = h('small');
  const time = h('time');
  let now = {};
  const x = ibtn('x', T.act.cancel, () => now.cancel?.run());
  const more = ibtn('chevron', T.feed.more, () => open(under.hidden), 'icon-btn sm rec-more');
  const bar = meter(id2);
  const why = notice();
  const warns = h('ul', { class: 'rec-warns' });
  const facts = h('dl');
  const extra = h('p', { class: 'say-text' });
  const unwait = h('div', { class: 'rec-unwait' }, h('span', { text: T.feed.unwaitNote }), btn('btn btn-secondary btn-sm', T.feed.unwait, () => A.cancelJob(id)));
  const log = h('div', { class: 'loglines' });
  const under = h('div', { class: 'under', hidden: true }, facts, extra, unwait, log);
  let asking = false;
  let removing = false;
  const ask = question(() => { if (!removing) { asking = false; update(); } }, () => void remove());
  const el = h('li', { class: 'rec', tabindex: '-1' }, h('div', { class: 'rec-head' }, mark, h('div', { class: 'rec-name' }, name, note), time, x, more), bar.el, why.el, ask.el, warns, under);
  attr(more, 'aria-expanded', 'false');
  attr(more, 'aria-describedby', id2);

  function open(on) {
    under.hidden = !on;
    attr(more, 'aria-expanded', String(on));
    if (on) fillLog();
  }
  function fillLog() {
    const lines = S.logs.filter((l) => l.job_id === id);
    log.hidden = !lines.length;
    if (log.childNodes.length === lines.length) return;
    log.replaceChildren(...lines.map(logLine));
  }
  async function remove() {
    if (removing || !now.remove) return;
    const was = instance(now.remove);
    removing = true;
    update();
    try {
      await A.remove(now.remove);
      toast({ icon: 'trash', title: T.done.deleted(label(was)) });
    } catch (e) { toastError(e); } finally {
      removing = asking = false;
      update();
    }
  }

  const row = {
    el,
    askRemove() { asking = true; update(); },
    escape() {
      if (!asking) return false;
      if (!removing) { asking = false; update(); }
      return true;
    },
    set(r) {
      const { state } = now;
      now = r;
      if (state !== r.state) {
        mark.replaceChildren(r.state === 'run' ? h('i', { class: 'dot is-warn' }) : icon({ ok: 'ok', bad: 'bad', no: 'x' }[r.state]));
        attr(mark, 'class', 'rec-ic is-' + r.state);
      }
      setText(name, r.title);
      setText(note, r.note);
      note.hidden = !r.note;
      setText(time, r.time);
      attr(time, 'title', r.stamp || null);
      time.hidden = !r.time || r.state === 'run';
      showIn(x, !!r.cancel);
      if (r.cancel) for (const k of ['title', 'aria-label']) attr(x, k, r.cancel.text);
      bar.el.hidden = !r.progress;
      if (r.progress) bar.set(r.progress);
      if (asking && r.remove == null) asking = false;
      why.set(asking ? null : r.why || null);
      ask.set(asking ? { text: T.set.delAsk(label(instance(r.remove))), yes: removing ? T.multi.deleting : T.act.del, bad: true, disabled: removing } : null);
      const said = (r.warns || []).join('\n');
      if (row.said !== said) {
        row.said = said;
        warns.replaceChildren(...(r.warns || []).map((text) => h('li', null, icon('alert'), h('span', { text }))));
      }
      warns.hidden = !said;
      const table = JSON.stringify(r.facts || []);
      if (row.table !== table) {
        row.table = table;
        facts.replaceChildren(...(r.facts || []).map(([dt, dd]) => h('div', null, h('dt', { text: dt }), h('dd', { text: dd }))));
      }
      facts.hidden = !r.facts?.length;
      setText(extra, [...(r.lines || []), r.output].filter(Boolean).join('\n'));
      extra.hidden = !extra.textContent;
      unwait.hidden = !r.unwait;
      const any = !!r.facts?.length || !extra.hidden || !!r.unwait || S.logs.some((l) => l.job_id === id);
      showIn(more, any);
      if (!any && !under.hidden) open(false);
      if (!under.hidden) fillLog();
    },
  };
  return row;
}

// 刚刚, 13:22, 昨天, 12-02
const pad = (n) => String(n).padStart(2, '0');
function when(stamp, now = Date.now()) {
  const ms = parseTime(stamp);
  if (ms == null) return '';
  if (now - ms < 60000) return T.feed.now;
  const d = new Date(ms);
  const day = (x) => new Date(x).toDateString();
  if (day(ms) === day(now)) return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  if (day(ms) === day(now - 86400000)) return T.feed.yesterday;
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}
const took = (sec) => (!(sec > 0) ? '' : sec < 60 ? T.feed.sec(Math.round(sec * 10) / 10) : dur(sec));

const isMake = (job) => job.kind === 'create' || job.kind === 'resume';

// a creation that was not finished: 继续新建 and 删除, while the instance still waits for it
function unfinished(inst, row) {
  const { power } = look(inst, viewState(inst));
  return { remove: inst.index, acts: [power.act === 'resume' && !power.off && { text: T.act.resume, run: () => A.resumeCreate(inst.index) }, { text: T.act.del, run: row.askRemove }].filter(Boolean) };
}

// an instance whose creation failed with no task of this manager behind it (made from the command line)
function ofInstance(inst, row) {
  const { remove, acts } = unfinished(inst, row);
  return { state: 'bad', title: T.job.of(label(inst), T.feed.kind.create), remove, why: { tone: 'err', title: T.feed.half, text: '', acts },
    lines: [inst.creation_error, inst.creation_log && T.card.log(inst.creation_log)] };
}

function ofJob(job, row) {
  const root = job.index < 0;
  const inst = root ? null : instance(job.index);
  const what = T.feed.kind[job.kind] || T.job[job.kind === 'bridge-restore' && inst?.engine === 'next' ? 'bridgeOff' : job.kind] || job.kind;
  const r = { output: job.error?.output, title: root ? what : T.job.of(inst ? label(inst) : defaultName(job.index), what), time: when(job.finished_at || job.created_at), stamp: clock(job.finished_at || job.created_at) };
  if (job.state === 'running') return { ...r, state: 'run', ...running(job, inst) };
  const warns = [...new Set([...(job.warnings || []), ...(job.result?.warnings || [])])];
  if (job.state === 'failed' || (job.state === 'canceled' && isMake(job) && inst?.status === 'create_failed')) return { ...r, warns, ...failure(job, inst, row) };
  if (job.state === 'canceled') return { ...r, state: 'no', note: T.feed.canceled, warns, lines: [job.error?.message, ...games(job)] };

  const result = job.result || {};
  const sec = result.total_seconds || (parseTime(job.finished_at) - parseTime(job.created_at)) / 1000;
  const compact = job.kind === 'disk-reclaim' ? result.compact : job.kind === 'disk-compact' ? result : null;
  const freed = compact && !compact.skipped && compact.freed_bytes >= 2 ** 20 ? T.feed.freed(shortBytes(compact.freed_bytes)) : '';
  // what the status line said when it was done: something to know is seen at once, the rest is under the record
  const said = receiptOf(job, {});
  const text = said && [said.title, said.text].filter(Boolean).join(colon());
  const facts = [];
  if (job.kind === 'start' && result.boot_seconds) facts.push([T.step.boot2, took(result.boot_seconds)], [T.feed.total, took(sec)]);
  return { ...r, state: 'ok', note: freed || took(sec), facts,
    warns: said?.tone === 'warn' && !warns.length ? [text] : warns,
    lines: [said?.tone === 'ok' && text, job.kind === 'start' && result.launched === false && T.feed.wasOn, ...games(job)] };
}

// what is under way: the same step as on the card and in the status line, and what ✕ does
function running(job, inst) {
  if (job.index < 0) {
    const task = rootTask(job);
    return { progress: task.progress, cancel: task.cancel && { text: T.act.cancel, run: task.cancel } };
  }
  const cancelJob = { text: T.act.cancel, run: () => A.cancelJob(job.id) };
  if (!inst) return { progress: progressOf('create', { name: 'queued' }), cancel: cancelJob }; // it waits for its turn
  const v = viewState(inst);
  if (v.job !== job) return { progress: rootTask(job).progress };
  const { progress, power } = look(inst, v);
  const cancel = v.held ? cancelJob : power.off ? null : power.act === 'stop' && v.key === 'starting' ? { text: T.act.cancelBoot, run: () => A.stop(job.index) }
    : power.act === 'cancel-create' ? { text: T.act.cancelNew, run: () => A.cancelCreate(job.index) } : power.act === 'cancel-job' || v.kind === 'import-game' ? cancelJob : null;
  // the start alone is waited for: ending that leaves the emulator going on
  return { progress: progress || rootTask(job).progress, cancel, unwait: job.kind === 'start' && !v.held, lines: [cap(stripInst(job.progress?.message))] };
}

// what went wrong and what to do: the words of the status line. The buttons are only on what still stands like that
function failure(job, inst, row) {
  const e = job.error || {};
  const raw = [e.message, e.advice].filter(Boolean).join('\n');
  const memory = e.code === 'insufficient_memory';
  const usage = isFull(job) && inRoot(job) && showUsage;
  const bad = (title, text, acts = [], more = {}) => ({ state: 'bad', why: { tone: 'err', title, text, acts: acts.filter(Boolean) }, lines: [raw !== [title, text].join('\n') && raw !== text && raw, ...games(job)], ...more });
  const settings = memory && inst && hasSettings(inst) && { text: T.feed.lessMem, run: () => openPane({ id: job.index, field: 'memory_mb' }) };
  // the new engine's own files are missing: only the image can be downloaded, the rest comes with ModAVD (its advice says so)
  const gone = e.code === 'not_ready' && inst?.engine === 'next' ? String(e.details?.missing_components || '').split(',') : [];
  const get = canFetchComponents() && gone.includes('system-image') && !gone.includes('emulator') && { text: T.act.getComp, run: () => openComponentFetch({ engine: 'next' }) };

  if (isMake(job)) {
    const last = jobsSorted().find((j) => j.index === job.index && isMake(j));
    if (!inst || inst.status !== 'create_failed' || last !== job) return bad(failedWord(job.kind, !!inst), whyTask(job).text, [get]);
    const { remove, acts } = unfinished(inst, row);
    const more = { remove, lines: [raw, inst.creation_error !== e.message && inst.creation_error, inst.creation_log && T.card.log(inst.creation_log)] };
    if (job.state === 'canceled') return { ...bad(T.feed.undone, '', acts, more), state: 'no', why: { tone: 'idle', title: T.feed.undone, text: '', acts } };
    if (isFull(job)) return bad(T.st.createN, whyTask(job).text, [usage, ...acts], more);
    return memory ? bad(T.feed.halfMem, T.feed.halfMemTip, acts, more) : bad(T.feed.half, whyHalf(e), [get, ...acts], more);
  }
  if (job.kind === 'start' || job.kind === 'bridge-restore') {
    const v = inst && viewState(inst);
    const { power } = v?.failed === job ? look(inst, v) : {};
    const start = power?.act === 'start' && !power.off && { text: power.text, run: () => act(job.index, 'start') }; // the button of the card
    if (memory) return bad(T.feed.noMem, T.feed.memTip, [start, settings]);
    return bad(failedWord(job.kind), isFull(job) ? whyTask(job).text : whyFailed(e, !!inst && inst.status !== 'offline'), [usage, get, start]);
  }
  const why = e.message ? whyTask(job, inst).text : hostCan('reports') ? T.feed.badWhy : advise('unknown');
  const next = job.kind === 'components' && latestJob('components') === job && { text: T.strip.getOn, run: () => openComponentFetch() };
  return bad(failedWord(job.kind), why, [usage, next, settings]);
}

// an import, a line for every game: also of one that failed or was canceled, for what is in the instance by then
function games(job) {
  if (job.kind !== 'import-game' || !Array.isArray(job.result)) return [];
  const g = T.feed.game;
  return job.result.map((x) => {
    const names = (list) => list.join(enumComma());
    const size = (x.apk_bytes || 0) + (x.resource_bytes || 0);
    const parts = [x.error || x.incomplete ? [x.error ? g.bad : g.part, x.error].filter(Boolean).join(colon()) : g.ok(fmtBytes(size)),
      x.apk_hash === 'mismatch' && g.other, x.skipped_files && g.files(x.skipped_files), x.skipped_dirs?.length && g.dirs(names(x.skipped_dirs)),
      x.resources_done?.length && g.got(names(x.resources_done)), x.resources_left?.length && g.left(names(x.resources_left)),
      x.retry === 'safe' ? g.again : x.retry === 'overwrite' && g.over].filter(Boolean);
    return [T.job.of(x.name || x.package, parts.join(comma())), x.notice].filter(Boolean).join('\n');
  });
}

// ---- 消息: what the manager wrote down
const logLine = (l) => h('span', { class: 'll' + (l.level === 'error' || l.level === 'warn' ? ' ' + l.level : '') }, h('span', { class: 'll-t', text: clock(l.time) }), l.msg);

function messages() {
  const log = h('div', { class: 'loglines', role: 'log', tabindex: '0', 'aria-label': T.feed.msg, 'data-empty': T.feed.noMsg });
  const fold = foldRow(T.feed.msg, log);
  let shown = 0;
  let first = null;
  fold.head.addEventListener('click', () => { log.scrollTop = log.scrollHeight; });
  return {
    fold,
    set() {
      const { logs } = S;
      if (logs[0] !== first || logs.length < shown) { // cut at the front
        log.replaceChildren();
        shown = 0;
        [first] = logs;
      }
      if (logs.length === shown) return;
      const atEnd = log.scrollHeight - log.scrollTop - log.clientHeight < 24;
      log.append(...logs.slice(Math.max(shown, logs.length - 200)).map(logLine));
      while (log.childNodes.length > 200) log.firstChild.remove();
      shown = logs.length;
      if (atEnd) log.scrollTop = log.scrollHeight;
    },
  };
}
